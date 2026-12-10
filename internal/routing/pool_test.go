package routing

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/model"
)

func endpoint(id string, weight, capacity int) Endpoint {
	return Endpoint{ID: id, Weight: weight, Capacity: capacity, Provider: model.Mock{}, Probe: func(context.Context) error { return nil }}
}

func pool(t *testing.T, strategy Strategy, cfg ...Endpoint) *Pool {
	t.Helper()
	p, err := New(cfg, strategy, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSelection(t *testing.T) {
	now := time.Now()
	a, b := endpoint("a", 5, 0), endpoint("b", 2, 0)
	p := pool(t, Weighted, a, b)
	var counts [2]int
	for range 70 {
		l := p.acquire(now, -1)
		counts[l.index]++
		l.release(success, now)
	}
	if counts != [2]int{50, 20} {
		t.Fatalf("weighted counts = %v", counts)
	}
	p = pool(t, LeastInflight, a, b)
	first := p.acquire(now, -1)
	second := p.acquire(now, -1)
	if first.index == second.index {
		t.Fatal("Least Inflight ignored active lease")
	}
	first.release(success, now)
	next := p.acquire(now, -1)
	if next.index != first.index {
		t.Fatal("Least Inflight did not select freed endpoint")
	}
	next.release(success, now)
	second.release(success, now)
}

func TestCapacityAndRepeatedRelease(t *testing.T) {
	p := pool(t, Weighted, endpoint("a", 1, 0))
	now := time.Now()
	var workers sync.WaitGroup
	leases := make(chan *lease, 100)
	for range 100 {
		workers.Go(func() {
			if l := p.acquire(now, -1); l != nil {
				leases <- l
			}
		})
	}
	workers.Wait()
	if len(leases) != 8 {
		t.Fatalf("reserved %d slots, want 8", len(leases))
	}
	if _, err := p.Complete(context.Background(), model.CompletionRequest{}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("saturated Complete: %v", err)
	}
	close(leases)
	for l := range leases {
		workers.Go(func() { l.release(success, now) })
		workers.Go(func() { l.release(failure, now) })
	}
	workers.Wait()
	if got := p.states[0].inflight; got != 0 {
		t.Fatalf("inflight after duplicate release = %d", got)
	}
}

func TestCircuitTrialAndGeneration(t *testing.T) {
	p := pool(t, Weighted, endpoint("a", 1, 0))
	now := time.Now()
	old := p.acquire(now, -1)
	for range 3 {
		p.acquire(now, -1).release(failure, now)
	}
	if l := p.acquire(now.Add(cooldown-time.Nanosecond), -1); l != nil {
		t.Fatal("selected open endpoint")
	}
	trialTime := now.Add(cooldown)
	trial := p.acquire(trialTime, -1)
	if trial == nil || p.acquire(trialTime, -1) != nil {
		t.Fatal("expected exactly one half-open trial")
	}
	p.recordHealth(0, old.generation, false)
	old.release(success, trialTime)
	if p.acquire(trialTime, -1) != nil || p.states[0].failures != 3 || p.states[0].unhealthy {
		t.Fatal("old request or probe changed new circuit state")
	}
	trial.release(neutral, trialTime)
	p.acquire(trialTime, -1).release(failure, trialTime)
	if p.acquire(trialTime, -1) != nil {
		t.Fatal("failed trial did not reopen the circuit")
	}
	p.acquire(trialTime.Add(cooldown), -1).release(success, trialTime.Add(cooldown))
	if p.acquire(trialTime, -1) == nil || p.acquire(trialTime, -1) == nil {
		t.Fatal("recovered circuit still limits trials")
	}
}

func TestProbeHealthAndExit(t *testing.T) {
	calls := make(chan context.Context, 8)
	outcome := make(chan error, 8)
	e := endpoint("a", 1, 0)
	e.Probe = func(ctx context.Context) error {
		select {
		case calls <- ctx:
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case err := <-outcome:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	p := pool(t, Weighted, e)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.probe(ctx, time.Millisecond, time.Second)
	}()
	nextProbe := func() context.Context {
		t.Helper()
		select {
		case probe := <-calls:
			return probe
		case <-time.After(2 * time.Second):
			t.Fatal("probe did not start")
			return nil
		}
	}
	first := nextProbe()
	if deadline, ok := first.Deadline(); !ok || time.Until(deadline) > time.Second {
		t.Fatal("probe has no bounded timeout")
	}
	outcome <- fmt.Errorf("probe failed")
	nextProbe() // The next call starts after the previous result is recorded.
	if p.acquire(time.Now(), -1) != nil {
		t.Fatal("unhealthy endpoint was selected")
	}
	outcome <- nil
	running := nextProbe()
	l := p.acquire(time.Now(), -1)
	if l == nil {
		t.Fatal("healthy endpoint did not return to service")
	}
	l.release(success, time.Now())
	cancel()
	select {
	case <-done:
		if running.Err() != context.Canceled {
			t.Fatalf("running probe: %v", running.Err())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("probe workers did not exit")
	}
}

func TestHealthRecoveryDoesNotFreeActiveTrial(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result outcome
	}{
		{"stale success", success},
		{"stale failure", failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := pool(t, Weighted, endpoint("a", 1, 8))
			now := time.Now()
			for range failureThreshold {
				p.acquire(now, -1).release(failure, now)
			}
			openUntil := now.Add(cooldown)
			trial := p.acquire(openUntil, -1)
			if trial == nil {
				t.Fatal("half-open trial was not admitted")
			}
			p.recordHealth(0, trial.generation, false)
			if p.acquire(openUntil, -1) != nil {
				t.Fatal("unhealthy endpoint admitted a request")
			}
			p.recordHealth(0, p.states[0].generation, true)
			if p.states[0].unhealthy {
				t.Fatal("health did not recover")
			}
			if p.acquire(openUntil, -1) != nil {
				t.Fatal("health recovery admitted a second half-open trial")
			}

			trial.release(tc.result, openUntil)
			state := p.states[0]
			if state.inflight != 0 || state.failures != failureThreshold || !state.openUntil.Equal(openUntil) {
				t.Fatalf("stale trial changed breaker state: %+v", state)
			}
			next := p.acquire(openUntil, -1)
			if next == nil {
				t.Fatal("old trial did not release its qualification")
			}
			trial.release(neutral, openUntil)
			if p.acquire(openUntil, -1) != nil {
				t.Fatal("duplicate old release cleared the replacement trial")
			}
			next.release(success, openUntil)
			if !p.states[0].openUntil.IsZero() || p.states[0].failures != 0 {
				t.Fatal("current successful trial did not close the breaker")
			}
		})
	}
}
