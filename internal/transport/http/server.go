package http

import (
	"context"
	"net"
	nethttp "net/http"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
)

// Server owns the HTTP listener, router, and readiness state.
type Server struct {
	httpServer *nethttp.Server
	engine     *gin.Engine
	ready      atomic.Bool
}

// NewServer creates a server that begins in the ready state.
func NewServer(addr string) *Server {
	s := &Server{}
	s.engine = NewRouter(s)
	s.httpServer = &nethttp.Server{
		Addr:              addr,
		Handler:           s.engine,
		ReadHeaderTimeout: 5 * time.Second,
	}
	s.ready.Store(true)
	return s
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
