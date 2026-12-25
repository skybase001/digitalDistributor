package repository

import (
	"context"
	"github.com/jackc/pgx/v5/pgxpool"
	"time"
)

func Connect(ctx context.Context, url string) (*pgxpool.Pool, error) {
	return ConnectMode(ctx, url, false)
}
func ConnectMode(ctx context.Context, url string, mock bool) (*pgxpool.Pool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	if mock {
		cfg.ConnConfig.RuntimeParams["search_path"] = "dd_mock"
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err = db.Ping(ctx); err != nil {
		db.Close()
		return nil, err
	}
	if mock {
		if _, err = db.Exec(ctx, "create schema if not exists dd_mock"); err != nil {
			db.Close()
			return nil, err
		}
	}
	return db, nil
}
