package logging

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLogger(t *testing.T) {
	var b bytes.Buffer
	l, err := newLogger(&b, "api", "WARN", "json")
	if err != nil {
		t.Fatal(err)
	}
	l.Info("suppressed")
	l.Warn("visible")
	var m map[string]any
	if json.Unmarshal(b.Bytes(), &m) != nil || m["service"] != "api" || m["msg"] != "visible" {
		t.Fatal(b.String())
	}
	if _, err = newLogger(&b, "", "bad", ""); err == nil {
		t.Fatal("level")
	}
	if _, err = newLogger(&b, "", "", "bad"); err == nil {
		t.Fatal("format")
	}
}
func TestIDs(t *testing.T) {
	const id = "12345678-1234-1234-1234-123456789abc"
	for _, value := range []string{id, "", "bad\nvalue", strings.Repeat("a", 100)} {
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set(Header, value)
		w := httptest.NewRecorder()
		r := Start(w, req)
		got := w.Header().Get(Header)
		if !valid.MatchString(got) || got != ID(r.Context()) || (got == value) != (value == id) {
			t.Fatal("invalid correlation")
		}
	}
}
