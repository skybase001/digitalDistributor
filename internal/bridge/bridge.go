// Package bridge runs in the channel process. No channel credentials enter the core.
package bridge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/logging"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/SKYWALKER-STAR/digitalDistributor/internal/procurement"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Settings struct {
	Shop, Account, ShopToken, CoreURL, CoreToken string
	DeliveryURL, DeliveryToken                   string
	Items                                        map[string]Listing
}
type Server struct {
	cfg    Settings
	db     *pgxpool.Pool
	client *http.Client
}
type Request struct {
	SpecName  string `json:"spec_name"`
	SpecValue string `json:"spec_value"`
	SKU       string `json:"sku_id"`
	Shop      string `json:"shop_id"`
	Buyer     string `json:"buyer_id"`
	Item      string `json:"item_id"`
	Order     string `json:"order_id"`
	Quantity  string `json:"quantity"`
}

func privateDeliveryHost(host string) bool {
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsPrivate()
}

// Validate reports field names only. Credentials must never appear in diagnostics.
func (c Settings) Validate() error {
	var issues []error
	if c.DeliveryURL != "" || c.DeliveryToken != "" {
		u, e := url.Parse(c.DeliveryURL)
		if e != nil || !(u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || privateDeliveryHost(u.Hostname()))) || u.Path != "" && u.Path != "/" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.TrimSpace(c.DeliveryToken) == "" {
			issues = append(issues, errors.New("set XY_DELIVERY_URL to an HTTPS origin or a loopback/private-IP HTTP origin and XY_DELIVERY_TOKEN to an external delivery token"))
		}
	}
	if strings.TrimSpace(c.Shop) == "" {
		issues = append(issues, errors.New("missing XY_SHOP"))
	}
	if strings.TrimSpace(c.Account) == "" {
		issues = append(issues, errors.New("missing XY_ACCOUNT"))
	}
	if len(c.ShopToken) < 32 {
		issues = append(issues, errors.New("XY_TOKEN requires at least 32 bytes"))
	}
	if len(c.CoreToken) < 32 {
		issues = append(issues, errors.New("CORE_TOKEN requires at least 32 bytes"))
	}
	if c.CoreToken != "" && c.CoreToken == c.ShopToken {
		issues = append(issues, errors.New("XY_TOKEN and CORE_TOKEN must differ"))
	}
	if len(c.Items) == 0 {
		issues = append(issues, errors.New("XY_ITEMS_JSON requires a non-empty object"))
	}
	if err := validateListings(c.Items); err != nil {
		issues = append(issues, err)
	}
	u, err := url.Parse(c.CoreURL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" || u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "api")) {
		issues = append(issues, errors.New("CORE_URL must be an HTTPS origin or local http://api:3000, without a path"))
	}
	return errors.Join(issues...)
}
func New(ctx context.Context, c Settings, db *pgxpool.Pool) (*Server, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	c.CoreURL = strings.TrimRight(c.CoreURL, "/")
	_, err := db.Exec(ctx, `create table if not exists xy_requests(
 shop text not null, channel_order text not null,buyer_hash bytea not null,item text not null,
 external_id text not null unique, body bytea not null, order_id text,
 created timestamptz default now(), primary key(shop,channel_order));
 alter table xy_requests add column if not exists spec_name text not null default '',
 add column if not exists spec_value text not null default '',
 add column if not exists sku_id text not null default '',
 add column if not exists delivery_due timestamptz;
 create index if not exists xy_delivery_due on xy_requests(shop,delivery_due) where delivery_due is not null`)
	if err != nil {
		return nil, err
	}
	return &Server{c, db, &http.Client{Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

type result struct {
	ErrorCode string             `json:"error_code"`
	ID        string             `json:"order_id"`
	External  string             `json:"external_order_id"`
	Status    string             `json:"status"`
	Product   string             `json:"product_id"`
	Quantity  int64              `json:"quantity"`
	Delivery  []procurement.Item `json:"delivery"`
	Items     []result           `json:"items"`
}

func (s *Server) call(ctx context.Context, operation, path string, body []byte) (res result, status int) {
	start := time.Now()
	log := logging.From(ctx)
	defer func() { logging.HTTP(log, start, operation, status, false) }()
	var out result
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req, err := http.NewRequestWithContext(ctx, method, s.cfg.CoreURL+"/api/v1/orders"+path, bytes.NewReader(body))
	if err != nil {
		return out, 0
	}
	req.Header.Set(logging.Header, logging.ID(ctx))
	req.Header.Set("Authorization", "Bearer "+s.cfg.CoreToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		reason := "transport_error"
		if errors.Is(err, context.DeadlineExceeded) {
			reason = "timeout"
		}
		log = log.With("reason", reason)
		return out, 0
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return out, resp.StatusCode
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out) != nil {
		log = log.With("reason", "invalid_core_response")
		return result{}, 0
	}
	return out, resp.StatusCode
}

var failureMessages = map[string]string{
	"spec_required":          "多规格商品必须提供 spec_value 或 sku_id",
	"spec_mismatch":          "规格名称或 SKU 与规格值不匹配",
	"spec_not_mapped":        "闲鱼规格值未配置映射",
	"sku_not_mapped":         "闲鱼 SKU 未配置映射",
	"unexpected_spec":        "单规格商品收到规格参数，请核对商品配置",
	"invalid_input":          "请求体必须为单个 JSON 对象，shop_id、order_id、item_id、buyer_id、quantity 及可选 spec_name、spec_value、sku_id 均为字符串",
	"unsupported_quantity":   "quantity 必须为字符串 1",
	"shop_mismatch":          "shop_id 与店铺配置不匹配",
	"invalid_identifier":     "订单、商品、买家或店铺标识为空、过长或含未替换的模板变量",
	"item_not_mapped":        "闲鱼商品未配置映射",
	"invalid_product_config": "商品映射或采购限价配置无效",
	"database_error":         "订单记录写入失败，请核实后使用原单重试",
	"order_binding_conflict": "同一订单绑定的买家、商品或规格不一致，需人工核查",
	"snapshot_conflict":      "订单采购参数异常，需人工核查",
	"lookup_rejected":        "无法确认历史采购记录，请核查原单",
	"order_response_invalid": "采购请求被拒绝或订单信息不匹配，请核查原单",
	"order_link_failed":      "采购订单关联失败，请使用原单核查",
	"order_link_conflict":    "采购订单关联冲突，需人工核查",
	"unknown_order_status":   "采购状态未知，需人工核查",
	"delivery_rejected":      "卡密领取失败，请核查原单及领取权限",
	"invalid_delivery":       "卡密为空或数量不符，需人工核查",
}
var purchaseMessages = map[string]string{
	"INSUFFICIENT_BALANCE": "采购可用余额不足",
	"PRODUCT_UNAVAILABLE":  "商品不可用或库存不足",
	"PRICE_LIMIT_EXCEEDED": "采购价格超过限价",
	"SUPPLIER_FAILED":      "供应商拒绝采购",
	"SUPPLIER_REFUNDED":    "供应商已退款",
	"ADMISSION_TIMEOUT":    "采购前检查超时",
	"PURCHASE_UNKNOWN":     "采购结果未知",
	"DELIVERY_MISMATCH":    "交付信息不匹配",
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r = logging.Start(w, r)
	start := time.Now()
	log := logging.From(r.Context())
	log.Debug("channel request received")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	reply := func(code int, status, value, category, reason string) {
		log = log.With("category", category, "reason", reason)

		b := map[string]string{"status": status}
		if status == "success" {
			b["content"] = value
		} else {
			b["message"] = value
			if code == 422 {
				b["category"] = category
				b["reason"] = reason
			}
		}
		w.WriteHeader(code)
		err := json.NewEncoder(w).Encode(b)
		if err != nil {
			log = log.With("write_failed", true)
		}
		logging.HTTP(log.With("outcome", status), start, "xianyu.cards", code, err != nil)
	}
	reject := func(category, reason string) { reply(422, "failed", failureMessages[reason], category, reason) }
	pending := func(reason string) { reply(200, "pending", "采购处理中", "retryable", reason) }
	rejectCore := func(status int, reason string) {
		log = log.With("core_status", status)
		if status == 401 || status == 403 || status == 422 {
			reject("config_error", reason)
			return
		}
		reject("manual_review", reason)
	}
	if r.Method != "POST" || r.URL.Path != "/api/v1/xianyu/cards" {
		reason := "invalid_path"
		if r.Method != "POST" {
			reason = "invalid_method"
		}
		reply(404, "failed", "接口不存在", "config_error", reason)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.cfg.ShopToken)) != 1 {
		reply(401, "failed", "未授权", "config_error", "invalid_xy_token")
		return
	}
	var input Request
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	d.DisallowUnknownFields()
	if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF {
		reject("failed", "invalid_input")
		return
	}
	if input.Quantity != "1" {
		reject("failed", "unsupported_quantity")
		return
	}
	if input.Shop != s.cfg.Account {
		reject("config_error", "shop_mismatch")
		return
	}
	for _, v := range []string{input.Order, input.Item, input.Buyer, input.Shop} {
		if !validLabel(v) {
			reject("failed", "invalid_identifier")
			return
		}
	}
	listing, ok := s.cfg.Items[input.Item]
	if !ok {
		reject("config_error", "item_not_mapped")
		return
	}
	item, value, reason := listing.resolve(input)
	if reason != "" {
		reject("config_error", reason)
		return
	}
	log = log.With("configured_product_id", item.Product, "spec_name", listing.SpecName, "spec_value", value, "sku_id", item.SKU)
	log.Debug("item mapped")
	ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
	defer cancel()
	external := fmt.Sprintf("xy_%x", sha256.Sum256([]byte(s.cfg.Shop+"\x00"+input.Order)))
	buyer := sha256.Sum256([]byte(input.Buyer))
	in := item.Offer.order(external)
	body, _ := json.Marshal(in)
	var id string
	err := s.db.QueryRow(ctx, `insert into xy_requests as x(shop,channel_order,buyer_hash,item,external_id,body,spec_name,spec_value,sku_id) values($1,$2,$3,$4,$5,$6,$7,$8,$9)
 on conflict(shop,channel_order) do update set shop=x.shop where x.buyer_hash=excluded.buyer_hash and x.item=excluded.item
 and x.spec_name=excluded.spec_name and x.spec_value=excluded.spec_value and x.sku_id=excluded.sku_id
 returning x.body,coalesce(x.order_id,'')`, s.cfg.Shop, input.Order, buyer[:], input.Item, external, body, listing.SpecName, value, item.SKU).Scan(&body, &id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		log.Error("channel database write failed")
		reject("retryable", "database_error")
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		reject("manual_review", "order_binding_conflict")
		return
	}
	if json.Unmarshal(body, &in) != nil || in.ExternalID != external {
		reject("manual_review", "snapshot_conflict")
		return
	}
	log = log.With("product_id", in.ProductID)
	var o result
	var status int
	replay := id != ""
	if id != "" {
		o, status = s.call(ctx, "core.get", "/"+url.PathEscape(id), nil)
	} else {
		// Look up a committed order first, including after a lost create response.
		list, code := s.call(ctx, "core.lookup", "?external_order_id="+url.QueryEscape(external), nil)
		if code == 0 || code == 429 || code >= 500 {
			log = log.With("core_status", code)
			pending("lookup_unavailable")
			return
		}
		if code != 200 || list.Items == nil || len(list.Items) > 1 {
			rejectCore(code, "lookup_rejected")
			return
		}
		if len(list.Items) == 1 {
			replay = true
			o = list.Items[0]
			status = 200
		} else {
			o, status = s.call(ctx, "core.create", "", body)
		}
	}
	if status == 0 || status == 429 || status >= 500 {
		log = log.With("core_status", status)
		pending("order_unavailable")
		return
	}
	if status < 200 || status > 202 || o.ID == "" || o.External != external || o.Quantity != 1 || o.Product != in.ProductID || id != "" && o.ID != id {
		rejectCore(status, "order_response_invalid")
		return
	}
	log = log.With("order_id", o.ID, "replay", replay)
	tag, err := s.db.Exec(ctx, "update xy_requests set order_id=$2 where external_id=$1 and (order_id is null or order_id=$2)", external, o.ID)
	if err != nil {
		log.Error("channel order link failed")
		reject("retryable", "order_link_failed")
		return
	}
	if tag.RowsAffected() != 1 {
		reject("manual_review", "order_link_conflict")
		return
	}
	switch o.Status {
	case "PENDING":
		if s.cfg.DeliveryURL != "" {
			if _, err := s.db.Exec(ctx, "update xy_requests set delivery_due=coalesce(delivery_due,now()) where external_id=$1", external); err != nil {
				reject("retryable", "database_error")
				return
			}
		}
		reply(200, "pending", "采购处理中", "pending", "order_pending")
		return
	case "FAILED", "MANUAL_REVIEW":
		log = log.With("order_status", o.Status, "error_code", o.ErrorCode)
		message, known := purchaseMessages[o.ErrorCode]
		if !known {
			message = "采购未完成"
		}
		if o.Status == "MANUAL_REVIEW" {
			message += "，需人工核查"
		}
		reply(422, "failed", message, strings.ToLower(o.Status), "order_not_successful")
		return
	case "SUCCESS":
	// Only verified successful orders can proceed to delivery.
	default:
		reject("manual_review", "unknown_order_status")
		return
	}
	if len(o.Delivery) == 0 {
		delivered, code := s.call(ctx, "core.delivery", "/"+url.PathEscape(o.ID)+"/delivery", nil)
		if code == 0 || code >= 500 || code == 429 || code == 202 {
			log = log.With("core_status", code)
			pending("delivery_unavailable")
			return
		}
		if code != 200 || delivered.Status != "SUCCESS" || delivered.ID != o.ID {
			rejectCore(code, "delivery_rejected")
			return
		}
		o = delivered
	}
	if len(o.Delivery) != 1 || strings.TrimSpace(o.Delivery[0].Code) == "" {
		reject("manual_review", "invalid_delivery")
		return
	}
	reply(200, "success", o.Delivery[0].Code, "success", "card_returned")
}
