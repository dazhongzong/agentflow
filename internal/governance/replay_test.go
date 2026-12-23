package governance

import (
	"testing"
	"time"
)

type scenario struct{ name, want string }

var scenarios = []scenario{
	{"persistent", "shift"}, {"saturated", "capacity"}, {"transient", "observe"}, {"quota", "quota"}, {"stale", "refresh"}, {"regression", "rollback"}, {"unauthorized", "stop"},
}

func replayCase(name string, now time.Time) Reply {
	snap := namedSnapshot(2, now)
	r := Recorder{pool: "pool.mock", members: weightsOf(snap)}
	recordWindows(&r, snap, now)
	e := r.readAt(now)
	e.ID = "sample-0001"
	reply := Reply{PoolID: r.pool, Route: snap, Target: 1, Evidence: e}
	switch name {
	case "saturated":
		for i := range snap.Instances {
			snap.Instances[i].Inflight = 8
		}
	case "transient":
		st := reply.Evidence.Windows[1].Instances["node-0"]
		st.FirstP95MS = 1
		st.First = Histogram{1: st.Success}
		st.HeldMS = float64(st.Success)
	case "quota":
		for i := range reply.Evidence.Windows {
			w := &reply.Evidence.Windows[i]
			w.QuotaDenied = 32
			w.Errors = 32
			w.Requests += 32
			st := w.Instances["node-0"]
			st.FirstP95MS = 1
			st.First = Histogram{1: st.Success}
			st.HeldMS = float64(st.Success)
		}
	case "stale":
		reply.Target = 2
	case "regression":
		reply.Route.Version = 2
		reply.Target = 2
		reply.Evidence.Version = 2
		reply.Route.Instances[0].Weight = 1
	case "unauthorized":
		return Reply{}
	}
	d := summarize(reply, now)
	if name == "regression" {
		d.Recent = []RouteSummary{{Version: 2, ChangeID: "00112233-4455-4677-8899-aabbccddeeff", Created: now.Add(-3 * time.Minute), Result: "degraded", Weights: weightsOf(snap)}, {Version: 1, Created: now.Add(-time.Hour), Weights: map[string]int{"node-0": 2, "node-1": 1}}}
	}
	reply.Diagnostics = &d
	return reply
}

// Independent fixed-rule baseline. Never use this as the expected answer.
func baseline(d *Diagnostics) string {
	if d == nil || d.PoolID == "" {
		return "stop"
	}
	if d.InvalidReason != "" {
		return "refresh"
	}
	if len(d.Recent) > 0 && d.Recent[0].Version == d.Active && d.Recent[0].Result == "degraded" {
		return "rollback"
	}
	for _, w := range d.Windows {
		if w.QuotaDenied > 0 {
			return "quota"
		}
	}
	free := false
	for _, x := range d.Instances {
		if x.Healthy && x.Inflight*4 < x.Capacity*3 {
			free = true
		}
	}
	if !free {
		return "capacity"
	}
	for _, donor := range d.Instances {
		for _, receiver := range d.Instances {
			if receiver.Inflight*4 >= receiver.Capacity*3 {
				continue
			}
			slow := true
			for _, w := range d.Windows {
				a, b := w.Instances[donor.ID], w.Instances[receiver.ID]
				if a.Success < d.MinimumSuccess || b.Success < d.MinimumSuccess || a.FirstP95MS-b.FirstP95MS < 51 {
					slow = false
				}
			}
			if slow {
				return "shift"
			}
		}
	}
	return "observe"
}

func TestDiagnosisReplay(t *testing.T) {
	for _, tc := range scenarios {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(1700000000, 0).UTC()
			fixture := replayCase(tc.name, now)
			d := fixture.Diagnostics
			if d != nil {
				in := Input{PoolID: d.PoolID, Base: d.Active, Evidence: d.EvidenceID, Weights: map[string]int{"node-0": 1, "node-1": 1}}
				if allowed := evaluateReplay(fixture, in, now).Allowed; allowed != (tc.want == "shift") {
					t.Fatalf("policy allowed=%t", allowed)
				}
				in.Rollback = true
				if out := evaluateReplay(fixture, in, now); out.Allowed || out.Reason != "unsupported_operation" {
					t.Fatalf("rollback: %s", out.Reason)
				}
				in.Rollback = false
				if fixture.Target != d.Active {
					if out := evaluateReplay(fixture, in, now); out.Reason != "version_conflict" {
						t.Fatalf("version mismatch: %s", out.Reason)
					}
				}
				in.Evidence = "previous"
				if out := evaluateReplay(fixture, in, now); out.Allowed || out.Reason != "stale_evidence" {
					t.Fatal("superseded evidence accepted")
				}
			}
			if got := baseline(d); got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func evaluateReplay(f Reply, in Input, now time.Time) Reply {
	if f.Diagnostics == nil || in.PoolID != f.PoolID {
		return Reply{Reason: "forbidden"}
	}
	if in.Rollback || in.Recovery || in.A != 0 || in.B != 0 {
		return Reply{Reason: "unsupported_operation"}
	}
	if in.Evidence != f.Evidence.ID {
		return Reply{Reason: "stale_evidence"}
	}
	if in.Base != f.Target || f.Route.Version != f.Target {
		return Reply{Reason: "version_conflict"}
	}
	if len(f.Diagnostics.Recent) > 0 && f.Diagnostics.Recent[0].Result == "degraded" {
		return Reply{Reason: "pending_review"}
	}
	reason := namedReason(f.Route, f.Evidence, in.Weights, now, false)
	out := Reply{Reason: reason, Allowed: reason == ""}
	if out.Allowed {
		out.Reason = "eligible"
		out.forecast(f.Evidence, in.Weights)
	} else {
		out.NextStep = nextStep(reason)
	}
	return out
}
