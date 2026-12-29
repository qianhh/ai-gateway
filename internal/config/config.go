package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultAddr is the default HTTP listener address.
	DefaultAddr = ":8080"
	// DefaultShutdownTimeout is the default graceful shutdown timeout.
	DefaultShutdownTimeout = 30 * time.Second
	// DefaultMaxRequestBodyBytes is the maximum accepted HTTP request body size.
	DefaultMaxRequestBodyBytes int64 = 1 << 20
	// DefaultReadTimeout is the default maximum duration for reading the entire request.
	DefaultReadTimeout = 30 * time.Second
	// DefaultWriteTimeout is the default maximum duration for writing the response.
	DefaultWriteTimeout = 30 * time.Second
	// DefaultIdleTimeout is the default maximum amount of time to wait for the next request.
	DefaultIdleTimeout = 60 * time.Second
	// DefaultReadHeaderTimeout is the default maximum duration for reading request headers.
	DefaultReadHeaderTimeout = 5 * time.Second
	// DefaultMaxHeaderBytes is the default maximum size of HTTP request headers.
	DefaultMaxHeaderBytes = 1 << 20
	// DefaultUpstreamConnectTimeout is the default maximum duration for starting an upstream stream.
	DefaultUpstreamConnectTimeout = 10 * time.Second
	// DefaultStreamFirstByteTimeout is the default maximum duration to receive the first upstream stream event.
	DefaultStreamFirstByteTimeout = 30 * time.Second
	// DefaultStreamIdleTimeout is the default maximum duration between upstream stream events.
	DefaultStreamIdleTimeout = 30 * time.Second
	// DefaultStreamTotalTimeout is the default maximum duration of one streaming response.
	DefaultStreamTotalTimeout = 5 * time.Minute
	// DefaultMaxStreamResponseBytes is the default maximum downstream SSE response size.
	DefaultMaxStreamResponseBytes int64 = 16 << 20
	// DefaultMaxConcurrentStreams is the default maximum number of concurrent streaming responses.
	DefaultMaxConcurrentStreams = 128
	// DefaultOIDCSubjectClaim names the default OIDC administrator subject claim.
	DefaultOIDCSubjectClaim = "sub"
	// DefaultOIDCTenantClaim names the default OIDC administrator tenant claim.
	DefaultOIDCTenantClaim = "tenant_id"
	// DefaultOIDCRolesClaim names the default OIDC administrator roles claim.
	DefaultOIDCRolesClaim = "roles"
)

// Config contains the gateway's HTTP listener and shutdown settings.
type Config struct {
	// OIDCIssuer is the issuer URL used to verify administrator tokens.
	OIDCIssuer string
	// OIDCAudience is the audience required in administrator tokens.
	OIDCAudience string
	// OIDCRedirectURL is the registered callback URL for administrator sign-in.
	OIDCRedirectURL string
	// OIDCSPACallbackURL is the fixed frontend URL used after administrator sign-in.
	OIDCSPACallbackURL string
	// OIDCSubjectClaim names the claim that identifies the administrator.
	OIDCSubjectClaim string
	// OIDCTenantClaim names the claim that identifies the administrator's tenant.
	OIDCTenantClaim string
	// OIDCRolesClaim names the claim that contains administrator roles.
	OIDCRolesClaim string
	// RedisURL is the connection URL for shared OIDC transaction and session storage.
	RedisURL string
	// Addr is a host:port HTTP listener address.
	Addr string
	// ShutdownTimeout is the maximum duration for draining in-flight requests.
	ShutdownTimeout time.Duration
	// MaxRequestBodyBytes is the maximum accepted HTTP request body size.
	MaxRequestBodyBytes int64
	// ReadTimeout is the maximum duration for reading the entire request.
	ReadTimeout time.Duration
	// WriteTimeout is the maximum duration for writing the response.
	WriteTimeout time.Duration
	// IdleTimeout is the maximum duration to wait for the next request.
	IdleTimeout time.Duration
	// ReadHeaderTimeout is the maximum duration for reading request headers.
	ReadHeaderTimeout time.Duration
	// MaxHeaderBytes is the maximum size of HTTP request headers.
	MaxHeaderBytes int
	// UpstreamConnectTimeout is the maximum duration for starting an upstream stream.
	UpstreamConnectTimeout time.Duration
	// StreamFirstByteTimeout is the maximum duration to receive the first upstream stream event.
	StreamFirstByteTimeout time.Duration
	// StreamIdleTimeout is the maximum duration between upstream stream events.
	StreamIdleTimeout time.Duration
	// StreamTotalTimeout is the maximum duration of one streaming response.
	StreamTotalTimeout time.Duration
	// MaxStreamResponseBytes is the maximum downstream SSE response size.
	MaxStreamResponseBytes int64
	// MaxConcurrentStreams is the maximum number of concurrent streaming responses.
	MaxConcurrentStreams int
}

// Load reads gateway settings from environment variables and validates the result.
func Load() (Config, error) {
	cfg := Config{
		OIDCSubjectClaim:       DefaultOIDCSubjectClaim,
		OIDCTenantClaim:        DefaultOIDCTenantClaim,
		OIDCRolesClaim:         DefaultOIDCRolesClaim,
		Addr:                   DefaultAddr,
		ShutdownTimeout:        DefaultShutdownTimeout,
		MaxRequestBodyBytes:    DefaultMaxRequestBodyBytes,
		ReadTimeout:            DefaultReadTimeout,
		WriteTimeout:           DefaultWriteTimeout,
		IdleTimeout:            DefaultIdleTimeout,
		ReadHeaderTimeout:      DefaultReadHeaderTimeout,
		MaxHeaderBytes:         DefaultMaxHeaderBytes,
		UpstreamConnectTimeout: DefaultUpstreamConnectTimeout,
		StreamFirstByteTimeout: DefaultStreamFirstByteTimeout,
		StreamIdleTimeout:      DefaultStreamIdleTimeout,
		StreamTotalTimeout:     DefaultStreamTotalTimeout,
		MaxStreamResponseBytes: DefaultMaxStreamResponseBytes,
		MaxConcurrentStreams:   DefaultMaxConcurrentStreams,
	}
	for name, target := range map[string]*string{
		"GATEWAY_OIDC_ISSUER":           &cfg.OIDCIssuer,
		"GATEWAY_OIDC_AUDIENCE":         &cfg.OIDCAudience,
		"GATEWAY_OIDC_REDIRECT_URL":     &cfg.OIDCRedirectURL,
		"GATEWAY_OIDC_SPA_CALLBACK_URL": &cfg.OIDCSPACallbackURL,
		"GATEWAY_OIDC_SUBJECT_CLAIM":    &cfg.OIDCSubjectClaim,
		"GATEWAY_OIDC_TENANT_CLAIM":     &cfg.OIDCTenantClaim,
		"GATEWAY_OIDC_ROLES_CLAIM":      &cfg.OIDCRolesClaim,
	} {
		if value := os.Getenv(name); value != "" {
			*target = value
		}
	}
	if value := os.Getenv("GATEWAY_REDIS_URL"); value != "" {
		cfg.RedisURL = value
	}

	if value := os.Getenv("GATEWAY_ADDR"); value != "" {
		cfg.Addr = value
	}
	if value := os.Getenv("GATEWAY_SHUTDOWN_TIMEOUT"); value != "" {
		timeout, err := time.ParseDuration(value)
		if err != nil {
			return Config{}, fmt.Errorf("GATEWAY_SHUTDOWN_TIMEOUT must be a duration: %w", err)
		}
		cfg.ShutdownTimeout = timeout
	}
	if value := os.Getenv("GATEWAY_MAX_REQUEST_BODY_BYTES"); value != "" {
		maxBytes, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return Config{}, fmt.Errorf("GATEWAY_MAX_REQUEST_BODY_BYTES must be a positive integer: %w", err)
		}
		cfg.MaxRequestBodyBytes = maxBytes
	}
	for name, target := range map[string]*time.Duration{
		"GATEWAY_READ_TIMEOUT":              &cfg.ReadTimeout,
		"GATEWAY_WRITE_TIMEOUT":             &cfg.WriteTimeout,
		"GATEWAY_IDLE_TIMEOUT":              &cfg.IdleTimeout,
		"GATEWAY_READ_HEADER_TIMEOUT":       &cfg.ReadHeaderTimeout,
		"GATEWAY_UPSTREAM_CONNECT_TIMEOUT":  &cfg.UpstreamConnectTimeout,
		"GATEWAY_STREAM_FIRST_BYTE_TIMEOUT": &cfg.StreamFirstByteTimeout,
		"GATEWAY_STREAM_IDLE_TIMEOUT":       &cfg.StreamIdleTimeout,
		"GATEWAY_STREAM_TOTAL_TIMEOUT":      &cfg.StreamTotalTimeout,
	} {
		if value := os.Getenv(name); value != "" {
			timeout, err := time.ParseDuration(value)
			if err != nil {
				return Config{}, fmt.Errorf("%s must be a duration: %w", name, err)
			}
			if timeout <= 0 {
				return Config{}, fmt.Errorf("%s must be greater than zero", name)
			}
			*target = timeout
		}
	}
	if value := os.Getenv("GATEWAY_MAX_HEADER_BYTES"); value != "" {
		maxBytes, err := strconv.Atoi(value)
		if err != nil {
			return Config{}, fmt.Errorf("GATEWAY_MAX_HEADER_BYTES must be a positive integer: %w", err)
		}
		cfg.MaxHeaderBytes = maxBytes
	}
	if value := os.Getenv("GATEWAY_MAX_STREAM_RESPONSE_BYTES"); value != "" {
		maxBytes, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return Config{}, fmt.Errorf("GATEWAY_MAX_STREAM_RESPONSE_BYTES must be a positive integer: %w", err)
		}
		if maxBytes <= 0 {
			return Config{}, fmt.Errorf("GATEWAY_MAX_STREAM_RESPONSE_BYTES must be a positive integer")
		}
		cfg.MaxStreamResponseBytes = maxBytes
	}
	if value := os.Getenv("GATEWAY_MAX_CONCURRENT_STREAMS"); value != "" {
		maxStreams, err := strconv.Atoi(value)
		if err != nil {
			return Config{}, fmt.Errorf("GATEWAY_MAX_CONCURRENT_STREAMS must be a positive integer: %w", err)
		}
		if maxStreams <= 0 {
			return Config{}, fmt.Errorf("GATEWAY_MAX_CONCURRENT_STREAMS must be a positive integer")
		}
		cfg.MaxConcurrentStreams = maxStreams
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate checks that the listener address and configured timeout and resource limits are usable.
func (c Config) Validate() error {
	if (c.OIDCIssuer == "") != (c.OIDCAudience == "") {
		return fmt.Errorf("GATEWAY_OIDC_ISSUER and GATEWAY_OIDC_AUDIENCE must be configured together")
	}
	if c.OIDCIssuer != "" {
		redisURL, err := url.Parse(c.RedisURL)
		if strings.TrimSpace(c.RedisURL) == "" || err != nil || redisURL.Host == "" || (redisURL.Scheme != "redis" && redisURL.Scheme != "rediss") {
			return fmt.Errorf("GATEWAY_REDIS_URL must be a valid redis:// or rediss:// URL when OIDC is enabled")
		}
		if strings.TrimSpace(c.OIDCRedirectURL) == "" {
			return fmt.Errorf("GATEWAY_OIDC_REDIRECT_URL is required when OIDC is enabled")
		}
		if strings.TrimSpace(c.OIDCSPACallbackURL) == "" {
			return fmt.Errorf("GATEWAY_OIDC_SPA_CALLBACK_URL is required when OIDC is enabled")
		}
		spaURL, err := url.Parse(c.OIDCSPACallbackURL)
		if err != nil || spaURL.Host == "" || spaURL.Hostname() == "" || spaURL.User != nil || spaURL.Fragment != "" || (spaURL.Scheme != "https" && !(spaURL.Scheme == "http" && isLoopbackHost(spaURL.Hostname()))) {
			return fmt.Errorf("GATEWAY_OIDC_SPA_CALLBACK_URL must use HTTPS, except for loopback HTTP development URLs")
		}
		redirectURL, err := url.Parse(c.OIDCRedirectURL)
		if err != nil || redirectURL.Host == "" || (redirectURL.Scheme != "https" && !(redirectURL.Scheme == "http" && isLoopbackHost(redirectURL.Hostname()))) {
			return fmt.Errorf("GATEWAY_OIDC_REDIRECT_URL must use HTTPS, except for loopback HTTP development URLs")
		}
		if c.OIDCSubjectClaim == "" || c.OIDCTenantClaim == "" || c.OIDCRolesClaim == "" {
			return fmt.Errorf("OIDC subject, tenant, and roles claim names must not be empty")
		}
	}
	_, port, err := net.SplitHostPort(c.Addr)
	if err != nil {
		return fmt.Errorf("GATEWAY_ADDR must be a host:port address: %w", err)
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return fmt.Errorf("GATEWAY_ADDR must contain a port between 1 and 65535")
	}
	if c.ShutdownTimeout <= 0 {
		return fmt.Errorf("GATEWAY_SHUTDOWN_TIMEOUT must be greater than zero")
	}
	if c.MaxRequestBodyBytes <= 0 {
		return fmt.Errorf("GATEWAY_MAX_REQUEST_BODY_BYTES must be greater than zero")
	}
	if c.ReadTimeout <= 0 {
		return fmt.Errorf("GATEWAY_READ_TIMEOUT must be greater than zero")
	}
	if c.WriteTimeout <= 0 {
		return fmt.Errorf("GATEWAY_WRITE_TIMEOUT must be greater than zero")
	}
	if c.IdleTimeout <= 0 {
		return fmt.Errorf("GATEWAY_IDLE_TIMEOUT must be greater than zero")
	}
	if c.ReadHeaderTimeout <= 0 {
		return fmt.Errorf("GATEWAY_READ_HEADER_TIMEOUT must be greater than zero")
	}
	if c.MaxHeaderBytes <= 0 {
		return fmt.Errorf("GATEWAY_MAX_HEADER_BYTES must be greater than zero")
	}
	if c.UpstreamConnectTimeout < 0 {
		return fmt.Errorf("GATEWAY_UPSTREAM_CONNECT_TIMEOUT must be greater than zero")
	}
	if c.StreamFirstByteTimeout < 0 {
		return fmt.Errorf("GATEWAY_STREAM_FIRST_BYTE_TIMEOUT must be greater than zero")
	}
	if c.StreamIdleTimeout < 0 {
		return fmt.Errorf("GATEWAY_STREAM_IDLE_TIMEOUT must be greater than zero")
	}
	if c.StreamTotalTimeout < 0 {
		return fmt.Errorf("GATEWAY_STREAM_TOTAL_TIMEOUT must be greater than zero")
	}
	if c.MaxStreamResponseBytes < 0 {
		return fmt.Errorf("GATEWAY_MAX_STREAM_RESPONSE_BYTES must be greater than zero")
	}
	if c.MaxConcurrentStreams < 0 {
		return fmt.Errorf("GATEWAY_MAX_CONCURRENT_STREAMS must be greater than zero")
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
