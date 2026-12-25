package integration

import (
	"context"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/procurement"
	g "github.com/SKYWALKER-STAR/digitalDistributor/internal/supplier/g2bulk"
	"testing"
)

type evidence struct {
	local string
	*testSupplier
}

func (e evidence) Order(ctx context.Context, id string) (g.Order, error) {
	o, err := e.testSupplier.Order(ctx, id)
	o.Description = e.local
	return o, err
}
func TestVerifiedRecovery(t *testing.T) {
	s, f, c := fixture(t)
	ctx := t.Context()
	f.lost.Store(true)
	in := procurement.CreateOrder{ExternalID: "lost", ProductID: "prod_2", Quantity: 1, MaxUnitPrice: "6", Currency: "USD"}
	o, _, err := s.Create(ctx, c, in, "req")
	if err != nil {
		t.Fatal(err)
	}
	step := func() {
		t.Helper()
		if ok, err := s.Step(ctx); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	step()
	s.Policy.Enabled = false
	if _, err = s.DB.Exec(ctx, "update dd_orders set due=now() where id=$1", o.ID); err != nil {
		t.Fatal(err)
	}
	step()
	resume := func(reference string) error {
		return procurement.ResumeVerified(ctx, s.DB, evidence{reference, f}, "test", o.ID, "ORD1", "ops", "T-01")
	}
	if resume("other") == nil {
		t.Fatal("accepted mismatched reference")
	}
	if err = resume(o.ID); err != nil {
		t.Fatal(err)
	}
	step()
	result, err := s.Get(ctx, c.ID, o.ID)
	if err != nil || result.Status != "SUCCESS" || f.calls.Load() != 1 {
		t.Fatal(result, err)
	}
	if resume(o.ID) == nil {
		t.Fatal("modified terminal order")
	}
	if _, err = s.Reveal(ctx, c, o.ID, "req"); err != nil {
		t.Fatal(err)
	}
}
func TestConcurrentWallet(t *testing.T) {
	s, f, c := fixture(t)
	ctx := t.Context()
	f.pending.Store(true)
	for _, id := range []string{"one", "two"} {
		_, _, err := s.Create(ctx, c, procurement.CreateOrder{ExternalID: id, ProductID: "prod_2", Quantity: 1, MaxUnitPrice: "11", Currency: "USD"}, "test")
		if err != nil {
			t.Fatal(err)
		}
	}
	errs := make(chan error, 2)
	for range 2 {
		go func() { _, err := s.Step(ctx); errs <- err }()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	b, err := s.Snapshot(ctx)
	if err != nil || f.calls.Load() != 1 || b.Reserved.String() != "11" {
		t.Fatal(err, b, f.calls.Load())
	}
}
