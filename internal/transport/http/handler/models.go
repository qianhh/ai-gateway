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
	// Authenticate resolves a credential to its tenant, key ID, and model scopes.
	Authenticate(context.Context, string) (chat.Principal, error)
}

// ModelLister lists logical models visible to an authenticated principal.
type ModelLister interface {
	// List returns the models visible to the supplied authenticated principal.
	List(context.Context, chat.Principal) (chat.ModelList, error)
}

// Models returns a handler for the tenant-scoped OpenAI-compatible model list.
func Models(authenticator APIKeyAuthenticator, lister ModelLister) gin.HandlerFunc {
	return func(c *gin.Context) {
		principal, authErr := AuthenticateBearer(c, authenticator)
		if authErr != nil {
			writeAPIError(c, authErr)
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

// AuthenticateBearer resolves only credentials supplied through the Authorization header.
func AuthenticateBearer(c *gin.Context, authenticator APIKeyAuthenticator) (chat.Principal, *APIError) {
	authorization := strings.TrimSpace(c.GetHeader("Authorization"))
	if authorization == "" {
		return chat.Principal{}, NewAPIError(ErrorMissingAPIKey, "", "")
	}
	parts := strings.Fields(authorization)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
		return chat.Principal{}, NewAPIError(ErrorMissingAPIKey, "", "")
	}
	if authenticator == nil {
		return chat.Principal{}, NewAPIError(ErrorDependencyUnavailable, "", "")
	}
	principal, err := authenticator.Authenticate(c.Request.Context(), parts[1])
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			return chat.Principal{}, apiErr
		}
		return chat.Principal{}, NewAPIError(ErrorInvalidAPIKey, "", "")
	}
	if strings.TrimSpace(principal.TenantID) == "" || strings.TrimSpace(principal.KeyID) == "" {
		return chat.Principal{}, NewAPIError(ErrorInvalidAPIKey, "", "")
	}
	return principal, nil
}
