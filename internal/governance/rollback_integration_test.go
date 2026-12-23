//go:build integration

package governance

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/routing"
	"testing"
	"time"
)

// Replay two complete windows. The candidate routes 500 requests to each
// instance; inject failures independently on each endpoint.
func errorWindows(s *Service, failed0, failed1 int) {
	snap := s.Pool.Snapshot()
	start := time.Now().Add(-2 * time.Minute)
	s.sample(start, snap)
	first := 667
	if snap.Version == 2 {
		first = 500
	}
	for round := range 2 {
		for i := range 1000 {
			id, wait := "node-0", 100*time.Millisecond
			if i >= first {
				id, wait = "node-1", time.Millisecond
			}
			result, outcome := "ok", "ok"
			if i < failed0 || i >= 1000-failed1 {
				result, outcome = "failed", "upstream_error"
			}
			tr := routing.Trace{Version: snap.Version, Attempts: []routing.Attempt{{Endpoint: id, Result: result, Held: wait, FirstWait: wait}}}
			s.Record(tr, "sse", outcome, wait, wait, 0, 0, 0, false)
		}
		for tick := 1; tick <= 30; tick++ {
			s.sample(start.Add(time.Duration(30*round+tick)*2*time.Second), snap)
		}
	}
}

func testErrorRollback(t *testing.T, ctx context.Context, db *sql.DB, s *Service, proposer, human auth.IssuedOperator) {
	name := s.poolID()
	_, token, err := EnrollPool(ctx, db, proposer.UserID, "propose", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = EnrollPool(ctx, db, human.UserID, "approve", name); err != nil {
		t.Fatal(err)
	}
	call := func(key, action string, in Input) Reply {
		t.Helper()
		in.PoolID = name
		out, err := s.Do(ctx, key, action, in)
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		return out
	}
	publish := func(in Input) Input {
		t.Helper()
		change := call(token, "submit_proposal", in).Change
		id := Input{ID: change.ID, PoolID: name}
		if _, err := s.Do(ctx, token, "approve", id); err == nil {
			t.Fatal("delegate approved")
		}
		call(human.Credential, "approve", id)
		call(human.Credential, "apply", id)
		if err := s.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		return id
	}
	errorWindows(s, 0, 0)
	id := publish(Input{Base: 1, Weights: map[string]int{"node-0": 1, "node-1": 1}, Evidence: s.read().ID, Nonce: rand.Text()})
	errorWindows(s, 0, 20)
	in := Input{Base: 2, Weights: map[string]int{"node-0": 2, "node-1": 1}, Evidence: s.read().ID, Nonce: rand.Text(), Rollback: true}
	expect := func(reason string) {
		t.Helper()
		r := call(token, "evaluate_weights", in)
		if r.Reason != reason || r.Allowed != (reason == "eligible") {
			t.Fatalf("want %s, got %s allowed=%t", reason, r.Reason, r.Allowed)
		}
	}
	expect("policy_or_evidence_blocked")
	report := call(human.Credential, "verify", id)
	var verification struct{ Result string }
	if json.Unmarshal(report.Change.Verification, &verification) != nil || verification.Result != "degraded" {
		t.Fatal("expected verified regression")
	}
	for _, failures := range [][2]int{{20, 0}, {10, 10}} {
		errorWindows(s, failures[0], failures[1])
		in.Evidence = s.read().ID
		expect("rollback_to_failing_instance")
		if _, err := s.Do(ctx, token, "submit_proposal", in); err == nil {
			t.Fatal("accepted rollback onto failing receiver")
		}
	}
	errorWindows(s, 0, 20)
	in.Evidence = s.read().ID
	expect("eligible")
	donor := s.latest.Windows[1].Instances["node-1"]
	donor.ProviderErrors--
	expect("unattributed_provider_errors")
	donor.ProviderErrors++
	in.Evidence = "superseded"
	expect("stale_evidence")
	in.Evidence = s.read().ID
	in.Base = 1
	expect("version_conflict")
	in.Base = 2
	in.Weights["node-0"] = 3
	expect("policy_or_evidence_blocked")
	in.Weights["node-0"] = 2
	w := &s.latest.Windows[0]
	for i := range s.latest.Windows {
		s.latest.Windows[i].End = s.latest.Windows[i].End.Add(-6 * time.Minute)
	}
	expect("evidence_expired")
	for i := range s.latest.Windows {
		s.latest.Windows[i].End = s.latest.Windows[i].End.Add(6 * time.Minute)
	}
	w.Instances["node-0"].Peak = 6
	expect("insufficient_capacity")
	w.Instances["node-0"].Peak = 0
	w.ProviderErrors--
	expect("invalid_window")
	w.ProviderErrors++
	w.Invalid = true
	expect("invalid_window")
	w.Invalid = false
	expect("eligible")
	publish(in)
	snap := s.Pool.Snapshot()
	if snap.Version != 3 || weightsOf(snap)["node-0"] != 2 || weightsOf(snap)["node-1"] != 1 {
		t.Fatal("rollback did not restore prior schedule")
	}
}
