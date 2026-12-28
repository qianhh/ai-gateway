package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/qianhh/ai-gateway/internal/auth"
	"github.com/qianhh/ai-gateway/internal/authz"
	"github.com/qianhh/ai-gateway/internal/chat"
)

type adminAuthenticatorStub struct {
	principal authz.AdminPrincipal
	err       error
}

func (a adminAuthenticatorStub) AuthenticateAdmin(context.Context, string) (authz.AdminPrincipal, error) {
	return a.principal, a.err
}

type adminKeyManagerStub struct {
	issuedTenant string
	keyID        string
	overlap      time.Duration
	issueCalls   int
	getCalls     int
	rotateCalls  int
	revokeCalls  int
	err          error
}

func (m *adminKeyManagerStub) Issue(_ context.Context, admin authz.AdminPrincipal, _ []chat.Role, _ []string, _ time.Time) (string, auth.KeyMetadata, error) {
	m.issueCalls++
	m.issuedTenant = admin.TenantID
	if m.err != nil {
		return "", auth.KeyMetadata{}, m.err
	}
	return "one-time-secret", auth.KeyMetadata{ID: "key-a", TenantID: admin.TenantID}, nil
}

func (m *adminKeyManagerStub) Get(_ context.Context, _ authz.AdminPrincipal, keyID string) (auth.KeyMetadata, error) {
	m.getCalls++
	m.keyID = keyID
	if m.err != nil {
		return auth.KeyMetadata{}, m.err
	}
	return auth.KeyMetadata{ID: keyID}, nil
}

func (m *adminKeyManagerStub) Rotate(_ context.Context, _ authz.AdminPrincipal, keyID string, overlap time.Duration) (string, auth.KeyMetadata, error) {
	m.rotateCalls++
	m.keyID = keyID
	m.overlap = overlap
	if m.err != nil {
		return "", auth.KeyMetadata{}, m.err
	}
	return "replacement-secret", auth.KeyMetadata{}, nil
}

func (m *adminKeyManagerStub) Revoke(_ context.Context, _ authz.AdminPrincipal, keyID string) error {
	m.revokeCalls++
	m.keyID = keyID
	return m.err
}

func TestAdminKeyHandlersRequireIndependentAuthentication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/admin/v1/keys", AdminCreateKey(nil, &adminKeyManagerStub{}))
	router.POST("/admin/v1/keys/configured", AdminCreateKey(adminAuthenticatorStub{}, &adminKeyManagerStub{}))
	tests := []struct {
		name          string
		path          string
		authorization string
		wantStatus    int
		wantCode      string
	}{
		{name: "missing credentials", path: "/admin/v1/keys", wantStatus: http.StatusUnauthorized, wantCode: string(ErrorMissingAdminCredentials)},
		{name: "not configured", path: "/admin/v1/keys", authorization: "Bearer admin-token", wantStatus: http.StatusServiceUnavailable, wantCode: string(ErrorDependencyUnavailable)},
		{name: "invalid principal", path: "/admin/v1/keys/configured", authorization: "Bearer data-plane-token", wantStatus: http.StatusUnauthorized, wantCode: string(ErrorInvalidAdminCredentials)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, tt.path, strings.NewReader(`{}`))
			if tt.authorization != "" {
				request.Header.Set("Authorization", tt.authorization)
			}
			router.ServeHTTP(recorder, request)
			if recorder.Code != tt.wantStatus || !strings.Contains(recorder.Body.String(), tt.wantCode) {
				t.Fatalf("response = %d %s, want status %d and code %s", recorder.Code, recorder.Body.String(), tt.wantStatus, tt.wantCode)
			}
		})
	}
}

func TestAdminKeysCreateUsesAuthenticatedTenantAndReturnsSecretOnce(t *testing.T) {
	gin.SetMode(gin.TestMode)
	manager := &adminKeyManagerStub{}
	admin := authz.AdminPrincipal{Subject: "operator", TenantID: "tenant-a", Roles: []chat.Role{chat.RoleKeyManager}}
	router := gin.New()
	router.POST("/admin/v1/keys", AdminCreateKey(adminAuthenticatorStub{principal: admin}, manager))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/admin/v1/keys", strings.NewReader(`{"roles":["model_operator"],"model_scopes":["model-a"]}`))
	request.Header.Set("Authorization", "Bearer admin-token")
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusCreated || !strings.Contains(recorder.Body.String(), `"key":"one-time-secret"`) {
		t.Fatalf("response = %d %s", recorder.Code, recorder.Body.String())
	}
	if manager.issuedTenant != "tenant-a" {
		t.Fatalf("issued tenant = %q, want authenticated tenant", manager.issuedTenant)
	}
}

func TestAdminKeyEndpointHandlersReturnTheirOwnResults(t *testing.T) {
	gin.SetMode(gin.TestMode)
	admin := authz.AdminPrincipal{Subject: "operator", TenantID: "tenant-a", Roles: []chat.Role{chat.RoleKeyManager}}
	authenticator := adminAuthenticatorStub{principal: admin}
	manager := &adminKeyManagerStub{}
	router := gin.New()
	router.GET("/admin/v1/keys/:key_id", AdminGetKey(authenticator, manager))
	router.POST("/admin/v1/keys/:key_id/rotate", AdminRotateKey(authenticator, manager))
	router.DELETE("/admin/v1/keys/:key_id", AdminRevokeKey(authenticator, manager))

	get := performAdminKeyRequest(router, http.MethodGet, "/admin/v1/keys/key-a", "")
	if get.Code != http.StatusOK || !strings.Contains(get.Body.String(), `"id":"key-a"`) || manager.getCalls != 1 {
		t.Fatalf("GET response = %d %s, manager calls = %d", get.Code, get.Body.String(), manager.getCalls)
	}
	rotate := performAdminKeyRequest(router, http.MethodPost, "/admin/v1/keys/key-a/rotate", `{"overlap_seconds":12}`)
	if rotate.Code != http.StatusOK || !strings.Contains(rotate.Body.String(), `"key":"replacement-secret"`) || manager.rotateCalls != 1 || manager.overlap != 12*time.Second {
		t.Fatalf("rotate response = %d %s, calls = %d, overlap = %s", rotate.Code, rotate.Body.String(), manager.rotateCalls, manager.overlap)
	}
	revoke := performAdminKeyRequest(router, http.MethodDelete, "/admin/v1/keys/key-a", "")
	if revoke.Code != http.StatusNoContent || manager.revokeCalls != 1 {
		t.Fatalf("revoke response = %d, manager calls = %d", revoke.Code, manager.revokeCalls)
	}
}

func TestAdminKeyEndpointHandlersMapManagerErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	admin := authz.AdminPrincipal{Subject: "operator", TenantID: "tenant-a", Roles: []chat.Role{chat.RoleKeyManager}}
	manager := &adminKeyManagerStub{err: authz.ErrPermissionDenied}
	router := gin.New()
	router.POST("/admin/v1/keys", AdminCreateKey(adminAuthenticatorStub{principal: admin}, manager))
	router.GET("/admin/v1/keys/:key_id", AdminGetKey(adminAuthenticatorStub{principal: admin}, manager))
	router.POST("/admin/v1/keys/:key_id/rotate", AdminRotateKey(adminAuthenticatorStub{principal: admin}, manager))
	router.DELETE("/admin/v1/keys/:key_id", AdminRevokeKey(adminAuthenticatorStub{principal: admin}, manager))
	tests := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/admin/v1/keys", `{}`},
		{http.MethodGet, "/admin/v1/keys/key-a", ""},
		{http.MethodPost, "/admin/v1/keys/key-a/rotate", `{}`},
		{http.MethodDelete, "/admin/v1/keys/key-a", ""},
	}
	for _, tt := range tests {
		recorder := performAdminKeyRequest(router, tt.method, tt.path, tt.body)
		if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), string(ErrorPermissionDenied)) {
			t.Errorf("%s %s response = %d %s, want permission denied", tt.method, tt.path, recorder.Code, recorder.Body.String())
		}
	}
	manager.err = errors.New("unavailable")
	recorder := performAdminKeyRequest(router, http.MethodGet, "/admin/v1/keys/key-a", "")
	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), string(ErrorInvalidParameter)) {
		t.Fatalf("unknown manager error response = %d %s", recorder.Code, recorder.Body.String())
	}
}

func performAdminKeyRequest(router http.Handler, method, path, body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer admin-token")
	if method == http.MethodPost {
		request.Header.Set("Content-Type", "application/json")
	}
	router.ServeHTTP(recorder, request)
	return recorder
}
