package httpapi

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/gateway"
	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/dazhongzong/agentflow/internal/routing"
	"github.com/gin-gonic/gin"
)

const streamRequest = `{"model":"mock","messages":[{"role":"user","content":"hello"}],"stream":true,"stream_options":{"include_usage":true}}`

type streamProvider struct {
	model.Mock
	open func(context.Context, model.CompletionRequest) (model.Stream, error)
}

func (p streamProvider) OpenStream(ctx context.Context, req model.CompletionRequest) (model.Stream, error) {
	return p.open(ctx, req)
}

type testStream struct {
	recv   func(context.Context) (model.Chunk, error)
	closed chan struct{}
}

func (s *testStream) Recv(ctx context.Context) (model.Chunk, error) { return s.recv(ctx) }
func (s *testStream) Close() error                                  { close(s.closed); return nil }

func streamServer(provider model.Provider, limits streamLimits) *httptest.Server {
	api := inferenceAPI{
		service: gateway.NewService(model.NewRegistry(map[string]model.Binding{
			"mock": {Upstream: "mock-local", Provider: provider},
		}, map[string][]string{"": {"mock"}}), 30*time.Second),
		readTimeout: 100 * time.Millisecond, streamLimits: limits,
	}
	router := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), &atomic.Bool{})
	router.POST("/v1/chat/completions", api.boundBodyRead, api.complete)
	return httptest.NewUnstartedServer(router)
}

func postStream(t *testing.T, s *httptest.Server, ctx context.Context) *http.Response {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL+"/v1/chat/completions", strings.NewReader(streamRequest))
	if err != nil {
		t.Fatal(err)
	}
	response, err := s.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func awaitSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("stream cleanup or progress timed out")
	}
}

func TestStreamFlushAndShutdownDrain(t *testing.T) {
	release := make(chan struct{})
	closed := make(chan struct{})
	count := 0
	provider := streamProvider{open: func(ctx context.Context, req model.CompletionRequest) (model.Stream, error) {
		if req.Model != "mock-local" {
			return nil, errors.New("wrong mapped model")
		}
		return &testStream{closed: closed, recv: func(ctx context.Context) (model.Chunk, error) {
			count++
			switch count {
			case 1:
				return model.Chunk{Role: "assistant", Content: "first"}, nil
			case 2:
				select {
				case <-release:
					return model.Chunk{FinishReason: "stop"}, nil
				case <-ctx.Done():
					return model.Chunk{}, ctx.Err()
				}
			case 3:
				return model.Chunk{Done: true}, nil
			default:
				return model.Chunk{}, errors.New("Recv after DONE")
			}
		}}, nil
	}}
	s := streamServer(provider, streamLimits{first: 150 * time.Millisecond, total: 4 * time.Second, write: time.Second})
	s.Start()
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	response := postStream(t, s, ctx)
	defer response.Body.Close()
	if response.StatusCode != 200 || response.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream status=%d headers=%v", response.StatusCode, response.Header)
	}
	reader := bufio.NewReader(response.Body)
	line, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(line, "\"content\":\"first\"") {
		t.Fatalf("first event did not flush: %q %v", line, err)
	}
	shutdown := make(chan error, 1)
	go func() { shutdown <- s.Config.Shutdown(ctx) }()
	// The stream must outlive both the first-event and the request-body deadlines.
	select {
	case err := <-shutdown:
		t.Fatalf("shutdown raced active stream: %v", err)
	case <-time.After(230 * time.Millisecond):
	}
	close(release)
	rest, err := io.ReadAll(reader)
	if err != nil || !strings.Contains(string(rest), "data: [DONE]") || !strings.Contains(string(rest), "\"finish_reason\":\"stop\"") {
		t.Fatalf("incomplete stream: %q %v", rest, err)
	}
	awaitSignal(t, closed)
	select {
	case err := <-shutdown:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestStreamShutdownTimeoutForcesClose(t *testing.T) {
	waiting := make(chan struct{})
	closed := make(chan struct{})
	canceled := make(chan error, 1)
	provider := streamProvider{open: func(context.Context, model.CompletionRequest) (model.Stream, error) {
		first := true
		return &testStream{closed: closed, recv: func(ctx context.Context) (model.Chunk, error) {
			if first {
				first = false
				return model.Chunk{Content: "first"}, nil
			}
			close(waiting)
			<-ctx.Done()
			canceled <- ctx.Err()
			return model.Chunk{}, ctx.Err()
		}}, nil
	}}
	s := streamServer(provider, streamLimits{first: time.Second, total: 10 * time.Second, write: time.Second})
	s.Start()
	defer s.Close()
	defer s.Config.Close()
	clientCtx, cancelClient := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelClient()
	response := postStream(t, s, clientCtx)
	defer response.Body.Close()
	awaitSignal(t, waiting)

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancelShutdown()
	if err := s.Config.Shutdown(shutdownCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Shutdown error = %v, want deadline exceeded", err)
	}
	select {
	case err := <-canceled:
		t.Fatalf("provider canceled before force close: %v", err)
	default:
	}
	// Mirror cmd/api's fallback once Shutdown runs out of time.
	if err := s.Config.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-canceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("provider context error = %v, want canceled", err)
		}
	case <-clientCtx.Done():
		t.Fatal("provider context remained active after Server.Close")
	}
	awaitSignal(t, closed)
	body, err := io.ReadAll(response.Body)
	if response.StatusCode != 200 || err == nil || errors.Is(err, context.DeadlineExceeded) ||
		!strings.Contains(string(body), "first") || strings.Contains(string(body), "[DONE]") {
		t.Fatalf("status = %d, body = %q, error = %v", response.StatusCode, body, err)
	}
}

func TestStreamFinishSequence(t *testing.T) {
	text := model.Chunk{Content: "hello"}
	finish := model.Chunk{FinishReason: "stop"}
	usage := model.Chunk{Usage: &model.Usage{TotalTokens: 3}}
	done := model.Chunk{Done: true}
	for _, tc := range []struct {
		name      string
		chunks    []model.Chunk
		status    int
		success   bool
		wantUsage bool
	}{
		{"done first", []model.Chunk{done}, 502, false, false},
		{"missing finish", []model.Chunk{text, done}, 200, false, false},
		{"duplicate finish", []model.Chunk{finish, finish, done}, 200, false, false},
		{"content after finish", []model.Chunk{finish, text, done}, 200, false, false},
		{"missing done after finish", []model.Chunk{text, finish}, 200, false, false},
		{"early usage", []model.Chunk{usage, finish, done}, 502, false, false},
		{"duplicate usage", []model.Chunk{finish, usage, usage, done}, 200, false, true},
		{"valid without usage", []model.Chunk{text, finish, done}, 200, true, false},
		{"valid with usage", []model.Chunk{text, finish, usage, done}, 200, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chunks := tc.chunks
			closed := make(chan struct{})
			provider := streamProvider{open: func(context.Context, model.CompletionRequest) (model.Stream, error) {
				return &testStream{closed: closed, recv: func(context.Context) (model.Chunk, error) {
					if len(chunks) == 0 {
						return model.Chunk{}, io.ErrUnexpectedEOF
					}
					chunk := chunks[0]
					chunks = chunks[1:]
					return chunk, nil
				}}, nil
			}}
			s := streamServer(provider, streamLimits{first: time.Second, total: 3 * time.Second, write: time.Second})
			s.Start()
			defer s.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			response := postStream(t, s, ctx)
			defer response.Body.Close()
			raw, err := io.ReadAll(response.Body)
			body := string(raw)
			if err != nil || response.StatusCode != tc.status ||
				strings.Contains(body, "data: [DONE]") != tc.success ||
				strings.Contains(body, "upstream_error") == tc.success ||
				strings.Contains(body, "\"usage\"") != tc.wantUsage {
				t.Fatalf("status = %d, body = %q, error = %v", response.StatusCode, body, err)
			}
			if tc.success {
				finishIndex := strings.Index(body, "\"finish_reason\":\"stop\"")
				doneIndex := strings.Index(body, "data: [DONE]")
				if finishIndex < 0 || finishIndex >= doneIndex {
					t.Fatalf("finish event must precede DONE: %q", body)
				}
			}
			awaitSignal(t, closed)
		})
	}
}

func TestStreamFailures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		first    bool
		late     bool
		total    time.Duration
		status   int
		expected string
	}{
		{"before headers", false, false, time.Second, 502, "upstream_error"},
		{"first deadline", false, true, time.Second, 504, "upstream_timeout"},
		{"missing done", true, false, time.Second, 200, "upstream_error"},
		{"total deadline", true, true, 150 * time.Millisecond, 200, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			closed := make(chan struct{})
			count := 0
			provider := streamProvider{open: func(context.Context, model.CompletionRequest) (model.Stream, error) {
				return &testStream{closed: closed, recv: func(ctx context.Context) (model.Chunk, error) {
					count++
					if tc.first && count == 1 {
						return model.Chunk{Content: "partial"}, nil
					}
					if tc.late {
						<-ctx.Done()
						return model.Chunk{}, ctx.Err()
					}
					return model.Chunk{}, io.ErrUnexpectedEOF
				}}, nil
			}}
			s := streamServer(provider, streamLimits{first: 100 * time.Millisecond, total: tc.total, write: time.Second})
			s.Start()
			defer s.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			res := postStream(t, s, ctx)
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if res.StatusCode != tc.status || strings.Contains(string(body), "[DONE]") ||
				(tc.expected != "" && (err != nil || !strings.Contains(string(body), tc.expected))) ||
				(tc.expected == "" && err == nil) {
				t.Fatalf("status=%d body=%q error=%v", res.StatusCode, body, err)
			}
			awaitSignal(t, closed)
		})
	}
}

func TestStreamClientCancel(t *testing.T) {
	entered := make(chan struct{})
	closed := make(chan struct{})
	count := 0
	provider := streamProvider{open: func(context.Context, model.CompletionRequest) (model.Stream, error) {
		return &testStream{closed: closed, recv: func(ctx context.Context) (model.Chunk, error) {
			count++
			if count == 1 {
				return model.Chunk{Content: "first"}, nil
			}
			close(entered)
			<-ctx.Done()
			return model.Chunk{}, ctx.Err()
		}}, nil
	}}
	s := streamServer(provider, streamLimits{first: time.Second, total: 4 * time.Second, write: time.Second})
	s.Start()
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res := postStream(t, s, ctx)
	defer res.Body.Close()
	awaitSignal(t, entered)
	cancel()
	awaitSignal(t, closed)
}

func TestSlowReaderBoundsUpstreamRecv(t *testing.T) {
	closed := make(chan struct{})
	var count atomic.Int32
	payload := strings.Repeat("x", 48<<10)
	provider := streamProvider{open: func(context.Context, model.CompletionRequest) (model.Stream, error) {
		return &testStream{closed: closed, recv: func(context.Context) (model.Chunk, error) {
			count.Add(1)
			return model.Chunk{Content: payload}, nil
		}}, nil
	}}
	s := streamServer(provider, streamLimits{first: time.Second, total: 5 * time.Second, write: 150 * time.Millisecond})
	s.Config.ConnContext = func(ctx context.Context, conn net.Conn) context.Context {
		if err := conn.(*net.TCPConn).SetWriteBuffer(4096); err != nil {
			t.Error(err)
		}
		return ctx
	}
	s.Start()
	defer s.Close()
	addr := strings.TrimPrefix(s.URL, "http://")
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.(*net.TCPConn).SetReadBuffer(1024); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(conn, "POST /v1/chat/completions HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n%s", addr, len(streamRequest), streamRequest); err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, closed)
	if calls := count.Load(); calls < 1 || calls > 32 {
		t.Fatalf("unexpected Recv count with blocked client: %d", calls)
	}
}

func TestRoutedStreamHoldsSharedCapacity(t *testing.T) {
	release := make(chan struct{})
	closed := make(chan struct{})
	count := 0
	provider := streamProvider{open: func(context.Context, model.CompletionRequest) (model.Stream, error) {
		return &testStream{closed: closed, recv: func(ctx context.Context) (model.Chunk, error) {
			count++
			switch count {
			case 1:
				return model.Chunk{Content: "first"}, nil
			case 2:
				select {
				case <-release:
					return model.Chunk{FinishReason: "stop"}, nil
				case <-ctx.Done():
					return model.Chunk{}, ctx.Err()
				}
			default:
				return model.Chunk{Done: true}, nil
			}
		}}, nil
	}}
	p, err := routing.New([]routing.Endpoint{{
		ID: "mock-a", Weight: 1, Capacity: 1, Provider: provider,
		Probe: func(context.Context) error { return nil },
	}}, routing.Weighted, nil)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	api := inferenceAPI{
		service: gateway.NewService(model.NewRegistry(map[string]model.Binding{
			"mock": {Upstream: "mock-local", Provider: p},
		}, map[string][]string{"a": {"mock"}, "b": {"mock"}}), time.Second),
		readTimeout: time.Second, streamLimits: streamLimits{first: time.Second, total: 5 * time.Second, write: time.Second},
	}
	router := NewRouter(logger, &atomic.Bool{})
	router.POST("/v1/chat/completions", api.boundBodyRead, func(c *gin.Context) {
		// Inject post-authentication principals without a database dependency.
		principal := auth.KeyPrincipal{TenantID: c.GetHeader("X-Test-Tenant")}
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), keyPrincipalContextKey{}, principal))
	}, api.complete)
	server := httptest.NewServer(router)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	post := func(ctx context.Context, tenant, body string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/v1/chat/completions", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Test-Tenant", tenant)
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res
	}
	live := post(ctx, "a", streamRequest)
	defer live.Body.Close()
	reader := bufio.NewReader(live.Body)
	if line, err := reader.ReadString('\n'); live.StatusCode != 200 || err != nil || !strings.Contains(line, "first") {
		t.Fatalf("status=%d first event=%q err=%v", live.StatusCode, line, err)
	}

	quick, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	ordinary := strings.Split(streamRequest, ",\"stream\":")[0] + "}"
	for _, body := range []string{ordinary, streamRequest} {
		busy := post(quick, "b", body)
		data, err := io.ReadAll(busy.Body)
		if err != nil || busy.StatusCode != 503 || !strings.Contains(string(data), "model_unavailable") {
			t.Fatalf("full pool: status=%d body=%q err=%v", busy.StatusCode, data, err)
		}
	}
	if denied := post(quick, "ungranted", ordinary); denied.StatusCode != 404 {
		t.Fatalf("ungranted tenant: status=%d", denied.StatusCode)
	}

	close(release)
	body, err := io.ReadAll(reader)
	if err != nil || !strings.Contains(string(body), "data: [DONE]") {
		t.Fatalf("stream completion: %q, %v", body, err)
	}
	awaitSignal(t, closed)
	if next := post(ctx, "b", ordinary); next.StatusCode != 200 {
		t.Fatalf("lease was not returned: status=%d", next.StatusCode)
	}
}
