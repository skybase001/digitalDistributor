package api

import (
	"context"
	"errors"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/config"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/procurement"
	"sort"
	"strconv"
	"time"

	"github.com/SKYWALKER-STAR/digitalDistributor/internal/supplier/g2bulk"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

// Only the read capabilities are available to these routes.
type Reader interface {
	Categories(context.Context) ([]g2bulk.Category, error)
	Products(context.Context) ([]g2bulk.Product, error)
	Product(context.Context, int64) (g2bulk.Product, error)
	Balance(context.Context) (decimal.Decimal, error)
}

func upstreamError(c *gin.Context, err error) {
	var limit *g2bulk.RateLimit
	switch {
	case errors.As(err, &limit):
		c.Header("Retry-After", strconv.Itoa(limit.Seconds))
		fail(c, 429, "RATE_LIMITED", "请稍后再试")
	case errors.Is(err, g2bulk.ErrNotFound):
		fail(c, 404, "NOT_FOUND", "商品不存在")
	default:
		fail(c, 503, "SUPPLIER_UNAVAILABLE", "供应商暂不可用或未配置")
	}
}

func productView(p g2bulk.Product, at string, a config.Access) gin.H {
	id := a.Local(p.ID)
	meta := a.Products[id]
	var face, region any
	if meta.FaceCurrency != "" {
		face = meta.FaceCurrency
	}
	if meta.Region != "" {
		region = meta.Region
	}
	var quantity *int64
	if p.Stock != nil && *p.Stock >= 0 {
		quantity = p.Stock
	}
	return gin.H{"id": id, "category_id": strconv.FormatInt(p.CategoryID, 10), "name": p.Title,
		"unit_price": p.UnitPrice.String(), "currency": "USD", "face_value": p.FaceValue, "face_currency": face, "region": region,
		"available": p.Stock != nil && *p.Stock != 0, "available_quantity": quantity, "quoted_at": at}
}

func page(c *gin.Context) (int64, int, bool) {
	val, n, ok := pagination(c)
	if !ok {
		return 0, 0, false
	}
	if val == "" {
		return 0, n, true
	}
	after, e := strconv.ParseInt(val, 10, 64)
	if e != nil {
		fail(c, 422, "INVALID_INPUT", "无效游标")
		return 0, 0, false
	}
	return after, n, true
}

type entry struct {
	id   int64
	view gin.H
}

func sendPage(c *gin.Context, entries []entry, n int) {
	sort.Slice(entries, func(i, j int) bool { return entries[i].id < entries[j].id })
	var cursor any
	if len(entries) > n {
		cursor = encodeCursor(c, strconv.FormatInt(entries[n-1].id, 10))
		entries = entries[:n]
	}
	items := make([]gin.H, len(entries))
	for i, v := range entries {
		items[i] = v.view
	}
	c.JSON(200, gin.H{"items": items, "next_cursor": cursor})
}

func registerReads(v *gin.RouterGroup, r Reader, a config.Access, s *procurement.Service) {
	if r == nil {
		for _, path := range []string{"/categories", "/products", "/products/:id", "/balance"} {
			v.GET(path, unavailable)
		}
		return
	}
	v.GET("/categories", func(c *gin.Context) {
		after, n, ok := page(c)
		if !ok {
			return
		}
		data, err := r.Categories(c.Request.Context())
		if err != nil {
			upstreamError(c, err)
			return
		}
		var entries []entry
		for _, x := range data {
			if x.ID > after {
				entries = append(entries, entry{x.ID, gin.H{"id": strconv.FormatInt(x.ID, 10), "name": x.Title, "parent_id": nil}})
			}
		}
		sendPage(c, entries, n)
	})
	v.GET("/products", func(c *gin.Context) {
		after, n, ok := page(c)
		if !ok {
			return
		}

		data, err := r.Products(c.Request.Context())
		if err != nil {
			upstreamError(c, err)
			return
		}
		at := time.Now().UTC().Format(time.RFC3339)
		var entries []entry
		for _, p := range data {
			id := a.Local(p.ID)
			if id == "" || !client(c).Allows(id) || c.Query("region") != "" && c.Query("region") != a.Products[id].Region {
				continue
			}
			if p.ID <= after || c.DefaultQuery("currency", "USD") != "USD" {
				continue
			}
			if cat := c.Query("category_id"); cat != "" && cat != strconv.FormatInt(p.CategoryID, 10) {
				continue
			}
			entries = append(entries, entry{p.ID, productView(p, at, a)})
		}
		sendPage(c, entries, n)
	})
	v.GET("/products/:id", func(c *gin.Context) {
		raw := c.Param("id")
		id := a.Resolve(raw)
		if id < 1 || !client(c).Allows(raw) {
			fail(c, 404, "NOT_FOUND", "商品不存在")
			return
		}
		p, err := r.Product(c.Request.Context(), id)
		if err != nil {
			upstreamError(c, err)
			return
		}
		c.JSON(200, productView(p, time.Now().UTC().Format(time.RFC3339), a))
	})
	v.GET("/balance", func(c *gin.Context) {
		if s != nil {
			b, err := s.Snapshot(c.Request.Context())
			if err != nil {
				upstreamError(c, err)
				return
			}
			c.JSON(200, b)
			return
		}
		b, err := r.Balance(c.Request.Context())
		if err != nil {
			upstreamError(c, err)
			return
		}
		// No local reservations ledger yet. Do not invent spendable funds.
		c.JSON(200, gin.H{"balance": b.String(), "currency": "USD", "as_of": time.Now().UTC().Format(time.RFC3339), "reserved": nil, "available": nil, "safety_amount": nil})
	})
}
