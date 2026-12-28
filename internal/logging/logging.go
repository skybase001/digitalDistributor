// Package logging keeps correlation metadata separate from credentials and payloads.
package logging

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func Configure(service string) {
	w, err := destination(service, os.Getenv("LOG_OUTPUT"), os.Getenv("LOG_FILE"))
	if err != nil {
		slog.Error("cannot configure log output", "reason", err)
		os.Exit(1)
	}
	log, err := newLogger(w, service, os.Getenv("LOG_LEVEL"), os.Getenv("LOG_FORMAT"))
	if err != nil {
		slog.Error("invalid logging configuration", "reason", err)
		os.Exit(1)
	}
	slog.SetDefault(log)
	log.Info("starting")
}

// The process owns the selected output for its entire lifetime.
func destination(service, output, path string) (*os.File, error) {
	switch strings.ToLower(output) {
	case "", "stdout":
		return os.Stdout, nil
	case "file":
		if strings.TrimSpace(path) == "" {
			return nil, errors.New("LOG_FILE is required for file output")
		}
		path = strings.ReplaceAll(path, "{service}", service)
		if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
			return nil, err
		}
		return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	default:
		return nil, errors.New("LOG_OUTPUT must be stdout or file")
	}
}

func newLogger(w io.Writer, service, level, format string) (*slog.Logger, error) {
	var opts slog.HandlerOptions
	switch strings.ToLower(level) {
	case "debug":
		opts.Level = slog.LevelDebug
	case "", "info":
	case "warn":
		opts.Level = slog.LevelWarn
	case "error":
		opts.Level = slog.LevelError
	default:
		return nil, errors.New("LOG_LEVEL must be debug, info, warn or error")
	}
	var h slog.Handler
	switch strings.ToLower(format) {
	case "", "text":
		h = slog.NewTextHandler(w, &opts)
	case "json":
		h = slog.NewJSONHandler(w, &opts)
	default:
		return nil, errors.New("LOG_FORMAT must be text or json")
	}
	return slog.New(h).With("service", service), nil
}

const Header = "X-Request-ID"

type key struct{}

var valid = regexp.MustCompile("^[a-fA-F0-9]{32}$|^[a-fA-F0-9]{8}(-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}$")

func WithID(ctx context.Context, id string) context.Context {
	if !valid.MatchString(id) {
		var b [16]byte
		rand.Read(b[:])
		id = hex.EncodeToString(b[:])
	}
	return context.WithValue(ctx, key{}, id)
}

func ID(ctx context.Context) string {
	id, _ := ctx.Value(key{}).(string)
	return id
}

func Start(w http.ResponseWriter, r *http.Request) *http.Request {
	if ID(r.Context()) == "" {
		var id string
		if values := r.Header.Values(Header); len(values) == 1 && !strings.Contains(r.Header.Get("Authorization"), values[0]) {
			id = values[0]
		}
		r = r.WithContext(WithID(r.Context(), id))
	}
	w.Header().Set(Header, ID(r.Context()))
	return r
}

func From(ctx context.Context) *slog.Logger {
	if id := ID(ctx); id != "" {
		return slog.With("request_id", id)
	}
	return slog.Default()
}

// HTTP receives fixed route templates or operation names, never raw URLs.
func HTTP(log *slog.Logger, start time.Time, operation string, status int, failed bool) {
	level := slog.LevelInfo
	if status == 0 || status >= 500 {
		level = slog.LevelError
	} else if failed || status >= 400 {
		level = slog.LevelWarn
	}
	log.Log(context.Background(), level, "http completed", "operation", operation, "status", status, "duration_ms", time.Since(start).Milliseconds())
}
