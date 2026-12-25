package api

import (
	"errors"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/config"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/logging"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/procurement"
	"github.com/gin-gonic/gin"
	"net/http"
	"slices"
	"time"
)

func client(c *gin.Context) config.Client { return c.MustGet("client").(config.Client) }
func storeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, procurement.ErrNotFound):
		fail(c, 404, "NOT_FOUND", "订单不存在")
	case errors.Is(err, procurement.ErrConflict):
		fail(c, 409, "ORDER_CONFLICT", "同一外部订单号的采购参数不一致")
	case errors.Is(err, procurement.ErrDenied):
		fail(c, 403, "FORBIDDEN", "商品或采购条件不在授权范围内")
	case errors.Is(err, procurement.ErrDisabled):
		fail(c, 503, "PURCHASE_DISABLED", "暂停新采购")
	default:
		fail(c, 503, "SERVICE_UNAVAILABLE", "暂时无法确认订单状态")
	}
}

func submit(c *gin.Context, s *procurement.Service, in procurement.CreateOrder) {
	if s == nil {
		unavailable(c)
		return
	}
	who := client(c)
	ctx := c.Request.Context()
	o, created, err := s.Create(ctx, who, in, c.Writer.Header().Get("X-Request-Id"))
	if err != nil {
		storeError(c, err)
		return
	}
	logging.From(ctx).Info("order accepted", "order_id", o.ID, "created", created)
	if created {
		timeout := time.NewTimer(2500 * time.Millisecond)
		defer timeout.Stop()
		poll := time.NewTicker(100 * time.Millisecond)
		defer poll.Stop()
	wait:
		for o.Status == "PENDING" {
			select {
			case <-ctx.Done():
				return
			case <-timeout.C:
				break wait
			case <-poll.C:
				o, err = s.Get(ctx, who.ID, o.ID)
				if err != nil {
					storeError(c, err)
					return
				}
			}
		}
	}
	status := 200
	if o.Status == "PENDING" {
		status = 202
		c.Header("Location", "/api/v1/orders/"+o.ID)
		c.Header("Retry-After", "3")
	} else if created && o.Status == "SUCCESS" {
		status = 201
	}
	if who.Can("delivery:read") {
		var codes []procurement.Item
		if o.Status == "SUCCESS" {
			codes, err = s.Reveal(ctx, who, o.ID, c.Writer.Header().Get("X-Request-Id"))
			if err != nil {
				storeError(c, err)
				return
			}
		}
		c.JSON(status, struct {
			procurement.Order
			Delivery []procurement.Item `json:"delivery"`
		}{o, codes})
		return
	}
	c.JSON(status, o)
}

func registerOrders(v *gin.RouterGroup, s *procurement.Service) {
	v.POST("/orders", func(c *gin.Context) { createOrder(c, s) })
	if s == nil {
		v.GET("/orders", unavailable)
		v.GET("/orders/:id", unavailable)
		v.GET("/orders/:id/delivery", unavailable)
		return
	}
	v.GET("/orders/:id", func(c *gin.Context) {
		o, err := s.Get(c.Request.Context(), client(c).ID, c.Param("id"))
		if err != nil {
			storeError(c, err)
			return
		}
		if o.Status == "PENDING" {
			c.Header("Retry-After", "3")
		}
		c.JSON(200, o)
	})
	v.GET("/orders/:id/delivery", func(c *gin.Context) {
		ctx := c.Request.Context()
		who := client(c)
		o, err := s.Get(ctx, who.ID, c.Param("id"))
		if err != nil {
			storeError(c, err)
			return
		}
		if o.Status == "PENDING" {
			c.Header("Retry-After", "3")
			c.JSON(http.StatusAccepted, gin.H{"order_id": o.ID, "status": o.Status})
			return
		}
		if o.Status != "SUCCESS" {
			fail(c, 409, "DELIVERY_UNAVAILABLE", "当前状态不可交付")
			return
		}
		codes, err := s.Reveal(ctx, who, o.ID, c.Writer.Header().Get("X-Request-Id"))
		if err != nil {
			storeError(c, err)
			return
		}
		c.JSON(200, gin.H{"order_id": o.ID, "status": o.Status, "delivery": codes})
	})
	v.GET("/orders", func(c *gin.Context) {
		after, n, ok := pagination(c)
		if !ok {
			return
		}
		f := procurement.Filter{External: c.Query("external_order_id"), Status: c.Query("status"), After: after, Limit: n}
		for k, dst := range map[string]**time.Time{"created_from": &f.From, "created_to": &f.To} {
			if v := c.Query(k); v != "" {
				t, err := time.Parse(time.RFC3339, v)
				if err != nil {
					fail(c, 422, "INVALID_INPUT", "时间格式错误")
					return
				}
				*dst = &t
			}
		}
		if !slices.Contains([]string{"", "SUCCESS", "PENDING", "MANUAL_REVIEW", "FAILED"}, f.Status) || f.From != nil && f.To != nil && !f.From.Before(*f.To) {
			fail(c, 422, "INVALID_INPUT", "筛选条件无效")
			return
		}
		orders, err := s.List(c.Request.Context(), client(c).ID, f)
		if err != nil {
			storeError(c, err)
			return
		}
		var cursor any
		if len(orders) > n {
			cursor = encodeCursor(c, orders[n-1].ID)
			orders = orders[:n]
		}
		c.JSON(200, gin.H{"items": orders, "next_cursor": cursor})
	})
}
