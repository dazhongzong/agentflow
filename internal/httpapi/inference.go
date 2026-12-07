package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/gin-gonic/gin"
)

const inferenceTimeout = 5 * time.Second

func RegisterInferenceRoutes(router *gin.Engine, service *auth.Service, models *model.Registry) {
	api := inferenceAPI{models: models, timeout: inferenceTimeout}
	group := router.Group("/v1")
	group.GET("/models", RequireKey(service, auth.ScopeModelsRead), api.list)
	group.POST("/chat/completions", api.boundBodyRead, RequireKey(service, auth.ScopeChat), api.complete)
}

type inferenceAPI struct {
	models  *model.Registry
	timeout time.Duration
}

func (api inferenceAPI) boundBodyRead(c *gin.Context) {
	if c.Request.ContentLength != 0 {
		if err := http.NewResponseController(c.Writer).SetReadDeadline(time.Now().Add(api.timeout)); err != nil {
			c.Header("Connection", "close")
			writeError(c, http.StatusInternalServerError, "internal_error", "could not set request read deadline")
			return
		}
	}
	c.Next()
}

func (api inferenceAPI) list(c *gin.Context) {
	data := make([]gin.H, 0)
	for _, id := range api.models.IDs() {
		data = append(data, gin.H{"id": id, "object": "model", "created": 0, "owned_by": "agentflow"})
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "data": data})
}

func (api inferenceAPI) complete(c *gin.Context) {
	var input struct {
		Model    string          `json:"model"`
		Messages []model.Message `json:"messages"`
		Stream   bool            `json:"stream"`
	}
	if !decodeJSON(c, &input, false, 1<<20) {
		return
	}
	if input.Stream || strings.TrimSpace(input.Model) == "" || len(input.Messages) == 0 {
		writeError(c, http.StatusBadRequest, "invalid_request", "model and messages are required and streaming is unsupported")
		return
	}
	hasUser := false
	for _, message := range input.Messages {
		switch message.Role {
		case "user":
			hasUser = true
		case "system", "assistant":
		default:
			writeError(c, http.StatusBadRequest, "invalid_request", "unsupported message role")
			return
		}
		if strings.TrimSpace(message.Content) == "" {
			writeError(c, http.StatusBadRequest, "invalid_request", "message content must be nonempty text")
			return
		}
	}
	if !hasUser {
		writeError(c, http.StatusBadRequest, "invalid_request", "a user message is required")
		return
	}
	provider, ok := api.models.Lookup(input.Model)
	if !ok {
		writeError(c, http.StatusNotFound, "model_not_found", "model not found")
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), api.timeout)
	defer cancel()
	content, err := provider.Complete(ctx, input.Messages)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		writeError(c, http.StatusGatewayTimeout, "upstream_timeout", "provider timed out")
	case ctx.Err() != nil:
		return
	case err != nil:
		writeError(c, http.StatusBadGateway, "upstream_error", "provider request failed")
	default:
		c.JSON(http.StatusOK, gin.H{
			"id": "chatcmpl-" + authRequestID(ctx), "object": "chat.completion",
			"created": time.Now().Unix(), "model": input.Model,
			"choices": []gin.H{{"index": 0, "finish_reason": "stop", "message": model.Message{
				Role: "assistant", Content: content,
			}}},
		})
	}
}
