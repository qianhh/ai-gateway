package http

import (
	"context"
	"net"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/qianhh/ai-gateway/internal/config"
)

func TestHealthEndpoints(t *testing.T) {
	s := NewServer(":0")

	tests := []struct {
		path       string
		wantStatus int
	}{
		{path: "/healthz", wantStatus: nethttp.StatusOK},
		{path: "/readyz", wantStatus: nethttp.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			req := httptest.NewRequest(nethttp.MethodGet, tt.path, nil)
			recorder := httptest.NewRecorder()
			s.Engine().ServeHTTP(recorder, req)
			if recorder.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", recorder.Code, tt.wantStatus)
			}
		})
	}

	s.SetReady(false)
	req := httptest.NewRequest(nethttp.MethodGet, "/readyz", nil)
	recorder := httptest.NewRecorder()
	s.Engine().ServeHTTP(recorder, req)
	if recorder.Code != nethttp.StatusServiceUnavailable {
		t.Errorf("readyz status after shutdown = %d, want %d", recorder.Code, nethttp.StatusServiceUnavailable)
	}
}

func TestServerEnforcesConfiguredChatBodyLimit(t *testing.T) {
	s := NewServerWithChatCompletionExecutor(":0", 8, nil)
	req := httptest.NewRequest(nethttp.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m"}`))
	req.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	s.Engine().ServeHTTP(recorder, req)
	if recorder.Code != nethttp.StatusRequestEntityTooLarge {
		t.Fatalf("chat completion status = %d, want %d", recorder.Code, nethttp.StatusRequestEntityTooLarge)
	}
}

func TestServerRecoversFromHandlerPanic(t *testing.T) {
	s := NewServer(":0")
	s.Engine().GET("/panic-secret", func(c *gin.Context) {
		panic("provider-secret")
	})

	req := httptest.NewRequest(nethttp.MethodGet, "/panic-secret", nil)
	recorder := httptest.NewRecorder()
	s.Engine().ServeHTTP(recorder, req)

	if recorder.Code != nethttp.StatusInternalServerError {
		t.Fatalf("panic status = %d, want %d", recorder.Code, nethttp.StatusInternalServerError)
	}
	body := recorder.Body.String()
	if strings.Contains(body, "provider-secret") {
		t.Fatalf("panic response exposed sensitive panic value: %s", body)
	}
	if !strings.Contains(body, `"code":"internal_error"`) {
		t.Fatalf("panic response = %s, want stable internal_error JSON", body)
	}
}

func TestServerAppliesConfiguredHTTPLimits(t *testing.T) {
	cfg := config.Config{
		Addr:                ":9090",
		MaxRequestBodyBytes: 1024,
		ReadTimeout:         11 * time.Second,
		WriteTimeout:        12 * time.Second,
		IdleTimeout:         13 * time.Second,
		ReadHeaderTimeout:   3 * time.Second,
		MaxHeaderBytes:      8192,
	}
	s := NewServerWithConfig(cfg)

	if s.httpServer.Addr != ":9090" {
		t.Errorf("Addr = %q, want %q", s.httpServer.Addr, ":9090")
	}
	if s.httpServer.ReadTimeout != 11*time.Second {
		t.Errorf("ReadTimeout = %v", s.httpServer.ReadTimeout)
	}
	if s.httpServer.WriteTimeout != 12*time.Second {
		t.Errorf("WriteTimeout = %v", s.httpServer.WriteTimeout)
	}
	if s.httpServer.IdleTimeout != 13*time.Second {
		t.Errorf("IdleTimeout = %v", s.httpServer.IdleTimeout)
	}
	if s.httpServer.ReadHeaderTimeout != 3*time.Second {
		t.Errorf("ReadHeaderTimeout = %v", s.httpServer.ReadHeaderTimeout)
	}
	if s.httpServer.MaxHeaderBytes != 8192 {
		t.Errorf("MaxHeaderBytes = %d, want 8192", s.httpServer.MaxHeaderBytes)
	}
}

func TestShutdownDrainsInFlightRequest(t *testing.T) {
	s := NewServer(":0")
	started := make(chan struct{})
	release := make(chan struct{})
	s.Engine().GET("/slow", func(c *gin.Context) {
		close(started)
		<-release
		c.Status(nethttp.StatusOK)
	})

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- s.Serve(listener)
	}()

	requestDone := make(chan error, 1)
	go func() {
		resp, err := nethttp.Get("http://" + listener.Addr().String() + "/slow")
		if err == nil {
			resp.Body.Close()
		}
		requestDone <- err
	}()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("in-flight request did not reach handler")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	shutdownDone := make(chan error, 1)
	go func() {
		shutdownDone <- s.Shutdown(ctx)
	}()

	time.Sleep(50 * time.Millisecond)
	req := httptest.NewRequest(nethttp.MethodGet, "/readyz", nil)
	recorder := httptest.NewRecorder()
	s.Engine().ServeHTTP(recorder, req)
	if recorder.Code != nethttp.StatusServiceUnavailable {
		t.Errorf("readyz status during shutdown = %d, want %d", recorder.Code, nethttp.StatusServiceUnavailable)
	}

	close(release)
	if err := <-shutdownDone; err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}
	if err := <-requestDone; err != nil {
		t.Fatalf("in-flight request error = %v", err)
	}
	if err := <-serveDone; err != nil {
		t.Fatalf("Serve() error = %v", err)
	}
}
