package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestMissingSettings(t *testing.T) {
	for _, key := range []string{"XY_SHOP", "XY_ACCOUNT", "XY_TOKEN", "CORE_TOKEN", "XY_DATABASE_URL", "XY_ITEMS_JSON", "CORE_URL", "TLS_CERT", "TLS_KEY"} {
		t.Setenv(key, "")
	}
	t.Setenv("XY_ITEMS_JSON", "secret-invalid-value")
	err := run()
	if err == nil || strings.Contains(err.Error(), "secret-invalid-value") {
		t.Fatal("unexpected diagnostic")
	}
	for _, field := range []string{"XY_SHOP", "XY_ACCOUNT", "XY_TOKEN", "CORE_TOKEN", "XY_DATABASE_URL", "XY_ITEMS_JSON", "CORE_URL"} {
		if !strings.Contains(err.Error(), field) {
			t.Error("missing field", field)
		}
	}
}
func TestDatabaseDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		cause error
		want  string
	}{
		{&pgconn.PgError{Code: "42501", Message: "secret"}, "privileges"},
		{&pgconn.PgError{Code: "28P01", Message: "secret"}, "authentication"},
		{errors.New("postgres://user:secret@db"), "connectivity"},
	} {
		msg := dbFailure("connect XY_DATABASE_URL", tc.cause).Error()
		if strings.Contains(msg, "secret") || !strings.Contains(msg, tc.want) {
			t.Error("incorrect database diagnostic")
		}
	}
}
