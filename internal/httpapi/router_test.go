package httpapi

import (
	"bytes"
	"context"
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

	"github.com/gin-gonic/gin"
)

type pingFunc func(context.Context) error

func (ping pingFunc) PingContext(ctx context.Context) error {
	return ping(ctx)
}

func TestProbes(t *testing.T) {
	var ready atomic.Bool
	router := NewRouter(slog.New(slog.NewJSONHandler(io.Discard, nil)), &ready, Probe{Timeout: time.Second, Pinger: pingFunc(func(context.Context) error { return nil })})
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

func TestDependencyReadiness(t *testing.T) {
	var ready atomic.Bool
	ready.Store(true)
	databaseFailed, redisFailed := true, false
	databaseCalls, redisCalls := 0, 0
	database := pingFunc(func(ctx context.Context) error {
		databaseCalls++
		if !databaseFailed {
			return nil
		}
		<-ctx.Done()
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Errorf("database probe context: %v", ctx.Err())
		}
		return ctx.Err()
	})
	redis := pingFunc(func(ctx context.Context) error {
		redisCalls++
		if !redisFailed {
			return nil
		}
		<-ctx.Done()
		return ctx.Err()
	})
	router := NewRouter(slog.New(slog.NewJSONHandler(io.Discard, nil)), &ready,
		Probe{Timeout: 5 * time.Millisecond, Pinger: database},
		Probe{Timeout: 5 * time.Millisecond, Pinger: redis})
	request := func(path string, want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want {
			t.Fatalf("%s returned %d, want %d", path, rec.Code, want)
		}
	}
	request("/healthz", http.StatusOK)
	if databaseCalls != 0 || redisCalls != 0 {
		t.Fatal("healthz must not probe dependencies")
	}
	request("/readyz", http.StatusServiceUnavailable)
	if redisCalls != 0 {
		t.Fatal("readyz must short-circuit after a database probe failure")
	}
	databaseFailed, redisFailed = false, true
	request("/readyz", http.StatusServiceUnavailable)
	redisFailed = false
	request("/readyz", http.StatusOK)
	ready.Store(false)
	request("/readyz", http.StatusServiceUnavailable)
	if databaseCalls != 3 || redisCalls != 2 {
		t.Fatalf("unexpected probe counts: PostgreSQL=%d Redis=%d", databaseCalls, redisCalls)
	}
}
