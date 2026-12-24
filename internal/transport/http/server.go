package http

import (
	"context"
	"net"
	nethttp "net/http"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
)

type Server struct {
	httpServer *nethttp.Server
	engine     *gin.Engine
	ready      atomic.Bool
}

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

func (s *Server) Engine() *gin.Engine {
	return s.engine
}

func (s *Server) Serve(listener net.Listener) error {
	err := s.httpServer.Serve(listener)
	if err == nethttp.ErrServerClosed {
		return nil
	}
	return err
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.ready.Store(false)
	return s.httpServer.Shutdown(ctx)
}

func (s *Server) SetReady(ready bool) {
	s.ready.Store(ready)
}

func (s *Server) IsReady() bool {
	return s.ready.Load()
}
