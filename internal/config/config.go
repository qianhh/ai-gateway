package config

import (
	"fmt"
	"net"
	"os"
	"strconv"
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
)

// Config contains the gateway's HTTP listener and shutdown settings.
type Config struct {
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
}

// Load reads gateway settings from environment variables and validates the result.
func Load() (Config, error) {
	cfg := Config{
		Addr:                DefaultAddr,
		ShutdownTimeout:     DefaultShutdownTimeout,
		MaxRequestBodyBytes: DefaultMaxRequestBodyBytes,
		ReadTimeout:         DefaultReadTimeout,
		WriteTimeout:        DefaultWriteTimeout,
		IdleTimeout:         DefaultIdleTimeout,
		ReadHeaderTimeout:   DefaultReadHeaderTimeout,
		MaxHeaderBytes:      DefaultMaxHeaderBytes,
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
		"GATEWAY_READ_TIMEOUT":        &cfg.ReadTimeout,
		"GATEWAY_WRITE_TIMEOUT":       &cfg.WriteTimeout,
		"GATEWAY_IDLE_TIMEOUT":        &cfg.IdleTimeout,
		"GATEWAY_READ_HEADER_TIMEOUT": &cfg.ReadHeaderTimeout,
	} {
		if value := os.Getenv(name); value != "" {
			timeout, err := time.ParseDuration(value)
			if err != nil {
				return Config{}, fmt.Errorf("%s must be a duration: %w", name, err)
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

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate checks that the listener address and shutdown timeout are usable.
func (c Config) Validate() error {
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
	return nil
}
