package httpapi

import (
	"bufio"
	"context"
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
	"github.com/gin-gonic/gin"
)

type gatewayKeys struct {
	auth.Store
	calls atomic.Int32
}

func (s *gatewayKeys) KeyByDigest(context.Context, [32]byte) (auth.KeyPrincipal, []string, error) {
	s.calls.Add(1)
	return auth.KeyPrincipal{TenantID: "a"}, []string{auth.ScopeChat}, nil
}

func TestGatewayLimitBeforeAuthAndThroughStream(t *testing.T) {
	keys := &gatewayKeys{}
	release := make(chan struct{})
	p := streamProvider{open: func(context.Context, model.CompletionRequest) (model.Stream, error) {
		first := true
		return &testStream{closed: make(chan struct{}), recv: func(ctx context.Context) (model.Chunk, error) {
			if first {
				first = false
				return model.Chunk{Content: "partial"}, nil
			}
			select {
			case <-release:
				return model.Chunk{}, io.ErrUnexpectedEOF
			case <-ctx.Done():
				return model.Chunk{}, ctx.Err()
			}
		}}, nil
	}}
	svc := gateway.NewService(model.NewRegistry(map[string]model.Binding{"mock": {Upstream: "mock-local", Provider: p}}, map[string][]string{"a": {"mock"}}), time.Second)
	m := NewMetrics(nil)
	r := NewObservedRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), &atomic.Bool{}, m)
	RegisterInferenceRoutes(r, GatewayLimit(1, m), auth.NewService(keys), svc, nil, nil)
	token := strings.Repeat("a", 64)
	if err := m.RegisterScrape(r, token); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(r)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request := func(method, path, body, key string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res
	}
	read := func(res *http.Response, want int) string {
		t.Helper()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want {
			t.Fatalf("status=%d want=%d err=%v body=%.200s", res.StatusCode, want, err, data)
		}
		return string(data)
	}
	const chat = "/v1/chat/completions"
	key := "af_key_" + strings.Repeat("A", 43)
	live := request("POST", chat, streamRequest, key)
	if live.StatusCode != 200 {
		t.Fatal(live.Status)
	}
	ordinary := strings.Split(streamRequest, ",\"stream\":")[0] + "}"
	other := "af_key_" + strings.Repeat("B", 42) + "A"
	for _, body := range []string{ordinary, streamRequest} {
		if !strings.Contains(read(request("POST", chat, body, other), 503), "gateway_overloaded") {
			t.Fatal("missing overload code")
		}
	}
	if keys.calls.Load() != 1 {
		t.Fatal("overload reached authentication")
	}
	read(request("GET", "/healthz", "", ""), 200)
	metrics := read(request("GET", "/metrics", "", token), 200)
	if !strings.Contains(metrics, "agentflow_gateway_inflight 1\n") || !strings.Contains(metrics, `agentflow_chat_requests_total{mode="unknown",outcome="gateway_overloaded",status="503"} 2`) {
		t.Fatal("missing gateway metrics")
	}
	close(release)
	read(live, 200)
	read(request("POST", chat, ordinary, "invalid"), 401)
	read(request("POST", chat, ordinary, other), 200)
	if !strings.Contains(read(request("GET", "/metrics", "", token), 200), "agentflow_gateway_inflight 0\n") {
		t.Fatal("leaked gateway slot")
	}
}

// Use a real HTTP/1 connection: a recorder never drains unread request bodies.
func TestGatewayOverloadWithIncompleteBody(t *testing.T) {
	r := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), &atomic.Bool{})
	limit := GatewayLimit(1, nil)
	RegisterInferenceRoutes(r, limit, auth.NewService(&gatewayKeys{}), nil, nil, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	r.GET("/hold", limit, func(c *gin.Context) { close(entered); <-release })
	server := httptest.NewServer(r)
	defer server.Close()
	defer close(release)
	go r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/hold", nil))
	awaitSignal(t, entered)
	for name, partial := range map[string]string{
		"fixed":   "Content-Length: 100\r\n\r\n{",
		"chunked": "Transfer-Encoding: chunked\r\n\r\n1\r\n{\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			conn, err := net.DialTimeout("tcp", server.Listener.Addr().String(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(conn, "POST /v1/chat/completions HTTP/1.1\r\nHost: localhost\r\n"+partial); err != nil {
				t.Fatal(err)
			}
			reader := bufio.NewReader(conn)
			res, err := http.ReadResponse(reader, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			data, err := io.ReadAll(res.Body)
			if err != nil || res.StatusCode != 503 || !strings.Contains(string(data), "gateway_overloaded") {
				t.Fatalf("status=%d body=%q err=%v", res.StatusCode, data, err)
			}
			if _, err := reader.ReadByte(); err != io.EOF {
				t.Fatalf("expected connection close after rejection, got %v", err)
			}
		})
	}
}
