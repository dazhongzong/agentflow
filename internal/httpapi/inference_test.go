package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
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

	"github.com/dazhongzong/agentflow/internal/gateway"
	"github.com/dazhongzong/agentflow/internal/model"
)

type providerFunc func(context.Context, model.CompletionRequest) (model.CompletionResponse, error)

func (f providerFunc) Complete(ctx context.Context, messages model.CompletionRequest) (model.CompletionResponse, error) {
	return f(ctx, messages)
}

func TestInferenceContract(t *testing.T) {
	api := inferenceAPI{readTimeout: 10 * time.Second, service: gateway.NewService(model.NewRegistry(map[string]model.Binding{
		model.MockID: {Upstream: "mock-local", Provider: model.Mock{}},
		"error": {Upstream: "error-local", Provider: providerFunc(func(context.Context, model.CompletionRequest) (model.CompletionResponse, error) {
			return model.CompletionResponse{}, errors.New("private upstream details")
		})},
		"slow": {Upstream: "slow-local", Provider: providerFunc(func(ctx context.Context, _ model.CompletionRequest) (model.CompletionResponse, error) {
			<-ctx.Done()
			return model.CompletionResponse{}, ctx.Err()
		})},
	}, map[string][]string{"": {"mock", "error", "slow"}}), 150*time.Millisecond)}
	router := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), &atomic.Bool{})
	router.GET("/v1/models", api.list)
	router.POST("/v1/chat/completions", api.boundBodyRead, api.complete)
	server := httptest.NewServer(router)
	defer server.Close()

	list, err := server.Client().Get(server.URL + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	defer list.Body.Close()
	var models struct {
		Object string
		Data   []struct{ ID, Object string }
	}
	if err := json.NewDecoder(list.Body).Decode(&models); err != nil || list.StatusCode != 200 ||
		models.Object != "list" || len(models.Data) != 3 || models.Data[1].ID != "mock" || models.Data[1].Object != "model" {
		t.Fatalf("unexpected model list: %+v, err=%v", models, err)
	}

	valid := `{"model":"mock","messages":[{"role":"user","content":"hello"}]}`
	for _, test := range []struct {
		name, body string
		status     int
	}{
		{"mock", valid, 200},
		{"missing model", strings.Replace(valid, "mock", "absent", 1), 404},
		{"provider failure", strings.Replace(valid, "mock", "error", 1), 502},
		{"deadline", strings.Replace(valid, "mock", "slow", 1), 504},
		{"unsupported field", strings.Replace(valid, "{", `{"temperature":0,`, 1), 400},
		{"unsupported message field", strings.Replace(valid, `"role":`, `"name":"other","role":`, 1), 400},
		{"stream options on non-streaming request", strings.Replace(valid, "{", `{"stream_options":{"include_usage":true},`, 1), 400},
		{"unsupported content", strings.Replace(valid, `"hello"`, "[]", 1), 400},
		{"empty messages", `{"model":"mock","messages":[]}`, 400},
		{"invalid role", strings.Replace(valid, "user", "tool", 1), 400},
		{"trailing JSON", valid + "{}", 400},
		{"exact body limit", valid + strings.Repeat(" ", inferenceBodyLimit-len(valid)), 200},
		{"over body limit", valid + strings.Repeat(" ", inferenceBodyLimit-len(valid)+1), 413},
	} {
		t.Run(test.name, func(t *testing.T) {
			res, err := server.Client().Post(server.URL+"/v1/chat/completions", "application/json", strings.NewReader(test.body))
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			id := res.Header.Get("X-Request-ID")
			if res.StatusCode != test.status || id == "" {
				t.Fatalf("status=%d request ID=%q", res.StatusCode, id)
			}
			if test.status == 200 {
				var data struct {
					ID, Object, Model string
					Created           int64
					Choices           []struct {
						Index   int
						Finish  string `json:"finish_reason"`
						Message model.Message
					}
				}
				if err := json.NewDecoder(res.Body).Decode(&data); err != nil || data.ID != "chatcmpl-"+id ||
					data.Object != "chat.completion" || data.Model != "mock" || data.Created <= 0 ||
					len(data.Choices) != 1 || data.Choices[0].Index != 0 || data.Choices[0].Finish != "stop" ||
					data.Choices[0].Message != (model.Message{Role: "assistant", Content: "Mock response"}) {
					t.Fatalf("unexpected completion: %+v, err=%v", data, err)
				}
				return
			}
			var data struct {
				Error struct{ Code, Type, Message string }
			}
			if err := json.NewDecoder(res.Body).Decode(&data); err != nil || data.Error.Code == "" ||
				data.Error.Type == "" || data.Error.Message == "" || strings.Contains(data.Error.Message, "private") {
				t.Fatalf("invalid or unsanitized error: %+v, err=%v", data, err)
			}
		})
	}
}

func TestInferenceTCPDeadlineAndCancellation(t *testing.T) {
	entered := make(chan string, 1)
	canceled := make(chan error, 1)
	provider := providerFunc(func(ctx context.Context, req model.CompletionRequest) (model.CompletionResponse, error) {
		entered <- req.Model
		<-ctx.Done()
		canceled <- ctx.Err()
		return model.CompletionResponse{}, ctx.Err()
	})
	api := inferenceAPI{readTimeout: 10 * time.Second, service: gateway.NewService(model.NewRegistry(
		map[string]model.Binding{"mock": {Upstream: "upstream-mock", Provider: provider}},
		map[string][]string{"": {"mock"}}), 30*time.Second)}
	router := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), &atomic.Bool{})
	router.POST("/v1/chat/completions", api.boundBodyRead, api.complete)
	server := httptest.NewServer(router)
	defer server.Close()
	addr := strings.TrimPrefix(server.URL, "http://")
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(14 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(conn, "POST /v1/chat/completions HTTP/1.1\r\nHost: %s\r\nContent-Length: 20\r\n\r\n{", addr); err != nil {
		t.Fatal(err)
	}
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 408 {
		t.Fatalf("slow body status=%d", res.StatusCode)
	}

	active, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer active.Close()
	body := `{"model":"mock","messages":[{"role":"user","content":"hello"}]}`
	if _, err := fmt.Fprintf(active, "POST /v1/chat/completions HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n%s", addr, len(body), body); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-entered:
		if id != "upstream-mock" {
			t.Fatalf("mapped model=%q", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("provider not called")
	}
	if err := active.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-canceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("client disconnect did not cancel provider")
	}
}
