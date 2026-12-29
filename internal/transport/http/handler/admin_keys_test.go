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

type adminOIDCLoginStub struct {
	url              string
	state            string
	token            string
	err              error
	revokedSessionID *string
}

func (s adminOIDCLoginStub) BeginLogin(context.Context) (string, string, error) {
	return s.url, s.state, s.err
}

func (s adminOIDCLoginStub) CompleteLogin(context.Context, string, string) (string, error) {
	return s.token, s.err
}

func (s adminOIDCLoginStub) LogoutSession(_ context.Context, sessionID string) error {
	if s.revokedSessionID != nil {
		*s.revokedSessionID = sessionID
	}
	return s.err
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

func TestAdminOIDCCallbackSetsSecureSessionCookie(t *testing.T) {
	gin.SetMode(gin.TestMode)
	login := adminOIDCLoginStub{url: "https://identity.example.test/authorize?response_type=code&code_challenge_method=S256", state: "state-a", token: "opaque-session-id"}
	router := gin.New()
	router.GET("/admin/v1/auth/login", AdminOIDCLogin(login))
	router.GET("/admin/v1/auth/callback", AdminOIDCCallback(login))

	loginResponse := httptest.NewRecorder()
	router.ServeHTTP(loginResponse, httptest.NewRequest(http.MethodGet, "/admin/v1/auth/login", nil))
	if loginResponse.Code != http.StatusFound || loginResponse.Header().Get("Location") != login.url || loginResponse.Header().Get("Set-Cookie") != "" {
		t.Fatalf("login response = %d, headers %v", loginResponse.Code, loginResponse.Header())
	}

	callbackResponse := httptest.NewRecorder()
	router.ServeHTTP(callbackResponse, httptest.NewRequest(http.MethodGet, "/admin/v1/auth/callback?state=state-a&code=code-a", nil))
	if callbackResponse.Code != http.StatusNoContent {
		t.Fatalf("callback response = %d %s, headers %v", callbackResponse.Code, callbackResponse.Body.String(), callbackResponse.Header())
	}
	cookies := callbackResponse.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != adminSessionCookieName || cookies[0].Value != "opaque-session-id" || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].Path != "/admin/v1" {
		t.Fatalf("callback cookies = %+v", cookies)
	}
}

func TestAdminOIDCCallbackToSPARedirectsAndHidesFailureDetails(t *testing.T) {
	gin.SetMode(gin.TestMode)
	callbackURL := "https://app.example.test/admin/callback?from=login"
	router := gin.New()
	router.GET("/admin/v1/auth/callback", AdminOIDCCallbackToSPA(adminOIDCLoginStub{token: "opaque-session-id"}, callbackURL))
	request := httptest.NewRequest(http.MethodGet, "/admin/v1/auth/callback?state=state-a&code=code-a&redirect_uri=https%3A%2F%2Fevil.example.test", nil)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusSeeOther || recorder.Header().Get("Location") != callbackURL {
		t.Fatalf("success response = %d, Location = %q", recorder.Code, recorder.Header().Get("Location"))
	}
	cookies := recorder.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Value != "opaque-session-id" || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("callback cookies = %+v", cookies)
	}

	failedRouter := gin.New()
	failedRouter.GET("/admin/v1/auth/callback", AdminOIDCCallbackToSPA(adminOIDCLoginStub{err: errors.New("provider secret detail")}, callbackURL))
	failed := httptest.NewRecorder()
	failedRouter.ServeHTTP(failed, httptest.NewRequest(http.MethodGet, "/admin/v1/auth/callback?code=bad", nil))
	if failed.Code != http.StatusSeeOther || failed.Header().Get("Location") != "https://app.example.test/admin/callback?error=oidc_callback_failed&from=login" || strings.Contains(failed.Header().Get("Location"), "provider") {
		t.Fatalf("failure response = %d, Location = %q", failed.Code, failed.Header().Get("Location"))
	}

	providerError := httptest.NewRecorder()
	router.ServeHTTP(providerError, httptest.NewRequest(http.MethodGet, "/admin/v1/auth/callback?error=access_denied&error_description=private", nil))
	if providerError.Code != http.StatusSeeOther || providerError.Header().Get("Location") != "https://app.example.test/admin/callback?error=oidc_callback_failed&from=login" {
		t.Fatalf("provider failure response = %d, Location = %q", providerError.Code, providerError.Header().Get("Location"))
	}
}

func TestAdminSessionReturnsPrincipalAndStableUnauthorizedResponses(t *testing.T) {
	gin.SetMode(gin.TestMode)
	admin := authz.AdminPrincipal{Subject: "operator-a", TenantID: "tenant-a", Roles: []chat.Role{chat.RoleKeyManager}}
	router := gin.New()
	router.GET("/admin/v1/auth/session", AdminSession(adminAuthenticatorStub{principal: admin}))
	request := httptest.NewRequest(http.MethodGet, "/admin/v1/auth/session", nil)
	request.AddCookie(&http.Cookie{Name: adminSessionCookieName, Value: "session-id"})
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"subject":"operator-a"`) || !strings.Contains(recorder.Body.String(), `"tenant_id":"tenant-a"`) || !strings.Contains(recorder.Body.String(), `"roles":["key_manager"]`) {
		t.Fatalf("session response = %d %s", recorder.Code, recorder.Body.String())
	}

	for _, tt := range []struct {
		name          string
		authenticator adminAuthenticatorStub
		cookie        bool
	}{
		{name: "missing"},
		{name: "invalid", authenticator: adminAuthenticatorStub{err: auth.ErrInvalidAdminToken}, cookie: true},
		{name: "expired", authenticator: adminAuthenticatorStub{err: auth.ErrInvalidAdminToken}, cookie: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			endpoint := gin.New()
			endpoint.GET("/admin/v1/auth/session", AdminSession(tt.authenticator))
			req := httptest.NewRequest(http.MethodGet, "/admin/v1/auth/session", nil)
			if tt.cookie {
				req.AddCookie(&http.Cookie{Name: adminSessionCookieName, Value: "session-id"})
			}
			res := httptest.NewRecorder()
			endpoint.ServeHTTP(res, req)
			if res.Code != http.StatusUnauthorized || !strings.Contains(res.Body.String(), "authentication_error") {
				t.Fatalf("response = %d %s", res.Code, res.Body.String())
			}
		})
	}
}

func TestAdminKeyHandlerAcceptsSessionCookie(t *testing.T) {
	gin.SetMode(gin.TestMode)
	manager := &adminKeyManagerStub{}
	admin := authz.AdminPrincipal{Subject: "operator", TenantID: "tenant-a", Roles: []chat.Role{chat.RoleKeyManager}}
	router := gin.New()
	router.GET("/admin/v1/keys/:key_id", AdminGetKey(adminAuthenticatorStub{principal: admin}, manager))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/admin/v1/keys/key-a", nil)
	request.AddCookie(&http.Cookie{Name: adminSessionCookieName, Value: "opaque-session-id"})
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || manager.getCalls != 1 {
		t.Fatalf("cookie-authenticated response = %d %s, manager calls = %d", recorder.Code, recorder.Body.String(), manager.getCalls)
	}
}

func TestAdminOIDCLogoutRevokesSessionAndClearsCookie(t *testing.T) {
	gin.SetMode(gin.TestMode)
	revokedSessionID := ""
	router := gin.New()
	router.POST("/admin/v1/auth/logout", AdminOIDCLogout(adminOIDCLoginStub{revokedSessionID: &revokedSessionID}))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/admin/v1/auth/logout", nil)
	request.AddCookie(&http.Cookie{Name: adminSessionCookieName, Value: "opaque-session-id"})
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNoContent || revokedSessionID != "opaque-session-id" {
		t.Fatalf("logout response = %d, revoked session = %q", recorder.Code, revokedSessionID)
	}
	cookies := recorder.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != adminSessionCookieName || cookies[0].Value != "" || cookies[0].MaxAge >= 0 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].Path != "/admin/v1" {
		t.Fatalf("logout cookies = %+v", cookies)
	}
}

func TestAdminOIDCLogoutWithoutCookieIsIdempotent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/admin/v1/auth/logout", AdminOIDCLogout(nil))
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/admin/v1/auth/logout", nil))
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("logout response = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestAdminOIDCAuthenticationDependencyFailureIsUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	manager := &adminKeyManagerStub{}
	router.GET("/admin/v1/keys/:key_id", AdminGetKey(adminAuthenticatorStub{err: auth.ErrAdminIdentityUnavailable}, manager))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/admin/v1/keys/key-a", nil)
	request.Header.Set("Authorization", "Bearer admin-token")
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusServiceUnavailable || !strings.Contains(recorder.Body.String(), string(ErrorDependencyUnavailable)) || manager.getCalls != 0 {
		t.Fatalf("response = %d %s, manager calls = %d", recorder.Code, recorder.Body.String(), manager.getCalls)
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
