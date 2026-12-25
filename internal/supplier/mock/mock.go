// Package mock implements an offline supplier backed by a durable simulated purchase history.
package mock

import (
	"context"
	"fmt"
	"time"

	g "github.com/SKYWALKER-STAR/digitalDistributor/internal/supplier/g2bulk"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

type Client struct{ db *pgxpool.Pool }

const (
	success int64 = iota + 1
	pending
	failed
	timeout
	noStock
	noBalance
)

var names = []string{"", "mock_success", "mock_pending", "mock_failed", "mock_timeout", "mock_no_stock", "mock_no_balance"}

func New(ctx context.Context, db *pgxpool.Pool) (*Client, error) {
	_, err := db.Exec(ctx, `CREATE TABLE IF NOT EXISTS mock_purchases (
 uid text primary key, reference text unique not null, product bigint not null,
 qty bigint not null, placed timestamptz not null default now())`)
	if err != nil {
		return nil, err
	}
	return &Client{db}, nil
}

func (*Client) VerifyAccount(_ context.Context, account string) error {
	if account != "mock" {
		return g.ErrMismatch
	}
	return nil
}
func (*Client) Categories(context.Context) ([]g.Category, error) {
	return []g.Category{{ID: 1, Title: "Mock"}}, nil
}
func (*Client) Product(_ context.Context, id int64) (g.Product, error) {
	if id < success || id > noBalance {
		return g.Product{}, g.ErrNotFound
	}
	price, stock := decimal.NewFromInt(1), int64(-1)
	if id == noStock {
		stock = 0
	}
	return g.Product{ID: id, Title: names[id], CategoryID: 1, UnitPrice: &price, Stock: &stock}, nil
}
func (c *Client) Products(ctx context.Context) ([]g.Product, error) {
	var products []g.Product
	for id := success; id <= noBalance; id++ {
		p, _ := c.Product(ctx, id)
		products = append(products, p)
	}
	return products, nil
}
func (c *Client) Balance(ctx context.Context) (decimal.Decimal, error) {
	var balance int64
	err := c.db.QueryRow(ctx, "select 1000000-coalesce(sum(qty),0) from mock_purchases").Scan(&balance)
	return decimal.NewFromInt(balance), err
}
func (c *Client) Purchase(ctx context.Context, i g.Intent) (g.Result, error) {
	switch i.ProductID {
	case failed:
		return g.Result{}, g.ErrRejected
	case noBalance:
		return g.Result{}, g.ErrInsufficientBalance
	case noStock:
		return g.Result{}, g.ErrLimit
	case success, pending, timeout:
	default:
		return g.Result{}, g.ErrNotFound
	}
	uid := "MOCK-" + i.UUID
	_, err := c.db.Exec(ctx, `insert into mock_purchases(uid,reference,product,qty) values($1,$2,$3,$4) on conflict(uid) do nothing`, uid, i.Reference, i.ProductID, i.Quantity)
	if err != nil {
		return g.Result{}, err
	}
	// Simulate a lost response after charging. Recovery must find the original order.
	if i.ProductID == timeout {
		return g.Result{}, g.ErrUnknown
	}
	return c.Delivery(ctx, uid, i.ProductID, i.Quantity)
}
func (c *Client) Delivery(ctx context.Context, uid string, p, q int64) (g.Result, error) {
	o, err := c.Order(ctx, uid)
	if err != nil {
		return g.Result{}, err
	}
	if o.ProductID != p || o.Quantity != q {
		return g.Result{}, g.ErrMismatch
	}
	r := g.Result{UID: uid, Transaction: "TX-" + uid, Status: o.Status}
	if o.Status == "COMPLETED" {
		for n := int64(0); n < q; n++ {
			r.Codes = append(r.Codes, fmt.Sprintf("MOCK-CARD-%s-%d", uid, n+1))
		}
	}
	return r, nil
}

type scanner interface{ Scan(...any) error }

func readOrder(row scanner) (g.Order, error) {
	var o g.Order
	var placed time.Time
	if err := row.Scan(&o.UID, &o.Description, &o.ProductID, &o.Quantity, &placed); err != nil {
		return o, err
	}
	total := decimal.NewFromInt(o.Quantity)
	o.Total = &total
	o.Created = placed.UTC().Format(time.RFC3339)
	o.Status = "COMPLETED"
	if o.ProductID == pending && time.Since(placed) < 10*time.Second {
		o.Status = "PENDING"
	}
	return o, nil
}
func (c *Client) Order(ctx context.Context, uid string) (g.Order, error) {
	return readOrder(c.db.QueryRow(ctx, "select * from mock_purchases where uid=$1", uid))
}
func (c *Client) Orders(ctx context.Context, page, limit int) ([]g.Order, g.Pagination, error) {
	rows, err := c.db.Query(ctx, "select * from mock_purchases order by placed desc,uid desc limit $1 offset $2", limit, (page-1)*limit)
	if err != nil {
		return nil, g.Pagination{}, err
	}
	defer rows.Close()
	var orders []g.Order
	for rows.Next() {
		o, err := readOrder(rows)
		if err != nil {
			return nil, g.Pagination{}, err
		}
		orders = append(orders, o)
	}
	if err = rows.Err(); err != nil {
		return nil, g.Pagination{}, err
	}
	var count int
	err = c.db.QueryRow(ctx, "select count(*) from mock_purchases").Scan(&count)
	return orders, g.Pagination{Page: page, Limit: limit, Total: count, Pages: (count + limit - 1) / limit}, err
}
func (c *Client) Transactions(ctx context.Context, page, limit int) ([]g.Transaction, g.Pagination, error) {
	orders, p, err := c.Orders(ctx, page, limit)
	if err != nil {
		return nil, p, err
	}
	var remaining int64
	err = c.db.QueryRow(ctx, "select 1000000-coalesce(sum(qty),0) from (select qty from mock_purchases order by placed desc,uid desc offset $1) older", (page-1)*limit).Scan(&remaining)
	if err != nil {
		return nil, p, err
	}
	var result []g.Transaction
	for _, o := range orders {
		after := decimal.NewFromInt(remaining)
		remaining += o.Quantity
		before := decimal.NewFromInt(remaining)
		result = append(result, g.Transaction{UID: "TX-" + o.UID, Kind: "charge_balance", Status: "success", Amount: o.Total, Before: &before, After: &after, Created: o.Created})
	}
	return result, p, nil
}
