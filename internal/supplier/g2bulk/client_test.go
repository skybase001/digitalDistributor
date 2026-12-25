package g2bulk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/logging"
	"github.com/shopspring/decimal"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func mock(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "test" {
			t.Error("missing key")
		}
		h(w, r)
	}))
	t.Cleanup(s.Close)
	c := New("test")
	c.base = s.URL + "/v1"
	return c
}

const product = `{"success":true,"product":{"id":2,"title":"test","category_id":1,"stock":-1,"unit_price":4.725}}`
const done = `{"success":true,"order_uid":"ORD123","product_id":2,"status":"COMPLETED","delivery_items":["example"]}`
const pending = `{"success":true,"order_uid":"ORD123","product_id":2,"status":"PENDING","delivery_items":null,"poll_url":"https://invalid.example/"}`

func TestPurchase(t *testing.T) {
	for _, tc := range []struct {
		name, body, status string
		want               error
		calls              int32
	}{
		{"immediate", done, "COMPLETED", nil, 1},
		{"pending", pending, "PENDING", nil, 1},
		{"malformed", "not-json", "", ErrUnknown, 1},
		{"lost", "", "", ErrUnknown, 1},
		{"quantity", done, "", ErrMismatch, 1},
		{"overprice", "", "", ErrLimit, 0},
		{"expired", "", "", ErrInvalid, 0},
		{"lowbalance", "", "", ErrLimit, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := Intent{ProductID: 2, Quantity: 1, Reference: "po_001", UUID: "550e8400-e29b-41d4-a716-446655440000", MaxUnitUSD: decimal.RequireFromString("4.725"), FirstAttempt: time.Now()}
			if tc.name == "overprice" {
				in.MaxUnitUSD = decimal.RequireFromString("4.72499")
			}
			if tc.name == "expired" {
				in.FirstAttempt = time.Now().Add(-30 * time.Minute)
			}
			if tc.name == "quantity" {
				in.Quantity = 2
			}
			var posts atomic.Int32
			c := mock(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/products/2":
					fmt.Fprint(w, product)
				case "/v1/getMe":
					if tc.name == "lowbalance" {
						fmt.Fprint(w, `{"success":true,"balance":4.72}`)
					} else {
						fmt.Fprint(w, `{"success":true,"balance":20}`)
					}
				case "/v1/products/2/purchase":
					posts.Add(1)
					var b map[string]any
					if r.Method != "POST" || r.Header.Get("X-Idempotency-Key") != in.UUID || json.NewDecoder(r.Body).Decode(&b) != nil || b["quantity"] != float64(in.Quantity) || b["description"] != in.Reference || len(b) != 2 {
						t.Error("invalid purchase")
					}
					if tc.name == "lost" {
						panic(http.ErrAbortHandler)
					}
					fmt.Fprint(w, tc.body)
				default:
					t.Error("unexpected endpoint")
				}
			})
			got, err := c.Purchase(t.Context(), in)
			if !errors.Is(err, tc.want) || got.Status != tc.status || posts.Load() != tc.calls || err != nil && len(got.Codes) > 0 {
				t.Fatalf("status %s error %v calls %d", got.Status, err, posts.Load())
			}
		})
	}
}

func TestDelivery(t *testing.T) {
	for _, tc := range []struct {
		http         int
		body, status string
		want         error
	}{
		{200, `{"success":true,"status":"COMPLETED","order_uid":"ORD123","product_id":2,"quantity":1,"delivery_items":["example"]}`, "COMPLETED", nil},
		{202, `{"success":true,"status":"PROCESSING","order_uid":"ORD123"}`, "PENDING", nil},
		{410, `{"success":false,"status":"REFUNDED","refunded":true,"order_uid":"ORD123"}`, "REFUNDED", nil},
		{410, `{"success":false,"order_uid":"ORD123"}`, "", ErrMismatch},
		{202, `{"success":true,"status":"PROCESSING","order_uid":"ORD456"}`, "", ErrMismatch},
	} {
		c := mock(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/orders/ORD123/delivery" {
				t.Error("UID path")
			}
			w.WriteHeader(tc.http)
			fmt.Fprint(w, tc.body)
		})
		got, err := c.Delivery(t.Context(), "ORD123", 2, 1)
		if got.Status != tc.status || !errors.Is(err, tc.want) {
			t.Fatalf("%d %s %v", tc.http, got.Status, err)
		}
	}
}

func TestThrottleAndRedirect(t *testing.T) {
	var calls atomic.Int32
	c := mock(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "20")
		w.WriteHeader(429)
	})
	for i := 0; i < 2; i++ {
		_, err := c.Balance(context.Background())
		var rate *RateLimit
		if !errors.As(err, &rate) || rate.Seconds < 19 {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Error("shared cooldown ignored")
	}
	c = mock(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/getMe" {
			t.Error("redirect followed")
		}
		http.Redirect(w, r, "/other", 302)
	})
	if _, err := c.Balance(t.Context()); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
}

func TestHistory(t *testing.T) {
	c := mock(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") != "2" || r.URL.Query().Get("limit") != "10" {
			t.Error("pagination")
		}
		switch r.URL.Path {
		case "/v1/orders":
			fmt.Fprint(w, `{"success":true,"pagination":{"page":2},"orders":[{"uid":"ORD123","product_id":2,"quantity":1,"total_price":"4.725"}]}`)
		case "/v1/transactions":
			fmt.Fprint(w, `{"success":true,"pagination":{"page":2},"data":[{"uid":"TXN123","amount":"4.725","balance_before":"10","balance_after":"5.275"}]}`)
		}
	})
	orders, _, err := c.Orders(t.Context(), 2, 10)
	if err != nil || len(orders) != 1 {
		t.Fatal(err)
	}
	txn, _, err := c.Transactions(t.Context(), 2, 10)
	if err != nil || len(txn) != 1 || !txn[0].Amount.Equal(*orders[0].Total) {
		t.Fatal(err)
	}
}

func TestTraceHeader(t *testing.T) {
	ctx := logging.WithID(t.Context(), "")
	c := mock(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(logging.Header) != logging.ID(ctx) {
			t.Error("missing trace header")
		}
		fmt.Fprint(w, product)
	})
	if _, err := c.Product(ctx, 2); err != nil {
		t.Fatal(err)
	}
}
