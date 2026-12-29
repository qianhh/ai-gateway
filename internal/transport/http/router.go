package http

import (
	"io"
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

func newRouterWithStreamLimits(state HealthState, maxRequestBodyBytes int64, executor handler.ChatCompletionExecutor, authenticator handler.APIKeyAuthenticator, lister handler.ModelLister, adminAuthenticator handler.AdminAuthenticator, keyManager handler.AdminKeyManager, limits handler.StreamLimits) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, _ any) {
		handler.WriteInternalError(c)
	}))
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
	router.GET("/admin/v1/auth/callback", handler.AdminOIDCCallback(oidcLogin))
	router.POST("/admin/v1/auth/logout", handler.AdminOIDCLogout(oidcLogin))
	return router
}

// NewRouterWithModels registers gateway routes with chat, authentication, and model-list services.
func NewRouterWithModels(state HealthState, executor handler.ChatCompletionExecutor, authenticator handler.APIKeyAuthenticator, lister handler.ModelLister) *gin.Engine {
	return newRouterWithModels(state, config.DefaultMaxRequestBodyBytes, executor, authenticator, lister)
}

func newRouterWithModels(state HealthState, maxRequestBodyBytes int64, executor handler.ChatCompletionExecutor, authenticator handler.APIKeyAuthenticator, lister handler.ModelLister) *gin.Engine {
	return newRouterWithStreamLimits(state, maxRequestBodyBytes, executor, authenticator, lister, nil, nil, handler.StreamLimits{
		UpstreamConnectTimeout: config.DefaultUpstreamConnectTimeout,
		FirstByteTimeout:       config.DefaultStreamFirstByteTimeout,
		IdleTimeout:            config.DefaultStreamIdleTimeout,
		TotalTimeout:           config.DefaultStreamTotalTimeout,
		MaxResponseBytes:       config.DefaultMaxStreamResponseBytes,
		MaxConcurrentStreams:   config.DefaultMaxConcurrentStreams,
		HeartbeatInterval:      15 * time.Second,
	})
}
