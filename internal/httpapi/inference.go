package httpapi

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/gateway"
	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/gin-gonic/gin"
)

const inferenceBodyLimit = 1 << 20

func RegisterInferenceRoutes(router *gin.Engine, service *auth.Service, inference *gateway.Service) {
	api := inferenceAPI{service: inference, readTimeout: 10 * time.Second, streamLimits: streamLimits{first: 15 * time.Second, total: 120 * time.Second, write: 5 * time.Second}}
	group := router.Group("/v1")
	group.GET("/models", RequireKey(service, auth.ScopeModelsRead), api.list)
	group.POST("/chat/completions", api.boundBodyRead, RequireKey(service, auth.ScopeChat), api.complete)
}

type inferenceAPI struct {
	service      *gateway.Service
	readTimeout  time.Duration
	streamLimits streamLimits
}

func (api inferenceAPI) boundBodyRead(c *gin.Context) {
	if c.Request.ContentLength != 0 {
		if err := http.NewResponseController(c.Writer).SetReadDeadline(time.Now().Add(api.readTimeout)); err != nil {
			c.Header("Connection", "close")
			writeError(c, http.StatusInternalServerError, "internal_error", "could not set request read deadline")
			return
		}
	}
	c.Next()
}

func (api inferenceAPI) list(c *gin.Context) {
	principal, _ := InferencePrincipal(c.Request.Context())
	ids := api.service.Models(principal.TenantID)
	data := make([]gin.H, 0, len(ids))
	for _, id := range ids {
		data = append(data, gin.H{"id": id, "object": "model", "created": 0, "owned_by": "agentflow"})
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "data": data})
}

func (api inferenceAPI) complete(c *gin.Context) {
	ctx := c.Request.Context()
	principal, _ := InferencePrincipal(ctx)
	body := http.MaxBytesReader(c.Writer, c.Request.Body, inferenceBodyLimit)
	call, err := api.service.Prepare(principal.TenantID, body)
	if err != nil {
		writeInferenceError(c, err)
		return
	}
	if call.Stream {
		api.stream(c, call)
		return
	}
	response, err := api.service.Complete(ctx, call)
	if err != nil {
		writeInferenceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"id": "chatcmpl-" + authRequestID(ctx), "object": "chat.completion",
		"created": time.Now().Unix(), "model": call.Model, "usage": response.Usage,
		"choices": []gin.H{{"index": 0, "finish_reason": response.FinishReason, "message": model.Message{
			Role: "assistant", Content: response.Content,
		}}},
	})
}

func writeInferenceError(c *gin.Context, err error) {
	var tooLarge *http.MaxBytesError
	switch {
	case errors.Is(err, os.ErrDeadlineExceeded):
		c.Header("Connection", "close")
		writeError(c, http.StatusRequestTimeout, "request_timeout", "request body read timed out")
	case errors.As(err, &tooLarge):
		c.Header("Connection", "close")
		writeError(c, http.StatusRequestEntityTooLarge, "request_too_large", "request body exceeds 1 MiB")
	case errors.Is(err, gateway.ErrInvalid):
		writeError(c, http.StatusBadRequest, "invalid_request", "unsupported or invalid inference request")
	case errors.Is(err, gateway.ErrModelNotFound):
		writeError(c, http.StatusNotFound, "model_not_found", "model not found")
	case errors.Is(err, gateway.ErrUnavailable):
		writeError(c, http.StatusServiceUnavailable, "model_unavailable", "no model endpoint available")
	case errors.Is(err, gateway.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		writeError(c, http.StatusGatewayTimeout, "upstream_timeout", "provider timed out")
	case errors.Is(err, context.Canceled):
		return
	default:
		writeError(c, http.StatusBadGateway, "upstream_error", "provider request failed")
	}
}
