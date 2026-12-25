package config

import (
	"fmt"
	"testing"
)

func TestFailClosed(t *testing.T) {
	env := map[string]string{"PURCHASE_ENABLED": "true", "G2BULK_ACCOUNT": "USR01", "CARD_KEYS_JSON": `{"v1":"example"}`, "CLIENTS_JSON": fmt.Sprintf(`[{"id":"shop","sha256":"%s","products":["prod_1"],"max_quantity":1,"max_order_usd":"12","scopes":["orders:create"]}]`, Digest("test"))}
	get := func(k string) string { return env[k] }
	cfg := Config{DatabaseURL: "dsn", G2BulkKey: "key"}
	if _, err := Policies(get, cfg); err == nil {
		t.Fatal("drift not acknowledged")
	}
	env["ACCEPT_PRICE_DRIFT"] = "true"
	if _, err := Policies(get, cfg); err != nil {
		t.Fatal(err)
	}
	env["CLIENTS_JSON"] = "[]"
	if _, err := Policies(get, cfg); err == nil {
		t.Fatal("no clients")
	}
}
