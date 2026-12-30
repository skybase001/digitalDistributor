package main

import (
	"context"
	"errors"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/delivery"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/health"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/logging"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/procurement"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/scheduler"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/supplier/mock"
	"github.com/SKYWALKER-STAR/digitalDistributor/migrations"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/SKYWALKER-STAR/digitalDistributor/internal/api"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/config"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/repository"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/supplier/g2bulk"
)

func main() {
	logging.Configure("api")
	if err := run(); err != nil {
		slog.Error("startup or shutdown failed", "reason", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Read(os.Getenv)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	policy, err := config.Policies(os.Getenv, cfg)
	if err != nil {
		return err
	}
	var reader api.Reader
	var upstream interface {
		api.Reader
		procurement.Supplier
		VerifyAccount(context.Context, string) error
	}
	hook, err := g2bulk.NewWebhook(os.Getenv("G2BULK_CALLBACK_URL"), os.Getenv("G2BULK_WEBHOOK_SECRET"))
	if err != nil {
		return err
	}
	if cfg.Mock {
		if cfg.DatabaseURL == "" {
			return errors.New("mock supplier requires DATABASE_URL")
		}
		slog.Warn("mock supplier enabled; simulated cards only")
	} else {
		client := g2bulk.New(cfg.G2BulkKey)
		if hook != nil {
			client.CallbackURL = hook.URL
		}
		upstream = client
	}
	if cfg.CatalogEnabled {
		reader = upstream
	}
	var orders *procurement.Service
	var ping func(context.Context) error
	if cfg.DatabaseURL != "" {
		db, err := repository.ConnectMode(ctx, cfg.DatabaseURL, cfg.Mock)
		if err != nil {
			return errors.New("database unavailable")
		}
		defer db.Close()
		slog.Info("database connected")
		ping = db.Ping
		if err = migrations.Apply(ctx, db); err != nil {
			return errors.New("database migration failed")
		}
		slog.Info("database initialized")
		if cfg.Mock {
			upstream, err = mock.New(ctx, db)
			if err != nil {
				return errors.New("mock supplier initialization failed")
			}
			reader = upstream
		}
		var vault *delivery.Vault
		if len(policy.Keys) > 0 {
			vault, err = delivery.New(policy.ActiveKey, policy.Keys)
			if err != nil {
				return err
			}
		}
		orders, err = procurement.New(ctx, db, upstream, policy, vault)
		if err != nil {
			return errors.New("wallet initialization failed")
		}
		if vault != nil && (cfg.Mock || cfg.G2BulkKey != "" && policy.Account != "default") {
			startupCtx := logging.WithID(ctx, "")
			if err = upstream.VerifyAccount(startupCtx, policy.Account); err != nil {
				logging.From(startupCtx).Error("supplier account verification failed; purchases and polling disabled")
				orders.Policy.Enabled = false
				reader = nil
			} else {
				if policy.Enabled {
					startup, cancel := context.WithTimeout(startupCtx, 50*time.Second)
					err = orders.Reconcile(startup)
					cancel()
					if err != nil {
						orders.Policy.Enabled = false
						logging.From(startup).Error("initial reconciliation failed; purchases disabled")
					}
				}
				child, cancel := context.WithCancel(ctx)
				done := make(chan struct{})
				go func() { defer close(done); scheduler.Run(child, orders) }()
				defer func() { cancel(); <-done }()
			}
		}
	}
	if policy.Enabled && (orders == nil || !orders.Policy.Enabled) {
		// A failed account check must not look like an intentional read-only release.
		ping = nil
	}
	var handler http.Handler = health.Wrap(api.Build(policy, reader, orders), ping)
	if hook != nil {
		if orders == nil {
			return errors.New("G2Bulk webhook requires order storage")
		}
		mux := http.NewServeMux()
		mux.HandleFunc("POST /webhooks/g2bulk", hook.Handler(func(ctx context.Context, uid string) error {
			_, err := orders.DB.Exec(ctx, "update dd_orders set due=now() where account=$1 and uid=$2 and status='PENDING' and phase='POLL' and due>now()", policy.Account, uid)
			if err == nil {
				select {
				case orders.Wake <- struct{}{}:
				default:
				}
			}
			return err
		}))
		mux.Handle("/", handler)
		handler = mux
	}
	server := &http.Server{Addr: cfg.Address, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second}
	slog.Info("starting HTTP listener", "address", cfg.Address, "purchase_enabled", orders != nil && orders.Policy.Enabled, "clients", len(policy.Clients))
	done := make(chan error, 1)
	cert, key := os.Getenv("TLS_CERT"), os.Getenv("TLS_KEY")
	go func() {
		if cert != "" || key != "" {
			done <- server.ListenAndServeTLS(cert, key)
		} else {
			done <- server.ListenAndServe()
		}
	}()

	select {
	case <-done:
		return errors.New("cannot start HTTP listener: check HOST, PORT and TLS configuration")
	case <-ctx.Done():
		slog.Info("shutting down")
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}
