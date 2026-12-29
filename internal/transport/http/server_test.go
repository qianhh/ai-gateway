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

	"github.com/qianhh/ai-gateway/internal/chat"
	"github.com/qianhh/ai-gateway/internal/config"
)

type serverTestAuthenticator struct{}

func (serverTestAuthenticator) Authenticate(context.Context, string) (chat.Principal, error) {
	return chat.Principal{TenantID: "tenant-a", KeyID: "key-a", ModelScopes: []string{"gpt-a"}}, nil
}

type serverTestModelLister struct{}

func (serverTestModelLister) List(context.Context, chat.Principal) (chat.ModelList, error) {
	return chat.ModelList{
		Object: "list",
		Data: []chat.Model{{
			ID: "gpt-a", Object: "model", Created: 1700000000, OwnedBy: "tenant-a",
		}},
	}, nil
}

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

func TestAdminCORSAllowsOnlyConfiguredSPAOrigin(t *testing.T) {
	cfg := config.Config{Addr: ":8080", OIDCSPACallbackURL: "https://app.example.test:443/admin/callback"}
	server := NewServerWithConfig(cfg)

	allowed := httptest.NewRecorder()
	allowedRequest := httptest.NewRequest(nethttp.MethodOptions, "/admin/v1/auth/session", nil)
	allowedRequest.Header.Set("Origin", "https://app.example.test")
	allowedRequest.Header.Set("Access-Control-Request-Method", "GET")
	allowedRequest.Header.Set("Access-Control-Request-Headers", "content-type, authorization")
	server.Engine().ServeHTTP(allowed, allowedRequest)
	if allowed.Code != nethttp.StatusNoContent || allowed.Header().Get("Access-Control-Allow-Origin") != "https://app.example.test" || allowed.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("allowed preflight = %d, headers %v", allowed.Code, allowed.Header())
	}

	denied := httptest.NewRecorder()
	deniedRequest := httptest.NewRequest(nethttp.MethodOptions, "/admin/v1/auth/session", nil)
	deniedRequest.Header.Set("Origin", "https://evil.example.test")
	deniedRequest.Header.Set("Access-Control-Request-Method", "GET")
	server.Engine().ServeHTTP(denied, deniedRequest)
	if denied.Code != nethttp.StatusForbidden || denied.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unapproved preflight = %d, headers %v", denied.Code, denied.Header())
	}

	disallowedHeader := httptest.NewRecorder()
	disallowedRequest := httptest.NewRequest(nethttp.MethodOptions, "/admin/v1/auth/session", nil)
	disallowedRequest.Header.Set("Origin", "https://app.example.test")
	disallowedRequest.Header.Set("Access-Control-Request-Method", "GET")
	disallowedRequest.Header.Set("Access-Control-Request-Headers", "x-unapproved")
	server.Engine().ServeHTTP(disallowedHeader, disallowedRequest)
	if disallowedHeader.Code != nethttp.StatusForbidden {
		t.Fatalf("unapproved header preflight = %d, headers %v", disallowedHeader.Code, disallowedHeader.Header())
	}

	disallowedMethod := httptest.NewRecorder()
	disallowedMethodRequest := httptest.NewRequest(nethttp.MethodOptions, "/admin/v1/auth/session", nil)
	disallowedMethodRequest.Header.Set("Origin", "https://app.example.test")
	disallowedMethodRequest.Header.Set("Access-Control-Request-Method", "PUT")
	server.Engine().ServeHTTP(disallowedMethod, disallowedMethodRequest)
	if disallowedMethod.Code != nethttp.StatusForbidden {
		t.Fatalf("unapproved method preflight = %d, headers %v", disallowedMethod.Code, disallowedMethod.Header())
	}

	session := httptest.NewRecorder()
	sessionRequest := httptest.NewRequest(nethttp.MethodGet, "/admin/v1/auth/session", nil)
	sessionRequest.Header.Set("Origin", "https://app.example.test")
	server.Engine().ServeHTTP(session, sessionRequest)
	if session.Code != nethttp.StatusUnauthorized || session.Header().Get("Access-Control-Allow-Origin") != "https://app.example.test" {
		t.Fatalf("session endpoint = %d, headers %v", session.Code, session.Header())
	}
}

func TestServerRoutesTenantScopedModelsEndpoint(t *testing.T) {
	s := NewServerWithServices(config.Config{
		Addr:                ":0",
		MaxRequestBodyBytes: config.DefaultMaxRequestBodyBytes,
		ReadTimeout:         config.DefaultReadTimeout,
		WriteTimeout:        config.DefaultWriteTimeout,
		IdleTimeout:         config.DefaultIdleTimeout,
		ReadHeaderTimeout:   config.DefaultReadHeaderTimeout,
		MaxHeaderBytes:      config.DefaultMaxHeaderBytes,
	}, nil, serverTestAuthenticator{}, serverTestModelLister{})

	request := httptest.NewRequest(nethttp.MethodGet, "/v1/models", nil)
	request.Header.Set("Authorization", "Bearer test-secret")
	recorder := httptest.NewRecorder()
	s.Engine().ServeHTTP(recorder, request)

	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("models status = %d, want %d", recorder.Code, nethttp.StatusOK)
	}
	body := recorder.Body.String()
	if !strings.Contains(body, `"object":"list"`) || !strings.Contains(body, `"id":"gpt-a"`) {
		t.Fatalf("models body = %s", body)
	}
}

func TestDependencyReadiness(t *testing.T) {
	s := NewServer(":0")
	if err := s.RegisterDependency("provider"); err != nil {
		t.Fatalf("RegisterDependency() error = %v", err)
	}

	request := func(path string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		s.Engine().ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, path, nil))
		return recorder
	}

	ready := request("/readyz")
	if ready.Code != nethttp.StatusServiceUnavailable {
		t.Fatalf("readyz status with unavailable dependency = %d, want %d", ready.Code, nethttp.StatusServiceUnavailable)
	}
	if strings.Contains(ready.Body.String(), "provider") {
		t.Fatalf("readyz response exposed dependency name: %s", ready.Body.String())
	}
	if live := request("/healthz"); live.Code != nethttp.StatusOK {
		t.Fatalf("healthz status with unavailable dependency = %d, want %d", live.Code, nethttp.StatusOK)
	}

	if err := s.SetDependencyReady("provider", true); err != nil {
		t.Fatalf("SetDependencyReady(true) error = %v", err)
	}
	if ready := request("/readyz"); ready.Code != nethttp.StatusOK {
		t.Fatalf("readyz status after dependency recovery = %d, want %d", ready.Code, nethttp.StatusOK)
	}

	if err := s.SetDependencyReady("provider", false); err != nil {
		t.Fatalf("SetDependencyReady(false) error = %v", err)
	}
	if ready := request("/readyz"); ready.Code != nethttp.StatusServiceUnavailable {
		t.Fatalf("readyz status after dependency failure = %d, want %d", ready.Code, nethttp.StatusServiceUnavailable)
	}
}

func TestDependencyReadinessRejectsInvalidRegistrationAndUpdates(t *testing.T) {
	s := NewServer(":0")
	if err := s.RegisterDependency(" "); err == nil {
		t.Fatal("RegisterDependency() accepted an empty name")
	}
	if err := s.SetDependencyReady("provider", true); err == nil {
		t.Fatal("SetDependencyReady() accepted an unregistered dependency")
	}
	if err := s.RegisterDependency("provider"); err != nil {
		t.Fatalf("RegisterDependency() error = %v", err)
	}
	if err := s.RegisterDependency("provider"); err == nil {
		t.Fatal("RegisterDependency() accepted a duplicate name")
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
	liveness := httptest.NewRecorder()
	s.Engine().ServeHTTP(liveness, httptest.NewRequest(nethttp.MethodGet, "/healthz", nil))
	if liveness.Code != nethttp.StatusOK {
		t.Errorf("healthz status during shutdown = %d, want %d", liveness.Code, nethttp.StatusOK)
	}
	s.SetReady(true)
	recorder = httptest.NewRecorder()
	s.Engine().ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/readyz", nil))
	if recorder.Code != nethttp.StatusServiceUnavailable {
		t.Errorf("readyz status after resetting manual readiness during shutdown = %d, want %d", recorder.Code, nethttp.StatusServiceUnavailable)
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
