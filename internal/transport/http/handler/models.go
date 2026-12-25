package handler

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/qianhh/ai-gateway/internal/chat"
)

// APIKeyAuthenticator resolves a Bearer API key to an authenticated principal.
type APIKeyAuthenticator interface {
	Authenticate(context.Context, string) (chat.Principal, error)
}

// ModelLister lists logical models visible to an authenticated principal.
type ModelLister interface {
	List(context.Context, chat.Principal) (chat.ModelList, error)
}

// Models returns a handler for the tenant-scoped OpenAI-compatible model list.
func Models(authenticator APIKeyAuthenticator, lister ModelLister) gin.HandlerFunc {
	return func(c *gin.Context) {
		authorization := strings.TrimSpace(c.GetHeader("Authorization"))
		if authorization == "" {
			writeAPIError(c, NewAPIError(ErrorMissingAPIKey, "", ""))
			return
		}

		parts := strings.Fields(authorization)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
			writeAPIError(c, NewAPIError(ErrorMissingAPIKey, "", ""))
			return
		}
		if authenticator == nil {
			writeAPIError(c, NewAPIError(ErrorDependencyUnavailable, "", ""))
			return
		}

		principal, err := authenticator.Authenticate(c.Request.Context(), parts[1])
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				writeAPIError(c, apiErr)
				return
			}
			writeAPIError(c, NewAPIError(ErrorInvalidAPIKey, "", ""))
			return
		}
		if strings.TrimSpace(principal.TenantID) == "" || strings.TrimSpace(principal.KeyID) == "" {
			writeAPIError(c, NewAPIError(ErrorInvalidAPIKey, "", ""))
			return
		}
		if lister == nil {
			writeAPIError(c, NewAPIError(ErrorDependencyUnavailable, "", ""))
			return
		}

		result, err := lister.List(c.Request.Context(), principal)
		if err != nil {
			if c.Request.Context().Err() != nil {
				return
			}
			writeAPIError(c, err)
			return
		}
		c.JSON(http.StatusOK, result)
	}
}
