package httpapi

import (
	"github.com/dazhongzong/agentflow/internal/billing"
	"testing"
	"time"
)

func TestTrafficBuckets(t *testing.T) {
	var trend trafficTrend
	now := time.Unix(10000, 0)
	trend.add(now.Add(-300*time.Second), time.Millisecond, &observation{outcome: "ok"})
	trend.add(now.Add(-time.Second), 3*time.Millisecond, &observation{outcome: "ok", evidence: billing.Evidence{Kind: billing.Known, Output: 7}})
	trend.add(now.Add(-time.Second), 7*time.Millisecond, &observation{outcome: "rejected"})
	trend.add(now, time.Second, &observation{})
	points := trend.snapshot(now)
	if len(points) != 60 || points[0].Requests != 1 || points[59].Requests != 2 || points[59].Errors != 1 || points[59].Output != 7 || points[59].TotalMS != 10 {
		t.Fatal(points)
	}
	if trend.snapshot(now.Add(310 * time.Second))[59].Requests != 0 {
		t.Fatal("stale bucket")
	}
}

func TestModelDiagnostics(t *testing.T) {
	m := NewMetrics(nil)
	m.TrackWorker("local", func() (string, int) { return "recovering", 0 })
	now := time.Unix(10000, 0)
	m.trend.add(now.Add(-300*time.Second), 10*time.Millisecond, &observation{
		model: "mock", outcome: "ok", ttft: 2 * time.Millisecond, reserve: time.Millisecond, finish: 3 * time.Millisecond})
	m.trend.add(now.Add(-time.Second), time.Millisecond, &observation{model: "mock", outcome: "quota_exceeded"})
	m.trend.add(now, time.Second, &observation{model: "mock", outcome: "ok"})
	d := m.diagnostics(now)
	s := d.Models["mock"]
	if s == nil || s.Requests != 2 || s.FirstCount != 1 || s.FirstMS != 2 || s.TotalMS != 11 ||
		s.ReserveCount != 1 || s.ReserveMS != 1 || s.FinishCount != 1 || s.FinishMS != 3 ||
		s.Errors["quota_exceeded"] != 1 || d.Workers["local"].State != "recovering" {
		t.Fatal(d)
	}
	if len(m.diagnostics(now.Add(305*time.Second)).Models) != 0 {
		t.Fatal("expired samples")
	}
}

func TestFirstContentP95AcrossBuckets(t *testing.T) {
	var trend trafficTrend
	now := time.Unix(10000, 0)
	for i := range 20 {
		d := 17*time.Millisecond + time.Nanosecond
		if i == 19 {
			d = time.Second
		}
		trend.add(now.Add(-time.Duration(i+1)*time.Second), d, &observation{model: "mock", outcome: "ok", ttft: d})
	}
	if s := trend.totals(now)["mock"]; s.FirstP95UpperMS != 18 || s.FirstCount != 20 {
		t.Fatal(s)
	}
	trend.add(now.Add(-time.Second), time.Second, &observation{model: "mock", outcome: "ok", ttft: time.Second})
	if s := trend.totals(now)["mock"]; s.FirstP95UpperMS != 1000 {
		t.Fatal(s)
	}
}
