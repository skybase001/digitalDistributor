package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/shopspring/decimal"
	"slices"
	"strconv"
	"strings"
)

type Client struct {
	ID        string          `json:"id"`
	Digest    string          `json:"sha256"`
	Scopes    []string        `json:"scopes"`
	Products  []string        `json:"products"`
	MaxQty    int64           `json:"max_quantity"`
	MaxCost   decimal.Decimal `json:"max_order_usd"`
	HardLimit bool            `json:"require_locked_price"`
}

func (c Client) Can(scope string) bool { return slices.Contains(c.Scopes, scope) }
func (c Client) Allows(product string) bool {
	return slices.Contains(c.Products, product) || slices.Contains(c.Products, "*")
}
func Digest(key string) string { h := sha256.Sum256([]byte(key)); return hex.EncodeToString(h[:]) }

type Mapping struct {
	Region       string `json:"region"`
	FaceCurrency string `json:"face_currency"`
	SupplierID   int64  `json:"supplier_id"`
}
type Access struct {
	Clients   []Client
	Products  map[string]Mapping
	Account   string
	Safety    decimal.Decimal
	Enabled   bool
	ActiveKey string
	Keys      map[string]string
}

func (a Access) Resolve(id string) int64 {
	if m, ok := a.Products[id]; ok {
		return m.SupplierID
	}
	if len(a.Products) > 0 {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimPrefix(id, "prod_"), 10, 64)
	if n <= 0 || id != "prod_"+strconv.FormatInt(n, 10) {
		return 0
	}
	return n
}
func (a Access) Local(id int64) string {
	if len(a.Products) == 0 {
		return "prod_" + strconv.FormatInt(id, 10)
	}
	for k, m := range a.Products {
		if m.SupplierID == id {
			return k
		}
	}
	return ""
}
func Policies(get func(string) string, cfg Config) (Access, error) {
	a := Access{Account: get("G2BULK_ACCOUNT"), Enabled: get("PURCHASE_ENABLED") == "true", ActiveKey: get("CARD_ACTIVE_KEY")}
	invalid := errors.New("invalid client, product, wallet or purchase configuration")
	if cfg.Mock {
		a.Account = "mock"
	} else if a.Account == "" {
		a.Account = "default"
	}
	if s := get("SAFETY_USD"); s != "" {
		v, err := decimal.NewFromString(s)
		if err != nil || v.IsNegative() {
			return a, invalid
		}
		a.Safety = v
	}
	if s := get("PRODUCTS_JSON"); s != "" {
		if json.Unmarshal([]byte(s), &a.Products) != nil || len(a.Products) == 0 {
			return a, invalid
		}
		seen := map[int64]bool{}
		for k, m := range a.Products {
			if k == "" || strings.ContainsAny(k, "/ ?#") || seen[m.SupplierID] || m.SupplierID <= 0 {
				return a, invalid
			}
			seen[m.SupplierID] = true
		}
	}
	if s := get("CLIENTS_JSON"); s != "" {
		decoder := json.NewDecoder(strings.NewReader(s))
		decoder.DisallowUnknownFields()
		if !json.Valid([]byte(s)) || decoder.Decode(&a.Clients) != nil || len(a.Clients) == 0 {
			return a, invalid
		}
		seen := map[string]bool{}
		for _, c := range a.Clients {
			raw, err := hex.DecodeString(c.Digest)
			if err != nil || len(raw) != 32 || seen[c.Digest] || c.Digest == Digest(cfg.G2BulkKey) || c.ID == "" || c.Digest != strings.ToLower(c.Digest) {
				return a, invalid
			}
			seen[c.Digest] = true
			if c.Can("orders:create") && (c.MaxQty < 1 || !c.MaxCost.IsPositive() || len(c.Products) == 0 || c.Allows("*")) {
				return a, invalid
			}
		}
	} else {
		a.Clients = []Client{{ID: "local", Digest: Digest(cfg.APIKey), Scopes: []string{"catalog:read", "balance:read"}, Products: []string{"*"}}}
	}
	if s := get("CARD_KEYS_JSON"); s != "" && json.Unmarshal([]byte(s), &a.Keys) != nil {
		return a, invalid
	}
	missingLive := !cfg.Mock && (cfg.G2BulkKey == "" || !strings.HasPrefix(a.Account, "USR") || get("ACCEPT_PRICE_DRIFT") != "true")
	if a.Enabled && (cfg.DatabaseURL == "" || get("CLIENTS_JSON") == "" || len(a.Keys) == 0 || missingLive) {
		return a, invalid
	}
	return a, nil
}
