package procurement

import (
	"github.com/shopspring/decimal"
	"regexp"
	"strings"
	"unicode/utf8"
)

type CreateOrder struct {
	ExternalID   string `json:"external_order_id"`
	ProductID    string `json:"product_id"`
	Quantity     int64  `json:"quantity"`
	MaxUnitPrice string `json:"max_unit_price"`
	Currency     string `json:"currency"`
}

var priceFormat = regexp.MustCompile("^[0-9]+([.][0-9]+)?$")
var currencyFormat = regexp.MustCompile("^[A-Z]{3}$")

func (o CreateOrder) Valid() bool {
	if strings.TrimSpace(o.ExternalID) == "" || utf8.RuneCountInString(o.ExternalID) > 128 || strings.TrimSpace(o.ProductID) == "" || o.Quantity < 1 || o.Quantity > 9007199254740991 {
		return false
	}
	if len(o.MaxUnitPrice) > 48 || len(o.ProductID) > 128 || strings.ContainsRune(o.ExternalID, 0) || !priceFormat.MatchString(o.MaxUnitPrice) || !currencyFormat.MatchString(o.Currency) {
		return false
	}
	price, err := decimal.NewFromString(o.MaxUnitPrice)
	return err == nil && price.IsPositive()
}
