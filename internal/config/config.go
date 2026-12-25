package config

import (
	"errors"
	"net"
	"strconv"
	"strings"
)

type Config struct {
	Mock           bool
	Address        string
	APIKey         string
	DatabaseURL    string
	G2BulkKey      string
	CatalogEnabled bool
}

func Read(get func(string) string) (Config, error) {
	key := strings.TrimSpace(get("API_KEY"))
	if len(key) < 32 && get("CLIENTS_JSON") == "" {
		return Config{}, errors.New("API_KEY requires at least 32 bytes")
	}
	port := get("PORT")
	if port == "" {
		port = "3000"
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return Config{}, errors.New("invalid PORT")
	}
	host := get("HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	mode := get("SUPPLIER_MODE")
	if mode != "" && mode != "live" && mode != "mock" {
		return Config{}, errors.New("SUPPLIER_MODE must be live or mock")
	}
	if mode == "mock" {
		return Config{Mock: true, Address: net.JoinHostPort(host, strconv.Itoa(n)), APIKey: key, DatabaseURL: get("DATABASE_URL"), CatalogEnabled: true}, nil
	}
	upstream := strings.TrimSpace(get("G2BULK_API_KEY"))
	if upstream != "" && upstream == key {
		return Config{}, errors.New("use separate API keys")
	}
	return Config{Address: net.JoinHostPort(host, strconv.Itoa(n)), APIKey: key, DatabaseURL: get("DATABASE_URL"), G2BulkKey: upstream, CatalogEnabled: upstream != "" || get("G2BULK_PUBLIC_CATALOG") == "true"}, nil
}
