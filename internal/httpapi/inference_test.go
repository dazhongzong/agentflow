package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/model"
)

type providerFunc func(context.Context, []model.Message) (string, error)

func (f providerFunc) Complete(ctx context.Context, messages []model.Message) (string, error) {
	return f(ctx, messages)
}

func TestInferenceContract(t *testing.T) {
	api := inferenceAPI{timeout: 150 * time.Millisecond, models: model.NewRegistry(map[string]model.Provider{
		model.MockID: model.Mock{},
		"error": providerFunc(func(context.Context, []model.Message) (string, error) {
			return "", errors.New("private upstream details")
		}),
		"slow": providerFunc(func(ctx context.Context, _ []model.Message) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}),
	})}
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
		{"unsupported streaming", strings.Replace(valid, "{", `{"stream":true,`, 1), 400},
		{"unsupported content", strings.Replace(valid, `"hello"`, "[]", 1), 400},
		{"empty messages", `{"model":"mock","messages":[]}`, 400},
		{"invalid role", strings.Replace(valid, "user", "tool", 1), 400},
		{"trailing JSON", valid + "{}", 400},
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
