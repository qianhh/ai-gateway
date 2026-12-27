package handler

import (
	nethttp "net/http"

	"github.com/gin-gonic/gin"
)

// ReadinessState provides the current readiness status for a health probe.
type ReadinessState interface {
	// IsReady reports whether readiness probes should succeed.
	IsReady() bool
}

// Liveness returns whether the process is running.
func Liveness(c *gin.Context) {
	c.JSON(nethttp.StatusOK, gin.H{"status": "ok"})
}

// Readiness returns whether the server can accept traffic.
func Readiness(state ReadinessState) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !state.IsReady() {
			c.JSON(nethttp.StatusServiceUnavailable, gin.H{"status": "not_ready"})
			return
		}
		c.JSON(nethttp.StatusOK, gin.H{"status": "ready"})
	}
}
