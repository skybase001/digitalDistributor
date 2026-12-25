package scheduler

import (
	"context"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/logging"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/procurement"
	"log/slog"
	"time"
)

// Worker lifetime belongs to the application, never an HTTP request.
func Run(ctx context.Context, s *procurement.Service) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				child, cancel := context.WithTimeout(logging.WithID(ctx, ""), 50*time.Second)
				if s.Reconcile(child) != nil && ctx.Err() == nil {
					logging.From(child).Warn("wallet reconciliation incomplete")
				}
				cancel()
			}
		}
	}()
	defer func() { <-done }()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		work, err := s.Step(ctx)
		if err == nil && work {
			continue
		}
		if err != nil && ctx.Err() == nil {
			slog.Warn("worker failed; recover by lease")
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.Wake:
		}
	}
}
