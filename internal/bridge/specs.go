package bridge

import (
	"fmt"
	"strings"

	"github.com/SKYWALKER-STAR/digitalDistributor/internal/procurement"
)

type Offer struct {
	Product string `json:"product_id"`
	Price   string `json:"max_unit_price"`
}

type Variant struct {
	Offer
	SKU string `json:"sku_id"`
}

type Listing struct {
	Offer
	SpecName string             `json:"spec_name"`
	Specs    map[string]Variant `json:"specs"`
}

func (o Offer) order(external string) procurement.CreateOrder {
	return procurement.CreateOrder{ExternalID: external, ProductID: o.Product, Quantity: 1, MaxUnitPrice: o.Price, Currency: "USD"}
}

func validLabel(s string) bool {
	return len(s) <= 128 && strings.TrimSpace(s) != "" && !strings.ContainsAny(s, "{}\x00")
}

func (l Listing) valid() bool {
	if l.Specs == nil {
		return l.SpecName == "" && l.Offer.order("check").Valid()
	}
	if len(l.Specs) == 0 || l.Offer != (Offer{}) || l.SpecName != "" && !validLabel(l.SpecName) {
		return false
	}
	seen := make(map[string]bool)
	for value, v := range l.Specs {
		if !validLabel(value) || !v.Offer.order("check").Valid() {
			return false
		}
		if v.SKU != "" {
			if !validLabel(v.SKU) || seen[v.SKU] {
				return false
			}
			seen[v.SKU] = true
		}
	}
	return true
}

func validateListings(items map[string]Listing) error {
	for id, l := range items {
		if !validLabel(id) || !l.valid() {
			return fmt.Errorf("invalid XY_ITEMS_JSON mapping for item %.128q: check product, price, specs and unique SKU IDs", id)
		}
	}
	return nil
}

// Resolve to the configured value so requests by SKU and by label bind to the same variant.
func (l Listing) resolve(r Request) (Variant, string, string) {
	if l.Specs == nil {
		if r.SpecName != "" || r.SpecValue != "" || r.SKU != "" {
			return Variant{}, "", "unexpected_spec"
		}
		return Variant{Offer: l.Offer}, "", ""
	}
	if r.SpecName != "" && (!validLabel(r.SpecName) || l.SpecName != "" && r.SpecName != l.SpecName) {
		return Variant{}, "", "spec_mismatch"
	}
	if r.SKU != "" {
		for value, v := range l.Specs {
			if v.SKU == r.SKU {
				if r.SpecValue != "" && r.SpecValue != value {
					return Variant{}, "", "spec_mismatch"
				}
				return v, value, ""
			}
		}
		return Variant{}, "", "sku_not_mapped"
	}
	if r.SpecValue == "" {
		return Variant{}, "", "spec_required"
	}
	v, ok := l.Specs[r.SpecValue]
	if !ok {
		return Variant{}, "", "spec_not_mapped"
	}
	return v, r.SpecValue, ""
}
