package httpapi

import (
	"sort"
	"time"

	"github.com/dazhongzong/agentflow/internal/routing"
)

// Fixed upper bounds keep memory independent of request volume. The final
// bucket is unbounded and reported separately, never as a finite latency.
var firstBounds = [...]int{1, 2, 4, 6, 8, 10, 12, 14, 16, 18, 20, 22, 24, 26, 28, 30, 35, 40, 50, 60, 80, 100, 150, 200, 300, 500, 750, 1000, 1500, 2000, 3000, 5000, 10000, 15000, 30000, 60000, 120000}

// Aggregation keys come from authorized model bindings and server error codes.
// Never retain prompts, IDs, credentials, raw errors or per-request traces.
type modelStats struct {
	firstBins                                       [len(firstBounds) + 1]int
	FirstP95UpperMS                                 int
	Requests, FirstCount, ReserveCount, FinishCount int
	TotalMS, FirstMS, ReserveMS, FinishMS           float64
	Errors                                          map[string]int
}

func milliseconds(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func (s *modelStats) record(d time.Duration, o *observation) {
	s.Requests++
	s.TotalMS += milliseconds(d)
	if o.ttft > 0 {
		s.FirstCount++
		index := sort.Search(len(firstBounds), func(i int) bool {
			return o.ttft <= time.Duration(firstBounds[i])*time.Millisecond
		})
		s.firstBins[index]++
		s.FirstMS += milliseconds(o.ttft)
	}
	if o.reserve > 0 {
		s.ReserveCount++
		s.ReserveMS += milliseconds(o.reserve)
	}
	if o.finish > 0 {
		s.FinishCount++
		s.FinishMS += milliseconds(o.finish)
	}
	if o.outcome != "ok" {
		if s.Errors == nil {
			s.Errors = make(map[string]int)
		}
		s.Errors[o.outcome]++
	}
}

func (t *trafficTrend) totals(now time.Time) map[string]*modelStats {
	out := make(map[string]*modelStats)
	end := now.Unix() / 5 * 5
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.points {
		p := &t.points[i]
		if p.Start < end-300 || p.Start >= end {
			continue
		}
		for model, v := range p.models {
			if out[model] == nil {
				out[model] = &modelStats{Errors: make(map[string]int)}
			}
			s := out[model]
			s.Requests += v.Requests
			s.TotalMS += v.TotalMS
			s.FirstCount += v.FirstCount
			for j, n := range v.firstBins {
				s.firstBins[j] += n
			}
			s.FirstMS += v.FirstMS
			s.ReserveCount += v.ReserveCount
			s.ReserveMS += v.ReserveMS
			s.FinishCount += v.FinishCount
			s.FinishMS += v.FinishMS
			for code, n := range v.Errors {
				s.Errors[code] += n
			}
		}
	}
	for _, s := range out {
		if s.FirstCount == 0 {
			continue
		}
		rank := s.FirstCount - s.FirstCount/20
		for i, limit := range firstBounds {
			rank -= s.firstBins[i]
			if rank <= 0 {
				s.FirstP95UpperMS = limit
				break
			}
		}
	}
	return out
}

type workerStatus struct {
	State              string
	Inflight, Capacity int
}

type diagnostics struct {
	Route   routing.Snapshot
	Workers map[string]workerStatus
	Models  map[string]*modelStats
	End     int64
}

func (m *Metrics) diagnostics(now time.Time) diagnostics {
	d := diagnostics{Models: m.trend.totals(now), Workers: make(map[string]workerStatus), End: now.Unix() / 5 * 5}
	if m.pool != nil {
		d.Route = m.pool.Snapshot()
	}
	for name, snapshot := range m.workers {
		state, busy := snapshot()
		d.Workers[name] = workerStatus{state, busy, 1}
	}
	return d
}
