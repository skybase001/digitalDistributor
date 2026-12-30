package g2bulk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/logging"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalid             = errors.New("invalid supplier request")
	ErrResponse            = errors.New("unexpected supplier response")
	ErrUnavailable         = errors.New("supplier unavailable")
	ErrNotFound            = errors.New("supplier resource not found")
	ErrRejected            = errors.New("supplier rejected request")
	ErrUnknown             = errors.New("purchase outcome unknown")
	ErrMismatch            = errors.New("order data mismatch")
	ErrInsufficientBalance = errors.New("supplier balance insufficient")
	ErrLimit               = errors.New("price, stock or balance outside limits")
)

type RateLimit struct{ Seconds int }

func (*RateLimit) Error() string { return "supplier rate limited" }

type Client struct {
	CallbackURL   string
	key, base     string
	http          *http.Client
	mu            sync.Mutex
	next, blocked time.Time
}

func New(key string) *Client {
	return &Client{key: strings.TrimSpace(key), base: "https://api.g2bulk.com/v1",
		http: &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// One shared client per process. Do not queue stale purchases behind a throttle.
func (c *Client) admit() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if now.Before(c.blocked) {
		return &RateLimit{int(c.blocked.Sub(now)/time.Second) + 1}
	}
	if c.next.Before(now) {
		c.next = now
	}
	if c.next.Sub(now) >= time.Second {
		return &RateLimit{1}
	}
	c.next = c.next.Add(20 * time.Millisecond)
	return nil
}

func (c *Client) call(ctx context.Context, path string, body []byte, idempotency string, out any) (code int, failure error) {
	start := time.Now()
	operation := "g2bulk." + strings.SplitN(strings.TrimPrefix(strings.SplitN(path, "?", 2)[0], "/"), "/", 2)[0]
	if body != nil {
		operation = "g2bulk.purchase"
	} else if strings.HasSuffix(path, "/delivery") {
		operation = "g2bulk.delivery"
	}
	defer func() { logging.HTTP(logging.From(ctx), start, operation, code, failure != nil) }()
	if c.key == "" && !(body == nil && (path == "/category" || strings.HasPrefix(path, "/products"))) {
		return 0, ErrInvalid
	}
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return 0, ErrInvalid
	}
	if c.key != "" {
		req.Header.Set("X-API-Key", c.key)
	}
	if id := logging.ID(ctx); id != "" {
		req.Header.Set(logging.Header, id)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Idempotency-Key", idempotency)
		// Never let a reused connection silently replay the POST.
		req.GetBody = nil
	}
	if err = c.admit(); err != nil {
		return 0, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, ErrUnavailable
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	switch status {
	case 429:
		n, err := strconv.Atoi(resp.Header.Get("Retry-After"))
		if err != nil || n < 1 || n > 86400 {
			n = 60
		}
		c.mu.Lock()
		until := time.Now().Add(time.Duration(n) * time.Second)
		if until.After(c.blocked) {
			c.blocked = until
		}
		c.mu.Unlock()
		return status, &RateLimit{n}
	case 404:
		return status, ErrNotFound
	case 400, 401, 403, 422:
		return status, ErrRejected
	case 200, 202, 410:
	default:
		return status, ErrUnavailable
	}
	const maxBody = 8 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(b) > maxBody || json.Unmarshal(b, out) != nil {
		return status, ErrResponse
	}
	return status, nil
}

func (c *Client) read(ctx context.Context, path string, out any, success *bool) error {
	status, err := c.call(ctx, path, nil, "", out)
	if err != nil {
		return err
	}
	if status != 200 || !*success {
		return ErrResponse
	}
	return nil
}
