package g2bulk

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSignedCompletion(t *testing.T) {
	const body = `{"event_id":"evt","order_uid":"ORD1","status":"COMPLETED"}`
	key := []byte("test-secret")
	hook, err := NewWebhook("https://example.test/webhooks/g2bulk", "whsec_"+base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatal(err)
	}
	wakes := 0
	h := hook.Handler(func(_ context.Context, uid string) error {
		if uid != "ORD1" {
			t.Fatal(uid)
		}
		wakes++
		return nil
	})
	for _, tc := range []struct {
		name   string
		age    time.Duration
		tamper bool
		want   int
	}{{"valid", 0, false, 204}, {"tampered", 0, true, 401}, {"expired", time.Hour, false, 401}} {
		stamp := strconv.FormatInt(time.Now().Add(-tc.age).Unix(), 10)
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte("evt." + stamp + "." + body))
		incoming := body
		if tc.tamper {
			incoming += " "
		}
		r := httptest.NewRequest("POST", "/webhooks/g2bulk", strings.NewReader(incoming))
		r.Header.Set("webhook-id", "evt")
		r.Header.Set("webhook-timestamp", stamp)
		r.Header.Set("webhook-signature", "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
		w := httptest.NewRecorder()
		h(w, r)
		if w.Code != tc.want {
			t.Errorf("%s: %d", tc.name, w.Code)
		}
	}
	if wakes != 1 {
		t.Fatal(wakes)
	}
}
