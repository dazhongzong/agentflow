package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestProbes(t *testing.T) {
	var ready atomic.Bool
	router := NewRouter(slog.New(slog.NewJSONHandler(io.Discard, nil)), &ready)
	for _, test := range []struct {
		path  string
		ready bool
		want  int
	}{
		{"/healthz", false, http.StatusOK},
		{"/readyz", false, http.StatusServiceUnavailable},
		{"/readyz", true, http.StatusOK},
		{"/readyz", false, http.StatusServiceUnavailable},
		{"/healthz", false, http.StatusOK},
	} {
		ready.Store(test.ready)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, test.path, nil))
		if rec.Code != test.want {
			t.Errorf("%s (ready=%t) returned %d, want %d", test.path, test.ready, rec.Code, test.want)
		}
	}
}

func TestRequestID(t *testing.T) {
	var ready atomic.Bool
	router := NewRouter(slog.New(slog.NewJSONHandler(io.Discard, nil)), &ready)
	var contextID string
	router.GET("/inspect", func(c *gin.Context) {
		contextID, _ = c.Request.Context().Value(requestIDKey{}).(string)
		c.Status(http.StatusNoContent)
	})
	seen := map[string]bool{}
	for range 2 {
		request := httptest.NewRequest(http.MethodGet, "/inspect", nil)
		request.Header.Set("X-Request-ID", "client-supplied")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, request)
		id := rec.Header().Get("X-Request-ID")
		if id == "" || id != contextID || id == "client-supplied" || seen[id] {
			t.Fatalf("invalid ID header=%q context=%q", id, contextID)
		}
		seen[id] = true
	}
}

func TestRecoveryAndAccessLog(t *testing.T) {
	var ready atomic.Bool
	var output bytes.Buffer
	router := NewRouter(slog.New(slog.NewJSONHandler(&output, nil)), &ready)
	router.POST("/panic", func(*gin.Context) {
		panic("private-panic-value")
	})
	request := httptest.NewRequest(http.MethodPost, "/panic?key=private-query", strings.NewReader("private-body"))
	request.Header.Set("Authorization", "Bearer private-auth")
	request.Header.Set("X-API-Key", "private-api-key")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, request)
	if rec.Code != http.StatusInternalServerError || rec.Header().Get("X-Request-ID") == "" {
		t.Fatalf("unexpected recovered response: %d %v", rec.Code, rec.Header())
	}
	logged := output.String()
	if strings.Contains(logged, "private-") || strings.Contains(logged, "Authorization") {
		t.Fatal("request data or panic value appeared in logs")
	}
	decoder := json.NewDecoder(&output)
	for {
		var entry map[string]any
		if err := decoder.Decode(&entry); err != nil {
			t.Fatalf("access log missing or invalid JSON: %v", err)
		}
		if entry["msg"] == "http request" {
			if entry["status"] != float64(500) || entry["request_id"] != rec.Header().Get("X-Request-ID") {
				t.Fatalf("unexpected access log: %v", entry)
			}
			break
		}
	}
}
