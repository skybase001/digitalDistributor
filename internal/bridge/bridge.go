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
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/SKYWALKER-STAR/digitalDistributor/internal/procurement"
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
	ID       string             `json:"order_id"`
	External string             `json:"external_order_id"`
	Status   string             `json:"status"`
	Product  string             `json:"product_id"`
	Quantity int64              `json:"quantity"`
	Delivery []procurement.Item `json:"delivery"`
	Items    []result           `json:"items"`
}

func (s *Server) call(ctx context.Context, path string, body []byte) (result, int) {
	var out result
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req, err := http.NewRequestWithContext(ctx, method, s.cfg.CoreURL+"/api/v1/orders"+path, bytes.NewReader(body))
	if err != nil {
		return out, 0
	}
	req.Header.Set("Authorization", "Bearer "+s.cfg.CoreToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return out, 0
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return out, resp.StatusCode
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out) != nil {
		return result{}, 0
	}
	return out, resp.StatusCode
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	reply := func(code int, status, value string) {
		b := map[string]string{"status": status}
		if status == "success" {
			b["content"] = value
		} else {
			b["message"] = value
		}
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(b)
	}
	reject := func() { reply(422, "failed", "需人工核查") }
	pending := func() { reply(200, "pending", "采购处理中") }
	if r.Method != "POST" || r.URL.Path != "/api/v1/xianyu/cards" {
		reply(404, "failed", "接口不存在")
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.cfg.ShopToken)) != 1 {
		reply(401, "failed", "未授权")
		return
	}
	var input Request
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	d.DisallowUnknownFields()
	if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF || input.Quantity != "1" || input.Shop != s.cfg.Account {
		reject()
		return
	}
	for _, v := range []string{input.Order, input.Item, input.Buyer, input.Shop} {
		if strings.TrimSpace(v) == "" || strings.ContainsAny(v, "{}\x00") || len(v) > 128 {
			reject()
			return
		}
	}
	item, ok := s.cfg.Items[input.Item]
	if !ok {
		reject()
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
	defer cancel()
	external := fmt.Sprintf("xy_%x", sha256.Sum256([]byte(s.cfg.Shop+"\x00"+input.Order)))
	buyer := sha256.Sum256([]byte(input.Buyer))
	in := procurement.CreateOrder{ExternalID: external, ProductID: item.Product, Quantity: 1, MaxUnitPrice: item.Price, Currency: "USD"}
	if !in.Valid() {
		reject()
		return
	}
	body, _ := json.Marshal(in)
	var id string
	err := s.db.QueryRow(ctx, `insert into xy_requests as x(shop,channel_order,buyer_hash,item,external_id,body) values($1,$2,$3,$4,$5,$6)
 on conflict(shop,channel_order) do update set shop=x.shop where x.buyer_hash=excluded.buyer_hash and x.item=excluded.item
 returning x.body,coalesce(x.order_id,'')`, s.cfg.Shop, input.Order, buyer[:], input.Item, external, body).Scan(&body, &id)
	if err != nil || json.Unmarshal(body, &in) != nil || in.ExternalID != external {
		reject()
		return
	}
	var o result
	var status int
	if id != "" {
		o, status = s.call(ctx, "/"+url.PathEscape(id), nil)
	} else {
		// Look up a committed order first, including after a lost create response.
		list, code := s.call(ctx, "?external_order_id="+url.QueryEscape(external), nil)
		if code == 0 || code == 429 || code >= 500 {
			pending()
			return
		}
		if code != 200 || list.Items == nil || len(list.Items) > 1 {
			reject()
			return
		}
		if len(list.Items) == 1 {
			o = list.Items[0]
			status = 200
		} else {
			o, status = s.call(ctx, "", body)
		}
	}
	if status == 0 || status == 429 || status >= 500 {
		pending()
		return
	}
	if status < 200 || status > 202 || o.ID == "" || o.External != external || o.Quantity != 1 || o.Product != in.ProductID || id != "" && o.ID != id {
		reject()
		return
	}
	tag, err := s.db.Exec(ctx, "update xy_requests set order_id=$2 where external_id=$1 and (order_id is null or order_id=$2)", external, o.ID)
	if err != nil || tag.RowsAffected() != 1 {
		reject()
		return
	}
	if o.Status == "PENDING" {
		pending()
		return
	}
	if o.Status != "SUCCESS" {
		reject()
		return
	}
	if len(o.Delivery) == 0 {
		delivered, code := s.call(ctx, "/"+url.PathEscape(o.ID)+"/delivery", nil)
		if code == 0 || code >= 500 || code == 429 || code == 202 {
			pending()
			return
		}
		if code != 200 || delivered.Status != "SUCCESS" || delivered.ID != o.ID {
			reject()
			return
		}
		o = delivered
	}
	if len(o.Delivery) != 1 || strings.TrimSpace(o.Delivery[0].Code) == "" {
		reject()
		return
	}
	reply(200, "success", o.Delivery[0].Code)
}
