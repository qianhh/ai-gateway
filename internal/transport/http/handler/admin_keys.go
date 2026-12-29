package handler

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/qianhh/ai-gateway/internal/auth"
	"github.com/qianhh/ai-gateway/internal/authz"
	"github.com/qianhh/ai-gateway/internal/chat"
	"github.com/qianhh/ai-gateway/internal/service"
)

const adminSessionCookieName = "gateway_admin_session"

// AdminAuthenticator resolves an administrator credential that is distinct from data-plane API keys.
type AdminAuthenticator interface {
	// AuthenticateAdmin resolves a control-plane credential to an administrator principal.
	AuthenticateAdmin(context.Context, string) (authz.AdminPrincipal, error)
}

// AdminOIDCLoginService starts OIDC authorization and completes its callback.
type AdminOIDCLoginService interface {
	// BeginLogin returns the issuer authorization URL and one-time state value.
	BeginLogin(context.Context) (string, string, error)
	// CompleteLogin exchanges the code and returns an opaque server-side session identifier.
	CompleteLogin(context.Context, string, string) (string, error)
	// LogoutSession revokes the identified server-side session.
	LogoutSession(context.Context, string) error
}

// AdminOIDCLogin redirects the administrator to the configured OIDC authorization endpoint.
func AdminOIDCLogin(authenticator AdminOIDCLoginService) gin.HandlerFunc {
	return func(c *gin.Context) {
		if authenticator == nil {
			writeAPIError(c, NewAPIError(ErrorDependencyUnavailable, "", ""))
			return
		}
		url, _, err := authenticator.BeginLogin(c.Request.Context())
		if err != nil {
			writeAdminAuthenticationError(c, err)
			return
		}
		c.Redirect(http.StatusFound, url)
	}
}

// AdminOIDCCallback exchanges the OIDC authorization code and sets an administrator session cookie.
func AdminOIDCCallback(authenticator AdminOIDCLoginService) gin.HandlerFunc {
	return adminOIDCCallback(authenticator, "", false)
}

// AdminOIDCCallbackToSPA redirects completed OIDC logins to the fixed SPA callback URL.
func AdminOIDCCallbackToSPA(authenticator AdminOIDCLoginService, callbackURL string) gin.HandlerFunc {
	return adminOIDCCallback(authenticator, callbackURL, true)
}

func adminOIDCCallback(authenticator AdminOIDCLoginService, callbackURL string, redirectToSPA bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if redirectToSPA {
			fail := func() {
				location := callbackURL
				if parsed, err := url.Parse(callbackURL); err == nil {
					query := parsed.Query()
					query.Set("error", "oidc_callback_failed")
					parsed.RawQuery = query.Encode()
					location = parsed.String()
				}
				c.Redirect(http.StatusSeeOther, location)
			}
			if authenticator == nil || c.Query("error") != "" {
				fail()
				return
			}
			sessionID, err := authenticator.CompleteLogin(c.Request.Context(), c.Query("state"), c.Query("code"))
			if err != nil {
				fail()
				return
			}
			setAdminSessionCookie(c, sessionID)
			c.Redirect(http.StatusSeeOther, callbackURL)
			return
		}
		if authenticator == nil {
			writeAPIError(c, NewAPIError(ErrorDependencyUnavailable, "", ""))
			return
		}
		if c.Query("error") != "" {
			writeAPIError(c, NewAPIError(ErrorInvalidAdminCredentials, "", ""))
			return
		}
		sessionID, err := authenticator.CompleteLogin(c.Request.Context(), c.Query("state"), c.Query("code"))
		if err != nil {
			writeAdminAuthenticationError(c, err)
			return
		}
		setAdminSessionCookie(c, sessionID)
		c.Status(http.StatusNoContent)
	}
}

func setAdminSessionCookie(c *gin.Context, sessionID string) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     adminSessionCookieName,
		Value:    sessionID,
		Path:     "/admin/v1",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

// AdminSession returns the authenticated administrator's identity and roles.
func AdminSession(authenticator AdminAuthenticator) gin.HandlerFunc {
	return func(c *gin.Context) {
		admin, apiErr := authenticateAdmin(c, authenticator)
		if apiErr != nil {
			writeAPIError(c, apiErr)
			return
		}
		c.JSON(http.StatusOK, admin)
	}
}

// AdminOIDCLogout revokes the browser session and clears its cookie.
func AdminOIDCLogout(authenticator AdminOIDCLoginService) gin.HandlerFunc {
	return func(c *gin.Context) {
		cookie, err := c.Cookie(adminSessionCookieName)
		if err == nil && cookie != "" && authenticator != nil {
			if err := authenticator.LogoutSession(c.Request.Context(), cookie); err != nil {
				writeAdminAuthenticationError(c, err)
				return
			}
		}
		clearAdminSessionCookie(c)
		c.Status(http.StatusNoContent)
	}
}

func clearAdminSessionCookie(c *gin.Context) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     adminSessionCookieName,
		Value:    "",
		Path:     "/admin/v1",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

// AdminKeyManager executes tenant-scoped API key lifecycle operations.
type AdminKeyManager interface {
	// Issue creates a key for the administrator's tenant.
	Issue(context.Context, authz.AdminPrincipal, []chat.Role, []string, time.Time) (string, auth.KeyMetadata, error)
	// Get returns key metadata for the administrator's tenant.
	Get(context.Context, authz.AdminPrincipal, string) (auth.KeyMetadata, error)
	// Rotate replaces a key in the administrator's tenant.
	Rotate(context.Context, authz.AdminPrincipal, string, time.Duration) (string, auth.KeyMetadata, error)
	// Revoke revokes a key in the administrator's tenant.
	Revoke(context.Context, authz.AdminPrincipal, string) error
}

type createAdminKeyRequest struct {
	// Roles assigns model invocation permissions to the issued key.
	Roles []chat.Role `json:"roles"`
	// ModelScopes limits the issued key to these logical model IDs.
	ModelScopes []string `json:"model_scopes"`
	// ExpiresAt optionally sets the key expiration time.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type rotateAdminKeyRequest struct {
	// OverlapSeconds controls how long the old key remains valid after rotation.
	OverlapSeconds int64 `json:"overlap_seconds"`
}

// AdminCreateKey returns the control-plane endpoint that issues an API key.
func AdminCreateKey(authenticator AdminAuthenticator, manager AdminKeyManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		admin, ok := authorizeAdminKeyRequest(c, authenticator, manager)
		if !ok {
			return
		}
		var request createAdminKeyRequest
		if err := c.ShouldBindJSON(&request); err != nil {
			writeAPIError(c, NewAPIError(ErrorInvalidJSON, "", ""))
			return
		}
		var expiresAt time.Time
		if request.ExpiresAt != nil {
			expiresAt = *request.ExpiresAt
		}
		key, metadata, err := manager.Issue(c.Request.Context(), admin, request.Roles, request.ModelScopes, expiresAt)
		if err != nil {
			writeAdminKeyError(c, err)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"key": key, "metadata": metadata})
	}
}

// AdminGetKey returns the control-plane endpoint that reads API key metadata.
func AdminGetKey(authenticator AdminAuthenticator, manager AdminKeyManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		admin, ok := authorizeAdminKeyRequest(c, authenticator, manager)
		if !ok {
			return
		}
		keyID := strings.TrimSpace(c.Param("key_id"))
		if keyID == "" {
			writeAPIError(c, NewAPIError(ErrorInvalidParameter, "key_id", ""))
			return
		}
		metadata, err := manager.Get(c.Request.Context(), admin, keyID)
		if err != nil {
			writeAdminKeyError(c, err)
			return
		}
		c.JSON(http.StatusOK, metadata)
	}
}

// AdminRotateKey returns the control-plane endpoint that rotates an API key.
func AdminRotateKey(authenticator AdminAuthenticator, manager AdminKeyManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		admin, ok := authorizeAdminKeyRequest(c, authenticator, manager)
		if !ok {
			return
		}
		keyID := strings.TrimSpace(c.Param("key_id"))
		if keyID == "" {
			writeAPIError(c, NewAPIError(ErrorInvalidParameter, "key_id", ""))
			return
		}
		var request rotateAdminKeyRequest
		if err := c.ShouldBindJSON(&request); err != nil {
			writeAPIError(c, NewAPIError(ErrorInvalidJSON, "", ""))
			return
		}
		if request.OverlapSeconds < 0 {
			writeAPIError(c, NewAPIError(ErrorInvalidParameter, "overlap_seconds", ""))
			return
		}
		key, metadata, err := manager.Rotate(c.Request.Context(), admin, keyID, time.Duration(request.OverlapSeconds)*time.Second)
		if err != nil {
			writeAdminKeyError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"key": key, "metadata": metadata})
	}
}

// AdminRevokeKey returns the control-plane endpoint that revokes an API key.
func AdminRevokeKey(authenticator AdminAuthenticator, manager AdminKeyManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		admin, ok := authorizeAdminKeyRequest(c, authenticator, manager)
		if !ok {
			return
		}
		keyID := strings.TrimSpace(c.Param("key_id"))
		if keyID == "" {
			writeAPIError(c, NewAPIError(ErrorInvalidParameter, "key_id", ""))
			return
		}
		if err := manager.Revoke(c.Request.Context(), admin, keyID); err != nil {
			writeAdminKeyError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func authorizeAdminKeyRequest(c *gin.Context, authenticator AdminAuthenticator, manager AdminKeyManager) (authz.AdminPrincipal, bool) {
	admin, apiErr := authenticateAdmin(c, authenticator)
	if apiErr != nil {
		writeAPIError(c, apiErr)
		return authz.AdminPrincipal{}, false
	}
	if manager == nil {
		writeAPIError(c, NewAPIError(ErrorDependencyUnavailable, "", ""))
		return authz.AdminPrincipal{}, false
	}
	return admin, true
}

func authenticateAdmin(c *gin.Context, authenticator AdminAuthenticator) (authz.AdminPrincipal, *APIError) {
	authorization := strings.TrimSpace(c.GetHeader("Authorization"))
	var token string
	if authorization == "" {
		cookie, err := c.Cookie(adminSessionCookieName)
		if err != nil || strings.TrimSpace(cookie) == "" {
			return authz.AdminPrincipal{}, NewAPIError(ErrorMissingAdminCredentials, "", "")
		}
		token = "session:" + cookie
	} else {
		parts := strings.Fields(authorization)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
			return authz.AdminPrincipal{}, NewAPIError(ErrorMissingAdminCredentials, "", "")
		}
		token = parts[1]
	}
	if authenticator == nil {
		return authz.AdminPrincipal{}, NewAPIError(ErrorDependencyUnavailable, "", "")
	}
	principal, err := authenticator.AuthenticateAdmin(c.Request.Context(), token)
	if err != nil || strings.TrimSpace(principal.Subject) == "" || strings.TrimSpace(principal.TenantID) == "" {
		return authz.AdminPrincipal{}, adminAuthenticationError(err)
	}
	return principal, nil
}

func writeAdminAuthenticationError(c *gin.Context, err error) {
	writeAPIError(c, adminAuthenticationError(err))
}

func adminAuthenticationError(err error) *APIError {
	if errors.Is(err, auth.ErrAdminIdentityUnavailable) {
		return NewAPIError(ErrorDependencyUnavailable, "", "")
	}
	return NewAPIError(ErrorInvalidAdminCredentials, "", "")
}

func writeAdminKeyError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, authz.ErrPermissionDenied):
		writeAPIError(c, NewAPIError(ErrorPermissionDenied, "", ""))
	case service.IsKeyNotFound(err):
		writeAPIError(c, NewAPIError(ErrorKeyNotFound, "", ""))
	case errors.Is(err, auth.ErrUnavailable):
		writeAPIError(c, NewAPIError(ErrorDependencyUnavailable, "", ""))
	default:
		writeAPIError(c, NewAPIError(ErrorInvalidParameter, "", ""))
	}
}
