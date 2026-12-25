package config

import "testing"

func TestConfig(t *testing.T) {
	env := map[string]string{}
	read := func(k string) string { return env[k] }
	if _, err := Read(read); err == nil {
		t.Fatal("missing API_KEY allowed")
	}
	env["API_KEY"] = "12345678901234567890123456789012"
	cfg, err := Read(read)
	if err != nil || cfg.Address != "127.0.0.1:3000" {
		t.Fatal(cfg.Address, err)
	}
	env["PORT"] = "0"
	if _, err := Read(read); err == nil {
		t.Fatal("invalid port allowed")
	}
}
