package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"strconv"
	"time"

	"github.com/dazhongzong/agentflow/internal/billing"
	"github.com/gin-gonic/gin"
)

type observationKey struct{}

// Only the handler goroutine updates the record, including deferred cleanup.
type observation struct {
	start                        time.Time
	ttft, admit, reserve, finish time.Duration
	mode, outcome, result        string
	evidence                     billing.Evidence
	quotaFailed                  bool
}

func observed(ctx context.Context) *observation {
	o, _ := ctx.Value(observationKey{}).(*observation)
	return o
}

func recordError(c *gin.Context, code string) {
	if o := observed(c.Request.Context()); o != nil {
		o.outcome = code
	}
}

func accessLog(logger *slog.Logger, m *Metrics) gin.HandlerFunc {
	return func(c *gin.Context) {
		var raw [16]byte
		rand.Read(raw[:])
		trace := hex.EncodeToString(raw[:])
		c.Header("X-Trace-ID", trace)
		ctx := c.Request.Context()
		o := &observation{start: time.Now(), mode: "unknown"}
		chat := c.FullPath() == "/v1/chat/completions"
		if chat {
			c.Request = c.Request.WithContext(context.WithValue(ctx, observationKey{}, o))
			if m != nil {
				m.active.Inc()
				defer m.active.Dec()
			}
		}
		defer func() {
			elapsed := time.Since(o.start)
			status := c.Writer.Status()
			// Unmatched requests have no trusted route or method.
			method := c.Request.Method
			if c.FullPath() == "" {
				method = "unknown"
			}
			attrs := []slog.Attr{slog.String("request_id", authRequestID(ctx)), slog.String("trace_id", trace),
				slog.String("method", method), slog.String("route", c.FullPath()), slog.Int("status", status), slog.Duration("duration", elapsed)}
			if chat {
				switch {
				case ctx.Err() != nil:
					o.outcome = "canceled"
				case o.outcome != "":
				case status >= 400:
					o.outcome = "http_error"
				case len(c.Errors) > 0:
					o.outcome = "write_error"
				default:
					o.outcome = "ok"
				}
				if m != nil {
					m.record(o, status, elapsed)
				}
				attrs = append(attrs, slog.String("mode", o.mode), slog.String("outcome", o.outcome),
					slog.String("billing_result", o.result), slog.Bool("quota_cleanup_failed", o.quotaFailed),
					slog.String("usage_kind", o.evidence.Kind))
				if o.evidence.Kind == billing.Known {
					attrs = append(attrs, slog.Int64("input_tokens", o.evidence.Input), slog.Int64("output_tokens", o.evidence.Output))
				}
				if o.ttft > 0 {
					attrs = append(attrs, slog.Duration("ttft", o.ttft))
				}
			}
			level := slog.LevelInfo
			if o.quotaFailed || o.result == "unknown" || status >= 500 {
				level = slog.LevelWarn
			}
			logger.LogAttrs(ctx, level, "http request", attrs...)
		}()
		c.Next()
	}
}

func (m *Metrics) record(o *observation, status int, elapsed time.Duration) {
	m.requests.WithLabelValues(o.mode, strconv.Itoa(status), o.outcome).Inc()
	m.duration.WithLabelValues(o.mode).Observe(elapsed.Seconds())
	if o.admit > 0 {
		m.stage.WithLabelValues("quota_reserve").Observe(o.admit.Seconds())
	}
	if o.reserve > 0 {
		m.stage.WithLabelValues("budget_reserve").Observe(o.reserve.Seconds())
	}
	if o.finish > 0 {
		m.stage.WithLabelValues("budget_finish").Observe(o.finish.Seconds())
	}
	if o.ttft > 0 {
		m.ttft.Observe(o.ttft.Seconds())
	}
	if o.evidence.Kind == billing.Known {
		m.tokens.WithLabelValues("input").Add(float64(o.evidence.Input))
		m.tokens.WithLabelValues("output").Add(float64(o.evidence.Output))
	}
	if o.result != "" {
		m.billing.WithLabelValues(o.result).Inc()
	}
	if o.quotaFailed {
		m.cleanup.Inc()
	}
}
