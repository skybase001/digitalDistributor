package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// A due timestamp exists only for a linked order for which cards returned pending.
// Reserve the next attempt before I/O so a restart or timeout reuses the same key.
func (s *Server) RunDeliveries(ctx context.Context) {
	client := &http.Client{Timeout: 90 * time.Second, CheckRedirect: s.client.CheckRedirect}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		var external, channel, id string
		err := s.db.QueryRow(ctx, `update xy_requests set delivery_due=now()+interval '2 minutes'
 where external_id=(select external_id from xy_requests where shop=$1 and delivery_due<=now()
 order by delivery_due limit 1 for update skip locked) returning external_id,channel_order,order_id`, s.cfg.Shop).Scan(&external, &channel, &id)
		if err == nil {
			delay := 5
			o, status := s.call(ctx, "core.get", "/"+url.PathEscape(id), nil)
			if status == 200 && o.ID == id && o.External == external {
				switch o.Status {
				case "FAILED", "MANUAL_REVIEW":
					delay = 0
				case "SUCCESS":
					done, err := s.notifyDelivery(ctx, client, external, channel)
					if done {
						delay = 0
					} else {
						delay = 30
					}
					if err != nil {
						slog.Warn("external delivery requires attention", "order_id", id, "reason", err)
					}
				}
			}
			_, err = s.db.Exec(ctx, `update xy_requests set delivery_due=case when $2::int>0 then now()+$2*interval '1 second' end where external_id=$1`, external, delay)
			if err == nil {
				continue
			}
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			slog.Warn("delivery queue unavailable")
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Server) notifyDelivery(ctx context.Context, client *http.Client, external, channel string) (bool, error) {
	body, err := json.Marshal(map[string]string{"idempotency_key": external, "delivery_request_id": external})
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(s.cfg.DeliveryURL, "/")+"/api/external/orders/"+url.PathEscape(channel)+"/deliver", bytes.NewReader(body))
	if err != nil {
		return false, errors.New("invalid delivery endpoint")
	}
	req.Header.Set("Authorization", "Bearer "+s.cfg.DeliveryToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return false, errors.New("delivery request interrupted")
	}
	defer resp.Body.Close()
	var result struct {
		Status string
		Review bool   `json:"requires_manual_review"`
		Key    string `json:"idempotency_key"`
		Order  string `json:"order_id"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&result) != nil || result.Key != external || result.Order != channel {
		return false, errors.New("delivery response not confirmed")
	}
	if result.Review || result.Status == "failed" {
		return true, errors.New("inspect external delivery record")
	}
	return result.Status == "succeeded", nil
}
