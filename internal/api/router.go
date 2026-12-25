package api

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/SKYWALKER-STAR/digitalDistributor/internal/config"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/logging"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/procurement"
	"github.com/gin-gonic/gin"
)

func fail(c *gin.Context, status int, code, message string) {
	c.Set("error_code", code)
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"code": code, "message": message}, "request_id": c.Writer.Header().Get("X-Request-Id")})
}

func New(key string) http.Handler {
	return WithSupplier(key, nil)
}

func WithSupplier(key string, reader Reader) http.Handler {
	return Build(config.Access{Clients: []config.Client{{ID: "local", Digest: config.Digest(key), Products: []string{"*"}, Scopes: []string{"catalog:read", "balance:read", "orders:read", "delivery:read", "orders:create"}}}}, reader, nil)
}
func Build(a config.Access, reader Reader, s *procurement.Service) http.Handler {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.RedirectTrailingSlash = false
	r.Use(func(c *gin.Context) {
		start := time.Now()
		c.Request = logging.Start(c.Writer, c.Request)
		c.Header("Cache-Control", "no-store")
		c.Next()
		log := logging.From(c.Request.Context())
		if reason := c.GetString("auth_reason"); reason != "" {
			log = log.With("reason", reason)
		}
		if code := c.GetString("error_code"); code != "" {
			log = log.With("error_code", code)
		}
		if who, ok := c.Get("client"); ok {
			log = log.With("client_id", who.(config.Client).ID)
		}
		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		} else {
			log = log.With("method", c.Request.Method)
		}
		logging.HTTP(log, start, route, c.Writer.Status(), false)
	})
	r.Use(gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, _ any) { fail(c, 500, "INTERNAL_ERROR", "服务内部错误") }))
	r.Use(func(c *gin.Context) { authorize(c, a) })
	r.NoRoute(func(c *gin.Context) { fail(c, 404, "NOT_FOUND", "接口不存在") })
	v := r.Group("/api/v1")
	registerReads(v, reader, a, s)
	registerOrders(v, s)
	return r
}

func unavailable(c *gin.Context) { fail(c, 501, "NOT_IMPLEMENTED", "业务模块尚未接入") }

func createOrder(c *gin.Context, s *procurement.Service) {
	if c.ContentType() != "application/json" {
		fail(c, 415, "BAD_REQUEST", "需要 JSON 请求体")
		return
	}
	body := http.MaxBytesReader(c.Writer, c.Request.Body, 16384)
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	var order procurement.CreateOrder
	if decoder.Decode(&order) != nil || decoder.Decode(new(any)) != io.EOF || !order.Valid() {
		fail(c, 422, "INVALID_INPUT", "参数不符合接口约定")
		return
	}
	submit(c, s, order)
}
