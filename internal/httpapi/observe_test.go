package httpapi

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/gateway"
	"github.com/dazhongzong/agentflow/internal/model"
)

func TestScrapeBoundary(t *testing.T) {
	m := NewMetrics(nil)
	r := NewObservedRouter(slog.New(slog.NewJSONHandler(io.Discard, nil)), &atomic.Bool{}, m)
	token := strings.Repeat("a", 64)
	scrape := func(want int, secrets ...string) {
		t.Helper()
		req := httptest.NewRequest("GET", "/metrics?token="+token, nil)
		for _, s := range secrets {
			req.Header.Add("Authorization", "Bearer "+s)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != want || strings.Contains(rec.Body.String(), token) || strings.Contains(rec.Body.String(), "agentflow_chat_inflight") != (want == 200) {
			t.Fatalf("unexpected scrape response %d, want %d", rec.Code, want)
		}
	}
	if m.RegisterScrape(r, "") != nil || m.RegisterScrape(r, "short") == nil || m.RegisterScrape(r, "af_key_"+token) == nil {
		t.Fatal("invalid token configuration")
	}
	scrape(404, token)
	if err := m.RegisterScrape(r, token); err != nil {
		t.Fatal(err)
	}
	scrape(401)
	scrape(401, "af_op_secret")
	scrape(401, token, token)
	scrape(200, token)
}

type blockedSink struct{ release chan struct{} }

func (w blockedSink) Write(p []byte) (int, error) { <-w.release; return len(p), nil }

func TestSlowLogSink(t *testing.T) {
	m := NewMetrics(nil)
	sink := blockedSink{make(chan struct{})}
	logger, flush := m.AccessLogger(sink)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 1100 {
			logger.Info("test")
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		close(sink.release)
		t.Fatal("blocked on sink")
	}
	close(sink.release)
	flush()
	logger.Info("late handler")
	families, err := m.registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() == "agentflow_log_dropped_total" && f.Metric[0].GetCounter().GetValue() >= 76 {
			return
		}
	}
	t.Fatal("drop count missing")
}

func TestObservedSSEErrorAfterHeaders(t *testing.T) {
	for _, content := range []string{"", "partial"} {
		provider := streamProvider{open: func(context.Context, model.CompletionRequest) (model.Stream, error) {
			first := true
			return &testStream{closed: make(chan struct{}), recv: func(context.Context) (model.Chunk, error) {
				if first {
					first = false
					return model.Chunk{Role: "assistant", Content: content}, nil
				}
				return model.Chunk{}, errors.New("private-provider")
			}}, nil
		}}
		var output bytes.Buffer
		m := NewMetrics(nil)
		r := NewObservedRouter(slog.New(slog.NewJSONHandler(&output, nil)), &atomic.Bool{}, m)
		api := inferenceAPI{service: gateway.NewService(model.NewRegistry(map[string]model.Binding{"mock": {Upstream: "internal", Provider: provider}}, map[string][]string{"": {"mock"}}), time.Second), streamLimits: streamLimits{first: time.Second, total: time.Second, write: time.Second}}
		r.POST("/v1/chat/completions", api.complete)
		s := httptest.NewServer(r)
		res := postStream(t, s, context.Background())
		b, err := io.ReadAll(res.Body)
		res.Body.Close()
		s.Close()
		if err != nil || res.StatusCode != http.StatusOK || !bytes.Contains(b, []byte("upstream_error")) || bytes.Contains(b, []byte("[DONE]")) {
			t.Fatal("expected failure after headers")
		}
		line := output.String()
		if strings.Contains(line, "private-") || strings.Contains(line, "hello") || !strings.Contains(line, "\"outcome\":\"upstream_error\"") || strings.Contains(line, "\"ttft\":") != (content != "") {
			t.Fatal("wrong redaction, outcome or first token")
		}
		families, err := m.registry.Gather()
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range families {
			if f.GetName() == "agentflow_chat_ttft_seconds" && (f.Metric[0].Histogram.GetSampleCount() == 1) != (content != "") {
				t.Fatal("role counted as token")
			}
			if f.GetName() == "agentflow_chat_inflight" && f.Metric[0].Gauge.GetValue() != 0 {
				t.Fatal("handler leaked")
			}
		}
	}
}

func TestTraceCorrelation(t *testing.T) {
	var output bytes.Buffer
	r := NewRouter(slog.New(slog.NewJSONHandler(&output, nil)), &atomic.Bool{})
	seen := map[string]bool{}
	for range 2 {
		req := httptest.NewRequest("private-method", "/private-path?key=private-query", nil)
		req.Header.Set("X-Trace-ID", "private-trace")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		trace := rec.Header().Get("X-Trace-ID")
		if _, err := hex.DecodeString(trace); err != nil || len(trace) != 32 || seen[trace] {
			t.Fatal("invalid trace ID")
		}
		seen[trace] = true
		var line map[string]any
		if strings.Contains(output.String(), "private-") || json.Unmarshal(output.Bytes(), &line) != nil ||
			line["trace_id"] != trace || line["request_id"] != rec.Header().Get("X-Request-ID") {
			t.Fatal("redaction or trace mismatch")
		}
		output.Reset()
	}
}
