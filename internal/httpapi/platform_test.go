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
