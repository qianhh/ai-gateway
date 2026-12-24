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
)

// Config contains the gateway's HTTP listener and shutdown settings.
type Config struct {
	// Addr is a host:port HTTP listener address.
	Addr string
	// ShutdownTimeout is the maximum duration for draining in-flight requests.
	ShutdownTimeout time.Duration
	// MaxRequestBodyBytes is the maximum accepted HTTP request body size.
	MaxRequestBodyBytes int64
}

// Load reads gateway settings from environment variables and validates the result.
func Load() (Config, error) {
	cfg := Config{
		Addr:                DefaultAddr,
		ShutdownTimeout:     DefaultShutdownTimeout,
		MaxRequestBodyBytes: DefaultMaxRequestBodyBytes,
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
	return nil
}
