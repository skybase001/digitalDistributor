package integration

import (
	"context"
	"encoding/json"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/api"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/supplier/g2bulk"
	"github.com/shopspring/decimal"
	"net/http/httptest"
	"os"
	"testing"
)

type fake struct{}

func (fake) Balance(context.Context) (decimal.Decimal, error) {
	return decimal.RequireFromString("19.9987"), nil
}
func (fake) Categories(context.Context) ([]g2bulk.Category, error) {
	return []g2bulk.Category{{ID: 2, Title: "two"}, {ID: 1, Title: "one"}}, nil
}
func (fake) Product(context.Context, int64) (g2bulk.Product, error) {
	price := decimal.RequireFromString("0.005")
	stock := int64(-1)
	return g2bulk.Product{ID: 2, CategoryID: 1, Title: "example", UnitPrice: &price, Stock: &stock}, nil
}
func (f fake) Products(ctx context.Context) ([]g2bulk.Product, error) {
	p, _ := f.Product(ctx, 2)
	return []g2bulk.Product{p}, nil
}

func TestReads(t *testing.T) {
	app := api.WithSupplier("dev", fake{})
	for _, tc := range []struct {
		path   string
		status int
		field  string
		want   any
	}{
		{"products", 200, "next_cursor", nil},
		{"products/prod_2", 200, "available", true},
		{"products/prod_2", 200, "unit_price", "0.005"},
		{"products/2", 404, "", nil},
		{"balance", 200, "balance", "19.9987"},
		{"products?limit=101", 422, "", nil},
	} {
		req := httptest.NewRequest("GET", "/api/v1/"+tc.path, nil)
		req.Header.Set("Authorization", "Bearer dev")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		var result map[string]any
		if json.Unmarshal(w.Body.Bytes(), &result) != nil || w.Code != tc.status || result[tc.field] != tc.want {
			t.Fatal(tc.path, w.Code)
		}
	}
}

func TestLivePublicCatalog(t *testing.T) {
	if os.Getenv("G2BULK_LIVE_CATALOG_TEST") != "1" {
		t.Skip("opt-in public GET only")
	}
	c := g2bulk.New("")
	cats, err := c.Categories(t.Context())
	if err != nil || len(cats) == 0 {
		t.Fatal("categories", err)
	}
	products, err := c.Products(t.Context())
	if err != nil || len(products) == 0 {
		t.Fatal("products", err)
	}
	if _, err = c.Product(t.Context(), products[0].ID); err != nil {
		t.Fatal("product", err)
	}
	t.Logf("public catalog: %d categories, %d products", len(cats), len(products))
}
