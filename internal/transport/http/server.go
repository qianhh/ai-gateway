package http

import (
	"context"
	"net"
	nethttp "net/http"
	"sync/atomic"

	"github.com/gin-gonic/gin"

	"github.com/qianhh/ai-gateway/internal/config"
	"github.com/qianhh/ai-gateway/internal/transport/http/handler"
)

// Server owns the HTTP listener, router, and readiness state.
type Server struct {
	httpServer *nethttp.Server
	engine     *gin.Engine
	ready      atomic.Bool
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
	s := &Server{}
	s.engine = newRouter(s, cfg.MaxRequestBodyBytes, executor)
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
	s.ready.Store(false)
	return s.httpServer.Shutdown(ctx)
}

// SetReady controls whether readiness probes report the server as ready.
func (s *Server) SetReady(ready bool) {
	s.ready.Store(ready)
}

// IsReady reports whether readiness probes should succeed.
func (s *Server) IsReady() bool {
	return s.ready.Load()
}
