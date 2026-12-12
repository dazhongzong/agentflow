package httpapi

import (
	"bytes"
	"io"
	"log/slog"
	"sync"
	"time"
)

// A single writer keeps stdout backpressure off the request path. Close
// also tolerates handlers still unwinding after a forced server shutdown.
type logQueue struct {
	mu      sync.Mutex
	lines   chan []byte
	done    chan struct{}
	metrics *Metrics
}

func (m *Metrics) AccessLogger(dst io.Writer) (*slog.Logger, func()) {
	lines := make(chan []byte, 1024)
	q := &logQueue{lines: lines, done: make(chan struct{}), metrics: m}
	go func() {
		defer close(q.done)
		for line := range lines {
			if n, err := dst.Write(line); err != nil || n != len(line) {
				m.dropped.Inc()
			}
		}
	}()
	return slog.New(slog.NewJSONHandler(q, nil)), q.close
}

func (q *logQueue) Write(p []byte) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	select {
	case q.lines <- bytes.Clone(p):
	default:
		q.metrics.dropped.Inc()
	}
	return len(p), nil
}

func (q *logQueue) close() {
	q.mu.Lock()
	close(q.lines)
	q.lines = nil
	q.mu.Unlock()
	select {
	case <-q.done:
	case <-time.After(time.Second):
	}
}
