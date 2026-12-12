package governance

import (
	"crypto/rand"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dazhongzong/agentflow/internal/routing"
)

// Fixed-size, non-overlapping 60s evidence. Values are milliseconds.
// Last bucket includes overflow and cannot establish a latency difference.
type Histogram [202]int

func (h *Histogram) add(d time.Duration) { h[min(len(h)-1, int(d/time.Millisecond))]++ }
func (h Histogram) P95() int {
	n := 0
	for _, x := range h {
		n += x
	}
	rank := (95*n + 99) / 100
	for i, x := range h {
		rank -= x
		if rank <= 0 {
			return i
		}
	}
	return 0
}

type Stats struct {
	Attempts, Primary, Success, Peak int
	First                            Histogram
	FirstP95MS                       int
	HeldMS                           float64
}
type Window struct {
	End                         time.Time
	Requests, Errors, TTFTCount int
	TTFTMS                      float64
	Total                       Histogram
	A, B                        Stats
	Invalid                     bool
}
type Evidence struct {
	ID      string
	Version int64
	Windows [2]Window
}
type Recorder struct {
	mu                sync.Mutex
	dropped           atomic.Bool
	start, lastSample time.Time
	current           Window
	latest            Evidence
	history           [30]Window
	index             int
}

func (r *Recorder) Record(trace routing.Trace, mode, outcome string, ttft, total, ledger, admit, write time.Duration, cleanupFailed bool) {
	if !r.mu.TryLock() {
		r.dropped.Store(true)
		return
	}
	defer r.mu.Unlock()
	w := &r.current
	w.Requests++
	w.Total.add(total)
	if outcome != "ok" {
		w.Errors++
	}
	if cleanupFailed || (trace.Version != 0 && trace.Version != r.latest.Version) || outcome == "quota_unavailable" || outcome == "billing_unavailable" || ledger > 100*time.Millisecond || admit > 50*time.Millisecond || write > 50*time.Millisecond {
		w.Invalid = true
	}
	if outcome == "ok" && ttft > 0 {
		w.TTFTCount++
		w.TTFTMS += float64(ttft) / 1e6
	}
	for i, a := range trace.Attempts {
		s := &w.A
		if a.Endpoint == "mock-b" {
			s = &w.B
		} else if a.Endpoint != "mock-a" {
			w.Invalid = true
			continue
		}
		s.Attempts++
		if i == 0 {
			s.Primary++
		}
		s.HeldMS += float64(a.Held) / 1e6
		if mode == "sse" && outcome == "ok" && a.Result == "ok" && a.FirstWait > 0 {
			s.Success++
			s.First.add(a.FirstWait)
		}
	}
}

func (r *Recorder) sample(now time.Time, s routing.Snapshot) {
	r.mu.Lock()
	defer r.mu.Unlock()
	gap := now.Sub(r.lastSample)
	wallGap := now.Round(0).Sub(r.lastSample.Round(0))
	r.lastSample = now
	if gap < 0 || gap > 4*time.Second || (gap-wallGap).Abs() > time.Second || s.Version != r.latest.Version || s.Draining != 0 || r.start.IsZero() {
		r.start = now
		r.latest = Evidence{Version: s.Version}
		r.current = Window{}
		r.dropped.Store(false)
		return
	}
	for i, x := range s.Instances {
		if !x.Healthy || x.Open || x.HalfOpen || x.Trial || now.Sub(x.LastProbe) > 12*time.Second {
			r.current.Invalid = true
		}
		if i == 0 {
			r.current.A.Peak = max(x.Inflight, r.current.A.Peak)
		} else {
			r.current.B.Peak = max(x.Inflight, r.current.B.Peak)
		}
	}
	if now.Sub(r.start) < time.Minute {
		return
	}
	r.current.A.FirstP95MS = r.current.A.First.P95()
	r.current.B.FirstP95MS = r.current.B.First.P95()
	r.current.End = now
	if r.dropped.Swap(false) || now.Sub(r.start) > 63*time.Second {
		r.current.Invalid = true
	}
	r.history[r.index%len(r.history)] = r.current
	r.index++
	r.latest.Windows = [2]Window{r.latest.Windows[1], r.current}
	r.latest.ID = rand.Text()
	r.start = now
	r.current = Window{}
}
func (r *Recorder) read() Evidence {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.latest
	if r.dropped.Load() || r.current.Invalid || time.Since(r.lastSample) > 4*time.Second {
		e.ID = ""
		e.Windows[1].Invalid = true
	}
	return e
}

func fresh(e Evidence, now time.Time) bool {
	gap := e.Windows[1].End.Sub(e.Windows[0].End)
	age := now.Sub(e.Windows[1].End)
	return e.ID != "" && gap >= time.Minute && gap <= 63*time.Second && age >= 0 && age <= 5*time.Minute && !e.Windows[0].Invalid && !e.Windows[1].Invalid
}

func safe(s routing.Snapshot, e Evidence, a, b int, now time.Time) bool {
	if !fresh(e, now) || s.Strategy != routing.Weighted || s.Draining != 0 || len(s.Instances) != 2 || e.Version != s.Version || e.ID == "" || a < 1 || b < 1 || a > 1000 || b > 1000 {
		return false
	}
	x, y := s.Instances[0], s.Instances[1]
	for _, i := range s.Instances {
		if !i.Healthy || i.Open || i.HalfOpen || i.Trial || i.LastProbe.After(now) || now.Sub(i.LastProbe) > 12*time.Second {
			return false
		}
	}
	delta := a*y.Weight - b*x.Weight
	receiver := y
	if delta > 0 {
		receiver = x
	}
	if receiver.Capacity <= 0 || receiver.Inflight*4 >= receiver.Capacity*3 {
		return false
	}
	if delta == 0 || 5*max(delta, -delta) > (a+b)*(x.Weight+y.Weight) {
		return false
	}
	for _, w := range e.Windows {
		slow, fast, capacity, weight := w.A, w.B, y.Capacity, b
		if delta > 0 {
			slow, fast, capacity, weight = w.B, w.A, x.Capacity, a
		}
		if fast.Attempts == 0 || fast.First.P95() == 201 || w.Invalid || w.End.After(now) || slow.Success < 100 || fast.Success < 100 || w.Errors != 0 || slow.First.P95()-fast.First.P95() < 51 || fast.Peak*4 >= capacity*3 {
			return false
		}
		predicted := float64(w.Requests*weight) / float64(a+b) * fast.HeldMS / float64(fast.Attempts) / 60000
		if predicted >= float64(capacity)*.75 {
			return false
		}
	}
	return true
}

func verify(before, after Evidence) string {
	result := "improved"
	for i, w := range after.Windows {
		b := before.Windows[i]
		if w.A.Primary+w.B.Primary != w.Requests || b.A.Primary+b.B.Primary != b.Requests || w.TTFTCount == 0 || b.TTFTCount == 0 || w.Requests == 0 || b.Requests == 0 || w.Invalid || b.Invalid || w.Requests*10 < b.Requests*9 || w.Requests*10 > b.Requests*11 || w.Total.P95() == 201 || b.Total.P95() == 201 || w.A.Success < 100 || w.B.Success < 100 {
			return "insufficient"
		}
		if float64(w.Errors)/float64(w.Requests) > float64(b.Errors)/float64(b.Requests)+.01 || w.Total.P95()*5 > b.Total.P95()*6 {
			return "degraded"
		}
		if absRatio := float64(w.TTFTCount)/float64(w.Requests) - float64(b.TTFTCount)/float64(b.Requests); absRatio > .05 || absRatio < -0.05 {
			return "insufficient"
		}
		if w.TTFTMS/float64(w.TTFTCount) > b.TTFTMS/float64(b.TTFTCount)-10 {
			result = "no_gain"
		}
	}
	return result
}
