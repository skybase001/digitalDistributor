package g2bulk

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Webhook struct {
	URL string
	key []byte
}

func NewWebhook(address, secret string) (*Webhook, error) {
	if address == "" && secret == "" {
		return nil, nil
	}
	u, err := url.Parse(address)
	key, e := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" || !strings.HasPrefix(secret, "whsec_") || len(key) == 0 || e != nil {
		return nil, errors.New("invalid G2BULK_CALLBACK_URL or G2BULK_WEBHOOK_SECRET")
	}
	return &Webhook{address, key}, nil
}

func (h *Webhook) Handler(wake func(context.Context, string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 65536))
		if err != nil {
			w.WriteHeader(400)
			return
		}
		id, stamp := r.Header.Get("webhook-id"), r.Header.Get("webhook-timestamp")
		ts, err := strconv.ParseInt(stamp, 10, 64)
		now := time.Now().Unix()
		if id == "" || err != nil || ts < now-300 || ts > now+300 {
			w.WriteHeader(401)
			return
		}
		mac := hmac.New(sha256.New, h.key)
		mac.Write([]byte(id + "." + stamp + "."))
		mac.Write(body)
		verified := false
		for _, sig := range strings.Fields(r.Header.Get("webhook-signature")) {
			version, encoded, ok := strings.Cut(sig, ",")
			value, e := base64.StdEncoding.DecodeString(encoded)
			if ok && version == "v1" && e == nil && hmac.Equal(value, mac.Sum(nil)) {
				verified = true
				break
			}
		}
		if !verified {
			w.WriteHeader(401)
			return
		}
		var event struct {
			ID     string `json:"event_id"`
			UID    string `json:"order_uid"`
			Status string `json:"status"`
		}
		if json.Unmarshal(body, &event) != nil || event.ID != id || !uid.MatchString(event.UID) {
			w.WriteHeader(400)
			return
		}
		switch event.Status {
		case "COMPLETED", "FAILED", "REFUNDED", "CANCELLED":
			if wake(r.Context(), event.UID) != nil {
				w.WriteHeader(503)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
