//go:build integration

package httpapi

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/gateway"
	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/dazhongzong/agentflow/internal/quota"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

func quotaFixture(t *testing.T, provider model.Provider, hook redis.Hook) (*httptest.Server, *redis.Client, string) {
	t.Helper()
	return quotaServer(t, provider, hook, quota.Limits{RPM: 60, TPM: 300, Inflight: 1, GlobalInflight: 64})
}

func quotaServer(t *testing.T, provider model.Provider, hook redis.Hook, limits quota.Limits) (*httptest.Server, *redis.Client, string) {
	t.Helper()
	addr := os.Getenv("AF_REDIS_ADDR")
	if addr == "" {
		t.Fatal("AF_REDIS_ADDR is required for Redis integration tests")
	}
	options := redis.Options{Addr: addr, Password: os.Getenv("AF_REDIS_PASSWORD"), Protocol: 2, MaxRetries: -1, ContextTimeoutEnabled: true}
	client, observer := redis.NewClient(&options), redis.NewClient(&options)
	t.Cleanup(func() { _ = client.Close(); _ = observer.Close() })
	if hook != nil {
		client.AddHook(hook)
	}
	limiter, err := quota.New(client, limits)
	if err != nil {
		t.Fatal(err)
	}
	tenant := rand.Text()
	prefix := "af:quota:{" + tenant + "}:"
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := observer.Del(ctx, prefix+"windows", prefix+"requests", prefix+"inflight").Err(); err != nil {
			t.Errorf("clean Redis quota keys: %v", err)
		}
	})
	return newInferenceTestServer(t, provider, tenant, limiter, nil), observer, prefix
}

func newInferenceTestServer(t *testing.T, provider model.Provider, tenant string, limiter *quota.Limiter, budget budgetStore) *httptest.Server {
	t.Helper()
	api := inferenceAPI{
		service: gateway.NewService(model.NewRegistry(map[string]model.Binding{
			"mock": {Upstream: "mock-local", Provider: provider},
		}, map[string][]string{tenant: {"mock"}}), time.Second),
		limiter: limiter, budget: budget, readTimeout: time.Second,
		streamLimits: streamLimits{first: time.Second, total: 10 * time.Second, write: time.Second},
	}
	router := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), &atomic.Bool{})
	router.POST("/v1/chat/completions", api.boundBodyRead, func(c *gin.Context) {
		p := auth.KeyPrincipal{TenantID: tenant}
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), keyPrincipalContextKey{}, p))
	}, api.complete)
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	return server
}

const quotaRequest = "{\"model\":\"mock\",\"messages\":[{\"role\":\"user\",\"content\":\"hello\"}]}"

func quotaPost(t *testing.T, ctx context.Context, s *httptest.Server, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	return res
}

func expectQuotaCounters(t *testing.T, ctx context.Context, client *redis.Client, prefix string, wantRPM, wantTPM int) {
	t.Helper()
	fields, err := client.HGetAll(ctx, prefix+"windows").Result()
	if err != nil {
		t.Fatal(err)
	}
	rpm, tpm := 0, 0
	for k, v := range fields {
		if k == "clock" {
			continue
		}
		r, n, ok := strings.Cut(v, ":")
		if !ok {
			t.Fatal("malformed quota counters")
		}
		rr, err := strconv.Atoi(r)
		if err != nil {
			t.Fatal(err)
		}
		nn, err := strconv.Atoi(n)
		if err != nil {
			t.Fatal(err)
		}
		rpm, tpm = rpm+rr, tpm+nn
	}
	if rpm != wantRPM || tpm != wantTPM {
		t.Fatalf("quota counters = %d/%d, want %d/%d", rpm, tpm, wantRPM, wantTPM)
	}
}

func TestQuotaClusterOverload(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	limits := quota.Limits{RPM: 60, TPM: 300, Inflight: 4, GlobalInflight: 1}
	server, client, prefix := quotaServer(t, model.Mock{}, nil, limits)
	q, err := quota.New(client, limits)
	if err != nil {
		t.Fatal(err)
	}
	other := rand.Text()
	defer func() {
		if err := client.Del(ctx, "af:quota:{"+other+"}:windows", "af:quota:{"+other+"}:requests", "af:quota:{"+other+"}:inflight").Err(); err != nil {
			t.Error(err)
		}
	}()
	if err := q.Reserve(ctx, other, "held"); err != nil {
		t.Fatal(err)
	}
	defer q.Settle(ctx, other, "held", 0)
	res := quotaPost(t, ctx, server, streamRequest)
	data, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 503 || !strings.Contains(string(data), "cluster_overloaded") {
		t.Fatalf("status=%d body=%s err=%v", res.StatusCode, data, err)
	}
	expectQuotaCounters(t, ctx, client, prefix, 0, 0)
	if err := q.Settle(ctx, other, "held", 0); err != nil {
		t.Fatal(err)
	}
	next := quotaPost(t, ctx, server, quotaRequest)
	if next.StatusCode != 200 {
		t.Fatalf("slot unavailable after settlement: %d", next.StatusCode)
	}
}

func TestQuotaStreamCancellationAndHiddenUsage(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	closed := make(chan struct{})
	var opens atomic.Int32
	p := streamProvider{open: func(ctx context.Context, req model.CompletionRequest) (model.Stream, error) {
		if opens.Add(1) > 1 {
			return (model.Mock{}).OpenStream(ctx, req)
		}
		first := true
		return &testStream{closed: closed, recv: func(ctx context.Context) (model.Chunk, error) {
			if first {
				first = false
				return model.Chunk{Content: "partial"}, nil
			}
			<-ctx.Done()
			return model.Chunk{}, ctx.Err()
		}}, nil
	}}
	server, observer, prefix := quotaFixture(t, p, nil)
	requestCtx, abort := context.WithCancel(ctx)
	defer abort()
	live := quotaPost(t, requestCtx, server, streamRequest)
	if live.StatusCode != 200 {
		t.Fatalf("stream status=%d", live.StatusCode)
	}
	denied := quotaPost(t, ctx, server, quotaRequest)
	if denied.StatusCode != 429 {
		t.Fatalf("active stream did not hold quota, status=%d", denied.StatusCode)
	}
	abort()
	awaitSignal(t, closed)
	for {
		count, err := observer.ZCard(ctx, prefix+"inflight").Result()
		if err != nil {
			t.Fatal(err)
		}
		if count == 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	expectQuotaCounters(t, ctx, observer, prefix, 1, 8)
	noUsage := strings.Replace(streamRequest, "\"include_usage\":true", "\"include_usage\":false", 1)
	second := quotaPost(t, ctx, server, noUsage)
	body, err := io.ReadAll(second.Body)
	if err != nil || second.StatusCode != 200 || strings.Contains(string(body), "\"usage\"") || !strings.Contains(string(body), "data: [DONE]") {
		t.Fatalf("status=%d body=%q err=%v", second.StatusCode, body, err)
	}
	expectQuotaCounters(t, ctx, observer, prefix, 2, 11)
}

type dropReserveReply struct {
	dropped atomic.Bool
}

func (*dropReserveReply) DialHook(next redis.DialHook) redis.DialHook { return next }
func (*dropReserveReply) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func (h *dropReserveReply) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		err := next(ctx, cmd)
		if err == nil && (cmd.Name() == "eval" || cmd.Name() == "evalsha") && h.dropped.CompareAndSwap(false, true) {
			return errors.New("test lost Redis admission reply")
		}
		return err
	}
}

func TestQuotaUnknownAdmissionNeverCallsProvider(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var calls atomic.Int32
	p := providerFunc(func(context.Context, model.CompletionRequest) (model.CompletionResponse, error) {
		calls.Add(1)
		return model.CompletionResponse{}, nil
	})
	hook := &dropReserveReply{}
	server, observer, prefix := quotaFixture(t, p, hook)
	res := quotaPost(t, ctx, server, quotaRequest)
	_, err := io.Copy(io.Discard, res.Body)
	if err != nil || res.StatusCode != 503 || !hook.dropped.Load() || calls.Load() != 0 {
		t.Fatalf("status=%d err=%v dropped=%t calls=%d", res.StatusCode, err, hook.dropped.Load(), calls.Load())
	}
	expectQuotaCounters(t, ctx, observer, prefix, 1, 0)
	if n, err := observer.ZCard(ctx, prefix+"inflight").Result(); err != nil || n != 0 {
		t.Fatalf("uncertain reservation was not released: %d (%v)", n, err)
	}
}

func TestQuotaUnarySettlement(t *testing.T) {
	for _, tc := range []struct {
		name   string
		usage  model.Usage
		err    error
		status int
		tpm    int
	}{
		{"credible usage", model.Usage{PromptTokens: 2, CompletionTokens: 9, TotalTokens: 11}, nil, 200, 11},
		{"untrusted usage", model.Usage{TotalTokens: 5}, nil, 200, 8},
		{"not executed", model.Usage{}, model.ErrNotExecuted, 502, 0},
		{"uncertain execution", model.Usage{}, io.ErrUnexpectedEOF, 502, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			p := providerFunc(func(context.Context, model.CompletionRequest) (model.CompletionResponse, error) {
				return model.CompletionResponse{Content: "done", Usage: tc.usage}, tc.err
			})
			server, observer, prefix := quotaFixture(t, p, nil)
			res := quotaPost(t, ctx, server, quotaRequest)
			if _, err := io.Copy(io.Discard, res.Body); err != nil || res.StatusCode != tc.status {
				t.Fatalf("status=%d (%v), want %d", res.StatusCode, err, tc.status)
			}
			expectQuotaCounters(t, ctx, observer, prefix, 1, tc.tpm)
		})
	}
}

type doneObserver struct {
	http.ResponseWriter
	onDone func()
}

func (w doneObserver) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w doneObserver) Flush()                      { w.ResponseWriter.(http.Flusher).Flush() }
func (w doneObserver) Write(data []byte) (int, error) {
	if strings.Contains(string(data), "data: [DONE]") {
		w.onDone()
	}
	return w.ResponseWriter.Write(data)
}

func TestQuotaReleasedBeforeStreamDone(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	server, observer, prefix := quotaFixture(t, model.Mock{}, nil)
	var seen atomic.Bool
	// Inspect the lease synchronously, before the client can see DONE.
	wrapped := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		server.Config.Handler.ServeHTTP(doneObserver{w, func() {
			seen.Store(true)
			if n, err := observer.ZCard(ctx, prefix+"inflight").Result(); err != nil || n != 0 {
				t.Errorf("inflight at DONE = %d, want 0 (err=%v)", n, err)
			}
		}}, r)
	}))
	defer wrapped.Close()
	res := quotaPost(t, ctx, wrapped, streamRequest)
	body, err := io.ReadAll(res.Body)
	if err != nil || !seen.Load() || !strings.Contains(string(body), "data: [DONE]") {
		t.Fatalf("stream completion: %q, %v", body, err)
	}
}
