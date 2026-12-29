package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("GATEWAY_OIDC_ISSUER", "")
	t.Setenv("GATEWAY_OIDC_AUDIENCE", "")
	t.Setenv("GATEWAY_OIDC_REDIRECT_URL", "")
	t.Setenv("GATEWAY_OIDC_SPA_CALLBACK_URL", "")
	t.Setenv("GATEWAY_OIDC_SUBJECT_CLAIM", "")
	t.Setenv("GATEWAY_OIDC_TENANT_CLAIM", "")
	t.Setenv("GATEWAY_OIDC_ROLES_CLAIM", "")
	t.Setenv("GATEWAY_REDIS_URL", "")
	t.Setenv("GATEWAY_ADDR", "")
	t.Setenv("GATEWAY_SHUTDOWN_TIMEOUT", "")
	t.Setenv("GATEWAY_MAX_REQUEST_BODY_BYTES", "")
	t.Setenv("GATEWAY_READ_TIMEOUT", "")
	t.Setenv("GATEWAY_WRITE_TIMEOUT", "")
	t.Setenv("GATEWAY_IDLE_TIMEOUT", "")
	t.Setenv("GATEWAY_READ_HEADER_TIMEOUT", "")
	t.Setenv("GATEWAY_MAX_HEADER_BYTES", "")
	t.Setenv("GATEWAY_UPSTREAM_CONNECT_TIMEOUT", "")
	t.Setenv("GATEWAY_STREAM_FIRST_BYTE_TIMEOUT", "")
	t.Setenv("GATEWAY_STREAM_IDLE_TIMEOUT", "")
	t.Setenv("GATEWAY_STREAM_TOTAL_TIMEOUT", "")
	t.Setenv("GATEWAY_MAX_STREAM_RESPONSE_BYTES", "")
	t.Setenv("GATEWAY_MAX_CONCURRENT_STREAMS", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Addr != DefaultAddr {
		t.Errorf("Addr = %q, want %q", cfg.Addr, DefaultAddr)
	}
	if cfg.OIDCSubjectClaim != "sub" || cfg.OIDCTenantClaim != "tenant_id" || cfg.OIDCRolesClaim != "roles" {
		t.Fatalf("OIDC claim defaults = %q, %q, %q", cfg.OIDCSubjectClaim, cfg.OIDCTenantClaim, cfg.OIDCRolesClaim)
	}
	if cfg.ShutdownTimeout != DefaultShutdownTimeout {
		t.Errorf("ShutdownTimeout = %v, want %v", cfg.ShutdownTimeout, DefaultShutdownTimeout)
	}
	if cfg.MaxRequestBodyBytes != DefaultMaxRequestBodyBytes {
		t.Errorf("MaxRequestBodyBytes = %d, want %d", cfg.MaxRequestBodyBytes, DefaultMaxRequestBodyBytes)
	}
	if cfg.ReadTimeout != DefaultReadTimeout {
		t.Errorf("ReadTimeout = %v, want %v", cfg.ReadTimeout, DefaultReadTimeout)
	}
	if cfg.WriteTimeout != DefaultWriteTimeout {
		t.Errorf("WriteTimeout = %v, want %v", cfg.WriteTimeout, DefaultWriteTimeout)
	}
	if cfg.IdleTimeout != DefaultIdleTimeout {
		t.Errorf("IdleTimeout = %v, want %v", cfg.IdleTimeout, DefaultIdleTimeout)
	}
	if cfg.ReadHeaderTimeout != DefaultReadHeaderTimeout {
		t.Errorf("ReadHeaderTimeout = %v, want %v", cfg.ReadHeaderTimeout, DefaultReadHeaderTimeout)
	}
	if cfg.MaxHeaderBytes != DefaultMaxHeaderBytes {
		t.Errorf("MaxHeaderBytes = %d, want %d", cfg.MaxHeaderBytes, DefaultMaxHeaderBytes)
	}
	if cfg.UpstreamConnectTimeout != DefaultUpstreamConnectTimeout {
		t.Errorf("UpstreamConnectTimeout = %v", cfg.UpstreamConnectTimeout)
	}
	if cfg.StreamFirstByteTimeout != DefaultStreamFirstByteTimeout {
		t.Errorf("StreamFirstByteTimeout = %v", cfg.StreamFirstByteTimeout)
	}
	if cfg.StreamIdleTimeout != DefaultStreamIdleTimeout {
		t.Errorf("StreamIdleTimeout = %v", cfg.StreamIdleTimeout)
	}
	if cfg.StreamTotalTimeout != DefaultStreamTotalTimeout {
		t.Errorf("StreamTotalTimeout = %v", cfg.StreamTotalTimeout)
	}
	if cfg.MaxStreamResponseBytes != DefaultMaxStreamResponseBytes {
		t.Errorf("MaxStreamResponseBytes = %d", cfg.MaxStreamResponseBytes)
	}
	if cfg.MaxConcurrentStreams != DefaultMaxConcurrentStreams {
		t.Errorf("MaxConcurrentStreams = %d", cfg.MaxConcurrentStreams)
	}
}

func TestLoadCustomValues(t *testing.T) {
	t.Setenv("GATEWAY_OIDC_ISSUER", "https://identity.example.test")
	t.Setenv("GATEWAY_OIDC_AUDIENCE", "gateway-admin")
	t.Setenv("GATEWAY_OIDC_REDIRECT_URL", "https://gateway.example.test/admin/v1/auth/callback")
	t.Setenv("GATEWAY_OIDC_SPA_CALLBACK_URL", "https://app.example.test/admin/callback")
	t.Setenv("GATEWAY_OIDC_SUBJECT_CLAIM", "user_id")
	t.Setenv("GATEWAY_OIDC_TENANT_CLAIM", "org_id")
	t.Setenv("GATEWAY_OIDC_ROLES_CLAIM", "groups")
	t.Setenv("GATEWAY_REDIS_URL", "redis://localhost:6379/2")
	t.Setenv("GATEWAY_ADDR", "127.0.0.1:9090")
	t.Setenv("GATEWAY_SHUTDOWN_TIMEOUT", "5s")
	t.Setenv("GATEWAY_MAX_REQUEST_BODY_BYTES", "2097152")
	t.Setenv("GATEWAY_READ_TIMEOUT", "11s")
	t.Setenv("GATEWAY_WRITE_TIMEOUT", "12s")
	t.Setenv("GATEWAY_IDLE_TIMEOUT", "13s")
	t.Setenv("GATEWAY_READ_HEADER_TIMEOUT", "3s")
	t.Setenv("GATEWAY_MAX_HEADER_BYTES", "8192")
	t.Setenv("GATEWAY_UPSTREAM_CONNECT_TIMEOUT", "4s")
	t.Setenv("GATEWAY_STREAM_FIRST_BYTE_TIMEOUT", "5s")
	t.Setenv("GATEWAY_STREAM_IDLE_TIMEOUT", "6s")
	t.Setenv("GATEWAY_STREAM_TOTAL_TIMEOUT", "7m")
	t.Setenv("GATEWAY_MAX_STREAM_RESPONSE_BYTES", "4096")
	t.Setenv("GATEWAY_MAX_CONCURRENT_STREAMS", "16")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Addr != "127.0.0.1:9090" {
		t.Errorf("Addr = %q", cfg.Addr)
	}
	if cfg.OIDCIssuer != "https://identity.example.test" || cfg.OIDCAudience != "gateway-admin" || cfg.OIDCRedirectURL != "https://gateway.example.test/admin/v1/auth/callback" || cfg.OIDCSPACallbackURL != "https://app.example.test/admin/callback" || cfg.OIDCSubjectClaim != "user_id" || cfg.OIDCTenantClaim != "org_id" || cfg.OIDCRolesClaim != "groups" {
		t.Fatalf("OIDC config = %+v", cfg)
	}
	if cfg.RedisURL != "redis://localhost:6379/2" {
		t.Fatalf("RedisURL = %q", cfg.RedisURL)
	}
	if cfg.ShutdownTimeout != 5*time.Second {
		t.Errorf("ShutdownTimeout = %v", cfg.ShutdownTimeout)
	}
	if cfg.MaxRequestBodyBytes != 2<<20 {
		t.Errorf("MaxRequestBodyBytes = %d, want %d", cfg.MaxRequestBodyBytes, 2<<20)
	}
	if cfg.ReadTimeout != 11*time.Second {
		t.Errorf("ReadTimeout = %v", cfg.ReadTimeout)
	}
	if cfg.WriteTimeout != 12*time.Second {
		t.Errorf("WriteTimeout = %v", cfg.WriteTimeout)
	}
	if cfg.IdleTimeout != 13*time.Second {
		t.Errorf("IdleTimeout = %v", cfg.IdleTimeout)
	}
	if cfg.ReadHeaderTimeout != 3*time.Second {
		t.Errorf("ReadHeaderTimeout = %v", cfg.ReadHeaderTimeout)
	}
	if cfg.MaxHeaderBytes != 8192 {
		t.Errorf("MaxHeaderBytes = %d", cfg.MaxHeaderBytes)
	}
	if cfg.UpstreamConnectTimeout != 4*time.Second {
		t.Errorf("UpstreamConnectTimeout = %v", cfg.UpstreamConnectTimeout)
	}
	if cfg.StreamFirstByteTimeout != 5*time.Second {
		t.Errorf("StreamFirstByteTimeout = %v", cfg.StreamFirstByteTimeout)
	}
	if cfg.StreamIdleTimeout != 6*time.Second {
		t.Errorf("StreamIdleTimeout = %v", cfg.StreamIdleTimeout)
	}
	if cfg.StreamTotalTimeout != 7*time.Minute {
		t.Errorf("StreamTotalTimeout = %v", cfg.StreamTotalTimeout)
	}
	if cfg.MaxStreamResponseBytes != 4096 {
		t.Errorf("MaxStreamResponseBytes = %d", cfg.MaxStreamResponseBytes)
	}
	if cfg.MaxConcurrentStreams != 16 {
		t.Errorf("MaxConcurrentStreams = %d", cfg.MaxConcurrentStreams)
	}
}

func TestLoadRejectsPartialOIDCConfiguration(t *testing.T) {
	t.Setenv("GATEWAY_OIDC_ISSUER", "https://identity.example.test")
	t.Setenv("GATEWAY_OIDC_AUDIENCE", "")
	t.Setenv("GATEWAY_OIDC_REDIRECT_URL", "")
	t.Setenv("GATEWAY_OIDC_SPA_CALLBACK_URL", "")
	if _, err := Load(); err == nil {
		t.Fatal("Load() error = nil for partial OIDC configuration")
	}
}

func TestLoadRejectsOIDCWithoutRedirectURL(t *testing.T) {
	t.Setenv("GATEWAY_OIDC_ISSUER", "https://identity.example.test")
	t.Setenv("GATEWAY_OIDC_AUDIENCE", "gateway-admin")
	t.Setenv("GATEWAY_OIDC_REDIRECT_URL", "")
	if _, err := Load(); err == nil {
		t.Fatal("Load() error = nil without OIDC redirect URL")
	}
}

func TestLoadRejectsOIDCWithoutRedisURL(t *testing.T) {
	t.Setenv("GATEWAY_OIDC_ISSUER", "https://identity.example.test")
	t.Setenv("GATEWAY_OIDC_AUDIENCE", "gateway-admin")
	t.Setenv("GATEWAY_OIDC_REDIRECT_URL", "https://gateway.example.test/admin/v1/auth/callback")
	t.Setenv("GATEWAY_OIDC_SPA_CALLBACK_URL", "https://app.example.test/admin/callback")
	t.Setenv("GATEWAY_REDIS_URL", "")
	if _, err := Load(); err == nil {
		t.Fatal("Load() error = nil without Redis URL")
	}
}

func TestLoadRejectsInvalidRedisURL(t *testing.T) {
	t.Setenv("GATEWAY_OIDC_ISSUER", "https://identity.example.test")
	t.Setenv("GATEWAY_OIDC_AUDIENCE", "gateway-admin")
	t.Setenv("GATEWAY_OIDC_REDIRECT_URL", "https://gateway.example.test/admin/v1/auth/callback")
	t.Setenv("GATEWAY_OIDC_SPA_CALLBACK_URL", "https://app.example.test/admin/callback")
	t.Setenv("GATEWAY_REDIS_URL", "http://localhost:6379")
	if _, err := Load(); err == nil {
		t.Fatal("Load() error = nil for invalid Redis URL")
	}
}

func TestValidateRejectsInsecureNonLoopbackOIDCRedirectURL(t *testing.T) {
	cfg := Config{OIDCIssuer: "https://identity.example.test", OIDCAudience: "gateway-admin", OIDCRedirectURL: "http://gateway.example.test/admin/v1/auth/callback", OIDCSPACallbackURL: "https://app.example.test/admin/callback", RedisURL: "redis://localhost:6379"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate() error = nil for non-loopback HTTP OIDC redirect URL")
	}
}

func TestValidateRequiresValidOIDCSPACallbackURL(t *testing.T) {
	base := Config{OIDCIssuer: "https://identity.example.test", OIDCAudience: "gateway-admin", OIDCRedirectURL: "https://gateway.example.test/admin/v1/auth/callback", OIDCSubjectClaim: DefaultOIDCSubjectClaim, OIDCTenantClaim: DefaultOIDCTenantClaim, OIDCRolesClaim: DefaultOIDCRolesClaim, RedisURL: "redis://localhost:6379", Addr: ":8080", ShutdownTimeout: time.Second, MaxRequestBodyBytes: 1, ReadTimeout: time.Second, WriteTimeout: time.Second, IdleTimeout: time.Second, ReadHeaderTimeout: time.Second, MaxHeaderBytes: 1}
	for _, callbackURL := range []string{"", "://invalid", "http://app.example.test/callback", "https://user@app.example.test/callback", "https://app.example.test/callback#fragment"} {
		cfg := base
		cfg.OIDCSPACallbackURL = callbackURL
		if err := cfg.Validate(); err == nil {
			t.Errorf("Validate() error = nil for SPA callback URL %q", callbackURL)
		}
	}
	base.OIDCSPACallbackURL = "http://localhost:3000/admin/callback?from=login"
	if err := base.Validate(); err != nil {
		t.Fatalf("Validate() error for loopback SPA callback URL = %v", err)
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
		{name: "zero read timeout", cfg: Config{Addr: ":8080", ShutdownTimeout: time.Second, MaxRequestBodyBytes: 1}},
		{name: "negative write timeout", cfg: Config{Addr: ":8080", ShutdownTimeout: time.Second, MaxRequestBodyBytes: 1, ReadTimeout: time.Second, WriteTimeout: -time.Second, IdleTimeout: time.Second, ReadHeaderTimeout: time.Second, MaxHeaderBytes: 1}},
		{name: "zero max header bytes", cfg: Config{Addr: ":8080", ShutdownTimeout: time.Second, MaxRequestBodyBytes: 1, ReadTimeout: time.Second, WriteTimeout: time.Second, IdleTimeout: time.Second, ReadHeaderTimeout: time.Second}},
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

func TestLoadRejectsInvalidServerTimeouts(t *testing.T) {
	for _, name := range []string{
		"GATEWAY_READ_TIMEOUT",
		"GATEWAY_WRITE_TIMEOUT",
		"GATEWAY_IDLE_TIMEOUT",
		"GATEWAY_READ_HEADER_TIMEOUT",
		"GATEWAY_UPSTREAM_CONNECT_TIMEOUT",
		"GATEWAY_STREAM_FIRST_BYTE_TIMEOUT",
		"GATEWAY_STREAM_IDLE_TIMEOUT",
		"GATEWAY_STREAM_TOTAL_TIMEOUT",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "not-a-duration")
			if _, err := Load(); err == nil {
				t.Fatal("Load() error = nil")
			}
		})
	}
}

func TestLoadRejectsInvalidMaxHeaderBytes(t *testing.T) {
	t.Setenv("GATEWAY_MAX_HEADER_BYTES", "not-an-integer")
	if _, err := Load(); err == nil {
		t.Fatal("Load() error = nil")
	}
}
