package handler

import (
	nethttp "net/http"

	"github.com/gin-gonic/gin"
)

type ReadinessState interface {
	IsReady() bool
}

func Liveness(c *gin.Context) {
	c.JSON(nethttp.StatusOK, gin.H{"status": "ok"})
}

func Readiness(state ReadinessState) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !state.IsReady() {
			c.JSON(nethttp.StatusServiceUnavailable, gin.H{"status": "not_ready"})
			return
		}
		c.JSON(nethttp.StatusOK, gin.H{"status": "ready"})
	}
}
