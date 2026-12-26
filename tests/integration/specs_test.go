package integration

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SKYWALKER-STAR/digitalDistributor/internal/api"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/bridge"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/config"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/scheduler"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/supplier/mock"
)

func TestBridgeSpecs(t *testing.T) {
	s, _, _ := fixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	supplier, err := mock.New(ctx, s.DB)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	s.Supplier = supplier
	key := strings.Repeat("x", 32)
	s.Policy.Clients[0].Digest = config.Digest(key)
	s.Policy.Clients[0].Products = []string{"prod_1", "prod_2"}
	core := httptest.NewServer(api.Build(s.Policy, supplier, s))
	defer core.Close()
	done := make(chan struct{})
	go func() { defer close(done); scheduler.Run(ctx, s) }()
	defer func() { cancel(); <-done }()
	cfg := bridge.Settings{Shop: "shop", Account: "account", CoreURL: core.URL, CoreToken: key, ShopToken: strings.Repeat("y", 32)}
	if err = json.Unmarshal([]byte(`{"gift":{"spec_name":"面值","specs":{
 "300 HKD":{"product_id":"prod_1","max_unit_price":"2","sku_id":"A"},
 "500 HKD":{"product_id":"prod_2","max_unit_price":"3","sku_id":"B"}
 }}}`), &cfg.Items); err != nil {
		t.Fatal(err)
	}
	app, err := bridge.New(ctx, cfg, s.DB)
	if err != nil {
		t.Fatal(err)
	}
	call := func(order, sku, value, want string) string {
		t.Helper()
		body, _ := json.Marshal(bridge.Request{Shop: "account", Order: order, Buyer: "buyer", Item: "gift", Quantity: "1", SpecName: "面值", SKU: sku, SpecValue: value})
		req := httptest.NewRequest("POST", "/api/v1/xianyu/cards", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer "+cfg.ShopToken)
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		var out struct{ Status, Content, Reason string }
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.Status == "failed" {
			out.Status = out.Reason
		}
		if out.Status != want || (out.Content != "") != (want == "success") {
			t.Fatalf("got %s, expected %s", out.Status, want)
		}
		return out.Content
	}
	call("1", "", "", "spec_required")
	call("1", "", "unknown", "spec_not_mapped")
	call("1", "X", "300 HKD", "sku_not_mapped")
	call("1", "A", "500 HKD", "spec_mismatch")
	card := call("1", "", "300 HKD", "success")
	call("1", "B", "", "order_binding_conflict")
	if call("1", "A", "", "success") != card {
		t.Fatal("replay returned different card")
	}
	call("2", "B", "", "pending")
	cancel()
	<-done
	if _, err = s.DB.Exec(t.Context(), `update mock_purchases set placed=now()-interval '15 seconds'; update dd_orders set due=now() where status='PENDING'`); err != nil {
		t.Fatal(err)
	}
	if worked, err := s.Step(t.Context()); err != nil || !worked {
		t.Fatal("pending order was not resumed", err)
	}
	if call("2", "", "500 HKD", "success") == card {
		t.Fatal("two purchases returned the same card")
	}
	var count int
	err = s.DB.QueryRow(t.Context(), `select count(*) from xy_requests x join dd_orders o on o.id=x.order_id
 where (x.spec_value='300 HKD' and o.product='prod_1' and o.max_price=2)
 or (x.spec_value='500 HKD' and o.product='prod_2' and o.max_price=3)`).Scan(&count)
	if err != nil || count != 2 {
		t.Fatal("incorrect mapping", count, err)
	}
	if err = s.DB.QueryRow(t.Context(), "select count(*) from mock_purchases").Scan(&count); err != nil || count != 2 {
		t.Fatal("unexpected purchases", count, err)
	}
}
