package http

import (
	"context"
	"fmt"
	"net"
	nethttp "net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/qianhh/ai-gateway/internal/config"
	"github.com/qianhh/ai-gateway/internal/transport/http/handler"
)

// Server owns the HTTP listener, router, and readiness state.
type Server struct {
	httpServer   *nethttp.Server
	engine       *gin.Engine
	ready        atomic.Bool
	shuttingDown atomic.Bool
	dependencyMu sync.RWMutex
	dependencies map[string]bool
}

// NewServer creates a server that begins in the ready state.
func NewServer(addr string) *Server {
	return NewServerWithChatCompletionExecutor(addr, config.DefaultMaxRequestBodyBytes, nil)
}

// NewServerWithConfig creates a server using the complete gateway HTTP configuration.
func NewServerWithConfig(cfg config.Config, executors ...handler.ChatCompletionExecutor) *Server {
	var executor handler.ChatCompletionExecutor
	if len(executors) > 0 {
		executor = executors[0]
	}
	return newServerWithModels(cfg, executor, nil, nil, nil, nil)
}

// NewServerWithServices creates a server with chat, API-key authentication, and model-list services.
func NewServerWithServices(cfg config.Config, executor handler.ChatCompletionExecutor, authenticator handler.APIKeyAuthenticator, lister handler.ModelLister) *Server {
	return newServerWithModels(cfg, executor, authenticator, lister, nil, nil)
}

// NewServerWithAdminServices creates a server with data-plane and independently authenticated key management services.
func NewServerWithAdminServices(cfg config.Config, executor handler.ChatCompletionExecutor, authenticator handler.APIKeyAuthenticator, lister handler.ModelLister, adminAuthenticator handler.AdminAuthenticator, keyManager handler.AdminKeyManager) *Server {
	return newServerWithModels(cfg, executor, authenticator, lister, adminAuthenticator, keyManager)
}

func newServerWithModels(cfg config.Config, executor handler.ChatCompletionExecutor, authenticator handler.APIKeyAuthenticator, lister handler.ModelLister, adminAuthenticator handler.AdminAuthenticator, keyManager handler.AdminKeyManager) *Server {
	s := &Server{}
	upstreamConnectTimeout := cfg.UpstreamConnectTimeout
	if upstreamConnectTimeout == 0 {
		upstreamConnectTimeout = config.DefaultUpstreamConnectTimeout
	}
	streamFirstByteTimeout := cfg.StreamFirstByteTimeout
	if streamFirstByteTimeout == 0 {
		streamFirstByteTimeout = config.DefaultStreamFirstByteTimeout
	}
	streamIdleTimeout := cfg.StreamIdleTimeout
	if streamIdleTimeout == 0 {
		streamIdleTimeout = config.DefaultStreamIdleTimeout
	}
	streamTotalTimeout := cfg.StreamTotalTimeout
	if streamTotalTimeout == 0 {
		streamTotalTimeout = config.DefaultStreamTotalTimeout
	}
	maxStreamResponseBytes := cfg.MaxStreamResponseBytes
	if maxStreamResponseBytes == 0 {
		maxStreamResponseBytes = config.DefaultMaxStreamResponseBytes
	}
	maxConcurrentStreams := cfg.MaxConcurrentStreams
	if maxConcurrentStreams == 0 {
		maxConcurrentStreams = config.DefaultMaxConcurrentStreams
	}
	s.engine = newRouterWithStreamLimits(s, cfg.MaxRequestBodyBytes, executor, authenticator, lister, adminAuthenticator, keyManager, cfg.OIDCSPACallbackURL, handler.StreamLimits{
		UpstreamConnectTimeout: upstreamConnectTimeout,
		FirstByteTimeout:       streamFirstByteTimeout,
		IdleTimeout:            streamIdleTimeout,
		TotalTimeout:           streamTotalTimeout,
		MaxResponseBytes:       maxStreamResponseBytes,
		MaxConcurrentStreams:   maxConcurrentStreams,
		HeartbeatInterval:      15 * time.Second,
	})
	s.httpServer = &nethttp.Server{
		Addr:              cfg.Addr,
		Handler:           s.engine,
		ReadTimeout:       cfg.ReadTimeout,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		MaxHeaderBytes:    cfg.MaxHeaderBytes,
	}
	s.ready.Store(true)
	return s
}

// NewServerWithChatCompletionExecutor creates a server with a configured request limit and executor.
func NewServerWithChatCompletionExecutor(addr string, maxRequestBodyBytes int64, executor handler.ChatCompletionExecutor) *Server {
	cfg := config.Config{
		Addr:                addr,
		ReadTimeout:         config.DefaultReadTimeout,
		WriteTimeout:        config.DefaultWriteTimeout,
		IdleTimeout:         config.DefaultIdleTimeout,
		ReadHeaderTimeout:   config.DefaultReadHeaderTimeout,
		MaxHeaderBytes:      config.DefaultMaxHeaderBytes,
		MaxRequestBodyBytes: maxRequestBodyBytes,
	}
	return NewServerWithConfig(cfg, executor)
}

// Engine returns the underlying Gin engine for tests and direct serving.
func (s *Server) Engine() *gin.Engine {
	return s.engine
}

// Serve accepts connections from listener until the HTTP server is shut down.
func (s *Server) Serve(listener net.Listener) error {
	err := s.httpServer.Serve(listener)
	if err == nethttp.ErrServerClosed {
		return nil
	}
	return err
}

// Shutdown stops readiness and gracefully drains in-flight requests.
func (s *Server) Shutdown(ctx context.Context) error {
	s.shuttingDown.Store(true)
	s.ready.Store(false)
	return s.httpServer.Shutdown(ctx)
}

// SetReady controls whether readiness probes report the server as ready.
func (s *Server) SetReady(ready bool) {
	s.ready.Store(ready)
}

// RegisterDependency adds a dependency that must become ready before the server is ready.
func (s *Server) RegisterDependency(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("dependency name cannot be empty")
	}

	s.dependencyMu.Lock()
	defer s.dependencyMu.Unlock()
	if _, exists := s.dependencies[name]; exists {
		return fmt.Errorf("dependency %q is already registered", name)
	}
	if s.dependencies == nil {
		s.dependencies = make(map[string]bool)
	}
	s.dependencies[name] = false
	return nil
}

// SetDependencyReady updates the readiness of a registered dependency.
func (s *Server) SetDependencyReady(name string, ready bool) error {
	s.dependencyMu.Lock()
	defer s.dependencyMu.Unlock()
	if _, exists := s.dependencies[name]; !exists {
		return fmt.Errorf("dependency %q is not registered", name)
	}
	s.dependencies[name] = ready
	return nil
}

// IsReady reports whether readiness probes should succeed.
func (s *Server) IsReady() bool {
	if !s.ready.Load() || s.shuttingDown.Load() {
		return false
	}

	s.dependencyMu.RLock()
	defer s.dependencyMu.RUnlock()
	for _, ready := range s.dependencies {
		if !ready {
			return false
		}
	}
	return true
}
