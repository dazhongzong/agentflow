package httpapi

import (
	"context"
	"crypto/rand"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
)

type requestIDKey struct{}

type Pinger interface {
	PingContext(context.Context) error
}

type Probe struct {
	Timeout time.Duration
	Pinger  Pinger
}

func NewRouter(logger *slog.Logger, ready *atomic.Bool, probes ...Probe) *gin.Engine {
	router := gin.New()
	router.Use(requestID, accessLog(logger), gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, recovered any) {
		if _, ok := recovered.(abortInferenceStream); ok {
			panic(http.ErrAbortHandler)
		}
		c.AbortWithStatus(http.StatusInternalServerError)
	}))
	router.GET("/healthz", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	router.GET("/readyz", func(c *gin.Context) {
		if !ready.Load() {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		for _, probe := range probes {
			ctx, cancel := context.WithTimeout(c.Request.Context(), probe.Timeout)
			err := probe.Pinger.PingContext(ctx)
			cancel()
			if err != nil {
				c.Status(http.StatusServiceUnavailable)
				return
			}
		}
		if !ready.Load() {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		c.Status(http.StatusOK)
	})
	return router
}

func requestID(c *gin.Context) {
	id := rand.Text()
	c.Header("X-Request-ID", id)
	ctx := context.WithValue(c.Request.Context(), requestIDKey{}, id)
	c.Request = c.Request.WithContext(ctx)
	c.Next()
}

func accessLog(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		started := time.Now()
		c.Next()
		ctx := c.Request.Context()
		id, _ := ctx.Value(requestIDKey{}).(string)
		logger.InfoContext(ctx, "http request",
			"request_id", id,
			"method", c.Request.Method,
			"route", c.FullPath(),
			"status", c.Writer.Status(),
			"duration", time.Since(started),
		)
	}
}
