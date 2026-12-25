package integration

import (
	"bytes"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SKYWALKER-STAR/digitalDistributor/internal/api"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/logging"
)

func TestCredentialDiagnostics(t *testing.T) {
	var out bytes.Buffer
	prev := slog.Default()
	defer slog.SetDefault(prev)
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	app := api.New("correct")
	secret := strings.Repeat("f", 32)
	for header, reason := range map[string]string{"": "missing_authorization", "Basic " + secret: "invalid_bearer_format", "Bearer " + secret: "unknown_token"} {
		out.Reset()
		r := httptest.NewRequest("GET", "/api/v1/products?test="+secret, nil)
		r.Header.Set("Authorization", header)
		r.Header.Set(logging.Header, "invalid-id")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		id := w.Header().Get(logging.Header)
		if w.Code != 401 || len(id) != 32 || !strings.Contains(out.String(), id) || !strings.Contains(out.String(), reason) || strings.Contains(out.String(), secret) || strings.Contains(w.Body.String(), reason) {
			t.Errorf("invalid diagnostics for %s", reason)
		}
	}
}
