package httpapi

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/billing"
	"github.com/dazhongzong/agentflow/internal/gateway"
	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/dazhongzong/agentflow/internal/quota"
	"github.com/gin-gonic/gin"
)

const inferenceBodyLimit = 1 << 20

// GatewayLimit shares one non-queueing gate across tenants and models.
// Hold the slot through authentication, streaming and deferred cleanup.
func GatewayLimit(maxInflight int, metrics *Metrics) gin.HandlerFunc {
	slots := make(chan struct{}, maxInflight)
	return func(c *gin.Context) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			if metrics != nil {
				metrics.gatewayInflight.Inc()
				defer metrics.gatewayInflight.Dec()
			}
			c.Next()
		default:
			if c.Request.ProtoMajor == 1 && c.Request.ContentLength != 0 {
				// Skip HTTP/1's pre-response drain and bound any final Body.Close
				// read. The original body deadline remains if shortening fails.
				c.Header("Connection", "close")
				_ = http.NewResponseController(c.Writer).SetReadDeadline(time.Now())
			}
			writeError(c, http.StatusServiceUnavailable, "gateway_overloaded", "gateway is busy")
		}
	}
}

func RegisterInferenceRoutes(router *gin.Engine, limit gin.HandlerFunc, service *auth.Service, inference *gateway.Service, limiter *quota.Limiter, budget budgetStore) {
	api := inferenceAPI{service: inference, limiter: limiter, budget: budget, readTimeout: 10 * time.Second, streamLimits: streamLimits{first: 15 * time.Second, total: 120 * time.Second, write: 5 * time.Second}}
	group := router.Group("/v1")
	group.GET("/models", RequireKey(service, auth.ScopeModelsRead), api.list)
	group.POST("/chat/completions", api.boundBodyRead, limit, RequireKey(service, auth.ScopeChat), api.complete)
}

type inferenceAPI struct {
	service      *gateway.Service
	limiter      *quota.Limiter
	budget       budgetStore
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
		if principal.Blocks(id) {
			continue
		}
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
	if principal.Blocks(call.Model) {
		writeError(c, 404, "model_not_found", "model not found")
		return
	}
	o := observed(ctx)
	if o != nil {
		o.model = call.Model
		o.localQwen = model.IsQwen(call.Model)
		o.mode = "json"
		if call.Stream {
			o.mode = "sse"
		}
	}
	estimate, version := quota.MockEstimate, billing.MockPriceVersion
	if model.IsQwen(call.Model) {
		estimate, version = model.QwenInput+model.QwenOutput, billing.QwenVersion
	}
	id := authRequestID(ctx)
	// Keep each Redis admission independent. Only the immutable ledger shares the logical ID.
	ledgerID := id
	if keys := c.Request.Header.Values("Idempotency-Key"); len(keys) > 0 {
		if len(keys) != 1 || !auth.ValidID(keys[0]) || api.budget == nil {
			writeError(c, 400, "invalid_idempotency_key", "expected one UUID")
			return
		}
		ledgerID = "idem-" + strings.ToLower(keys[0])
		c.Header("X-Ledger-ID", ledgerID)
	}
	accounting := requestAccounting{
		request: ctx, budget: api.budget, tenant: principal.TenantID,
		id: ledgerID, evidence: billing.Evidence{Kind: billing.NotExecuted},
	}
	settle := func() {}
	if api.limiter != nil {
		reserve, cancel := context.WithTimeout(ctx, time.Second)
		started := time.Now()
		limiter := api.limiter
		if a := call.Allowance; a.RPM != 0 {
			limiter = limiter.WithLimits(a.RPM, a.TPM, a.Inflight)
		}
		err := limiter.ReserveTokens(reserve, principal.TenantID, id, estimate)
		if o != nil {
			o.admit = time.Since(started)
		}
		cancel()
		if err != nil {
			if errors.Is(err, quota.ErrUnavailable) {
				// The Redis reply may have been lost after admission. Never dispatch.
				defer api.settleQuota(ctx, principal.TenantID, id, &accounting.evidence)
			}
			writeInferenceError(c, err)
			return
		}
		settle = sync.OnceFunc(func() {
			api.settleQuota(ctx, principal.TenantID, id, &accounting.evidence)
		})
		defer settle()
	}
	if api.budget != nil {
		reserve, cancel := context.WithTimeout(ctx, time.Second)
		started := time.Now()
		err := api.budget.Reserve(reserve, principal.TenantID, ledgerID, call.Model, version)
		if o != nil {
			o.reserve = time.Since(started)
		}
		cancel()
		if o != nil && err != nil {
			o.result = "unknown"
			if errors.Is(err, billing.ErrBudget) {
				o.result = "denied"
			}
		}
		if err != nil {
			if ledgerID != id && (errors.Is(err, billing.ErrReplay) || errors.Is(err, billing.ErrConflict)) {
				if o != nil {
					o.result = "denied"
				}
				writeError(c, 409, "duplicate_request", "already reserved; check billing")
				return
			}
			writeInferenceError(c, err)
			return
		}
		defer accounting.cleanup()
	}
	if ctx.Err() != nil {
		return
	}
	if call.Stream {
		api.stream(c, call, &accounting, settle)
		return
	}
	accounting.evidence = billing.Evidence{Kind: billing.Unknown}
	response, err := api.service.Complete(ctx, call)
	if knownNotExecuted(err) {
		accounting.evidence = billing.Evidence{Kind: billing.NotExecuted}
	} else {
		accounting.evidence = usageEvidence(&response.Usage)
	}
	if persistErr := accounting.persist(); persistErr != nil {
		writeInferenceError(c, persistErr)
		return
	}
	if err != nil {
		writeInferenceError(c, err)
		return
	}
	settle()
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
	case errors.Is(err, model.ErrInputLimit):
		writeError(c, 400, "invalid_request", "input exceeds model token limit")
	case errors.Is(err, gateway.ErrInvalid):
		writeError(c, http.StatusBadRequest, "invalid_request", "unsupported or invalid inference request")
	case errors.Is(err, gateway.ErrModelNotFound):
		writeError(c, http.StatusNotFound, "model_not_found", "model not found")
	case errors.Is(err, billing.ErrBudget):
		writeError(c, http.StatusPaymentRequired, "insufficient_budget", "insufficient mock budget")
	case errors.Is(err, billing.ErrUnavailable), errors.Is(err, billing.ErrReplay),
		errors.Is(err, billing.ErrConflict), errors.Is(err, billing.ErrInvalid), errors.Is(err, billing.ErrNotFound):
		writeError(c, http.StatusServiceUnavailable, "billing_unavailable", "billing unavailable")
	case errors.Is(err, quota.ErrGlobalExceeded):
		writeError(c, http.StatusServiceUnavailable, "cluster_overloaded", "inference cluster is busy")
	case errors.Is(err, quota.ErrExceeded):
		writeError(c, http.StatusTooManyRequests, "quota_exceeded", "tenant quota exceeded")
	case errors.Is(err, quota.ErrDuplicate), errors.Is(err, quota.ErrUnavailable):
		writeError(c, http.StatusServiceUnavailable, "quota_unavailable", "tenant quota unavailable")
	case errors.Is(err, gateway.ErrUnavailable):
		writeError(c, http.StatusServiceUnavailable, "model_unavailable", "no model endpoint available")
	case errors.Is(err, gateway.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		writeError(c, http.StatusGatewayTimeout, "upstream_timeout", "provider timed out")
	case errors.Is(err, context.Canceled):
		recordError(c, "canceled")
		return
	default:
		writeError(c, http.StatusBadGateway, "upstream_error", "provider request failed")
	}
}

func (api inferenceAPI) settleQuota(request context.Context, tenant, id string, evidence *billing.Evidence) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(request), time.Second)
	defer cancel()
	actual := quota.UnknownUsage
	switch evidence.Kind {
	case billing.NotExecuted:
		actual = 0
	case billing.Known:
		actual = int(evidence.Input + evidence.Output)
	}
	if err := api.limiter.Settle(ctx, tenant, id, actual); err != nil {
		if o := observed(request); o != nil {
			o.quotaFailed = true
		}
	}
}

func knownNotExecuted(err error) bool {
	return errors.Is(err, model.ErrNotExecuted) || errors.Is(err, gateway.ErrUnavailable)
}

func usageEvidence(usage *model.Usage) billing.Evidence {
	if usage == nil || usage.TotalTokens <= 0 || int64(usage.TotalTokens) > billing.MaxTokens ||
		usage.PromptTokens < 0 || usage.PromptTokens > usage.TotalTokens ||
		usage.CompletionTokens != usage.TotalTokens-usage.PromptTokens {
		return billing.Evidence{Kind: billing.Unknown}
	}
	return billing.Evidence{Kind: billing.Known, Input: int64(usage.PromptTokens), Output: int64(usage.CompletionTokens)}
}
