package model

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type fragmentedReader struct{ io.Reader }

func (r fragmentedReader) Read(p []byte) (int, error) {
	if len(p) > 3 {
		p = p[:3]
	}
	return r.Reader.Read(p)
}

func TestSSEFraming(t *testing.T) {
	raw := ": heartbeat\r\n\r\nevent: message\r\ndata: {\"choices\":[\r\ndata: {\"delta\":{\"role\":\"assistant\",\"content\":\"hello\"}}]}\r\n\r\n" +
		"data: {\"choices\":[],\"usage\":{\"total_tokens\":3}}\n\ndata: [DONE]\n\n"
	stream := NewSSEStream(io.NopCloser(fragmentedReader{strings.NewReader(raw)}))
	defer stream.Close()
	ctx := context.Background()
	first, err := stream.Recv(ctx)
	if err != nil || first.Role != "assistant" || first.Content != "hello" {
		t.Fatalf("chunk=%+v err=%v", first, err)
	}
	totals, err := stream.Recv(ctx)
	if err != nil || totals.Usage == nil || totals.Usage.TotalTokens != 3 {
		t.Fatalf("usage=%+v err=%v", totals, err)
	}
	done, err := stream.Recv(ctx)
	if err != nil || !done.Done {
		t.Fatalf("done=%+v err=%v", done, err)
	}
	if _, err := stream.Recv(ctx); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}

func TestSSEBoundsAndInvalidEvents(t *testing.T) {
	for _, tc := range []struct {
		name, wire string
		expected   string
	}{
		{"line", ":" + strings.Repeat("x", MaxSSELine) + "\r\n\r\n", "line exceeds"},
		{"event", strings.Repeat(":"+strings.Repeat("x", MaxSSELine-1)+"\r\n", 4) + "\r\n", "event exceeds"},
		{"tool", `data: {"choices":[{"delta":{"tool_calls":[]}}]}` + "\n\n", "unsupported"},
		{"truncated", "data: [DONE]\n", "unexpected EOF"},
		{"missing done", ": keepalive\n\n", "unexpected EOF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := NewSSEStream(io.NopCloser(strings.NewReader(tc.wire)))
			defer stream.Close()
			if _, err := stream.Recv(context.Background()); err == nil || !strings.Contains(err.Error(), tc.expected) {
				t.Fatalf("error=%v want %q", err, tc.expected)
			}
		})
	}
	// CRLF is outside the 64 KiB line limit.
	wire := ":" + strings.Repeat("x", MaxSSELine-1) + "\r\n\r\ndata: [DONE]\n\n"
	stream := NewSSEStream(io.NopCloser(strings.NewReader(wire)))
	defer stream.Close()
	if done, err := stream.Recv(context.Background()); err != nil || !done.Done {
		t.Fatalf("boundary: %+v %v", done, err)
	}
}

type observedPipe struct {
	*io.PipeReader
	reading chan struct{}
	closes  atomic.Int32
}

func (p *observedPipe) Read(dst []byte) (int, error) {
	close(p.reading)
	return p.PipeReader.Read(dst)
}

func (p *observedPipe) Close() error {
	p.closes.Add(1)
	return p.PipeReader.Close()
}

func TestSSEBlockedRecvStops(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"cancel", context.Canceled},
		{"close", io.ErrClosedPipe},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader, writer := io.Pipe()
			defer writer.Close()
			body := &observedPipe{PipeReader: reader, reading: make(chan struct{})}
			stream := NewSSEStream(body)
			defer stream.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			result := make(chan error, 1)
			go func() {
				_, err := stream.Recv(ctx)
				result <- err
			}()
			select {
			case <-body.reading:
			case <-time.After(3 * time.Second):
				t.Fatal("Recv did not enter Read")
			}
			if tc.name == "cancel" {
				cancel()
			} else if err := stream.Close(); err != nil {
				t.Fatal(err)
			}
			// Keep the writer open so only cancellation or Close can unblock Recv.
			select {
			case err := <-result:
				if !errors.Is(err, tc.want) {
					t.Fatalf("Recv error = %v, want %v", err, tc.want)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("Recv left a read blocked on the open pipe")
			}
			if err := stream.Close(); err != nil {
				t.Fatal(err)
			}
			if got := body.closes.Load(); got != 1 {
				t.Fatalf("body closed %d times, want once", got)
			}
		})
	}
}

func TestSSECompletedRecvDetachesContext(t *testing.T) {
	wire := "data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	stream := NewSSEStream(io.NopCloser(strings.NewReader(wire)))
	defer stream.Close()
	ctx, cancel := context.WithCancel(context.Background())
	first, err := stream.Recv(ctx)
	cancel()
	if err != nil || first.FinishReason != "stop" {
		t.Fatalf("first chunk = %+v, err = %v", first, err)
	}
	if done, err := stream.Recv(context.Background()); err != nil || !done.Done {
		t.Fatalf("next chunk = %+v, err = %v", done, err)
	}
}
