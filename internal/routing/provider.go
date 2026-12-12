package routing

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/dazhongzong/agentflow/internal/model"
)

func (p *Pool) Complete(ctx context.Context, req model.CompletionRequest) (model.CompletionResponse, error) {
	return attempt(ctx, p, func(e Endpoint) (model.CompletionResponse, error, bool) {
		response, err := e.Provider.Complete(ctx, req)
		return response, err, true
	}, func(l *lease, response model.CompletionResponse) model.CompletionResponse {
		l.release(classify(ctx, nil), time.Now())
		return response
	})
}

func (p *Pool) OpenStream(ctx context.Context, req model.CompletionRequest) (model.Stream, error) {
	return attempt(ctx, p, func(e Endpoint) (model.Stream, error, bool) {
		provider, ok := e.Provider.(model.StreamingProvider)
		if !ok {
			return nil, model.ErrNotExecuted, true
		}
		stream, err := provider.OpenStream(ctx, req)
		if stream != nil && (err != nil || ctx.Err() != nil) {
			_ = stream.Close()
			if err == nil {
				err = ctx.Err()
			} else if errors.Is(err, model.ErrNotExecuted) {
				// A returned stream makes non-execution uncertain.
				switch {
				case errors.Is(err, context.DeadlineExceeded):
					err = context.DeadlineExceeded
				case errors.Is(err, context.Canceled):
					err = context.Canceled
				default:
					err = model.ErrInvalidStream
				}
			}
			return nil, err, false
		}
		if stream == nil && err == nil {
			err = model.ErrInvalidStream
		}
		return stream, err, stream == nil
	}, func(l *lease, stream model.Stream) model.Stream {
		return &leasedStream{upstream: stream, lease: l}
	})
}

// attempt handles the common selection and retry boundary. An opened stream
// owns its lease until Close, including while downstream writes are blocked.
func attempt[T any](ctx context.Context, p *Pool, invoke func(Endpoint) (T, error, bool), finish func(*lease, T) T) (T, error) {
	trace, _ := ctx.Value(key{}).(*Trace)
	v := p.pin()
	if trace != nil {
		trace.Version = v.version
	}
	transferred := false
	defer func() {
		if !transferred {
			p.unpin(v)
		}
	}()
	var zero T
	exclude := -1
	var pending *lease
	defer func() {
		if pending != nil {
			pending.release(neutral, time.Now())
		}
	}()
	for number := 1; ; number++ {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		l := p.selectLease(time.Now(), exclude, v)
		if l == nil {
			return zero, ErrUnavailable
		}
		pending = l
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		if p.logger != nil {
			p.logger.DebugContext(ctx, "model endpoint attempt", "endpoint", p.endpoints[l.index].ID, "attempt", number)
		}
		started := time.Now()
		value, err, canRetry := invoke(p.endpoints[l.index])
		var a *Attempt
		if trace != nil {
			trace.Attempts = append(trace.Attempts, Attempt{Endpoint: p.endpoints[l.index].ID, Call: time.Since(started), Result: outcomeName(ctx, err)})
			a = &trace.Attempts[len(trace.Attempts)-1]
		}
		if err == nil {
			value = finish(l, value)
			if stream, ok := any(value).(*leasedStream); ok {
				transferred = true
				stream.event = a
				stream.started = started
				if a != nil {
					a.Result = "incomplete"
				}
			} else if a != nil {
				a.Held = time.Since(started)
			}
			pending = nil
			return value, nil
		}
		l.release(classify(ctx, err), time.Now())
		if a != nil {
			a.Held = time.Since(started)
		}
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		if !canRetry || number == 2 || !errors.Is(err, model.ErrNotExecuted) ||
			errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return zero, err
		}
		exclude = l.index
	}
}

func classify(ctx context.Context, err error) outcome {
	switch {
	case ctx.Err() != nil:
		if errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
			return failure
		}
		return neutral
	case err == nil:
		return success
	case errors.Is(err, context.Canceled):
		return neutral
	default:
		return failure
	}
}

type leasedStream struct {
	event    *Attempt
	started  time.Time
	upstream model.Stream
	lease    *lease
	end      model.StreamEnd

	mu        sync.Mutex
	result    outcome
	closeOnce sync.Once
	closeErr  error
}

func (s *leasedStream) Recv(ctx context.Context) (model.Chunk, error) {
	start := time.Now()
	chunk, err := s.upstream.Recv(ctx)
	elapsed := time.Since(start)
	if err == nil && !s.end.Accept(chunk) {
		err = model.ErrInvalidStream
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.event; a != nil {
		a.Call += elapsed
		if err == nil && chunk.Content != "" && a.FirstElapsed == 0 {
			a.FirstWait = a.Call
			a.FirstElapsed = time.Since(s.started)
		}
		if err != nil || chunk.Done || ctx.Err() != nil {
			a.Result = outcomeName(ctx, err)
		}
	}
	if err != nil || chunk.Done || ctx.Err() != nil {
		s.result = classify(ctx, err)
	}
	return chunk, err
}

func (s *leasedStream) Close() error {
	s.closeOnce.Do(func() {
		defer func() {
			s.mu.Lock()
			result := s.result
			if a := s.event; a != nil {
				a.Held = time.Since(s.started)
				if s.closeErr != nil && a.Result == "ok" {
					a.Result = "close_error"
				}
				s.event = nil
			}
			s.mu.Unlock()
			s.lease.release(result, time.Now())
			s.lease.pool.unpin(s.lease.schedule)
		}()
		s.closeErr = s.upstream.Close()
	})
	return s.closeErr
}
