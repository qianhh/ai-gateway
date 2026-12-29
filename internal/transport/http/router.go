package http

import (
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/qianhh/ai-gateway/internal/config"
	"github.com/qianhh/ai-gateway/internal/transport/http/handler"
)

// HealthState provides the readiness information exposed by the health routes.
type HealthState interface {
	// IsReady reports whether the server and its registered dependencies can accept traffic.
	IsReady() bool
	// SetReady updates the server's readiness state.
	SetReady(bool)
}

// NewRouter registers the gateway health and chat completion routes.
func NewRouter(state HealthState) *gin.Engine {
	return newRouter(state, config.DefaultMaxRequestBodyBytes, nil)
}

func newRouter(state HealthState, maxRequestBodyBytes int64, executor handler.ChatCompletionExecutor) *gin.Engine {
	return newRouterWithModels(state, maxRequestBodyBytes, executor, nil, nil)
}

func newRouterWithStreamLimits(state HealthState, maxRequestBodyBytes int64, executor handler.ChatCompletionExecutor, authenticator handler.APIKeyAuthenticator, lister handler.ModelLister, adminAuthenticator handler.AdminAuthenticator, keyManager handler.AdminKeyManager, spaCallbackURL string, limits handler.StreamLimits) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, _ any) {
		handler.WriteInternalError(c)
	}))
	router.Use(adminCORS(spaOrigin(spaCallbackURL)))
	router.GET("/healthz", handler.Liveness)
	router.GET("/readyz", handler.Readiness(state))
	router.POST("/v1/chat/completions", handler.ChatCompletionsWithAuthAndStreamLimits(executor, maxRequestBodyBytes, authenticator, limits))
	router.GET("/v1/models", handler.Models(authenticator, lister))
	router.POST("/admin/v1/keys", handler.AdminCreateKey(adminAuthenticator, keyManager))
	router.GET("/admin/v1/keys/:key_id", handler.AdminGetKey(adminAuthenticator, keyManager))
	router.POST("/admin/v1/keys/:key_id/rotate", handler.AdminRotateKey(adminAuthenticator, keyManager))
	router.DELETE("/admin/v1/keys/:key_id", handler.AdminRevokeKey(adminAuthenticator, keyManager))
	var oidcLogin handler.AdminOIDCLoginService
	if configured, ok := adminAuthenticator.(handler.AdminOIDCLoginService); ok {
		oidcLogin = configured
	}
	router.GET("/admin/v1/auth/login", handler.AdminOIDCLogin(oidcLogin))
	router.GET("/admin/v1/auth/callback", handler.AdminOIDCCallbackToSPA(oidcLogin, spaCallbackURL))
	router.GET("/admin/v1/auth/session", handler.AdminSession(adminAuthenticator))
	router.POST("/admin/v1/auth/logout", handler.AdminOIDCLogout(oidcLogin))
	return router
}

// NewRouterWithModels registers gateway routes with chat, authentication, and model-list services.
func NewRouterWithModels(state HealthState, executor handler.ChatCompletionExecutor, authenticator handler.APIKeyAuthenticator, lister handler.ModelLister) *gin.Engine {
	return newRouterWithModels(state, config.DefaultMaxRequestBodyBytes, executor, authenticator, lister)
}

func newRouterWithModels(state HealthState, maxRequestBodyBytes int64, executor handler.ChatCompletionExecutor, authenticator handler.APIKeyAuthenticator, lister handler.ModelLister) *gin.Engine {
	return newRouterWithStreamLimits(state, maxRequestBodyBytes, executor, authenticator, lister, nil, nil, "", handler.StreamLimits{
		UpstreamConnectTimeout: config.DefaultUpstreamConnectTimeout,
		FirstByteTimeout:       config.DefaultStreamFirstByteTimeout,
		IdleTimeout:            config.DefaultStreamIdleTimeout,
		TotalTimeout:           config.DefaultStreamTotalTimeout,
		MaxResponseBytes:       config.DefaultMaxStreamResponseBytes,
		MaxConcurrentStreams:   config.DefaultMaxConcurrentStreams,
		HeartbeatInterval:      15 * time.Second,
	})
}

func spaOrigin(callbackURL string) string {
	parsed, err := url.Parse(callbackURL)
	if err != nil || parsed.Scheme == "" || parsed.Hostname() == "" {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	hostname := strings.ToLower(parsed.Hostname())
	port := parsed.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	host := hostname
	if port != "" {
		host = net.JoinHostPort(hostname, port)
	} else if strings.Contains(hostname, ":") {
		host = "[" + hostname + "]"
	}
	return scheme + "://" + host
}

func adminCORS(allowedOrigin string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !strings.HasPrefix(c.Request.URL.Path, "/admin/v1/") {
			c.Next()
			return
		}
		origin := c.GetHeader("Origin")
		if origin == "" {
			c.Next()
			return
		}
		c.Writer.Header().Add("Vary", "Origin")
		if allowedOrigin == "" || origin != allowedOrigin || (c.Request.Method != http.MethodOptions && !allowedCORSMethod(c.Request.Method)) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.Header("Access-Control-Allow-Origin", allowedOrigin)
		c.Header("Access-Control-Allow-Credentials", "true")
		if c.Request.Method == http.MethodOptions {
			c.Writer.Header().Add("Vary", "Access-Control-Request-Method")
			c.Writer.Header().Add("Vary", "Access-Control-Request-Headers")
			if !allowedCORSMethod(c.GetHeader("Access-Control-Request-Method")) || !allowedCORSHeaders(c.GetHeader("Access-Control-Request-Headers")) {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
			c.Header("Access-Control-Allow-Methods", "GET, POST, DELETE")
			c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type")
			c.Status(http.StatusNoContent)
			c.Abort()
			return
		}
		c.Next()
	}
}

func allowedCORSMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodPost || method == http.MethodDelete
}

func allowedCORSHeaders(headers string) bool {
	for _, header := range strings.Split(headers, ",") {
		switch strings.ToLower(strings.TrimSpace(header)) {
		case "", "authorization", "content-type":
		default:
			return false
		}
	}
	return true
}
