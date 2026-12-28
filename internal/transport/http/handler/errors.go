package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/qianhh/ai-gateway/internal/authz"
	"github.com/qianhh/ai-gateway/internal/service"
)

// APIErrorCode identifies a stable gateway error.
type APIErrorCode string

const (
	ErrorInvalidJSON              APIErrorCode = "invalid_json"
	ErrorInvalidContentType       APIErrorCode = "invalid_content_type"
	ErrorInvalidParameter         APIErrorCode = "invalid_parameter"
	ErrorMissingRequiredParameter APIErrorCode = "missing_required_parameter"
	ErrorUnsupportedParameter     APIErrorCode = "unsupported_parameter"
	ErrorRequestTooLarge          APIErrorCode = "request_too_large"
	ErrorMissingAPIKey            APIErrorCode = "missing_api_key"
	ErrorInvalidAPIKey            APIErrorCode = "invalid_api_key"
	ErrorMissingAdminCredentials  APIErrorCode = "missing_admin_credentials"
	ErrorInvalidAdminCredentials  APIErrorCode = "invalid_admin_credentials"
	ErrorPermissionDenied         APIErrorCode = "permission_denied"
	ErrorModelNotFound            APIErrorCode = "model_not_found"
	ErrorKeyNotFound              APIErrorCode = "key_not_found"
	ErrorTenantRPMExceeded        APIErrorCode = "tenant_rpm_exceeded"
	ErrorTenantTPMExceeded        APIErrorCode = "tenant_tpm_exceeded"
	ErrorTenantHardQuotaExceeded  APIErrorCode = "tenant_hard_quota_exceeded"
	ErrorUpstreamFailure          APIErrorCode = "upstream_error"
	ErrorUpstreamRateLimited      APIErrorCode = "upstream_rate_limited"
	ErrorUpstreamUnavailable      APIErrorCode = "upstream_unavailable"
	ErrorDependencyUnavailable    APIErrorCode = "dependency_unavailable"
	ErrorUpstreamTimeout          APIErrorCode = "upstream_timeout"
	ErrorInternal                 APIErrorCode = "internal_error"
)

// APIError carries a stable code and safe parameter name for an API response.
type APIError struct {
	// Code is the stable machine-readable error identifier.
	Code APIErrorCode
	// Param is the safe request parameter name associated with the error, when applicable.
	Param string
	// RetryAfter is an optional provider retry hint forwarded in the response header.
	RetryAfter string
}

// NewAPIError creates an API error for use by gateway services.
func NewAPIError(code APIErrorCode, param, retryAfter string) *APIError {
	return &APIError{Code: code, Param: param, RetryAfter: retryAfter}
}

// Error returns the stable API error code as its error string.
func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	return string(e.Code)
}

type errorMapping struct {
	status  int
	kind    string
	message string
}

var errorMappings = map[APIErrorCode]errorMapping{
	ErrorInvalidJSON:              {http.StatusBadRequest, "invalid_request_error", "The request body is not valid JSON."},
	ErrorInvalidContentType:       {http.StatusBadRequest, "invalid_request_error", "Content-Type must be application/json."},
	ErrorInvalidParameter:         {http.StatusBadRequest, "invalid_request_error", "The request contains an invalid parameter."},
	ErrorMissingRequiredParameter: {http.StatusBadRequest, "invalid_request_error", "A required parameter is missing."},
	ErrorUnsupportedParameter:     {http.StatusBadRequest, "invalid_request_error", "The request contains an unsupported parameter."},
	ErrorRequestTooLarge:          {http.StatusRequestEntityTooLarge, "invalid_request_error", "The request body exceeds the configured size limit."},
	ErrorMissingAPIKey:            {http.StatusUnauthorized, "authentication_error", "A valid API key is required."},
	ErrorInvalidAPIKey:            {http.StatusUnauthorized, "authentication_error", "The API key is invalid."},
	ErrorMissingAdminCredentials:  {http.StatusUnauthorized, "authentication_error", "A valid administrator credential is required."},
	ErrorInvalidAdminCredentials:  {http.StatusUnauthorized, "authentication_error", "The administrator credential is invalid."},
	ErrorPermissionDenied:         {http.StatusForbidden, "permission_error", "The request is not authorized."},
	ErrorModelNotFound:            {http.StatusNotFound, "invalid_request_error", "The requested model is not available."},
	ErrorKeyNotFound:              {http.StatusNotFound, "invalid_request_error", "The requested key is not available."},
	ErrorTenantRPMExceeded:        {http.StatusTooManyRequests, "rate_limit_error", "The tenant request rate limit has been exceeded."},
	ErrorTenantTPMExceeded:        {http.StatusTooManyRequests, "rate_limit_error", "The tenant token rate limit has been exceeded."},
	ErrorTenantHardQuotaExceeded:  {http.StatusTooManyRequests, "rate_limit_error", "The tenant quota has been exceeded."},
	ErrorUpstreamFailure:          {http.StatusBadGateway, "server_error", "The upstream request failed."},
	ErrorUpstreamRateLimited:      {http.StatusServiceUnavailable, "server_error", "The upstream service is temporarily unavailable."},
	ErrorUpstreamUnavailable:      {http.StatusServiceUnavailable, "server_error", "The upstream service is temporarily unavailable."},
	ErrorDependencyUnavailable:    {http.StatusServiceUnavailable, "server_error", "A required service is temporarily unavailable."},
	ErrorUpstreamTimeout:          {http.StatusGatewayTimeout, "server_error", "The upstream request timed out."},
	ErrorInternal:                 {http.StatusInternalServerError, "server_error", "The request could not be completed."},
}

type errorResponse struct {
	Error errorDetails `json:"error"`
}

type errorDetails struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Param   any    `json:"param"`
	Code    string `json:"code"`
}

func writeAPIError(c *gin.Context, err error) {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr == nil {
		var completionErr *service.CompletionError
		if errors.As(err, &completionErr) && completionErr != nil {
			code := ErrorUpstreamFailure
			switch completionErr.Failure {
			case service.CompletionFailureUpstreamUnavailable:
				code = ErrorUpstreamUnavailable
			case service.CompletionFailureUpstreamTimeout:
				code = ErrorUpstreamTimeout
			case service.CompletionFailureUnsupported:
				code = ErrorUnsupportedParameter
			}
			apiErr = NewAPIError(code, "", completionErr.RetryAfter)
		} else if errors.Is(err, authz.ErrPermissionDenied) {
			apiErr = NewAPIError(ErrorPermissionDenied, "", "")
		} else if errors.Is(err, authz.ErrModelUnavailable) {
			apiErr = NewAPIError(ErrorModelNotFound, "", "")
		} else if errors.Is(err, service.ErrModelAuthorizationUnavailable) {
			apiErr = NewAPIError(ErrorDependencyUnavailable, "", "")
		} else if errors.Is(err, context.DeadlineExceeded) {
			apiErr = NewAPIError(ErrorUpstreamTimeout, "", "")
		} else {
			apiErr = NewAPIError(ErrorUpstreamFailure, "", "")
		}
	}

	mapping, ok := errorMappings[apiErr.Code]
	if !ok {
		apiErr = NewAPIError(ErrorUpstreamFailure, "", "")
		mapping = errorMappings[ErrorUpstreamFailure]
	}

	if retryAfter, valid := validRetryAfter(apiErr.RetryAfter); valid {
		c.Header("Retry-After", retryAfter)
	}
	var param any
	if apiErr.Param != "" {
		param = apiErr.Param
	}
	c.JSON(mapping.status, errorResponse{Error: errorDetails{
		Message: mapping.message,
		Type:    mapping.kind,
		Param:   param,
		Code:    string(apiErr.Code),
	}})
}

// WriteInternalError writes the stable internal-server error response.
func WriteInternalError(c *gin.Context) {
	writeAPIError(c, NewAPIError(ErrorInternal, "", ""))
}

func validRetryAfter(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 {
		return strconv.FormatInt(seconds, 10), true
	}
	if parsed, err := http.ParseTime(value); err == nil {
		return parsed.UTC().Format(http.TimeFormat), true
	}
	return "", false
}
