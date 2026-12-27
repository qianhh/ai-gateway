package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/qianhh/ai-gateway/internal/chat"
)

type testAPIKeyAuthenticator struct {
	principal chat.Principal
	err       error
	apiKey    string
}

func (a *testAPIKeyAuthenticator) Authenticate(_ context.Context, apiKey string) (chat.Principal, error) {
	a.apiKey = apiKey
	return a.principal, a.err
}

type testModelLister struct {
	result chat.ModelList
	err    error
}

func (l *testModelLister) List(context.Context, chat.Principal) (chat.ModelList, error) {
	return l.result, l.err
}

func TestModelsReturnsAuthenticatedTenantModelList(t *testing.T) {
	gin.SetMode(gin.TestMode)
	authenticator := &testAPIKeyAuthenticator{principal: chat.Principal{
		TenantID:    "tenant-a",
		KeyID:       "key-a",
		ModelScopes: []string{"gpt-a"},
	}}
	lister := &testModelLister{result: chat.ModelList{
		Object: "list",
		Data: []chat.Model{{
			ID: "gpt-a", Object: "model", Created: 1700000000, OwnedBy: "tenant-a",
		}},
	}}
	router := gin.New()
	router.GET("/v1/models", Models(authenticator, lister))

	request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	request.Header.Set("Authorization", "Bearer test-secret")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if authenticator.apiKey != "test-secret" {
		t.Fatalf("authenticated key = %q, want test-secret", authenticator.apiKey)
	}
	var result chat.ModelList
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode model list: %v", err)
	}
	if result.Object != "list" || len(result.Data) != 1 || result.Data[0].ID != "gpt-a" {
		t.Fatalf("model list = %#v", result)
	}
}

func TestModelsRejectsMissingAndInvalidCredentials(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name          string
		authorization string
		authenticator APIKeyAuthenticator
		wantCode      APIErrorCode
		wantStatus    int
	}{
		{name: "missing", wantCode: ErrorMissingAPIKey, wantStatus: http.StatusUnauthorized},
		{name: "query string key", authorization: "", wantCode: ErrorMissingAPIKey, wantStatus: http.StatusUnauthorized},
		{name: "wrong scheme", authorization: "Basic secret", wantCode: ErrorMissingAPIKey, wantStatus: http.StatusUnauthorized},
		{
			name:          "invalid key",
			authorization: "Bearer secret",
			authenticator: &testAPIKeyAuthenticator{err: errors.New("invalid")},
			wantCode:      ErrorInvalidAPIKey,
			wantStatus:    http.StatusUnauthorized,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			router := gin.New()
			router.GET("/v1/models", Models(tt.authenticator, &testModelLister{}))
			request := httptest.NewRequest(http.MethodGet, "/v1/models?api_key=secret", nil)
			if tt.authorization != "" {
				request.Header.Set("Authorization", tt.authorization)
			}
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)
			if recorder.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", recorder.Code, tt.wantStatus)
			}
			var response errorResponse
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode error: %v", err)
			}
			if response.Error.Code != string(tt.wantCode) {
				t.Fatalf("code = %q, want %q", response.Error.Code, tt.wantCode)
			}
		})
	}
}

func TestModelsDoesNotExposeListerErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/v1/models", Models(
		&testAPIKeyAuthenticator{principal: chat.Principal{TenantID: "tenant-a", KeyID: "key-a"}},
		&testModelLister{err: errors.New("postgres password=secret")},
	))
	request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	request.Header.Set("Authorization", "Bearer secret")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusBadGateway)
	}
	if string(recorder.Body.Bytes()) != `{"error":{"message":"The upstream request failed.","type":"server_error","param":null,"code":"upstream_error"}}` {
		t.Fatalf("body = %s", recorder.Body.String())
	}
}
