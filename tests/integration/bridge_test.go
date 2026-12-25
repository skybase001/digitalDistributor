package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SKYWALKER-STAR/digitalDistributor/internal/api"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/bridge"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/config"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/procurement"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/scheduler"
)

func TestBridge(t *testing.T) {
	s, f, _ := fixture(t)
	key := strings.Repeat("d", 32)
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
	app, err := bridge.New(ctx, cfg, s.DB)
	if err != nil {
		t.Fatal(err)
	}
	call := func(order, buyer, qty, want string) {
		t.Helper()
		body := fmt.Sprintf(`{"order_id":"%s","shop_id":"account","buyer_id":"%s","item_id":"SKU","quantity":"%s"}`, order, buyer, qty)
		req := httptest.NewRequest("POST", "/api/v1/xianyu/cards", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+cfg.ShopToken)
		resp := httptest.NewRecorder()
		app.ServeHTTP(resp, req)
		var out struct{ Status, Content string }
		if json.Unmarshal(resp.Body.Bytes(), &out) != nil || out.Status != want || (out.Content != "") != (want == "success") {
			t.Fatalf("unexpected %d %s", resp.Code, out.Status)
		}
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
	call("two", "A", "1", "pending")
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
	call("two", "A", "1", "success")
	if f.calls.Load() != 2 {
		t.Fatal("async recharged")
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
