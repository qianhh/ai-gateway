package http

import (
	"github.com/gin-gonic/gin"

	"github.com/qianhh/ai-gateway/internal/transport/http/handler"
)

type HealthState interface {
	IsReady() bool
	SetReady(bool)
}

func NewRouter(state HealthState) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.GET("/healthz", handler.Liveness)
	router.GET("/readyz", handler.Readiness(state))
	return router
}
