package governance

import (
	"crypto/rand"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dazhongzong/agentflow/internal/routing"
)

// Mock uses 1ms bins; real models use 20ms bins. Only the isolated
// Qwen demo uses two 12s windows with six requests each.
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
	Attempts, Primary, Success, Peak, ProviderErrors int
	First                                            Histogram
	FirstP95MS                                       int
	HeldMS                                           float64
}
type Window struct {
	QuotaDenied, AdmissionErrors, ProviderErrors int
	Instances                                    map[string]*Stats `json:",omitempty"`
	End                                          time.Time
	Requests, Errors, TTFTCount                  int
	TTFTMS                                       float64
	Total                                        Histogram
	A, B                                         Stats
	Invalid                                      bool
}
type Evidence struct {
	PoolID string `json:",omitempty"`
	Real   bool   `json:",omitempty"`
	// Transient recorder state, never persisted as proposal evidence.
	interruption string
	QwenDemo     bool `json:",omitempty"`
	ID           string
	Version      int64
	Windows      [2]Window
}
type Recorder struct {
	pool    string
	members map[string]int
	real    bool
	// Only the disposable Qwen integration harness installs this clock.
	demoClock         func(time.Time) time.Time
	qwenDemo          bool
	mu                sync.Mutex
	dropped           atomic.Bool
	start, lastSample time.Time
	current           Window
	latest            Evidence
	history           [30]Window
	index             int
}

func (r *Recorder) endpoints() (string, string) {
	if r.qwenDemo {
		return "qwen-a", "qwen-b"
	}
	return "mock-a", "mock-b"
}
func (e Evidence) duration() time.Duration {
	if e.QwenDemo {
		return 12 * time.Second
	}
	return time.Minute
}
func (e Evidence) binMS() int {
	if e.QwenDemo || e.Real {
		return 20
	}
	return 1
}
func (e Evidence) minimum() int {
	if e.QwenDemo || e.Real {
		return 2
	}
	return 100
}
func (r *Recorder) Record(trace routing.Trace, mode, outcome string, ttft, total, ledger, admit, write time.Duration, cleanupFailed bool) {
	if !r.mu.TryLock() {
		r.dropped.Store(true)
		return
	}
	defer r.mu.Unlock()
	w := &r.current
	w.Requests++
	scale := time.Duration(r.latest.binMS())
	w.Total.add(total / scale)
	aID, bID := r.endpoints()
	attributable := false
	if outcome != "ok" {
		w.Errors++
		switch outcome {
		case "quota_exceeded":
			w.QuotaDenied++
		case "quota_unavailable", "cluster_overloaded", "billing_unavailable":
			w.AdmissionErrors++
		case "upstream_timeout", "upstream_error", "model_unavailable":
			w.ProviderErrors++
			// A terminal failure after multiple attempts cannot safely be
			// attributed to the primary endpoint.
			attributable = len(trace.Attempts) == 1 && trace.Version == r.latest.Version
		}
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
		if r.pool != "" {
			s = w.Instances[a.Endpoint]
			if s == nil {
				w.Invalid = true
				continue
			}
		} else if a.Endpoint == bID {
			s = &w.B
		} else if a.Endpoint != aID {
			w.Invalid = true
			continue
		}
		s.Attempts++
		if attributable && (a.Result == "failed" || a.Result == "timeout") {
			s.ProviderErrors++
		}
		if i == 0 {
			s.Primary++
		}
		s.HeldMS += float64(a.Held) / 1e6
		if mode == "sse" && outcome == "ok" && a.Result == "ok" && a.FirstWait > 0 {
			s.Success++
			s.First.add(a.FirstWait / scale)
		}
	}
}

func (r *Recorder) observationTime(now time.Time) time.Time {
	if r.qwenDemo && r.demoClock != nil {
		return r.demoClock(now)
	}
	return now
}

func (r *Recorder) resetWindow() {
	r.current = Window{}
	if r.pool != "" {
		r.current.Instances = make(map[string]*Stats, len(r.members))
		for id := range r.members {
			r.current.Instances[id] = new(Stats)
		}
	}
}

func (r *Recorder) sample(now time.Time, s routing.Snapshot) {
	r.observe(now, s, false)
}

// During interactive Qwen review, keep checking probes and clock continuity
// without rolling empty windows or extending the lifetime of measured data.
func (r *Recorder) observe(now time.Time, s routing.Snapshot, reviewing bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now = r.observationTime(now)
	gap := now.Sub(r.lastSample)
	wallGap := now.Round(0).Sub(r.lastSample.Round(0))
	r.lastSample = now
	clockJump := wallGap < 0 || gap < 0 || (gap-wallGap).Abs() > time.Second
	if clockJump || gap > 4*time.Second || s.Version != r.latest.Version || s.Draining != 0 || r.start.IsZero() {
		r.start = now
		r.latest = Evidence{Version: s.Version, QwenDemo: r.qwenDemo, PoolID: r.pool, Real: r.real}
		if clockJump {
			r.latest.interruption = "clock_anomaly"
		}
		r.resetWindow()
		r.dropped.Store(false)
		return
	}
	for i, x := range s.Instances {
		if !x.Healthy || x.Open || x.HalfOpen || x.Trial || now.Sub(x.LastProbe) > 12*time.Second {
			r.current.Invalid = true
		}
		if r.pool != "" {
			if st := r.current.Instances[x.ID]; st != nil {
				st.Peak = max(st.Peak, x.Inflight)
			} else {
				r.current.Invalid = true
			}
		} else if i == 0 {
			r.current.A.Peak = max(x.Inflight, r.current.A.Peak)
		} else {
			r.current.B.Peak = max(x.Inflight, r.current.B.Peak)
		}
	}
	if reviewing && r.qwenDemo {
		if r.current.Requests != 0 {
			r.current.Invalid = true
		}
		return
	}
	if now.Sub(r.start) < r.latest.duration() {
		return
	}
	for _, st := range r.current.Instances {
		st.FirstP95MS = st.First.P95() * r.latest.binMS()
	}
	r.current.A.FirstP95MS = r.current.A.First.P95() * r.latest.binMS()
	r.current.B.FirstP95MS = r.current.B.First.P95() * r.latest.binMS()
	r.current.End = now
	if r.dropped.Swap(false) || now.Sub(r.start) > r.latest.duration()+3*time.Second {
		r.current.Invalid = true
	}
	r.history[r.index%len(r.history)] = r.current
	r.index++
	r.latest.Windows = [2]Window{r.latest.Windows[1], r.current}
	r.latest.ID = rand.Text()
	r.latest.interruption = ""
	r.start = now
	r.resetWindow()
}
func (r *Recorder) read() Evidence {
	return r.readAt(time.Now())
}

func (r *Recorder) readAt(now time.Time) Evidence {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.latest
	if r.dropped.Load() || r.current.Invalid || now.Sub(r.lastSample) > 4*time.Second {
		if now.Sub(r.lastSample) > 4*time.Second {
			e.interruption = "window_discontinuity"
		}
		e.ID = ""
		e.Windows[1].Invalid = true
	}
	return e
}

func fresh(e Evidence, now time.Time) bool {
	return freshnessReason(e, now) == ""
}

func freshnessReason(e Evidence, now time.Time) string {
	first, last := e.Windows[0], e.Windows[1]
	gap := last.End.Sub(first.End)
	age := now.Sub(last.End)
	switch {
	case e.interruption != "":
		return e.interruption
	case age < 0:
		return "clock_anomaly"
	case first.End.IsZero() || last.End.IsZero() || gap < e.duration() || gap > e.duration()+3*time.Second:
		return "window_discontinuity"
	case age > 5*time.Minute:
		return "evidence_expired"
	case e.ID == "" || first.Invalid || last.Invalid:
		return "invalid_window"
	}
	if e.QwenDemo {
		for _, w := range e.Windows {
			if e.PoolID != "" {
				if len(w.Instances) != 2 {
					return "insufficient_samples"
				}
				var success, attempts int
				for _, st := range w.Instances {
					if st == nil || st.Success < 2 {
						return "insufficient_samples"
					}
					success += st.Success
					attempts += st.Attempts
				}
				if success != 6 || attempts != 6 || w.Requests != 6 || w.TTFTCount != 6 || w.Errors != 0 || w.Total.P95() == 201 {
					return "insufficient_samples"
				}
				continue
			}
			if w.Requests != 6 || w.TTFTCount != 6 || w.Errors != 0 || w.A.Success+w.B.Success != 6 || w.A.Attempts+w.B.Attempts != 6 || w.A.Success < 2 || w.B.Success < 2 || w.Total.P95() == 201 {
				return "insufficient_samples"
			}
		}
	}
	return ""
}

func safe(s routing.Snapshot, e Evidence, a, b int, now time.Time) bool {
	return adjustmentReason(s, e, a, b, now) == ""
}

func adjustmentReason(s routing.Snapshot, e Evidence, a, b int, now time.Time) string {
	if e.Version != s.Version {
		return "version_conflict"
	}
	if reason := freshnessReason(e, now); reason != "" {
		return reason
	}
	if s.Strategy != routing.Weighted || s.Draining != 0 || len(s.Instances) != 2 || a < 1 || b < 1 || a > 1000 || b > 1000 {
		return "policy_or_evidence_blocked"
	}
	x, y := s.Instances[0], s.Instances[1]
	for _, i := range s.Instances {
		if !i.Healthy || i.Open || i.HalfOpen || i.Trial || i.LastProbe.After(now) || now.Sub(i.LastProbe) > 12*time.Second {
			return "instance_unhealthy"
		}
	}
	delta := a*y.Weight - b*x.Weight
	receiver := y
	if delta > 0 {
		receiver = x
	}
	if receiver.Capacity <= 0 || receiver.Inflight*4 >= receiver.Capacity*3 {
		return "insufficient_capacity"
	}
	if delta == 0 || 5*max(delta, -delta) > (a+b)*(x.Weight+y.Weight) {
		return "invalid_weight_step"
	}
	for _, w := range e.Windows {
		slow, fast, capacity, weight := w.A, w.B, y.Capacity, b
		if delta > 0 {
			slow, fast, capacity, weight = w.B, w.A, x.Capacity, a
		}
		if fast.Attempts == 0 || slow.Success < e.minimum() || fast.Success < e.minimum() {
			return "insufficient_samples"
		}
		if fast.First.P95() == 201 || w.Invalid || w.End.After(now) || w.Errors != 0 {
			return "invalid_window"
		}
		if (slow.First.P95()-fast.First.P95()-1)*e.binMS() < 50 {
			return "latency_gap_insufficient"
		}
		if e.QwenDemo {
			if fast.HeldMS <= 0 {
				return "invalid_window"
			}
			if receiver.Inflight != 0 || fast.HeldMS >= float64(e.duration().Milliseconds())*.75 {
				return "insufficient_capacity"
			}
		} else if fast.Peak*4 >= capacity*3 {
			return "insufficient_capacity"
		}
		predicted := float64(w.Requests*weight) / float64(a+b) * fast.HeldMS / float64(fast.Attempts) / float64(e.duration().Milliseconds())
		if predicted >= float64(capacity)*.75 {
			return "insufficient_capacity"
		}
	}
	return ""
}

func completeSample(w Window, e Evidence, checkMinimum bool) bool {
	if e.PoolID == "" {
		return w.A.Primary+w.B.Primary == w.Requests && (!checkMinimum || w.A.Success >= e.minimum() && w.B.Success >= e.minimum())
	}
	n := 0
	for _, x := range w.Instances {
		if x == nil || x.Success < e.minimum() {
			return false
		}
		n += x.Primary
	}
	return n == w.Requests
}

func verify(before, after Evidence) string {
	if before.QwenDemo != after.QwenDemo || before.PoolID != after.PoolID || before.Real != after.Real {
		return "insufficient"
	}
	result := "improved"
	for i, w := range after.Windows {
		b := before.Windows[i]
		if !completeSample(w, after, true) || !completeSample(b, before, false) || w.TTFTCount == 0 || b.TTFTCount == 0 || w.Requests == 0 || b.Requests == 0 || w.Invalid || b.Invalid || w.Requests*10 < b.Requests*9 || w.Requests*10 > b.Requests*11 || w.Total.P95() == 201 || b.Total.P95() == 201 {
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
