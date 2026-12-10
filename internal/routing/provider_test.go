package routing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/model"
)

type fakeProvider struct {
	complete func(context.Context) error
	open     func(context.Context) (model.Stream, error)
}

func (p fakeProvider) Complete(ctx context.Context, _ model.CompletionRequest) (model.CompletionResponse, error) {
	return model.CompletionResponse{}, p.complete(ctx)
}

func (p fakeProvider) OpenStream(ctx context.Context, _ model.CompletionRequest) (model.Stream, error) {
	return p.open(ctx)
}

func TestRetryOnlyOnKnownNonExecution(t *testing.T) {
	for _, tc := range []struct {
		name      string
		first     error
		cancel    bool
		wantCalls int
		wantErr   error
	}{
		{"known rejection", fmt.Errorf("rejected: %w", model.ErrNotExecuted), false, 2, nil},
		{"unknown execution", io.ErrUnexpectedEOF, false, 1, io.ErrUnexpectedEOF},
		{"timeout", context.DeadlineExceeded, false, 1, context.DeadlineExceeded},
		{"client canceled", model.ErrNotExecuted, true, 1, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			deadline, _ := ctx.Deadline()
			a, b := endpoint("a", 1, 0), endpoint("b", 1, 0)
			calls := 0
			a.Provider = fakeProvider{complete: func(context.Context) error {
				calls++
				if tc.cancel {
					cancel()
				}
				return tc.first
			}}
			b.Provider = fakeProvider{complete: func(second context.Context) error {
				calls++
				if got, _ := second.Deadline(); !got.Equal(deadline) {
					t.Fatal("retry reset timeout budget")
				}
				return nil
			}}
			p := pool(t, Weighted, a, b)
			_, err := p.Complete(ctx, model.CompletionRequest{})
			if !errors.Is(err, tc.wantErr) || calls != tc.wantCalls || p.states[0].inflight != 0 || p.states[1].inflight != 0 {
				t.Fatalf("calls=%d err=%v states=%+v", calls, err, p.states)
			}
			if tc.cancel && p.states[0].failures != 0 {
				t.Fatal("client cancellation polluted breaker")
			}
		})
	}
}

func TestStreamRetryAndRelease(t *testing.T) {
	t.Run("open retries at most once", func(t *testing.T) {
		calls := 0
		fail := fakeProvider{open: func(context.Context) (model.Stream, error) {
			calls++
			return nil, model.ErrNotExecuted
		}}
		a, b, c := endpoint("a", 1, 1), endpoint("b", 1, 1), endpoint("c", 1, 1)
		a.Provider, b.Provider, c.Provider = fail, fail, fail
		p := pool(t, Weighted, a, b, c)
		if _, err := p.OpenStream(context.Background(), model.CompletionRequest{}); !errors.Is(err, model.ErrNotExecuted) || calls != 2 {
			t.Fatalf("calls=%d err=%v", calls, err)
		}
	})
	t.Run("opened streams never retry", func(t *testing.T) {
		a, b := endpoint("a", 1, 1), endpoint("b", 1, 1)
		body := &fakeStream{recv: func(context.Context) (model.Chunk, error) { return model.Chunk{}, model.ErrNotExecuted }}
		a.Provider = fakeProvider{open: func(context.Context) (model.Stream, error) { return body, nil }}
		b.Provider = fakeProvider{open: func(context.Context) (model.Stream, error) {
			t.Fatal("retried an opened stream")
			return nil, nil
		}}
		p := pool(t, Weighted, a, b)
		stream, err := p.OpenStream(context.Background(), model.CompletionRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := stream.Recv(context.Background()); !errors.Is(err, model.ErrNotExecuted) {
			t.Fatal(err)
		}
		if p.states[0].inflight != 1 {
			t.Fatal("lease released before Close")
		}
		if err := stream.Close(); err != nil {
			t.Fatal(err)
		}
		if err := stream.Close(); err != nil || body.closes != 1 || p.states[0].inflight != 0 || p.states[0].failures != 1 {
			t.Fatalf("closes=%d state=%+v err=%v", body.closes, p.states[0], err)
		}
	})
	t.Run("downstream abort is neutral", func(t *testing.T) {
		e := endpoint("a", 1, 1)
		p := pool(t, Weighted, e)
		s, err := p.OpenStream(context.Background(), model.CompletionRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Recv(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil || p.states[0].inflight != 0 || p.states[0].failures != 0 {
			t.Fatalf("state=%+v err=%v", p.states[0], err)
		}
	})
}

type fakeStream struct {
	recv   func(context.Context) (model.Chunk, error)
	closes int
}

func (s *fakeStream) Recv(ctx context.Context) (model.Chunk, error) { return s.recv(ctx) }
func (s *fakeStream) Close() error                                  { s.closes++; return nil }

func TestStreamUpstreamFailureReclaimsCapacity(t *testing.T) {
	for _, tc := range []struct {
		name string
		recv func(context.Context) (model.Chunk, error)
	}{
		{"invalid terminal event", func(context.Context) (model.Chunk, error) {
			return model.Chunk{Done: true}, nil
		}},
		{"upstream deadline", func(context.Context) (model.Chunk, error) {
			return model.Chunk{}, context.DeadlineExceeded
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := endpoint("a", 1, 1)
			e.Provider = fakeProvider{open: func(context.Context) (model.Stream, error) {
				return &fakeStream{recv: tc.recv}, nil
			}}
			p := pool(t, Weighted, e)
			s, err := p.OpenStream(context.Background(), model.CompletionRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Recv(context.Background()); err == nil {
				t.Fatal("upstream failure appeared successful")
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if state := p.states[0]; state.inflight != 0 || state.failures != 1 {
				t.Fatalf("unexpected endpoint state: %+v", state)
			}
		})
	}
}
