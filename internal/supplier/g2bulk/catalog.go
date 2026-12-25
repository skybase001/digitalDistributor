package g2bulk

import (
	"context"
	"github.com/shopspring/decimal"
	"strconv"
)

type Category struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}
type Product struct {
	ID         int64            `json:"id"`
	Title      string           `json:"title"`
	CategoryID int64            `json:"category_id"`
	UnitPrice  *decimal.Decimal `json:"unit_price"`
	FaceValue  *decimal.Decimal `json:"face_value"`
	Stock      *int64           `json:"stock"`
}

func (p Product) valid() bool {
	return p.ID > 0 && p.CategoryID > 0 && p.Title != "" && p.UnitPrice != nil && p.UnitPrice.IsPositive() && (p.Stock == nil || *p.Stock >= -1)
}

func (c *Client) Categories(ctx context.Context) ([]Category, error) {
	var r struct {
		Success    bool
		Categories []Category
	}
	if err := c.read(ctx, "/category", &r, &r.Success); err != nil {
		return nil, err
	}
	if r.Categories == nil {
		return nil, ErrResponse
	}
	for _, v := range r.Categories {
		if v.ID <= 0 || v.Title == "" {
			return nil, ErrResponse
		}
	}
	return r.Categories, nil
}
func (c *Client) Products(ctx context.Context) ([]Product, error) {
	var r struct {
		Success  bool
		Products []Product
	}
	if err := c.read(ctx, "/products", &r, &r.Success); err != nil {
		return nil, err
	}
	if r.Products == nil {
		return nil, ErrResponse
	}
	for _, v := range r.Products {
		if !v.valid() {
			return nil, ErrResponse
		}
	}
	return r.Products, nil
}
func (c *Client) Product(ctx context.Context, id int64) (Product, error) {
	if id <= 0 {
		return Product{}, ErrInvalid
	}
	var r struct {
		Success bool
		Product Product
	}
	if err := c.read(ctx, "/products/"+strconv.FormatInt(id, 10), &r, &r.Success); err != nil {
		return Product{}, err
	}
	if !r.Product.valid() || r.Product.ID != id {
		return Product{}, ErrResponse
	}
	return r.Product, nil
}
func (c *Client) Balance(ctx context.Context) (decimal.Decimal, error) {
	var r struct {
		Success bool
		Balance *decimal.Decimal
	}
	if err := c.read(ctx, "/getMe", &r, &r.Success); err != nil {
		return decimal.Zero, err
	}
	if r.Balance == nil {
		return decimal.Zero, ErrResponse
	}
	return *r.Balance, nil
}

// VerifyAccount prevents a rotated API key from spending a different wallet.
func (c *Client) VerifyAccount(ctx context.Context, expected string) error {
	var r struct {
		Success bool
		UID     string `json:"user_uid"`
	}
	if err := c.read(ctx, "/getMe", &r, &r.Success); err != nil {
		return err
	}
	if expected == "" || r.UID != expected {
		return ErrMismatch
	}
	return nil
}
