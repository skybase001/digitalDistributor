package procurement

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/logging"
	"time"

	"github.com/SKYWALKER-STAR/digitalDistributor/internal/config"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/delivery"
	g "github.com/SKYWALKER-STAR/digitalDistributor/internal/supplier/g2bulk"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

type Supplier interface {
	Balance(context.Context) (decimal.Decimal, error)
	Product(context.Context, int64) (g.Product, error)
	Purchase(context.Context, g.Intent) (g.Result, error)
	Delivery(context.Context, string, int64, int64) (g.Result, error)
	Order(context.Context, string) (g.Order, error)
	Orders(context.Context, int, int) ([]g.Order, g.Pagination, error)
	Transactions(context.Context, int, int) ([]g.Transaction, g.Pagination, error)
}

type Service struct {
	DB       *pgxpool.Pool
	Supplier Supplier
	Policy   config.Access
	Vault    *delivery.Vault
	Wake     chan struct{}
}

func New(ctx context.Context, db *pgxpool.Pool, s Supplier, a config.Access, v *delivery.Vault) (*Service, error) {
	_, err := db.Exec(ctx, "insert into dd_wallet(account) values($1) on conflict do nothing", a.Account)
	if err != nil {
		return nil, err
	}
	return &Service{db, s, a, v, make(chan struct{}, 1)}, nil
}

var (
	ErrConflict = errors.New("conflicting parameters")
	ErrDisabled = errors.New("purchase unavailable")
	ErrDenied   = errors.New("not allowed")
	ErrNotFound = pgx.ErrNoRows
)

type Order struct {
	ID         string    `json:"order_id"`
	ExternalID string    `json:"external_order_id"`
	Product    string    `json:"product_id"`
	Qty        int64     `json:"quantity"`
	Status     string    `json:"status"`
	Total      *string   `json:"total_amount"`
	Currency   string    `json:"currency"`
	Code       *string   `json:"error_code"`
	Created    time.Time `json:"created_at"`
	Updated    time.Time `json:"updated_at"`
	Price      string    `json:"-"`
}

const fields = "id,external_id,product,qty,status,total::text,error_code,created,updated,max_price::text"

func read(row pgx.Row) (Order, error) {
	o := Order{Currency: "USD"}
	err := row.Scan(&o.ID, &o.ExternalID, &o.Product, &o.Qty, &o.Status, &o.Total, &o.Code, &o.Created, &o.Updated, &o.Price)
	o.Created = o.Created.UTC()
	o.Updated = o.Updated.UTC()
	return o, err
}
func (s *Service) Get(ctx context.Context, client, id string) (Order, error) {
	return read(s.DB.QueryRow(ctx, "select "+fields+" from dd_orders where client_id=$1 and id=$2", client, id))
}

type Filter struct {
	External, Status, After string
	From, To                *time.Time
	Limit                   int
}

func (s *Service) List(ctx context.Context, client string, f Filter) ([]Order, error) {
	rows, err := s.DB.Query(ctx, "select "+fields+` from dd_orders where client_id=$1
 and ($2='' or external_id=$2) and ($3='' or status=$3)
 and ($4::timestamptz is null or created>=$4) and ($5::timestamptz is null or created<$5)
 and ($6='' or (created,id)<(select created,id from dd_orders where client_id=$1 and id=$6))
 order by created desc,id desc limit $7`, client, f.External, f.Status, f.From, f.To, f.After, f.Limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Order{}
	for rows.Next() {
		o, err := read(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, o)
	}
	return result, rows.Err()
}

func (s *Service) Create(ctx context.Context, c config.Client, in CreateOrder, request string) (Order, bool, error) {
	if !in.Valid() {
		return Order{}, false, ErrDenied
	}
	price, _ := decimal.NewFromString(in.MaxUnitPrice)
	lookup := func() (Order, bool, error) {
		o, err := read(s.DB.QueryRow(ctx, "select "+fields+" from dd_orders where client_id=$1 and external_id=$2", c.ID, in.ExternalID))
		if err == nil && (o.Product != in.ProductID || o.Qty != in.Quantity || o.Currency != in.Currency || !decimal.RequireFromString(o.Price).Equal(price)) {
			return Order{}, false, ErrConflict
		}
		return o, false, err
	}
	if o, _, err := lookup(); !errors.Is(err, pgx.ErrNoRows) {
		return o, false, err
	}
	if !s.Policy.Enabled || s.Supplier == nil || s.Vault == nil {
		return Order{}, false, ErrDisabled
	}
	product := s.Policy.Resolve(in.ProductID)
	if !c.Can("orders:create") || c.HardLimit || !c.Allows(in.ProductID) || product < 1 || in.Currency != "USD" || in.Quantity > c.MaxQty || price.Mul(decimal.NewFromInt(in.Quantity)).GreaterThan(c.MaxCost) {
		return Order{}, false, ErrDenied
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return Order{}, false, err
	}
	defer tx.Rollback(ctx)
	var blocked bool
	if err = tx.QueryRow(ctx, "select blocked from dd_wallet where account=$1 for update", s.Policy.Account).Scan(&blocked); err != nil {
		return Order{}, false, err
	}
	if blocked {
		return Order{}, false, ErrDisabled
	}
	buf := make([]byte, 16)
	rand.Read(buf)
	id := fmt.Sprintf("po_%x", buf)
	o, err := read(tx.QueryRow(ctx, `insert into dd_orders(id,client_id,external_id,product,supplier_product,qty,max_price,account,intent)
 values($1,$2,$3,$4,$5,$6,$7::text::numeric,$8,gen_random_uuid()) on conflict(client_id,external_id) do nothing returning `+fields,
		id, c.ID, in.ExternalID, in.ProductID, product, in.Quantity, price.String(), s.Policy.Account))
	if errors.Is(err, pgx.ErrNoRows) {
		tx.Rollback(ctx)
		return lookup()
	}
	if err != nil {
		return Order{}, false, err
	}
	if _, err = tx.Exec(ctx, "insert into dd_audit(client_id,order_id,request_id,action) values($1,$2,$3,'CREATE')", c.ID, id, request); err != nil {
		return Order{}, false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Order{}, false, err
	}
	select {
	case s.Wake <- struct{}{}:
	default:
	}
	return o, true, nil
}

type Item struct {
	Code string `json:"code"`
}

func (s *Service) Reveal(ctx context.Context, c config.Client, id, request string) ([]Item, error) {
	if !c.Can("delivery:read") || s.Vault == nil {
		return nil, ErrDenied
	}
	var key string
	var data []byte
	err := s.DB.QueryRow(ctx, `select key_id,ciphertext from dd_orders where client_id=$1 and id=$2 and status='SUCCESS'`, c.ID, id).Scan(&key, &data)
	if err != nil {
		return nil, err
	}
	codes, err := s.Vault.Open(id, key, data)
	if err != nil {
		return nil, err
	}
	_, err = s.DB.Exec(ctx, "insert into dd_audit(client_id,order_id,request_id,action) values($1,$2,$3,'REVEAL')", c.ID, id, request)
	if err != nil {
		return nil, err
	}
	logging.From(ctx).Info("delivery accessed", "order_id", id)
	items := make([]Item, len(codes))
	for i, code := range codes {
		items[i] = Item{code}
	}
	return items, nil
}

type Balance struct {
	Balance   decimal.Decimal `json:"balance"`
	Reserved  decimal.Decimal `json:"reserved"`
	Safety    decimal.Decimal `json:"safety_amount"`
	Available decimal.Decimal `json:"available"`
	Currency  string          `json:"currency"`
	At        time.Time       `json:"as_of"`
}

func (s *Service) Snapshot(ctx context.Context) (Balance, error) {
	b := Balance{Safety: s.Policy.Safety, Currency: "USD"}
	var held string
	var blocked bool
	var rev int64
	if err := s.DB.QueryRow(ctx, "select revision from dd_wallet where account=$1", s.Policy.Account).Scan(&rev); err != nil {
		return b, err
	}
	amount, err := s.Supplier.Balance(ctx)
	if err != nil {
		return b, err
	}
	b.At = time.Now().UTC()
	b.Balance = amount
	err = s.DB.QueryRow(ctx, `update dd_wallet set balance=$2::text::numeric,checked_at=$3 where account=$1 and revision=$4 returning
 (select coalesce(sum(held),0)::text from dd_orders where account=$1),blocked`, s.Policy.Account, amount.String(), b.At, rev).Scan(&held, &blocked)
	if err != nil {
		return b, err
	}
	b.Reserved = decimal.RequireFromString(held)
	b.Available = decimal.Max(decimal.Zero, b.Balance.Sub(b.Safety).Sub(b.Reserved))
	if blocked {
		b.Available = decimal.Zero
	}
	return b, nil
}
