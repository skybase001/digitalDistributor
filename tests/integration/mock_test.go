package integration

import (
	g "github.com/SKYWALKER-STAR/digitalDistributor/internal/supplier/g2bulk"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/supplier/mock"
	"testing"
	"time"
)

func TestMockSupplier(t *testing.T) {
	ctx := t.Context()
	db := testDB(t)
	c, err := mock.New(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	intent := g.Intent{UUID: "one", Reference: "first", ProductID: 2, Quantity: 1}
	r, err := c.Purchase(ctx, intent)
	if err != nil || r.Status != "PENDING" {
		t.Fatal(r.Status, err)
	}
	if _, err = db.Exec(ctx, "update mock_purchases set placed=now()-interval '11 seconds'"); err != nil {
		t.Fatal(err)
	}
	restarted, err := mock.New(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	done, err := restarted.Purchase(ctx, intent)
	if err != nil || done.UID != r.UID || len(done.Codes) != 1 {
		t.Fatal(done.Status, err)
	}
	intent = g.Intent{UUID: "two", Reference: "lost", ProductID: 4, Quantity: 1, FirstAttempt: time.Now()}
	if _, err = c.Purchase(ctx, intent); err != g.ErrUnknown {
		t.Fatal(err)
	}
	orders, _, err := c.Orders(ctx, 1, 100)
	if err != nil || len(orders) != 2 || orders[0].Description != "lost" {
		t.Fatal(orders, err)
	}
	tx, _, err := c.Transactions(ctx, 1, 100)
	if err != nil || len(tx) != 2 || tx[1].UID != done.Transaction || !tx[0].Before.Equal(*tx[1].After) {
		t.Fatal(tx, err)
	}
}
