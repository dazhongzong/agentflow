package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/gateway"
	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/dazhongzong/agentflow/internal/quota"
	"github.com/gin-gonic/gin"
)

const inferenceBodyLimit = 1 << 20

func RegisterInferenceRoutes(router *gin.Engine, service *auth.Service, inference *gateway.Service, limiter *quota.Limiter) {
	api := inferenceAPI{service: inference, limiter: limiter, readTimeout: 10 * time.Second, streamLimits: streamLimits{first: 15 * time.Second, total: 120 * time.Second, write: 5 * time.Second}}
	group := router.Group("/v1")
	group.GET("/models", RequireKey(service, auth.ScopeModelsRead), api.list)
	group.POST("/chat/completions", api.boundBodyRead, RequireKey(service, auth.ScopeChat), api.complete)
}

type inferenceAPI struct {
	service      *gateway.Service
	limiter      *quota.Limiter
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
	actual := 0 // Failure before dispatch is known not to have executed.
	id := authRequestID(ctx)
	if api.limiter != nil {
		reserve, cancel := context.WithTimeout(ctx, time.Second)
		err := api.limiter.Reserve(reserve, principal.TenantID, id)
		cancel()
		if err != nil {
			if errors.Is(err, quota.ErrUnavailable) {
				// The Redis reply may have been lost after admission. Never dispatch.
				defer api.settleQuota(ctx, principal.TenantID, id, &actual)
			}
			writeInferenceError(c, err)
			return
		}
		defer api.settleQuota(ctx, principal.TenantID, id, &actual)
	}
	if ctx.Err() != nil {
		return
	}
	if call.Stream {
		api.stream(c, call, &actual)
		return
	}
	actual = quota.UnknownUsage
	response, err := api.service.Complete(ctx, call)
	if knownNotExecuted(err) {
		actual = 0
	} else {
		actual = usageTokens(&response.Usage)
	}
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
	case errors.Is(err, quota.ErrExceeded):
		writeError(c, http.StatusTooManyRequests, "quota_exceeded", "tenant quota exceeded")
	case errors.Is(err, quota.ErrDuplicate), errors.Is(err, quota.ErrUnavailable):
		writeError(c, http.StatusServiceUnavailable, "quota_unavailable", "tenant quota unavailable")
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

func (api inferenceAPI) settleQuota(request context.Context, tenant, id string, actual *int) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(request), time.Second)
	defer cancel()
	if err := api.limiter.Settle(ctx, tenant, id, *actual); err != nil {
		slog.WarnContext(ctx, "tenant quota settlement failed", "request_id", id)
	}
}

func knownNotExecuted(err error) bool {
	return errors.Is(err, model.ErrNotExecuted) || errors.Is(err, gateway.ErrUnavailable)
}

func usageTokens(usage *model.Usage) int {
	if usage == nil || usage.TotalTokens <= 0 || usage.TotalTokens > quota.MaxTokens ||
		usage.PromptTokens < 0 || usage.PromptTokens > usage.TotalTokens ||
		usage.CompletionTokens != usage.TotalTokens-usage.PromptTokens {
		return quota.UnknownUsage
	}
	return usage.TotalTokens
}
