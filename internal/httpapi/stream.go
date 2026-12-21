package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/dazhongzong/agentflow/internal/billing"
	"github.com/dazhongzong/agentflow/internal/gateway"
	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/gin-gonic/gin"
)

// Gin consumes http.ErrAbortHandler, so pass an internal signal to its recovery callback.
type abortInferenceStream struct{}

type streamLimits struct {
	first, total, write time.Duration
}

func (api inferenceAPI) stream(c *gin.Context, call gateway.Call, accounting *requestAccounting, settleQuota func()) {
	request := c.Request.Context()
	controller := http.NewResponseController(c.Writer)
	// The request body has reached EOF. A leftover read deadline would also
	// time out net/http's disconnect detection during a long stream.
	if err := controller.SetReadDeadline(time.Time{}); err != nil {
		if err := accounting.persist(); err != nil {
			writeInferenceError(c, err)
		} else {
			writeInferenceError(c, gateway.ErrUpstream)
		}
		return
	}
	total, cancelTotal := context.WithTimeout(request, api.streamLimits.total)
	defer cancelTotal()
	ctx, cancel := context.WithCancelCause(total)
	defer cancel(nil)
	first := time.AfterFunc(api.streamLimits.first, func() { cancel(context.DeadlineExceeded) })
	defer first.Stop()

	accounting.evidence = billing.Evidence{Kind: billing.Unknown}
	stream, err := call.OpenStream(ctx)
	if stream != nil {
		defer func() {
			if stream != nil {
				cancel(nil)
				_ = stream.Close()
			}
		}()
	}
	defer accounting.cleanup()
	fail := func(err error) {
		if persistErr := accounting.persist(); persistErr != nil {
			err = persistErr
		}
		api.streamFailure(c, ctx, err)
	}
	if err != nil || stream == nil {
		if stream == nil && knownNotExecuted(err) {
			accounting.evidence = billing.Evidence{Kind: billing.NotExecuted}
		}
		fail(err)
		return
	}
	created := time.Now().Unix()
	id := "chatcmpl-" + authRequestID(request)
	var end model.StreamEnd
	usage := billing.Evidence{Kind: billing.Unknown}
	for {
		chunk, err := stream.Recv(ctx)
		if err != nil {
			fail(err)
			return
		}
		if !end.Accept(chunk) {
			fail(gateway.ErrUpstream)
			return
		}
		if chunk.Usage != nil {
			usage = usageEvidence(chunk.Usage)
		}
		if chunk.Done {
			accounting.evidence = usage
			if err := accounting.persist(); err != nil {
				api.streamFailure(c, ctx, err)
				return
			}
			// A client may start its next request as soon as DONE is visible.
			// Release the endpoint before returning the tenant slot.
			completed := stream
			stream = nil
			_ = completed.Close()
			settleQuota()
		}
		frame, err := streamFrame(id, created, call, chunk)
		if err != nil {
			fail(err)
			return
		}
		if err := ctx.Err(); err != nil {
			fail(err)
			return
		}
		if len(frame) == 0 {
			continue
		}
		if !c.Writer.Written() {
			if !first.Stop() {
				cancel(context.DeadlineExceeded)
			}
			if err := ctx.Err(); err != nil {
				fail(err)
				return
			}
			c.Header("Content-Type", "text/event-stream")
			c.Header("Cache-Control", "no-cache")
		}
		if err := api.writeSSE(c, ctx, frame); err != nil {
			recordError(c, "write_error")
			if c.Writer.Written() {
				panic(abortInferenceStream{})
			}
			c.Writer.Header().Del("Content-Type")
			fail(err)
			return
		}
		if o := observed(request); o != nil && chunk.Content != "" && o.ttft == 0 {
			o.ttft = time.Since(o.start)
		}
		if chunk.Done {
			return
		}
	}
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
	if o := observed(ctx); o != nil {
		start := time.Now()
		defer func() { o.write += time.Since(start) }()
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
	if errors.Is(err, billing.ErrUnavailable) {
		mapped = billing.ErrUnavailable
	} else if errors.Is(err, model.ErrInputLimit) {
		mapped = model.ErrInputLimit
	} else if errors.Is(err, gateway.ErrUnavailable) {
		mapped = gateway.ErrUnavailable
	}
	if mapped != billing.ErrUnavailable && (errors.Is(context.Cause(ctx), context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded)) {
		mapped = gateway.ErrTimeout
	}
	if !c.Writer.Written() {
		writeInferenceError(c, mapped)
		return
	}
	code := "upstream_error"
	if mapped == gateway.ErrTimeout {
		code = "upstream_timeout"
	} else if mapped == billing.ErrUnavailable {
		code = "billing_unavailable"
	}
	recordError(c, code)
	frame, encodeErr := encodeSSE(gin.H{"error": gin.H{"message": mapped.Error(), "type": code, "code": code}})
	if encodeErr != nil || api.writeSSE(c, ctx, frame) != nil {
		panic(abortInferenceStream{})
	}
}
