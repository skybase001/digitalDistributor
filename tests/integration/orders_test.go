package integration

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SKYWALKER-STAR/digitalDistributor/internal/api"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/config"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/delivery"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/procurement"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/scheduler"
	g "github.com/SKYWALKER-STAR/digitalDistributor/internal/supplier/g2bulk"
	"github.com/SKYWALKER-STAR/digitalDistributor/migrations"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

type testSupplier struct {
	fake
	calls   atomic.Int64
	pending atomic.Bool
	lost    atomic.Bool
	refund  atomic.Bool
	price   atomic.Int64
}

func (f *testSupplier) Purchase(ctx context.Context, i g.Intent) (g.Result, error) {
	n := f.calls.Add(1)
	if f.lost.Load() {
		return g.Result{}, g.ErrUnknown
	}
	id := fmt.Sprintf("ORD%d", n)
	if f.pending.Load() {
		return g.Result{UID: id, Status: "PENDING"}, nil
	}
	return f.Delivery(ctx, id, i.ProductID, i.Quantity)
}
func (f *testSupplier) Delivery(ctx context.Context, id string, p, q int64) (g.Result, error) {
	if f.refund.Load() {
		return g.Result{UID: id, Status: "REFUNDED"}, nil
	}
	return g.Result{UID: id, Status: "COMPLETED", Codes: []string{"SECRET-CARD-" + id}}, nil
}
func (f *testSupplier) Order(ctx context.Context, id string) (g.Order, error) {
	amount := decimal.NewFromInt(5 + f.price.Load())
	o := g.Order{UID: id, Status: "COMPLETED", Total: &amount, ProductID: 2, Quantity: 1}
	if f.refund.Load() {
		o.Refunded = true
		o.Status = "REFUNDED"
	}
	return o, nil
}
func (f *testSupplier) Orders(context.Context, int, int) ([]g.Order, g.Pagination, error) {
	return nil, g.Pagination{}, nil
}
func (f *testSupplier) Transactions(context.Context, int, int) ([]g.Transaction, g.Pagination, error) {
	a, b, c := decimal.NewFromInt(5), decimal.NewFromInt(20), decimal.NewFromInt(15)
	return []g.Transaction{{UID: "TXN1", Kind: "charge_balance", Amount: &a, Before: &b, After: &c, Created: time.Now().UTC().Format(time.RFC3339)}}, g.Pagination{Pages: 1}, nil
}

func testDB(t *testing.T) *pgxpool.Pool {
	dsn := os.Getenv("DD_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set DD_TEST_DATABASE_URL to a dedicated test database")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("dsn")
	}
	schema := fmt.Sprintf("ddtest_%d", time.Now().UnixNano())
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(t.Context(), "create schema "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, err := db.Exec(context.Background(), "drop schema "+schema+" cascade")
		if err != nil {
			t.Error(err)
		}
		db.Close()
	})
	for range 2 {
		if err = migrations.Apply(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func fixture(t *testing.T) (*procurement.Service, *testSupplier, config.Client) {
	db := testDB(t)
	f := &testSupplier{}
	vault, err := delivery.New("1", map[string]string{"1": base64.StdEncoding.EncodeToString(make([]byte, 32))})
	if err != nil {
		t.Fatal(err)
	}
	who := config.Client{ID: "shop", Digest: config.Digest("dev"), MaxQty: 1, MaxCost: decimal.NewFromInt(30), Scopes: []string{"orders:create", "orders:read", "delivery:read", "balance:read", "catalog:read"}, Products: []string{"prod_2"}}
	other := who
	other.ID = "other"
	other.Digest = config.Digest("second")
	restricted := who
	restricted.Scopes = []string{"orders:read", "orders:create"}
	restricted.Digest = config.Digest("restricted")
	a := config.Access{Account: "test", Enabled: true, Clients: []config.Client{who, other, restricted}}
	s, err := procurement.New(t.Context(), db, f, a, vault)
	if err != nil {
		t.Fatal(err)
	}
	return s, f, who
}

func TestFullService(t *testing.T) {
	s, f, _ := fixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); scheduler.Run(ctx, s) }()
	defer func() { cancel(); <-done }()
	app := api.Build(s.Policy, f, s)
	call := func(path, body, key string, expected int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != expected {
			t.Fatalf("%s got %d want %d %s", path, w.Code, expected, w.Body.String())
		}
		return w.Body.String()
	}
	const body = `{"external_order_id":"A","product_id":"prod_2","quantity":1,"max_unit_price":"6.00","currency":"USD"}`
	for _, p := range []string{"categories", "products", "products/prod_2", "balance"} {
		call(p, "", "dev", 200)
	}
	raw := call("orders", body, "dev", 201)
	var o procurement.Order
	if json.Unmarshal([]byte(raw), &o) != nil || o.Status != "SUCCESS" || !strings.Contains(raw, "SECRET-CARD") {
		t.Fatal("immediate delivery")
	}
	call("orders", strings.Replace(body, "6.00", "6", 1), "dev", 200)
	call("orders", strings.Replace(body, "6.00", "7", 1), "dev", 409)
	path := "orders/" + o.ID
	for _, result := range []string{call(path, "", "dev", 200), call("orders?external_order_id=A&status=SUCCESS", "", "dev", 200), call("orders", body, "restricted", 200)} {
		if strings.Contains(result, "SECRET-CARD") || !strings.Contains(result, o.ID) {
			t.Fatal("unsafe read")
		}
	}
	call(path, "", "second", 404)
	call(path+"/delivery", "", "second", 404)
	call(path+"/delivery", "", "restricted", 403)
	call("balance", "", "restricted", 403)
	for range 2 {
		if !strings.Contains(call(path+"/delivery", "", "dev", 200), "SECRET-CARD") {
			t.Fatal("delivery")
		}
	}
	if f.calls.Load() != 1 {
		t.Fatal("repurchase")
	}
	call("orders", body, "second", 201)
	var audit int
	var data []byte
	if err := s.DB.QueryRow(ctx, "select ciphertext,(select count(*) from dd_audit where order_id=$1 and action='REVEAL') from dd_orders where id=$1", o.ID).Scan(&data, &audit); err != nil || audit != 4 || strings.Contains(string(data), "SECRET-CARD") {
		t.Fatal(err, audit)
	}
	if _, err := s.Vault.Open("different", "1", data); err == nil {
		t.Fatal("unbound ciphertext")
	}
	for range 2 {
		if err := s.Reconcile(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := s.DB.QueryRow(ctx, "select count(*) from dd_ledger").Scan(&count); err != nil || count != 1 {
		t.Fatal(err, count)
	}
}

func TestRecovery(t *testing.T) {
	s, f, c := fixture(t)
	ctx := t.Context()
	in := procurement.CreateOrder{ExternalID: "A", ProductID: "prod_2", Quantity: 1, MaxUnitPrice: "11", Currency: "USD"}
	f.pending.Store(true)
	var created atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, fresh, err := s.Create(ctx, c, in, "req")
			if err != nil {
				t.Error(err)
			}
			if fresh {
				created.Add(1)
			}
		}()
	}
	wg.Wait()
	if created.Load() != 1 {
		t.Fatal("duplicate")
	}
	step := func() {
		t.Helper()
		if ok, err := s.Step(ctx); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	step()
	in.ExternalID = "B"
	second, _, err := s.Create(ctx, c, in, "req")
	if err != nil {
		t.Fatal(err)
	}
	step()
	b, err := s.Get(ctx, c.ID, second.ID)
	if err != nil || b.Status != "FAILED" || *b.Code != "INSUFFICIENT_BALANCE" {
		t.Fatal(err, b)
	}
	if _, err = s.DB.Exec(ctx, "update dd_orders set due=now(),lease=now()-interval '1 second' where status='PENDING'"); err != nil {
		t.Fatal(err)
	}
	s, err = procurement.New(ctx, s.DB, f, s.Policy, s.Vault)
	if err != nil {
		t.Fatal(err)
	}
	step()
	if f.calls.Load() != 1 {
		t.Fatal("pending recharged")
	}
	f.lost.Store(true)
	in.ExternalID = "C"
	unknown, _, err := s.Create(ctx, c, in, "req")
	if err != nil {
		t.Fatal(err)
	}
	step()
	if _, err = s.DB.Exec(ctx, "update dd_orders set due=now(),first_sent=now()-interval '31 minutes' where id=$1", unknown.ID); err != nil {
		t.Fatal(err)
	}
	step()
	u, err := s.Get(ctx, c.ID, unknown.ID)
	if err != nil || u.Status != "MANUAL_REVIEW" || f.calls.Load() != 2 {
		t.Fatal(err, u)
	}
	snapshot, err := s.Snapshot(ctx)
	if err != nil || snapshot.Reserved.String() != "11" {
		t.Fatal(err, snapshot)
	}
}
func TestCursor(t *testing.T) {
	app := api.WithSupplier("dev", fake{})
	request := func(path string, code int) string {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/"+path, nil)
		req.Header.Set("Authorization", "Bearer dev")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatal(w.Code)
		}
		return w.Body.String()
	}
	var page struct {
		Cursor string `json:"next_cursor"`
	}
	if json.Unmarshal([]byte(request("categories?limit=1", 200)), &page) != nil || page.Cursor == "" {
		t.Fatal("cursor")
	}
	if !strings.Contains(request("categories?cursor="+page.Cursor, 200), "two") {
		t.Fatal("page")
	}
	request("products?cursor="+page.Cursor, 422)
	request("categories?cursor="+page.Cursor+"&category_id=3", 422)
}
