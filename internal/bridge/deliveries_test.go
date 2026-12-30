package bridge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestConcurrentCompletionAndLostAckReuseKey(t *testing.T) {
	var mu sync.Mutex
	received := map[string]bool{}
	attempts := 0
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]string
		if r.URL.Path != "/api/external/orders/123/deliver" || r.Header.Get("Authorization") != "Bearer test" || json.NewDecoder(r.Body).Decode(&payload) != nil || payload["idempotency_key"] != "xy_same" || payload["delivery_request_id"] != "xy_same" {
			t.Error("wrong delivery identity")
			w.WriteHeader(400)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		received[payload["idempotency_key"]] = true
		attempts++
		if attempts == 1 {
			w.WriteHeader(502)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"status": "succeeded", "idempotency_key": "xy_same", "order_id": "123"})
	}))
	defer receiver.Close()
	s := Server{cfg: Settings{DeliveryURL: receiver.URL, DeliveryToken: "test"}}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { s.notifyDelivery(t.Context(), receiver.Client(), "xy_same", "123") })
	}
	wg.Wait()
	done, err := s.notifyDelivery(t.Context(), receiver.Client(), "xy_same", "123")
	if err != nil || !done || len(received) != 1 || attempts != 3 {
		t.Fatalf("done=%v err=%v unique=%d attempts=%d", done, err, len(received), attempts)
	}
}

func TestPrivateDeliveryHost(t *testing.T) {
	for host, want := range map[string]bool{"192.168.1.6": true, "172.20.0.4": true, "8.8.8.8": false, "example.com": false} {
		if got := privateDeliveryHost(host); got != want {
			t.Errorf("privateDeliveryHost(%q) = %v, want %v", host, got, want)
		}
	}
}
