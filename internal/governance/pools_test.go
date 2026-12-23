package governance

import (
	"fmt"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/routing"
)

func namedSnapshot(n int, now time.Time) routing.Snapshot {
	s := routing.Snapshot{Version: 1, Strategy: routing.Weighted}
	for i := range n {
		weight := 1
		if i == 0 {
			weight = 2
		}
		s.Instances = append(s.Instances, routing.Instance{ID: fmt.Sprintf("node-%d", i), Weight: weight, Capacity: 8, Healthy: true, LastProbe: now})
	}
	return s
}

func recordWindows(r *Recorder, s routing.Snapshot, end time.Time) {
	start := end.Add(-2 * time.Minute)
	r.sample(start, s)
	for round := range 2 {
		for i, x := range s.Instances {
			wait := time.Millisecond
			if i == 0 {
				wait = 100 * time.Millisecond
			}
			for range x.Weight * 100 {
				trace := routing.Trace{Version: s.Version, Attempts: []routing.Attempt{{Endpoint: x.ID, Result: "ok", FirstWait: wait, Held: wait}}}
				r.Record(trace, "sse", "ok", wait, wait, 0, 0, 0, false)
			}
		}
		for tick := 1; tick <= 30; tick++ {
			r.sample(start.Add(time.Duration(round*30+tick)*2*time.Second), s)
		}
	}
}

func TestNamedPools(t *testing.T) {
	now := time.Now()
	for _, n := range []int{1, 2, 3, 5} {
		s := namedSnapshot(n, now)
		r := Recorder{pool: "pool.mock", members: weightsOf(s)}
		recordWindows(&r, s, now)
		e := r.readAt(now)
		weights := weightsOf(s)
		weights["node-0"] = 1
		if n == 1 {
			if got := namedReason(s, e, weights, now, false); got != "diagnosis_only" {
				t.Fatal(got)
			}
			continue
		}
		if got := namedReason(s, e, weights, now, false); got != "" {
			t.Fatalf("n=%d: %s", n, got)
		}
		s.Instances[1].Inflight = 6
		if got := namedReason(s, e, weights, now, false); got != "insufficient_capacity" {
			t.Fatal(got)
		}
		s.Instances[1].Inflight = 0
		delete(weights, "node-1")
		if got := namedReason(s, e, weights, now, false); got != "invalid_weights" {
			t.Fatal(got)
		}
		weights["node-1"] = 1
		e.Windows[0].Instances["node-1"].Success = 0
		if got := namedReason(s, e, weights, now, false); got != "insufficient_samples" {
			t.Fatal(got)
		}
	}
}

func TestNamedDiagnostics(t *testing.T) {
	now := time.Now()
	s := namedSnapshot(3, now)
	r := Recorder{pool: "pool.mock", members: weightsOf(s)}
	recordWindows(&r, s, now)
	e := r.readAt(now)
	weights := map[string]int{"node-0": 1, "node-1": 1, "node-2": 1}
	reply := Reply{Route: s}
	reply.forecast(e, weights)
	if len(reply.Shares) != 3 || reply.EstimatedOccupancy["node-1"] <= 0 {
		t.Fatal("missing estimates")
	}
	e.Windows[0].QuotaDenied = 1
	if got := namedReason(s, e, weights, now, false); got != "quota_denied" {
		t.Fatal(got)
	}
	e.Windows[0].QuotaDenied = 0
	e.Windows[0].Instances["node-0"].First = Histogram{1: 200}
	if got := namedReason(s, e, weights, now, false); got != "latency_gap_insufficient" {
		t.Fatal(got)
	}
	if got := namedReason(s, e, weights, now.Add(301*time.Second), false); got != "evidence_expired" {
		t.Fatal(got)
	}
}

func TestProviderFailureAttribution(t *testing.T) {
	now := time.Now()
	snap := namedSnapshot(2, now)
	r := Recorder{pool: "pool.mock", members: weightsOf(snap)}
	r.sample(now, snap)
	record := func(outcome string, attempts ...routing.Attempt) {
		r.Record(routing.Trace{Version: snap.Version, Attempts: attempts}, "sse", outcome, 0, 0, 0, 0, 0, false)
	}
	a := routing.Attempt{Endpoint: "node-0", Result: "failed"}
	b := routing.Attempt{Endpoint: "node-1", Result: "timeout"}
	record("upstream_timeout", b)
	record("upstream_error", a, b)
	record("upstream_error", routing.Attempt{Endpoint: "node-0", Result: "canceled"})
	record("model_unavailable")
	record("quota_exceeded", a)
	w := r.current
	if w.ProviderErrors != 4 || w.Instances["node-0"].ProviderErrors != 0 || w.Instances["node-1"].ProviderErrors != 1 {
		t.Fatalf("provider failures pool=%d node-0=%d node-1=%d", w.ProviderErrors, w.Instances["node-0"].ProviderErrors, w.Instances["node-1"].ProviderErrors)
	}
}
