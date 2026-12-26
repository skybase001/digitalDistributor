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
	"net/url"
	"strings"
	"time"

	"github.com/SKYWALKER-STAR/digitalDistributor/internal/procurement"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Settings struct {
	Shop, Account, ShopToken, CoreURL, CoreToken string
	Items                                        map[string]struct {
		Product string `json:"product_id"`
		Price   string `json:"max_unit_price"`
	}
}
type Server struct {
	cfg    Settings
	db     *pgxpool.Pool
	client *http.Client
}
type Request struct {
	Shop     string `json:"shop_id"`
	Buyer    string `json:"buyer_id"`
	Item     string `json:"item_id"`
	Order    string `json:"order_id"`
	Quantity string `json:"quantity"`
}

// Validate reports field names only. Credentials must never appear in diagnostics.
func (c Settings) Validate() error {
	var issues []error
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
 created timestamptz default now(), primary key(shop,channel_order))`)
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
		}
		w.WriteHeader(code)
		err := json.NewEncoder(w).Encode(b)
		if err != nil {
			log = log.With("write_failed", true)
		}
		logging.HTTP(log.With("outcome", status), start, "xianyu.cards", code, err != nil)
	}
	reject := func(category, reason string) { reply(422, "failed", "需人工核查", category, reason) }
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
		if strings.TrimSpace(v) == "" || strings.ContainsAny(v, "{}\x00") || len(v) > 128 {
			reject("failed", "invalid_identifier")
			return
		}
	}
	item, ok := s.cfg.Items[input.Item]
	if !ok {
		reject("config_error", "item_not_mapped")
		return
	}
	log = log.With("product_id", item.Product)
	log.Debug("item mapped")
	ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
	defer cancel()
	external := fmt.Sprintf("xy_%x", sha256.Sum256([]byte(s.cfg.Shop+"\x00"+input.Order)))
	buyer := sha256.Sum256([]byte(input.Buyer))
	in := procurement.CreateOrder{ExternalID: external, ProductID: item.Product, Quantity: 1, MaxUnitPrice: item.Price, Currency: "USD"}
	if !in.Valid() {
		reject("config_error", "invalid_product_config")
		return
	}
	body, _ := json.Marshal(in)
	var id string
	err := s.db.QueryRow(ctx, `insert into xy_requests as x(shop,channel_order,buyer_hash,item,external_id,body) values($1,$2,$3,$4,$5,$6)
 on conflict(shop,channel_order) do update set shop=x.shop where x.buyer_hash=excluded.buyer_hash and x.item=excluded.item
 returning x.body,coalesce(x.order_id,'')`, s.cfg.Shop, input.Order, buyer[:], input.Item, external, body).Scan(&body, &id)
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
		reply(200, "pending", "采购处理中", "pending", "order_pending")
		return
	case "FAILED", "MANUAL_REVIEW":
		log = log.With("order_status", o.Status, "error_code", o.ErrorCode)
		reject(strings.ToLower(o.Status), "order_not_successful")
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
