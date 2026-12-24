package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("GATEWAY_ADDR", "")
	t.Setenv("GATEWAY_SHUTDOWN_TIMEOUT", "")
	t.Setenv("GATEWAY_MAX_REQUEST_BODY_BYTES", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Addr != DefaultAddr {
		t.Errorf("Addr = %q, want %q", cfg.Addr, DefaultAddr)
	}
	if cfg.ShutdownTimeout != DefaultShutdownTimeout {
		t.Errorf("ShutdownTimeout = %v, want %v", cfg.ShutdownTimeout, DefaultShutdownTimeout)
	}
	if cfg.MaxRequestBodyBytes != DefaultMaxRequestBodyBytes {
		t.Errorf("MaxRequestBodyBytes = %d, want %d", cfg.MaxRequestBodyBytes, DefaultMaxRequestBodyBytes)
	}
}

func TestLoadCustomValues(t *testing.T) {
	t.Setenv("GATEWAY_ADDR", "127.0.0.1:9090")
	t.Setenv("GATEWAY_SHUTDOWN_TIMEOUT", "5s")
	t.Setenv("GATEWAY_MAX_REQUEST_BODY_BYTES", "2097152")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Addr != "127.0.0.1:9090" {
		t.Errorf("Addr = %q", cfg.Addr)
	}
	if cfg.ShutdownTimeout != 5*time.Second {
		t.Errorf("ShutdownTimeout = %v", cfg.ShutdownTimeout)
	}
	if cfg.MaxRequestBodyBytes != 2<<20 {
		t.Errorf("MaxRequestBodyBytes = %d, want %d", cfg.MaxRequestBodyBytes, 2<<20)
	}
}

func TestValidateRejectsInvalidSettings(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
	}{
		{name: "missing port", cfg: Config{Addr: "localhost", ShutdownTimeout: time.Second}},
		{name: "invalid port", cfg: Config{Addr: ":70000", ShutdownTimeout: time.Second}},
		{name: "zero timeout", cfg: Config{Addr: ":8080", ShutdownTimeout: 0}},
		{name: "negative timeout", cfg: Config{Addr: ":8080", ShutdownTimeout: -time.Second}},
		{name: "zero body limit", cfg: Config{Addr: ":8080", ShutdownTimeout: time.Second}},
		{name: "negative body limit", cfg: Config{Addr: ":8080", ShutdownTimeout: time.Second, MaxRequestBodyBytes: -1}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.cfg.Validate(); err == nil {
				t.Fatal("Validate() error = nil")
			}
		})
	}
}

func TestLoadRejectsInvalidMaxRequestBodyBytes(t *testing.T) {
	t.Setenv("GATEWAY_ADDR", "")
	t.Setenv("GATEWAY_SHUTDOWN_TIMEOUT", "")
	t.Setenv("GATEWAY_MAX_REQUEST_BODY_BYTES", "not-an-integer")
	if _, err := Load(); err == nil {
		t.Fatal("Load() error = nil")
	}
}

func TestLoadRejectsInvalidTimeout(t *testing.T) {
	t.Setenv("GATEWAY_ADDR", "")
	t.Setenv("GATEWAY_SHUTDOWN_TIMEOUT", "not-a-duration")
	if _, err := Load(); err == nil {
		t.Fatal("Load() error = nil")
	}
}
