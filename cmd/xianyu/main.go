package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/health"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/SKYWALKER-STAR/digitalDistributor/internal/bridge"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/repository"
)

func main() {
	if run() != nil {
		slog.Error("bridge failed, verify database, TLS and settings")
		os.Exit(1)
	}
}
func run() error {
	get := os.Getenv
	cfg := bridge.Settings{Shop: get("XY_SHOP"), Account: get("XY_ACCOUNT"), ShopToken: get("XY_TOKEN"), CoreURL: get("CORE_URL"), CoreToken: get("CORE_TOKEN")}
	if err := json.Unmarshal([]byte(get("XY_ITEMS_JSON")), &cfg.Items); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if get("XY_DATABASE_URL") == "" {
		return errors.New("missing XY_DATABASE_URL")
	}
	db, err := repository.Connect(ctx, get("XY_DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.Close()
	app, err := bridge.New(ctx, cfg, db)
	if err != nil {
		return err
	}
	addr := get("XY_LISTEN")
	if addr == "" {
		addr = "127.0.0.1:3001"
	}
	srv := &http.Server{Addr: addr, Handler: health.Wrap(app, db.Ping), ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	done := make(chan error, 1)
	go func() {
		if get("TLS_CERT") != "" || get("TLS_KEY") != "" {
			done <- srv.ListenAndServeTLS(get("TLS_CERT"), get("TLS_KEY"))
		} else {
			done <- srv.ListenAndServe()
		}
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shut)
	}
}
