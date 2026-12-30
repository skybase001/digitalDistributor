package g2bulk

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

type Intent struct {
	ProductID, Quantity int64
	UUID, Reference     string
	MaxUnitUSD          decimal.Decimal
	// Persisted by the caller before the first possible submission. Never reset on retry.
	FirstAttempt time.Time
}
type Result struct {
	UID         string   `json:"order_uid"`
	Transaction string   `json:"transaction_uid"`
	Status      string   `json:"status"`
	Codes       []string `json:"delivery_items"`
}
type response struct {
	Result
	Success   bool
	ProductID int64 `json:"product_id"`
	Quantity  int64
	Refunded  bool
}

var uuid = regexp.MustCompile("(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var uid = regexp.MustCompile("^ORD[A-Z0-9]{1,64}$")

// Purchase submits once. The supplier offers no atomic price ceiling.
// Never expose this directly to HTTP clients.
func (c *Client) Purchase(ctx context.Context, in Intent) (Result, error) {
	if !uuid.MatchString(in.UUID) || in.Quantity <= 0 || in.ProductID <= 0 || !in.MaxUnitUSD.IsPositive() || strings.TrimSpace(in.Reference) == "" || !withinWindow(in.FirstAttempt) {
		return Result{}, ErrInvalid
	}
	balance, err := c.Balance(ctx)
	if err != nil {
		return Result{}, err
	}
	p, err := c.Product(ctx, in.ProductID)
	if err != nil {
		return Result{}, err
	}
	if p.Stock == nil || (*p.Stock != -1 && *p.Stock < in.Quantity) || p.UnitPrice.GreaterThan(in.MaxUnitUSD) || balance.LessThan(p.UnitPrice.Mul(decimal.NewFromInt(in.Quantity))) {
		return Result{}, ErrLimit
	}
	body, err := json.Marshal(struct {
		Quantity    int64  `json:"quantity"`
		Description string `json:"description"`
		CallbackURL string `json:"callback_url,omitempty"`
	}{in.Quantity, in.Reference, c.CallbackURL})
	if err != nil || !withinWindow(in.FirstAttempt) {
		return Result{}, ErrInvalid
	}
	var r response
	status, err := c.call(ctx, "/products/"+strconv.FormatInt(p.ID, 10)+"/purchase", body, in.UUID, &r)
	if err != nil {
		var rate *RateLimit
		if errors.As(err, &rate) || errors.Is(err, ErrRejected) || errors.Is(err, ErrNotFound) {
			return Result{}, err
		}
		return Result{}, ErrUnknown
	}
	if status != 200 || !uid.MatchString(r.UID) {
		return Result{}, ErrUnknown
	}
	if r.ProductID != in.ProductID {
		return Result{UID: r.UID}, ErrMismatch
	}
	return validate(r, in.Quantity, 200, true)
}

func withinWindow(t time.Time) bool { age := time.Since(t); return age >= 0 && age < 29*time.Minute }

func (c *Client) Delivery(ctx context.Context, orderUID string, productID, quantity int64) (Result, error) {
	if !uid.MatchString(orderUID) || quantity < 1 || productID < 1 {
		return Result{}, ErrInvalid
	}
	var r response
	status, err := c.call(ctx, "/orders/"+orderUID+"/delivery", nil, "", &r)
	if err != nil {
		return Result{}, err
	}
	if r.UID != orderUID || r.ProductID != 0 && r.ProductID != productID || status == 200 && (r.ProductID != productID || r.Quantity != quantity) {
		return Result{}, ErrMismatch
	}
	return validate(r, quantity, status, false)
}

func validate(r response, n int64, status int, purchase bool) (Result, error) {
	review := Result{UID: r.UID, Transaction: r.Transaction}
	switch {
	case status == 410 && !purchase && r.Refunded && !r.Success && r.Status == "REFUNDED" && len(r.Codes) == 0:
		return r.Result, nil
	case !r.Success || r.Refunded || r.Quantity != 0 && r.Quantity != n:
		return review, ErrMismatch
	case (purchase && r.Status == "PENDING" || status == 202 && (r.Status == "PROCESSING" || r.Status == "PENDING")) && len(r.Codes) == 0:
		r.Status = "PENDING"
		return r.Result, nil
	case status == 200 && r.Status == "COMPLETED" && int64(len(r.Codes)) == n:
		seen := map[string]bool{}
		for _, code := range r.Codes {
			v := strings.TrimSpace(code)
			if v == "" || seen[v] {
				return review, ErrMismatch
			}
			seen[v] = true
		}
		return r.Result, nil
	default:
		return review, ErrMismatch
	}
}
