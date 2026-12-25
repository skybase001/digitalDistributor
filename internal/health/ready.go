// Package health provides a local probe without exposing configuration or contacting suppliers.
package health

import (
	"context"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/logging"
	"net/http"
	"time"
)

func Wrap(next http.Handler, ping func(context.Context) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = logging.Start(w, r)
		if r.Method == http.MethodGet && r.URL.Path == "/health/live" {
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/health/ready" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if ping == nil || ping(ctx) != nil {
			logging.From(ctx).Warn("readiness check failed")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
