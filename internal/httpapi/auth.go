package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/gin-gonic/gin"
)

const authTimeout = 3 * time.Second

type operatorContextKey struct{}
type keyPrincipalContextKey struct{}

func RegisterAuthRoutes(router *gin.Engine, service *auth.Service) {
	api := keyAPI{service: service}
	admin := router.Group("/api/v1/keys", api.requireOperator)
	admin.POST("", api.issue)
	admin.GET("", api.list)
	admin.POST("/:id/rotate", api.rotate)
	admin.POST("/:id/revoke", api.revoke)

	inference := router.Group("/v1")
	inference.GET("/models", RequireKey(service, auth.ScopeModelsRead), inferenceNotImplemented)
	inference.POST("/chat/completions", RequireKey(service, auth.ScopeChat), inferenceNotImplemented)
}

func inferenceNotImplemented(c *gin.Context) {
	writeError(c, http.StatusNotImplemented, "not_implemented", "inference is not implemented")
}

func RequireKey(service *auth.Service, scope string) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), authTimeout)
		principal, err := service.AuthenticateKey(ctx, bearer(c.Request), scope)
		cancel()
		if err != nil {
			writeAuthError(c, err)
			return
		}
		ctx = context.WithValue(c.Request.Context(), keyPrincipalContextKey{}, principal)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

func InferencePrincipal(ctx context.Context) (auth.KeyPrincipal, bool) {
	principal, ok := ctx.Value(keyPrincipalContextKey{}).(auth.KeyPrincipal)
	return principal, ok
}

type keyAPI struct {
	service *auth.Service
}

func (api keyAPI) requireOperator(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(c.Request.Context(), authTimeout)
	defer cancel()
	if c.Request.ContentLength != 0 {
		// Keep the deadline through net/http's request-body cleanup, including
		// responses that reject the request before consuming its body.
		deadline, _ := ctx.Deadline()
		if err := http.NewResponseController(c.Writer).SetReadDeadline(deadline); err != nil {
			c.Header("Connection", "close")
			writeError(c, http.StatusInternalServerError, "internal_error", "could not set request read deadline")
			return
		}
	}
	actor, err := api.service.AuthenticateOperator(ctx, bearer(c.Request), c.Query("tenant_id"))
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.Request = c.Request.WithContext(context.WithValue(ctx, operatorContextKey{}, actor))
	c.Next()
}

func (api keyAPI) issue(c *gin.Context) {
	var input struct {
		Scopes     []string `json:"scopes"`
		TTLSeconds *int64   `json:"ttl_seconds"`
	}
	if !decodeBody(c, &input, false) {
		return
	}
	seconds := int64(auth.DefaultKeyTTL / time.Second)
	if input.TTLSeconds != nil {
		seconds = *input.TTLSeconds
	}
	if seconds < 1 || seconds > int64(auth.MaxKeyTTL/time.Second) {
		writeAuthError(c, auth.ErrInvalid)
		return
	}
	ctx := c.Request.Context()
	result, err := api.service.Issue(ctx, operator(ctx), input.Scopes, time.Duration(seconds)*time.Second, authRequestID(ctx))
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.JSON(http.StatusCreated, result)
}

func (api keyAPI) list(c *gin.Context) {
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "50"))
	if err != nil {
		writeAuthError(c, auth.ErrInvalid)
		return
	}
	ctx := c.Request.Context()
	keys, err := api.service.ListKeys(ctx, operator(ctx), c.Query("after"), limit)
	if err != nil {
		writeAuthError(c, err)
		return
	}
	result := gin.H{"keys": keys}
	if len(keys) == limit {
		result["next_after"] = keys[len(keys)-1].ID
	}
	c.JSON(http.StatusOK, result)
}

func (api keyAPI) rotate(c *gin.Context) {
	var input struct {
		GraceSeconds *int64 `json:"grace_seconds"`
	}
	if !decodeBody(c, &input, true) {
		return
	}
	seconds := int64(auth.MaxGrace / time.Second)
	if input.GraceSeconds != nil {
		seconds = *input.GraceSeconds
	}
	if seconds < 0 || seconds > int64(auth.MaxGrace/time.Second) {
		writeAuthError(c, auth.ErrInvalid)
		return
	}
	ctx := c.Request.Context()
	result, err := api.service.Rotate(ctx, operator(ctx), c.Param("id"), time.Duration(seconds)*time.Second, authRequestID(ctx))
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.JSON(http.StatusCreated, result)
}

func (api keyAPI) revoke(c *gin.Context) {
	ctx := c.Request.Context()
	if err := api.service.Revoke(ctx, operator(ctx), c.Param("id"), authRequestID(ctx)); err != nil {
		writeAuthError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func operator(ctx context.Context) auth.Operator {
	actor, _ := ctx.Value(operatorContextKey{}).(auth.Operator)
	return actor
}

func authRequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

func bearer(request *http.Request) string {
	values := request.Header.Values("Authorization")
	if len(values) != 1 {
		return ""
	}
	scheme, secret, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return secret
}

func decodeBody(c *gin.Context, dst any, optional bool) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	err := decoder.Decode(dst)
	if optional && errors.Is(err, io.EOF) {
		return true
	}
	if err == nil {
		err = decoder.Decode(new(any))
		if errors.Is(err, io.EOF) {
			return true
		}
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		c.Header("Connection", "close")
		writeError(c, http.StatusRequestTimeout, "request_timeout", "request body read timed out")
		return false
	}
	writeAuthError(c, auth.ErrInvalid)
	return false
}

func writeAuthError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, auth.ErrInvalid):
		writeError(c, http.StatusBadRequest, "invalid_request", "invalid input")
	case errors.Is(err, auth.ErrUnauthenticated):
		c.Header("WWW-Authenticate", "Bearer")
		writeError(c, http.StatusUnauthorized, "invalid_credential", "invalid or expired credential")
	case errors.Is(err, auth.ErrForbidden):
		writeError(c, http.StatusForbidden, "permission_denied", "permission denied")
	case errors.Is(err, auth.ErrNotFound):
		writeError(c, http.StatusNotFound, "not_found", "resource not found")
	case errors.Is(err, auth.ErrConflict):
		writeError(c, http.StatusConflict, "conflict", "operation conflicts with current state")
	case errors.Is(err, auth.ErrUnavailable):
		writeError(c, http.StatusServiceUnavailable, "unavailable", "authentication store unavailable")
	default:
		writeError(c, http.StatusInternalServerError, "internal_error", "internal error")
	}
}

func writeError(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{
		"message": message,
		"type":    code,
		"code":    code,
	}})
}
