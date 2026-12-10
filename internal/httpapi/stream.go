package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/dazhongzong/agentflow/internal/gateway"
	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/gin-gonic/gin"
)

// Gin consumes http.ErrAbortHandler, so pass an internal signal to its recovery callback.
type abortInferenceStream struct{}

type streamLimits struct {
	first, total, write time.Duration
}

func (api inferenceAPI) stream(c *gin.Context, call gateway.Call) {
	request := c.Request.Context()
	controller := http.NewResponseController(c.Writer)
	// The request body has reached EOF. A leftover read deadline would also
	// time out net/http's disconnect detection during a long stream.
	if err := controller.SetReadDeadline(time.Time{}); err != nil {
		writeInferenceError(c, gateway.ErrUpstream)
		return
	}
	total, cancelTotal := context.WithTimeout(request, api.streamLimits.total)
	defer cancelTotal()
	ctx, cancel := context.WithCancelCause(total)
	defer cancel(nil)
	first := time.AfterFunc(api.streamLimits.first, func() { cancel(gateway.ErrTimeout) })
	defer first.Stop()

	stream, err := call.OpenStream(ctx)
	if stream != nil {
		defer func() { cancel(nil); _ = stream.Close() }()
	}
	if err != nil || stream == nil {
		api.streamFailure(c, ctx, err)
		return
	}
	created := time.Now().Unix()
	id := "chatcmpl-" + authRequestID(request)
	var end streamEnd
	for {
		chunk, err := stream.Recv(ctx)
		if err != nil {
			api.streamFailure(c, ctx, err)
			return
		}
		if !end.accept(chunk) {
			api.streamFailure(c, ctx, gateway.ErrUpstream)
			return
		}
		frame, err := streamFrame(id, created, call, chunk)
		if err != nil {
			api.streamFailure(c, ctx, err)
			return
		}
		if err := ctx.Err(); err != nil {
			api.streamFailure(c, ctx, err)
			return
		}
		if len(frame) == 0 {
			continue
		}
		if !c.Writer.Written() {
			if !first.Stop() {
				cancel(gateway.ErrTimeout)
			}
			if err := ctx.Err(); err != nil {
				api.streamFailure(c, ctx, err)
				return
			}
			c.Header("Content-Type", "text/event-stream")
			c.Header("Cache-Control", "no-cache")
		}
		if err := api.writeSSE(c, ctx, frame); err != nil {
			if c.Writer.Written() {
				panic(abortInferenceStream{})
			}
			c.Writer.Header().Del("Content-Type")
			api.streamFailure(c, ctx, err)
			return
		}
		if chunk.Done {
			return
		}
	}
}

// A successful single-choice stream finishes once before DONE. Usage, when
// supplied, belongs to the finish event or a separate event before DONE.
type streamEnd struct {
	finished  bool
	usageSeen bool
}

func (s *streamEnd) accept(chunk model.Chunk) bool {
	if chunk.Done {
		return s.finished && chunk.Role == "" && chunk.Content == "" && chunk.FinishReason == "" && chunk.Usage == nil
	}
	if s.finished && (chunk.Role != "" || chunk.Content != "" || chunk.FinishReason != "") {
		return false
	}
	if chunk.FinishReason != "" {
		switch strings.TrimSpace(chunk.FinishReason) {
		case "", "tool_calls", "function_call":
			return false
		}
		s.finished = true
	}
	if chunk.Usage != nil {
		if !s.finished || s.usageSeen {
			return false
		}
		s.usageSeen = true
	}
	return true
}

func streamFrame(id string, created int64, call gateway.Call, chunk model.Chunk) ([]byte, error) {
	if chunk.Done {
		return []byte("data: [DONE]\n\n"), nil
	}
	choices := make([]gin.H, 0, 1)
	if chunk.Role != "" || chunk.Content != "" || chunk.FinishReason != "" {
		delta := gin.H{}
		if chunk.Role != "" {
			delta["role"] = chunk.Role
		}
		if chunk.Content != "" {
			delta["content"] = chunk.Content
		}
		var finish any
		if chunk.FinishReason != "" {
			finish = chunk.FinishReason
		}
		choices = append(choices, gin.H{"index": 0, "delta": delta, "finish_reason": finish})
	}
	result := gin.H{"id": id, "object": "chat.completion.chunk", "created": created, "model": call.Model, "choices": choices}
	if call.IncludeUsage && chunk.Usage != nil {
		result["usage"] = chunk.Usage
	} else if len(choices) == 0 {
		return nil, nil
	}
	return encodeSSE(result)
}

func encodeSSE(value any) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if len(data)+len("data: ") > model.MaxSSELine {
		return nil, gateway.ErrUpstream
	}
	frame := append([]byte("data: "), data...)
	return append(frame, '\n', '\n'), nil
}

func (api inferenceAPI) writeSSE(c *gin.Context, ctx context.Context, frame []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline := time.Now().Add(api.streamLimits.write)
	if total, ok := ctx.Deadline(); ok && total.Before(deadline) {
		deadline = total
	}
	transport := http.ResponseWriter(c.Writer)
	if wrapper, ok := transport.(interface{ Unwrap() http.ResponseWriter }); ok {
		transport = wrapper.Unwrap()
	}
	controller := http.NewResponseController(transport)
	if err := controller.SetWriteDeadline(deadline); err != nil {
		return err
	}
	if _, err := c.Writer.Write(frame); err != nil {
		return err
	}
	if err := controller.Flush(); err != nil {
		return err
	}
	return controller.SetWriteDeadline(time.Time{})
}

func (api inferenceAPI) streamFailure(c *gin.Context, ctx context.Context, err error) {
	if c.Request.Context().Err() != nil {
		if c.Writer.Written() {
			panic(abortInferenceStream{})
		}
		return
	}
	mapped := gateway.ErrUpstream
	if errors.Is(context.Cause(ctx), gateway.ErrTimeout) || errors.Is(ctx.Err(), context.DeadlineExceeded) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		mapped = gateway.ErrTimeout
	}
	if !c.Writer.Written() {
		writeInferenceError(c, mapped)
		return
	}
	code := "upstream_error"
	if mapped == gateway.ErrTimeout {
		code = "upstream_timeout"
	}
	frame, encodeErr := encodeSSE(gin.H{"error": gin.H{"message": mapped.Error(), "type": code, "code": code}})
	if encodeErr != nil || api.writeSSE(c, ctx, frame) != nil {
		panic(abortInferenceStream{})
	}
}
