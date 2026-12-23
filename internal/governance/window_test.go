package governance

import (
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/routing"
)

func TestAttributionGuards(t *testing.T) {
	now := time.Now()
	s := routing.Snapshot{Version: 1, Strategy: routing.Weighted, Instances: []routing.Instance{
		{ID: "mock-a", Weight: 2, Capacity: 8, Healthy: true, LastProbe: now},
		{ID: "mock-b", Weight: 1, Capacity: 8, Healthy: true, LastProbe: now}}}
	e := Evidence{ID: "sample", Version: 1}
	for i := range e.Windows {
		w := &e.Windows[i]
		w.End = now.Add(time.Duration(i-1) * time.Minute)
		w.Requests = 300
		w.A.Success = 200
		w.B.Success = 100
		w.A.Attempts = 200
		w.B.Attempts = 100
		w.A.First[100] = 200
		w.B.First[1] = 100
	}
	if !safe(s, e, 1, 1, now) || safe(s, e, 1, 100, now) || safe(s, e, 1, 1, now.Add(6*time.Minute)) {
		t.Fatal("weight or freshness guard")
	}
	for _, n := range []int{5, 6, 8} {
		s.Instances[1].Inflight = n
		if safe(s, e, 1, 1, now) != (n < 6) {
			t.Fatal("live receiver capacity", n)
		}
	}
	s.Instances[1].Inflight = 0
	for i := range s.Instances {
		s.Instances[i].HalfOpen = true
		if safe(s, e, 1, 1, now) {
			t.Fatal("half-open accepted")
		}
		s.Instances[i].HalfOpen = false
	}
	reverse := e
	for i, w := range e.Windows {
		reverse.Windows[i].A, reverse.Windows[i].B = w.B, w.A
	}
	if !safe(s, reverse, 3, 1, now) {
		t.Fatal("reverse direction")
	}
	s.Instances[0].Inflight = 6
	if safe(s, reverse, 3, 1, now) {
		t.Fatal("reverse receiver full")
	}
	s.Instances[0].Inflight = 0
	for _, tc := range []struct {
		name, code string
		pg, write  time.Duration
	}{
		{"quota", "quota_exceeded", 0, 0}, {"watermark", "quota_unavailable", 0, 0}, {"billing", "ok", 150 * time.Millisecond, 0}, {"downstream", "ok", 0, 150 * time.Millisecond}, {"committed_error", "upstream_error", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Recorder{current: e.Windows[1]}
			r.Record(routing.Trace{}, "sse", tc.code, 0, 0, tc.pg, 0, tc.write, false)
			test := e
			test.Windows[1] = r.current
			if safe(s, test, 1, 1, now) {
				t.Fatal("unsafe adjustment")
			}
		})
	}
}

func TestEvidenceContinuity(t *testing.T) {
	now := time.Now()
	e := Evidence{ID: "sample", Windows: [2]Window{{End: now.Add(-time.Minute)}, {End: now}}}
	if !fresh(e, now) || fresh(e, now.Add(301*time.Second)) || fresh(e, now.Add(-time.Second)) {
		t.Fatal("age")
	}
	e.Windows[0].End = now.Add(-64 * time.Second)
	if fresh(e, now) {
		t.Fatal("gap")
	}
	e.Windows[0].End = now.Add(-60 * time.Second)
	e.Windows[0].Invalid = true
	if fresh(e, now) {
		t.Fatal("invalid")
	}
}

func TestPairEvidenceGuards(t *testing.T) {
	now := time.Now()
	s := routing.Snapshot{Version: 1, Strategy: routing.Weighted, Instances: []routing.Instance{
		{ID: "qwen-a", Weight: 2, Capacity: 1, Healthy: true, LastProbe: now},
		{ID: "qwen-b", Weight: 1, Capacity: 1, Healthy: true, LastProbe: now}}}
	e := Evidence{QwenDemo: true, Version: 1, ID: "pair"}
	for i := range e.Windows {
		w := &e.Windows[i]
		w.End = now.Add(time.Duration(i-1) * 12 * time.Second)
		w.Requests, w.TTFTCount = 6, 6
		w.A = Stats{Primary: 4, Attempts: 4, Success: 4, HeldMS: 4000}
		w.B = Stats{Primary: 2, Attempts: 2, Success: 2, HeldMS: 400}
		w.A.First[50], w.B.First[10] = 4, 2
	}
	if !safe(s, e, 1, 1, now) {
		t.Fatal("valid pair rejected")
	}
	mock := e
	mock.QwenDemo = false
	if fresh(mock, now) || verify(mock, e) != "insufficient" {
		t.Fatal("mixed evidence")
	}
	s.Instances[1].Inflight = 1
	if safe(s, e, 1, 1, now) {
		t.Fatal("busy receiver")
	}
	s.Instances[1].Inflight = 0
	e.Windows[0].B.HeldMS = 6000 // Three projected requests at 3s each occupy 75%.
	if safe(s, e, 1, 1, now) {
		t.Fatal("projected saturation")
	}
	e.Windows[1].TTFTCount--
	if fresh(e, now) {
		t.Fatal("missing first content")
	}
}

func TestQwenReviewContinuity(t *testing.T) {
	now := time.Now()
	snap := routing.Snapshot{Version: 1, Instances: []routing.Instance{{Healthy: true}, {Healthy: true}}}
	r := Recorder{qwenDemo: true, start: now, lastSample: now, latest: Evidence{ID: "baseline", Version: 1, QwenDemo: true}}
	for i := range r.latest.Windows {
		w := &r.latest.Windows[i]
		w.End = now.Add(time.Duration(i-1) * 12 * time.Second)
		w.Requests, w.TTFTCount = 6, 6
		w.A.Success, w.A.Attempts, w.B.Success, w.B.Attempts = 4, 4, 2, 2
	}
	for i := 1; i <= 301; i++ {
		at := now.Add(time.Duration(i) * time.Second)
		for j := range snap.Instances {
			snap.Instances[j].LastProbe = at
		}
		r.observe(at, snap, true)
		if e := r.read(); e.ID != "baseline" || fresh(e, at) != (i <= 300) {
			t.Fatalf("review second %d", i)
		}
	}
	r.observe(now.Add(306*time.Second), snap, true)
	if r.read().ID != "" {
		t.Fatal("sampling gap retained evidence")
	}
}

func TestInterruptedEvidenceRecovery(t *testing.T) {
	start := time.Unix(1700000000, 0)
	snap := routing.Snapshot{Version: 1, Strategy: routing.Weighted, Instances: []routing.Instance{
		{Weight: 2, Capacity: 8, Healthy: true}, {Weight: 1, Capacity: 8, Healthy: true},
	}}
	for _, tc := range []struct {
		offset time.Duration
		reason string
	}{
		{-time.Second, "clock_anomaly"}, {5 * time.Second, "window_discontinuity"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			r := Recorder{lastSample: start, start: start, latest: Evidence{ID: "old", Version: 1}}
			now := start.Add(tc.offset)
			tick := func() {
				for i := range snap.Instances {
					snap.Instances[i].LastProbe = now
				}
				r.sample(now, snap)
			}
			tick()
			if e := r.readAt(now); e.ID != "" || freshnessReason(e, now) != tc.reason {
				t.Fatalf("reset: %q %s", e.ID, freshnessReason(e, now))
			}
			for round := 0; round < 2; round++ {
				r.current = Window{Requests: 300, A: Stats{Success: 200, Attempts: 200}, B: Stats{Success: 100, Attempts: 100}}
				r.current.A.First[100] = 200
				r.current.B.First[1] = 100
				for i := 0; i < 30; i++ {
					now = now.Add(2 * time.Second)
					tick()
				}
				e := r.readAt(now)
				if e.ID == "old" || safe(snap, e, 1, 1, now) != (round == 1) {
					t.Fatalf("window %d: %s", round+1, adjustmentReason(snap, e, 1, 1, now))
				}
			}
			e := r.readAt(now)
			if got := freshnessReason(r.readAt(now.Add(5*time.Second)), now.Add(5*time.Second)); got != "window_discontinuity" {
				t.Fatal(got)
			}
			if !fresh(e, now.Add(5*time.Minute)) || freshnessReason(e, now.Add(5*time.Minute+time.Nanosecond)) != "evidence_expired" {
				t.Fatal("expiry boundary")
			}
			snap.Instances[1].Inflight = 6
			if got := adjustmentReason(snap, e, 1, 1, now); got != "insufficient_capacity" {
				t.Fatal(got)
			}
			snap.Instances[1].Inflight = 0
		})
	}
}

func TestDemoClockScope(t *testing.T) {
	start := time.Unix(1700000000, 0)
	r := Recorder{demoClock: func(raw time.Time) time.Time { return raw.Add(-10 * time.Second) }}
	if !r.observationTime(start).Equal(start) {
		t.Fatal("clock override outside Qwen demo")
	}
	r.qwenDemo = true
	snap := routing.Snapshot{Version: 1}
	r.sample(start.Add(10*time.Second), snap)
	if !r.start.Equal(start) {
		t.Fatal("demo did not normalize time")
	}
	r.sample(start.Add(15*time.Second), snap)
	if !r.start.Equal(start.Add(5 * time.Second)) {
		t.Fatal("real sampling gap ignored")
	}
}
