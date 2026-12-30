package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/logging"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SKYWALKER-STAR/digitalDistributor/internal/api"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/bridge"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/config"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/procurement"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/scheduler"
)

func TestBridge(t *testing.T) {
	s, f, _ := fixture(t)
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(old)
	key := strings.Repeat("d", 32)
	const trace = "12345678123412341234123456789abc"
	defer func() {
		if t.Failed() {
			return
		}
		data := logs.String()
		for _, secret := range []string{key, strings.Repeat("s", 32), "SECRET-CARD", "private-buyer", "external_order_id="} {
			if strings.Contains(data, secret) {
				t.Error("sensitive data in log")
			}
		}
		for _, event := range []string{"core.create", "order accepted", "order completed", "xianyu.cards", "order retry scheduled"} {
			found := false
			for _, line := range strings.Split(data, "\n") {
				if strings.Contains(line, event) && strings.Contains(line, trace) {
					found = true
				}
			}
			if !found {
				t.Errorf("missing correlated %s", event)
			}
		}
	}()
	s.Policy.Clients[0].Digest = config.Digest(key)
	core := httptest.NewServer(api.Build(s.Policy, f, s))
	defer core.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); scheduler.Run(ctx, s) }()
	defer func() { cancel(); <-done }()
	cfg := bridge.Settings{Shop: "stable-shop", Account: "account", ShopToken: strings.Repeat("s", 32), CoreToken: key, CoreURL: core.URL}
	if err := json.Unmarshal([]byte(`{"SKU":{"product_id":"prod_2","max_unit_price":"6"}}`), &cfg.Items); err != nil {
		t.Fatal(err)
	}
	delivered := make(chan string, 2)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]string
		if r.URL.Path != "/api/external/orders/two/deliver" || json.NewDecoder(r.Body).Decode(&payload) != nil {
			w.WriteHeader(400)
			return
		}
		delivered <- payload["idempotency_key"]
		json.NewEncoder(w).Encode(map[string]string{"status": "succeeded", "idempotency_key": payload["idempotency_key"], "order_id": "two"})
	}))
	defer receiver.Close()
	cfg.DeliveryURL = receiver.URL
	cfg.DeliveryToken = "test-external"
	app, err := bridge.New(ctx, cfg, s.DB)
	if err != nil {
		t.Fatal(err)
	}
	call := func(order, buyer, qty, want string) {
		t.Helper()
		body := fmt.Sprintf(`{"order_id":"%s","shop_id":"account","buyer_id":"%s","item_id":"SKU","quantity":"%s"}`, order, buyer, qty)
		req := httptest.NewRequest("POST", "/api/v1/xianyu/cards", strings.NewReader(body))
		if order == "two" && want == "pending" {
			req.Header.Set(logging.Header, trace)
		}
		req.Header.Set("Authorization", "Bearer "+cfg.ShopToken)
		resp := httptest.NewRecorder()
		app.ServeHTTP(resp, req)
		if id := resp.Header().Get(logging.Header); id == "" || want == "pending" && id != trace {
			t.Fatal("missing channel trace")
		}
		var out struct{ Status, Content, Category, Reason, Message string }
		if json.Unmarshal(resp.Body.Bytes(), &out) != nil || out.Status != want || (out.Content != "") != (want == "success") {
			t.Fatalf("unexpected %d %s", resp.Code, out.Status)
		}
		if want == "failed" && (resp.Code != 422 || out.Category == "" || out.Reason == "" || out.Message == "" || out.Message == "需人工核查") {
			t.Error("missing failure details")
		}
		if order == "over-limit" && (out.Category != "manual_review" || !strings.Contains(out.Message, "超过限价")) {
			t.Error("missing price review details")
		}
	}
	req := httptest.NewRequest("POST", "/api/v1/xianyu/cards", strings.NewReader(`{"quantity":1}`))
	req.Header.Set("Authorization", "Bearer "+cfg.ShopToken)
	resp := httptest.NewRecorder()
	app.ServeHTTP(resp, req)
	if resp.Code != 422 || !strings.Contains(resp.Body.String(), `"reason":"invalid_input"`) || !strings.Contains(resp.Body.String(), "字符串") {
		t.Error("expected JSON type guidance")
	}

	call("one", "A", "2", "failed")
	call("one", "A", "1", "success")
	call("one", "B", "1", "failed")
	if _, err = s.DB.Exec(ctx, "update xy_requests set order_id=null"); err != nil {
		t.Fatal(err)
	}
	call("one", "A", "1", "success")
	if f.calls.Load() != 1 {
		t.Fatal("duplicate purchase")
	}
	f.pending.Store(true)
	call("two", "private-buyer", "1", "pending")
	if _, err = s.DB.Exec(ctx, "update dd_orders set due=now() where status='PENDING'"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		worked, err := s.Step(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !worked {
			break
		}
	}
	call("two", "private-buyer", "1", "success")
	// Start notification after procurement finished, as on restart after a short pending response.
	var expected string
	if err := s.DB.QueryRow(ctx, "select external_id from xy_requests where channel_order='two' and delivery_due is not null").Scan(&expected); err != nil {
		t.Fatal(err)
	}
	dispatchCtx, stopDispatch := context.WithCancel(ctx)
	dispatchDone := make(chan struct{})
	go func() { defer close(dispatchDone); app.RunDeliveries(dispatchCtx) }()
	defer func() { stopDispatch(); <-dispatchDone }()
	select {
	case got := <-delivered:
		if got != expected {
			t.Fatal("delivery key does not identify original order")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("deferred delivery not triggered")
	}

	var count int
	if err := s.DB.QueryRow(ctx, "select count(*) from dd_audit where request_id=$1 and action in ('CREATE','SUCCESS')", trace).Scan(&count); err != nil || count != 2 {
		t.Fatal("trace not persisted across polling", err)
	}
	if f.calls.Load() != 2 {
		t.Fatal("async recharged")
	}
	f.pending.Store(false)
	f.price.Store(2)
	call("over-limit", "A", "1", "failed")
	f.price.Store(0)
	f.refund.Store(true)
	call("refund", "A", "1", "failed")
	for _, want := range []string{
		`"category":"manual_review","reason":"order_binding_conflict"`,
		`"category":"pending","reason":"order_pending"`,
		`"order_status":"MANUAL_REVIEW","error_code":"PRICE_LIMIT_EXCEEDED","category":"manual_review"`,
		`"order_status":"FAILED","error_code":"SUPPLIER_REFUNDED","category":"failed"`,
	} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("missing bridge diagnostic %s", want)
		}
	}
}

func TestStopAndReview(t *testing.T) {
	s, f, c := fixture(t)
	ctx := t.Context()
	in := procurement.CreateOrder{ExternalID: "1", ProductID: "prod_2", Quantity: 1, MaxUnitPrice: "7", Currency: "USD"}
	f.price.Store(3)
	o, _, err := s.Create(ctx, c, in, "x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Step(ctx); err != nil {
		t.Fatal(err)
	}
	o, err = s.Get(ctx, c.ID, o.ID)
	if err != nil || o.Status != "MANUAL_REVIEW" || *o.Code != "PRICE_LIMIT_EXCEEDED" {
		t.Fatal(o, err)
	}
	if _, err = s.Reveal(ctx, c, o.ID, "x"); err == nil {
		t.Fatal("released disputed codes")
	}
	f.price.Store(0)
	f.refund.Store(true)
	in.ExternalID = "2"
	o, _, err = s.Create(ctx, c, in, "y")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Step(ctx); err != nil {
		t.Fatal(err)
	}
	s.Policy.Enabled = false
	o, _, err = s.Create(ctx, c, in, "y")
	if err != nil || o.Status != "FAILED" || *o.Code != "SUPPLIER_REFUNDED" {
		t.Fatal(o, err)
	}
	in.ExternalID = "3"
	if _, _, err = s.Create(ctx, c, in, "z"); err != procurement.ErrDisabled {
		t.Fatal("stop switch", err)
	}
}
