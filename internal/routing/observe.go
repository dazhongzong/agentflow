package routing

import (
	"context"
	"errors"
	"github.com/dazhongzong/agentflow/internal/model"
	"time"
)

// Trace is owned by one HTTP handler and read after stream closure.
type Trace struct {
	Version  int64
	Attempts []Attempt
}
type Attempt struct {
	Endpoint, Result                    string
	Call, FirstWait, FirstElapsed, Held time.Duration
}
type key struct{}

func WithTrace(ctx context.Context, t *Trace) context.Context {
	return context.WithValue(ctx, key{}, t)
}
func outcomeName(ctx context.Context, err error) string {
	switch {
	case errors.Is(context.Cause(ctx), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case ctx.Err() != nil, errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, model.ErrNotExecuted):
		return "not_executed"
	case err != nil:
		return "failed"
	default:
		return "ok"
	}
}

type Instance struct {
	ID                             string
	Weight, Capacity, Inflight     int
	LastProbe                      time.Time
	Healthy, Open, Trial, HalfOpen bool
}
type Snapshot struct {
	Version   int64
	Strategy  Strategy
	Draining  int
	Instances []Instance
}

func (p *Pool) Snapshot() Snapshot {
	v := Snapshot{Instances: make([]Instance, len(p.endpoints))}
	p.mu.Lock()
	defer p.mu.Unlock()
	v.Version = p.current.version
	v.Strategy = p.strategy
	if p.previous != nil {
		v.Draining = p.previous.refs
	}
	now := time.Now()
	for i, s := range p.states {
		e := p.endpoints[i]
		v.Instances[i] = Instance{e.ID, p.current.weights[i], e.Capacity, s.inflight, s.lastProbe, !s.disabled && !s.unhealthy, now.Before(s.openUntil), s.trial != nil, !s.openUntil.IsZero() && !now.Before(s.openUntil)}
	}
	return v
}
