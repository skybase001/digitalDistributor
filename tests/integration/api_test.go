package integration

import (
	"encoding/json"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/api"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTP(t *testing.T) {
	const key = "12345678901234567890123456789012"
	s := httptest.NewServer(api.New(key))
	defer s.Close()
	check := func(path, body string, auth bool, want int) {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req, err := http.NewRequest(method, s.URL+"/api/v1/"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if auth {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := s.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var result struct {
			ID string `json:"request_id"`
		}
		if err = json.NewDecoder(res.Body).Decode(&result); err != nil || res.StatusCode != want || res.Header.Get("Cache-Control") != "no-store" || result.ID == "" || result.ID != res.Header.Get("X-Request-Id") {
			t.Fatalf("%s %s got %v, want %v, err %v", method, path, res.StatusCode, want, err)
		}
	}
	for _, path := range []string{"categories", "products", "products/1", "balance", "orders", "orders/1", "orders/1/delivery"} {
		check(path, "", false, 401)
		check(path, "", true, 501)
	}
	const valid = `{"external_order_id":"1","product_id":"2","quantity":1,"max_unit_price":"1.99","currency":"USD"}`
	check("orders", valid, false, 401)
	check("orders", valid, true, 501)
	for _, body := range []string{"{}", valid + valid, strings.Replace(valid, "1.99", "0.00", 1), strings.Replace(valid, ":1,", ":0,", 1), strings.Replace(valid, ":1,", ":\"1\",", 1), strings.Replace(valid, "}", ",\"buyer_id\":\"3\"}", 1)} {
		check("orders", body, true, 422)
	}
	check("xianyu/cards", valid, true, 404)
}
