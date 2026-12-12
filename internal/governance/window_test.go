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
