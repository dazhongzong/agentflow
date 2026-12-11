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
		l := p.acquire(time.Now(), exclude)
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
		value, err, canRetry := invoke(p.endpoints[l.index])
		if err == nil {
			value = finish(l, value)
			pending = nil
			return value, nil
		}
		l.release(classify(ctx, err), time.Now())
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
	upstream model.Stream
	lease    *lease
	end      model.StreamEnd

	mu        sync.Mutex
	result    outcome
	closeOnce sync.Once
	closeErr  error
}

func (s *leasedStream) Recv(ctx context.Context) (model.Chunk, error) {
	chunk, err := s.upstream.Recv(ctx)
	if err == nil && !s.end.Accept(chunk) {
		err = model.ErrInvalidStream
	}
	if err != nil || chunk.Done || ctx.Err() != nil {
		s.mu.Lock()
		s.result = classify(ctx, err)
		s.mu.Unlock()
	}
	return chunk, err
}

func (s *leasedStream) Close() error {
	s.closeOnce.Do(func() {
		defer func() {
			s.mu.Lock()
			result := s.result
			s.mu.Unlock()
			s.lease.release(result, time.Now())
		}()
		s.closeErr = s.upstream.Close()
	})
	return s.closeErr
}
