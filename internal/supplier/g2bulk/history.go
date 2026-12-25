package g2bulk

import (
	"context"
	"fmt"
	"github.com/shopspring/decimal"
)

type Order struct {
	UID                 string
	ProductID           int64 `json:"product_id"`
	Quantity            int64
	Status, Description string
	Total               *decimal.Decimal `json:"total_price"`
	Created             string           `json:"created_at"`
	Refunded            bool             `json:"is_refunded"`
}
type Transaction struct {
	UID, Status, Description string
	Amount                   *decimal.Decimal
	Kind                     string           `json:"transaction_type"`
	After                    *decimal.Decimal `json:"balance_after"`
	Before                   *decimal.Decimal `json:"balance_before"`
	Created                  string           `json:"created_at"`
}
type Pagination struct {
	Page, Limit, Total int
	Pages              int `json:"total_pages"`
}

func (c *Client) Orders(ctx context.Context, page, limit int) ([]Order, Pagination, error) {
	var r struct {
		Success    bool
		Orders     []Order
		Pagination Pagination
	}
	if page < 1 || limit < 1 || limit > 100 {
		return nil, Pagination{}, ErrInvalid
	}
	if err := c.read(ctx, fmt.Sprintf("/orders?page=%d&limit=%d", page, limit), &r, &r.Success); err != nil {
		return nil, Pagination{}, err
	}
	if r.Orders == nil || r.Pagination.Page != page {
		return nil, Pagination{}, ErrResponse
	}
	for _, o := range r.Orders {
		if !uid.MatchString(o.UID) || o.Total == nil || o.Quantity < 1 || o.ProductID < 1 {
			return nil, Pagination{}, ErrResponse
		}
	}
	return r.Orders, r.Pagination, nil
}
func (c *Client) Transactions(ctx context.Context, page, limit int) ([]Transaction, Pagination, error) {
	var r struct {
		Success    bool
		Data       []Transaction
		Pagination Pagination
	}
	if page < 1 || limit < 1 || limit > 100 {
		return nil, Pagination{}, ErrInvalid
	}
	if err := c.read(ctx, fmt.Sprintf("/transactions?page=%d&limit=%d", page, limit), &r, &r.Success); err != nil {
		return nil, Pagination{}, err
	}
	if r.Data == nil || r.Pagination.Page != page {
		return nil, Pagination{}, ErrResponse
	}
	for _, t := range r.Data {
		if t.UID == "" || t.Amount == nil || t.Before == nil || t.After == nil {
			return nil, Pagination{}, ErrResponse
		}
	}
	return r.Data, r.Pagination, nil
}
