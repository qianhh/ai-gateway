package http

import (
	"github.com/gin-gonic/gin"

	"github.com/qianhh/ai-gateway/internal/transport/http/handler"
)

// HealthState provides the readiness information exposed by the health routes.
type HealthState interface {
	IsReady() bool
	SetReady(bool)
}

// NewRouter registers the gateway health routes.
func NewRouter(state HealthState) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.GET("/healthz", handler.Liveness)
	router.GET("/readyz", handler.Readiness(state))
	return router
}
