package http

import (
	"io"

	"github.com/gin-gonic/gin"

	"github.com/qianhh/ai-gateway/internal/config"
	"github.com/qianhh/ai-gateway/internal/transport/http/handler"
)

// HealthState provides the readiness information exposed by the health routes.
type HealthState interface {
	IsReady() bool
	SetReady(bool)
}

// NewRouter registers the gateway health and chat completion routes.
func NewRouter(state HealthState) *gin.Engine {
	return newRouter(state, config.DefaultMaxRequestBodyBytes, nil)
}

func newRouter(state HealthState, maxRequestBodyBytes int64, executor handler.ChatCompletionExecutor) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, _ any) {
		handler.WriteInternalError(c)
	}))
	router.GET("/healthz", handler.Liveness)
	router.GET("/readyz", handler.Readiness(state))
	router.POST("/v1/chat/completions", handler.ChatCompletions(executor, maxRequestBodyBytes))
	return router
}
