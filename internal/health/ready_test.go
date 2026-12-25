package health

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestReady(t *testing.T) {
	for _, tc := range []struct {
		path string
		ping func(context.Context) error
		want int
	}{
		{"/health/live", func(context.Context) error { t.Fatal("liveness called dependency probe"); return nil }, 204},
		{"/health/ready", nil, 503},
		{"/health/ready", func(context.Context) error { return context.DeadlineExceeded }, 503},
		{"/health/ready", func(context.Context) error { return nil }, 204},
		{"/api/v1/orders", nil, 404},
	} {
		w := httptest.NewRecorder()
		Wrap(http.NotFoundHandler(), tc.ping).ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		if w.Code != tc.want || w.Body.Len() != 0 && tc.path == "/health/ready" {
			t.Fatalf("%s: %d", tc.path, w.Code)
		}
	}
}
