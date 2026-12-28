package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/qianhh/ai-gateway/internal/service"
)

func TestWriteAPIErrorMappings(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		code   APIErrorCode
		status int
		kind   string
	}{
		{ErrorInvalidJSON, http.StatusBadRequest, "invalid_request_error"},
		{ErrorInvalidContentType, http.StatusBadRequest, "invalid_request_error"},
		{ErrorInvalidParameter, http.StatusBadRequest, "invalid_request_error"},
		{ErrorMissingRequiredParameter, http.StatusBadRequest, "invalid_request_error"},
		{ErrorUnsupportedParameter, http.StatusBadRequest, "invalid_request_error"},
		{ErrorRequestTooLarge, http.StatusRequestEntityTooLarge, "invalid_request_error"},
		{ErrorMissingAPIKey, http.StatusUnauthorized, "authentication_error"},
		{ErrorInvalidAPIKey, http.StatusUnauthorized, "authentication_error"},
		{ErrorMissingAdminCredentials, http.StatusUnauthorized, "authentication_error"},
		{ErrorInvalidAdminCredentials, http.StatusUnauthorized, "authentication_error"},
		{ErrorPermissionDenied, http.StatusForbidden, "permission_error"},
		{ErrorModelNotFound, http.StatusNotFound, "invalid_request_error"},
		{ErrorKeyNotFound, http.StatusNotFound, "invalid_request_error"},
		{ErrorTenantRPMExceeded, http.StatusTooManyRequests, "rate_limit_error"},
		{ErrorTenantTPMExceeded, http.StatusTooManyRequests, "rate_limit_error"},
		{ErrorTenantHardQuotaExceeded, http.StatusTooManyRequests, "rate_limit_error"},
		{ErrorUpstreamFailure, http.StatusBadGateway, "server_error"},
		{ErrorUpstreamRateLimited, http.StatusServiceUnavailable, "server_error"},
		{ErrorUpstreamUnavailable, http.StatusServiceUnavailable, "server_error"},
		{ErrorDependencyUnavailable, http.StatusServiceUnavailable, "server_error"},
		{ErrorUpstreamTimeout, http.StatusGatewayTimeout, "server_error"},
		{ErrorInternal, http.StatusInternalServerError, "server_error"},
	}

	for _, tt := range tests {
		t.Run(string(tt.code), func(t *testing.T) {
			router := gin.New()
			router.GET("/", func(c *gin.Context) {
				writeAPIError(c, NewAPIError(tt.code, "field", ""))
			})
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
			if recorder.Code != tt.status {
				t.Fatalf("status = %d, want %d", recorder.Code, tt.status)
			}
			var response errorResponse
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode error response: %v", err)
			}
			if response.Error.Code != string(tt.code) || response.Error.Type != tt.kind {
				t.Errorf("error = %#v; want code %q and type %q", response.Error, tt.code, tt.kind)
			}
			if response.Error.Param != "field" {
				t.Errorf("param = %#v, want %q", response.Error.Param, "field")
			}
		})
	}
}

func TestWriteAPIErrorRetryAfter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tt := range []struct {
		name       string
		retryAfter string
		want       string
	}{
		{name: "explicit duration", retryAfter: "30", want: "30"},
		{name: "invalid value", retryAfter: "not a date\r\nInjected: true", want: ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			router := gin.New()
			router.GET("/", func(c *gin.Context) {
				writeAPIError(c, NewAPIError(ErrorUpstreamRateLimited, "", tt.retryAfter))
			})
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
			if got := recorder.Header().Get("Retry-After"); got != tt.want {
				t.Errorf("Retry-After = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestWriteAPIErrorHandlesNilAndUnknownErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var typedNil *APIError
	for _, testErr := range []error{typedNil, NewAPIError("unknown_code", "", "")} {
		router := gin.New()
		router.GET("/", func(c *gin.Context) {
			writeAPIError(c, testErr)
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
		if recorder.Code != http.StatusBadGateway {
			t.Errorf("status = %d, want %d", recorder.Code, http.StatusBadGateway)
		}
		var response errorResponse
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("decode error response: %v", err)
		}
		if response.Error.Code != string(ErrorUpstreamFailure) {
			t.Errorf("error code = %q, want %q", response.Error.Code, ErrorUpstreamFailure)
		}
	}
}

func TestWriteAPIErrorMapsCompletionFailures(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name       string
		failure    service.CompletionFailure
		retryAfter string
		wantCode   APIErrorCode
		wantStatus int
	}{
		{
			name:       "upstream failure",
			failure:    service.CompletionFailureUpstreamFailure,
			wantCode:   ErrorUpstreamFailure,
			wantStatus: http.StatusBadGateway,
		},
		{
			name:       "upstream unavailable",
			failure:    service.CompletionFailureUpstreamUnavailable,
			retryAfter: "30",
			wantCode:   ErrorUpstreamUnavailable,
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name:       "upstream timeout",
			failure:    service.CompletionFailureUpstreamTimeout,
			wantCode:   ErrorUpstreamTimeout,
			wantStatus: http.StatusGatewayTimeout,
		},
		{
			name:       "unknown completion failure",
			failure:    "unexpected",
			wantCode:   ErrorUpstreamFailure,
			wantStatus: http.StatusBadGateway,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			router := gin.New()
			router.GET("/", func(c *gin.Context) {
				writeAPIError(c, &service.CompletionError{
					Failure:    tt.failure,
					RetryAfter: tt.retryAfter,
				})
			})
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
			if recorder.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", recorder.Code, tt.wantStatus)
			}
			var response errorResponse
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode error response: %v", err)
			}
			if response.Error.Code != string(tt.wantCode) {
				t.Errorf("error code = %q, want %q", response.Error.Code, tt.wantCode)
			}
			if got := recorder.Header().Get("Retry-After"); got != tt.retryAfter {
				t.Errorf("Retry-After = %q, want %q", got, tt.retryAfter)
			}
		})
	}
}
