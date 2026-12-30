package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/health"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/logging"
	"github.com/jackc/pgx/v5/pgconn"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/SKYWALKER-STAR/digitalDistributor/internal/bridge"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/repository"
)

func main() {
	logging.Configure("xianyu")
	if err := run(); err != nil {
		slog.Error("bridge failed", "reason", err)
		os.Exit(1)
	}
}
func run() error {
	get := os.Getenv
	cfg := bridge.Settings{DeliveryURL: get("XY_DELIVERY_URL"), DeliveryToken: get("XY_DELIVERY_TOKEN"), Shop: get("XY_SHOP"), Account: get("XY_ACCOUNT"), ShopToken: get("XY_TOKEN"), CoreURL: get("CORE_URL"), CoreToken: get("CORE_TOKEN")}
	var issues []error
	if raw := get("XY_ITEMS_JSON"); raw != "" {
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.DisallowUnknownFields()
		if !json.Valid([]byte(raw)) || decoder.Decode(&cfg.Items) != nil {
			issues = append(issues, errors.New("invalid XY_ITEMS_JSON: expected item mappings with product_id and max_unit_price or specs"))
		}
	}
	if strings.TrimSpace(get("XY_DATABASE_URL")) == "" {
		issues = append(issues, errors.New("missing XY_DATABASE_URL"))
	}
	if (get("TLS_CERT") == "") != (get("TLS_KEY") == "") {
		issues = append(issues, errors.New("set both TLS_CERT and TLS_KEY"))
	}
	if err := errors.Join(append(issues, cfg.Validate())...); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := repository.ConnectMode(ctx, get("XY_DATABASE_URL"), get("SUPPLIER_MODE") == "mock")
	if err != nil {
		return dbFailure("connect XY_DATABASE_URL", err)
	}
	defer db.Close()
	slog.Info("database connected")
	app, err := bridge.New(ctx, cfg, db)
	if err != nil {
		return dbFailure("initialize xy_requests", err)
	}
	if cfg.DeliveryURL != "" {
		child, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); app.RunDeliveries(child) }()
		defer func() { cancel(); <-done }()
	}
	slog.Info("database initialized", "item_count", len(cfg.Items))
	addr := get("XY_LISTEN")
	if addr == "" {
		addr = "127.0.0.1:3001"
	}
	srv := &http.Server{Addr: addr, Handler: health.Wrap(app, db.Ping), ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	slog.Info("starting HTTP listener", "address", addr)
	done := make(chan error, 1)
	go func() {
		if get("TLS_CERT") != "" || get("TLS_KEY") != "" {
			done <- srv.ListenAndServeTLS(get("TLS_CERT"), get("TLS_KEY"))
		} else {
			done <- srv.ListenAndServe()
		}
	}()
	select {
	case <-done:
		return errors.New("cannot start HTTP listener: check XY_LISTEN, port availability and TLS_CERT/TLS_KEY")
	case <-ctx.Done():
		slog.Info("shutting down")
		shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if srv.Shutdown(shut) != nil {
			return errors.New("HTTP shutdown failed")
		}
		return nil
	}
}

// pgx errors can include the original connection string. Only emit known categories.
func dbFailure(stage string, err error) error {
	var pg *pgconn.PgError
	var dns *net.DNSError
	reason := "check URL, connectivity and SSL settings"
	switch {
	case errors.As(err, &pg):
		switch pg.Code {
		case "28P01", "28000":
			reason = "authentication rejected"
		case "3D000":
			reason = "database does not exist"
		case "42501":
			reason = "insufficient database or schema privileges"
		case "3F000":
			reason = "no usable schema"
		default:
			reason = "database rejected request"
		}
	case errors.Is(err, context.DeadlineExceeded):
		reason = "connection timed out"
	case errors.As(err, &dns):
		reason = "hostname lookup failed"
	case errors.Is(err, syscall.ECONNREFUSED):
		reason = "connection refused"
	}
	return errors.New(stage + ": " + reason)
}
