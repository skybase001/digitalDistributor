package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/config"
	"github.com/gin-gonic/gin"
	"strconv"
	"strings"
)

func authorize(c *gin.Context, a config.Access) {
	token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	if !ok || token == "" {
		reason := "invalid_bearer_format"
		if c.GetHeader("Authorization") == "" {
			reason = "missing_authorization"
		}
		c.Set("auth_reason", reason)
		fail(c, 401, "UNAUTHORIZED", "凭证无效")
		return
	}
	digest := config.Digest(token)
	for _, who := range a.Clients {
		if subtle.ConstantTimeCompare([]byte(who.Digest), []byte(digest)) != 1 {
			continue
		}
		scope := "catalog:read"
		switch c.FullPath() {
		case "/api/v1/balance":
			scope = "balance:read"
		case "/api/v1/orders/:id/delivery":
			scope = "delivery:read"
		case "/api/v1/orders", "/api/v1/orders/:id":
			scope = "orders:read"
			if c.Request.Method == "POST" {
				scope = "orders:create"
			}
		case "":
			scope = ""
		}
		c.Set("client", who)
		if scope != "" && !who.Can(scope) {
			c.Set("auth_reason", "missing_scope")
			fail(c, 403, "FORBIDDEN", "无接口权限")
			return
		}
		return
	}
	c.Set("auth_reason", "unknown_token")
	fail(c, 401, "UNAUTHORIZED", "凭证无效")
}

func encodeCursor(c *gin.Context, value string) string {
	q := c.Request.URL.Query()
	q.Del("cursor")
	q.Del("limit")
	mac := hmac.New(sha256.New, []byte(c.GetHeader("Authorization")))
	mac.Write([]byte(client(c).ID + "\x00" + c.FullPath() + "\x00" + q.Encode() + "\x00" + value))
	return base64.RawURLEncoding.EncodeToString(append(mac.Sum(nil), []byte(value)...))
}
func pagination(c *gin.Context) (string, int, bool) {
	n, err := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if err != nil || n < 1 || n > 100 {
		fail(c, 422, "INVALID_INPUT", "分页大小错误")
		return "", 0, false
	}
	if token := c.Query("cursor"); token != "" {
		b, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || len(b) <= 32 || !hmac.Equal([]byte(token), []byte(encodeCursor(c, string(b[32:])))) {
			fail(c, 422, "INVALID_INPUT", "游标与筛选条件不匹配")
			return "", 0, false
		}
		return string(b[32:]), n, true
	}
	return "", n, true
}
