package routing

import (
	"context"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/model"
)

func TestVersionDrainAndAttribution(t *testing.T) {
	a, b := endpoint("a", 2, 1), endpoint("b", 1, 1)
	a.Provider = model.Mock{}
	b.Provider = model.Mock{}
	p := pool(t, Weighted, a, b)
	var trace Trace
	ctx := WithTrace(t.Context(), &trace)
	s, err := p.OpenStream(ctx, model.CompletionRequest{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	weights := map[string]int{"a": 1, "b": 1}
	if p.Apply(2, weights) != nil || p.Apply(3, weights) == nil || p.Snapshot().Draining != 1 {
		t.Fatal("version guard")
	}
	var newer Trace
	if _, err := p.Complete(WithTrace(t.Context(), &newer), model.CompletionRequest{}); err != nil || newer.Attempts[0].Endpoint != "b" || newer.Version != 2 {
		t.Fatal("lost capacity across versions")
	}
	if _, err = s.Recv(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	for {
		c, err := s.Recv(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if c.Done {
			break
		}
	}
	s.Close()
	x := trace.Attempts[0]
	if trace.Version != 1 || x.Result != "ok" || x.FirstElapsed-x.FirstWait < 14*time.Millisecond || p.Snapshot().Draining != 0 || p.Apply(1, weights) == nil || p.Apply(3, weights) != nil {
		t.Fatalf("trace=%+v", trace)
	}
}

func TestRetryPinsVersion(t *testing.T) {
	a, b := endpoint("a", 2, 1), endpoint("b", 1, 1)
	var p *Pool
	a.Provider = fakeProvider{complete: func(context.Context) error {
		if err := p.Apply(2, map[string]int{"a": 1, "b": 1}); err != nil {
			t.Fatal(err)
		}
		return model.ErrNotExecuted
	}}
	b.Provider = model.Mock{}
	p = pool(t, Weighted, a, b)
	var trace Trace
	_, err := p.Complete(WithTrace(t.Context(), &trace), model.CompletionRequest{})
	if err != nil || trace.Version != 1 || len(trace.Attempts) != 2 || trace.Attempts[0].Result != "not_executed" || trace.Attempts[1].Result != "ok" || p.current.credits[1] != 0 {
		t.Fatalf("%+v", trace)
	}
}

func TestOldBreakerResetsBothSchedules(t *testing.T) {
	p := pool(t, Weighted, endpoint("a", 2, 8), endpoint("b", 1, 8))
	old := p.pin()
	defer p.unpin(old)
	now := time.Now()
	l := p.selectLease(now, -1, old)
	if p.Apply(2, map[string]int{"a": 3, "b": 1}) != nil {
		t.Fatal("apply")
	}
	p.current.credits[0] = 3
	p.states[0].failures = failureThreshold - 1
	l.release(failure, now)
	if old.credits[0] != 0 || p.current.credits[0] != 0 || !p.Snapshot().Instances[0].Open {
		t.Fatal("stale credit")
	}
}

func TestProbeInvalidatesBothCredits(t *testing.T) {
	p := pool(t, Weighted, endpoint("a", 2, 8), endpoint("b", 1, 8))
	old := p.pin()
	defer p.unpin(old)
	if p.Apply(2, map[string]int{"a": 3, "b": 1}) != nil {
		t.Fatal("apply")
	}
	old.credits[0], p.current.credits[0] = 2, 3
	p.recordHealth(0, 0, false)
	if old.credits[0] != 0 || p.current.credits[0] != 0 {
		t.Fatal("probe left stale credits")
	}
}

func TestHalfOpenBeforeAndDuringTrial(t *testing.T) {
	p := pool(t, Weighted, endpoint("a", 1, 8))
	p.states[0].openUntil = time.Now().Add(-time.Second)
	snap := func() Instance { return p.Snapshot().Instances[0] }
	if x := snap(); !x.HalfOpen || x.Trial || x.Open {
		t.Fatal(x)
	}
	l := p.acquire(time.Now(), -1)
	if x := snap(); l == nil || !x.Trial || !x.HalfOpen {
		t.Fatal(x)
	}
	l.release(success, time.Now())
	if x := snap(); x.HalfOpen || x.Trial || x.Open {
		t.Fatal(x)
	}
}

func TestInitializeOnlyBeforeServing(t *testing.T) {
	weights := map[string]int{"a": 2, "b": 1}
	for _, served := range []bool{false, true} {
		p := pool(t, Weighted, endpoint("a", 1, 1), endpoint("b", 1, 1))
		if served {
			p.unpin(p.pin())
		} else if err := p.Initialize(1, weights); err != nil {
			t.Fatal(err)
		}
		if p.Initialize(1, weights) == nil || p.Apply(1, weights) == nil {
			t.Fatal("same-version rewrite")
		}
		if err := p.Apply(2, weights); err != nil {
			t.Fatal(err)
		}
		if p.Initialize(1, weights) == nil {
			t.Fatal("version rollback")
		}
	}
}
