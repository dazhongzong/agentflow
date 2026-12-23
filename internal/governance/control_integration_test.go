//go:build integration

package governance

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/config"
	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/dazhongzong/agentflow/internal/platform/db"
	"github.com/dazhongzong/agentflow/internal/routing"
)

type delayedMock struct {
	model.Mock
	delay *atomic.Int64
}

func (m delayedMock) OpenStream(ctx context.Context, r model.CompletionRequest) (model.Stream, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(time.Duration(m.delay.Load())):
	}
	return m.Mock.OpenStream(ctx, r)
}

func TestGovernance(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	cfg, err := config.LoadDatabase()
	check(err)
	if !strings.HasPrefix(os.Getenv("AF_TEST_COMPOSE_PROJECT"), "agentflow-af01c-") || !strings.HasSuffix(strings.SplitN(cfg.URL, "?", 2)[0], "@127.0.0.1:"+os.Getenv("AF_POSTGRES_PORT")+"/agentflow") {
		t.Fatal("use make test-db")
	}
	database, err := db.Open(ctx, cfg)
	check(err)
	defer database.SQL.Close()
	svc := auth.NewService(auth.NewPostgresStore(database.GORM))
	user := func() auth.IssuedOperator {
		x, e := svc.Bootstrap(ctx, strings.ToLower(rand.Text()), rand.Text(), time.Hour)
		check(e)
		return x
	}
	proposer, human := user(), user()
	grant := func(u auth.IssuedOperator, role string) string {
		_, secret, e := Enroll(ctx, database.SQL, u.UserID, role)
		check(e)
		return secret
	}
	delegate := grant(proposer, "propose")
	grant(proposer, "approve")
	grant(human, "approve")
	_, err = database.SQL.ExecContext(ctx, "INSERT INTO route_versions(version,a,b) VALUES(1,2,1)")
	check(err)
	live := os.Getenv("AF_LIVE_DELAY") == "1"
	var da, dbDelay atomic.Int64
	if live {
		da.Store(int64(100 * time.Millisecond))
	}
	endpoint := func(id string, w int) routing.Endpoint {
		d := &da
		if id == "mock-b" {
			d = &dbDelay
		}
		return routing.Endpoint{ID: id, Weight: w, Provider: delayedMock{delay: d}, Probe: func(context.Context) error { return nil }}
	}
	pool, err := routing.New([]routing.Endpoint{endpoint("mock-a", 2), endpoint("mock-b", 1)}, routing.Weighted, nil)
	check(err)
	s := Service{DB: database.SQL, Pool: pool}
	check(s.Sync(ctx))
	router := gin.New()
	s.Register(router)
	host := httptest.NewServer(router)
	defer host.Close()
	addr := strings.TrimPrefix(host.URL, "http://")
	tool := connectMCP(t, ctx, addr, delegate)
	probe, stop := context.WithCancel(ctx)
	defer stop()
	go pool.Probe(probe)
	for pool.Snapshot().Instances[1].LastProbe.IsZero() || pool.Snapshot().Instances[0].LastProbe.IsZero() {
		check(ctx.Err())
		time.Sleep(time.Millisecond)
	}
	// Replay deterministic timing observations through actual weighted scheduling.
	replay := func(version int64, slowB bool) {
		if live && slowB {
			dbDelay.Store(int64(180 * time.Millisecond))
		} else {
			dbDelay.Store(0)
		}
		now := time.Now()
		s.start = time.Time{}
		s.sample(now.Add(-120*time.Second), pool.Snapshot())
		for round := range 2 {
			for range 50 {
				type result struct {
					tr  routing.Trace
					err error
				}
				results := make(chan result, 6)
				for range 6 {
					go func() {
						var tr routing.Trace
						stream, err := pool.OpenStream(routing.WithTrace(ctx, &tr), model.CompletionRequest{})
						if err == nil {
							for {
								chunk, e := stream.Recv(ctx)
								if e != nil || chunk.Done {
									err = e
									break
								}
							}
							if e := stream.Close(); err == nil {
								err = e
							}
						}
						results <- result{tr, err}
					}()
				}
				for range 6 {
					res := <-results
					check(res.err)
					tr := res.tr
					a := &tr.Attempts[0]
					latency := time.Millisecond
					if a.Endpoint == "mock-a" {
						latency += 100 * time.Millisecond
					} else if slowB {
						latency += 180 * time.Millisecond
					}
					if live {
						s.Record(tr, "sse", "ok", a.FirstElapsed, a.Held, 0, 0, 0, false)
						continue
					}
					a.Held = latency
					a.FirstWait = latency
					s.Record(tr, "sse", "ok", latency, latency, 0, 0, 0, false)
				}
			}
			for tick := 1; tick <= 30; tick++ {
				s.sample(now.Add(time.Duration(round-2)*time.Minute+time.Duration(tick)*2*time.Second), pool.Snapshot())
			}
		}
		if live {
			// Compress only the observation clock. Preserve actual request timings.
			end := time.Now()
			s.lastSample = end
			s.latest.Windows[0].End = end.Add(-time.Minute)
			s.latest.Windows[1].End = end
		}
		e := s.read()
		t.Logf("live=%t v%d first choices %d:%d TTFT mean %.2f ms", live, version, e.Windows[1].A.Primary, e.Windows[1].B.Primary, e.Windows[1].TTFTMS/300)
		if e.Version != version {
			t.Fatal("wrong version")
		}
	}
	call := func(token, action string, in Input) Reply {
		t.Helper()
		r, err := s.Do(ctx, token, action, in)
		check(err)
		return r
	}
	deny := func(token, action string, in Input) {
		t.Helper()
		if _, err := s.Do(ctx, token, action, in); err == nil {
			t.Fatal("unexpected grant", action)
		}
	}
	replay(1, false)
	in := Input{Base: 1, A: 1, B: 1, Evidence: tool("compare_instances", Input{}).Evidence.ID, Nonce: rand.Text()}
	deny(grant(user(), "read"), "submit_proposal", in)
	deny("invalid", "evaluate_weights", in)
	for _, tc := range []struct {
		base       int64
		id, reason string
	}{
		{0, in.Evidence, "version_conflict"}, {1, "superseded", "stale_evidence"},
	} {
		bad := in
		bad.Base, bad.Evidence = tc.base, tc.id
		if out := tool("evaluate_weights", bad); out.Allowed || out.Reason != tc.reason || out.NextStep == "" {
			t.Fatalf("evaluation: %v %q %q", out.Allowed, out.Reason, out.NextStep)
		}
		deny(delegate, "submit_proposal", bad)
	}
	if !tool("evaluate_weights", in).Allowed {
		t.Fatal("evaluation")
	}
	rejected := Input{ID: tool("submit_proposal", in).Change.ID}
	call(human.Credential, "reject", rejected)
	deny(human.Credential, "approve", rejected)
	deny(human.Credential, "apply", rejected)
	if !tool("get_change", rejected).Change.Rejected || s.Pool.Snapshot().Version != 1 {
		t.Fatal("rejection was not final")
	}
	in.Nonce = rand.Text()
	publish := func(in Input) Input {
		t.Helper()
		id := Input{ID: tool("submit_proposal", in).Change.ID}
		if call(delegate, "submit_proposal", in).Change.ID != id.ID {
			t.Fatal("nonce")
		}
		conflict := in
		conflict.A++
		deny(delegate, "submit_proposal", conflict)
		deny(delegate, "approve", id)
		deny(proposer.Credential, "approve", id)
		deny(human.Credential, "apply", id)
		_, err := Call(ctx, addr, human.Credential, "approve", id)
		check(err)
		if !in.Rollback && !live {
			// Fill to the receiving endpoint's live boundary after approval.
			var held []model.Stream
			for pool.Snapshot().Instances[1].Inflight < 6 {
				stream, err := pool.OpenStream(ctx, model.CompletionRequest{})
				check(err)
				held = append(held, stream)
			}
			deny(human.Credential, "apply", id)
			for _, stream := range held {
				check(stream.Close())
			}
		}
		_, err = Call(ctx, addr, human.Credential, "apply", id)
		check(err)
		call(human.Credential, "apply", id)
		check(s.Sync(ctx))
		return id
	}
	id := publish(in)
	replay(2, false)
	if verify(s.read(), s.read()) != "no_gain" {
		t.Fatal("no-op verification")
	}
	first := call(delegate, "get_change", id).Change.Evidence
	if verify(first, s.read()) != "improved" {
		t.Fatal("missed improvement")
	}
	replay(2, true)
	report := call(human.Credential, "verify", id)
	if !bytes.Contains(report.Change.Verification, []byte("degraded")) {
		t.Fatal("missed regression")
	}
	deny(delegate, "submit_proposal", Input{Base: 1, A: 1, B: 1, Evidence: in.Evidence, Nonce: rand.Text()})
	publish(Input{Base: 2, A: 2, B: 1, Evidence: tool("compare_instances", Input{}).Evidence.ID, Nonce: rand.Text(), Rollback: true})
	replay(3, false)
	if pool.Snapshot().Instances[0].Weight != 2 {
		t.Fatal("rollback")
	}
	_, err = database.SQL.ExecContext(ctx, "INSERT INTO route_versions(version,a,b) VALUES(4,1,1)")
	check(err)
	recovery := Input{Base: 4, A: 2, B: 1, Recovery: true, Nonce: rand.Text(), Evidence: s.read().ID}
	bad := recovery
	bad.A = 3
	deny(delegate, "submit_proposal", bad)
	// Exercise recovery without relying on the MCP rate limiter.
	rid := Input{ID: call(delegate, "submit_proposal", recovery).Change.ID}
	deny(human.Credential, "approve", rid)
	recoveryHuman := user()
	grant(recoveryHuman, "approve-recovery")
	call(recoveryHuman.Credential, "approve", rid)
	call(recoveryHuman.Credential, "apply", rid)
	check(s.Sync(ctx))
	if pool.Snapshot().Version != 5 {
		t.Fatal("recovery")
	}
	replay(5, false)
	deny(delegate, "submit_proposal", Input{Base: 5, A: 1, B: 1, Rollback: true, Evidence: s.read().ID, Nonce: rand.Text()})
	next := Input{Base: 5, A: 1, B: 1, Evidence: s.read().ID, Nonce: rand.Text()}
	pending := Input{ID: call(delegate, "submit_proposal", next).Change.ID}
	if call(human.Credential, "approve", pending).Change.ProposerGrant == "" {
		t.Fatal("missing grant")
	}
	t.Run("pool isolation and membership", func(t *testing.T) {
		open := func(name string, n int) *Service {
			var items []routing.Endpoint
			for _, x := range namedSnapshot(n, time.Now()).Instances {
				items = append(items, endpoint(x.ID, x.Weight))
			}
			p, err := routing.New(items, routing.Weighted, nil)
			if err != nil {
				t.Fatal(err)
			}
			service, err := OpenPool(ctx, database.SQL, name, p, false)
			if err != nil {
				t.Fatal(err)
			}
			probe, stop := context.WithCancel(ctx)
			t.Cleanup(stop)
			go p.Probe(probe)
			deadline := time.Now().Add(3 * time.Second)
			for {
				ready := true
				for _, x := range p.Snapshot().Instances {
					ready = ready && !x.LastProbe.IsZero()
				}
				if ready {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("probe timeout")
				}
				time.Sleep(time.Millisecond)
			}
			return service
		}
		name := "pool.mock"
		t.Run("verified upstream regression", func(t *testing.T) { testErrorRollback(t, ctx, database.SQL, open("regression", 2), proposer, human) })
		named := open(name, 2)
		restart, err := routing.New([]routing.Endpoint{endpoint("node-1", 1), endpoint("node-0", 1)}, routing.Weighted, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = OpenPool(ctx, database.SQL, name, restart, false); err != nil {
			t.Fatal(err)
		}
		restored := restart.Snapshot()
		if restored.Version != 1 || weightsOf(restored)["node-0"] != 2 || weightsOf(restored)["node-1"] != 1 {
			t.Fatal("v1 deployment weights replaced persisted schedule", restored)
		}
		other := open("other", 2)
		_, token, err := EnrollPool(ctx, database.SQL, proposer.UserID, "propose", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err = EnrollPool(ctx, database.SQL, human.UserID, "approve", name); err != nil {
			t.Fatal(err)
		}
		g := gin.New()
		RegisterPools(g, map[string]*Service{name: named, "other": other})
		h := httptest.NewServer(g)
		defer h.Close()
		tools := connectMCP(t, ctx, strings.TrimPrefix(h.URL, "http://"), token)
		if out := tools("list_pools", Input{}); len(out.Pools) != 1 || out.Pools[0] != name {
			t.Fatal(out.Pools)
		}
		if _, err = named.Do(ctx, delegate, "get_route", Input{}); err == nil {
			t.Fatal("old grant crossed pools")
		}
		if _, err = other.Do(ctx, token, "get_route", Input{}); err == nil {
			t.Fatal("grant crossed pools")
		}
		recordWindows(&named.Recorder, named.Pool.Snapshot(), time.Now())
		summary, err := named.Do(ctx, token, "inspect_pool", Input{PoolID: name})
		if err != nil || summary.Diagnostics == nil || len(summary.Diagnostics.Recent) != 1 || summary.Diagnostics.PoolID != name || summary.Diagnostics.Windows[0].Requests != 300 {
			t.Fatal("pool summary", err)
		}
		if _, err = other.Do(ctx, token, "inspect_pool", Input{}); err == nil {
			t.Fatal("cross pool inspection")
		}
		read := tools("compare_instances", Input{PoolID: name})
		proposal := Input{PoolID: name, Base: 1, Weights: map[string]int{"node-0": 1, "node-1": 1}, Evidence: read.Evidence.ID, Nonce: rand.Text()}
		if result := tools("evaluate_weights", proposal); !result.Allowed {
			t.Fatal(result.Reason)
		}
		change := tools("submit_proposal", proposal).Change
		request := Input{ID: change.ID, PoolID: name}
		if _, err = named.Do(ctx, human.Credential, "approve", request); err != nil {
			t.Fatal(err)
		}
		if _, err = named.Do(ctx, human.Credential, "apply", request); err != nil {
			t.Fatal(err)
		}
		if err = named.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		if named.Pool.Snapshot().Version != 2 || other.Pool.Snapshot().Version != 1 {
			t.Fatal("version isolation")
		}
		recordWindows(&named.Recorder, named.Pool.Snapshot(), time.Now())
		proposal.Base = 2
		proposal.Nonce = rand.Text()
		proposal.Evidence = named.read().ID
		proposal.Rollback = true
		proposal.Weights["node-0"] = 2
		stale, err := named.Do(ctx, token, "submit_proposal", proposal)
		if err != nil {
			t.Fatal(err)
		}
		history, err := named.Do(ctx, token, "inspect_pool", Input{PoolID: name})
		if err != nil || len(history.Diagnostics.Recent) != 2 || history.Diagnostics.Recent[0].ChangeID != change.ID || history.Diagnostics.Recent[0].Version != 2 || history.Diagnostics.Recent[0].Weights["node-0"] != 1 {
			t.Fatal("recent pool versions", err)
		}
		three := open(name, 3)
		two := open(name, 2)
		if three.Pool.Snapshot().Version != 3 || two.Pool.Snapshot().Version != 4 || two.read().ID != "" {
			t.Fatal("membership epoch")
		}
		if _, err = two.Do(ctx, human.Credential, "approve", Input{ID: stale.Change.ID, PoolID: name}); err == nil {
			t.Fatal("stale approval")
		}
	})
	check(svc.RevokeOperator(ctx, proposer.TenantID, proposer.UserID))
	deny(human.Credential, "apply", pending)
	deny(delegate, "get_route", Input{})
	var n int
	check(database.SQL.QueryRowContext(ctx, "SELECT count(*) FROM route_audit WHERE action='apply_failed' AND change_id=$1", pending.ID).Scan(&n))
	if n != 1 {
		t.Fatal("failure audit")
	}
}

func connectMCP(t *testing.T, ctx context.Context, addr, delegate string) func(string, Input) Reply {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(ctx, os.Getenv("AF_TEST_MCP"))
	cmd.Env = []string{"AF_HTTP_ADDR=" + addr, "AF_DELEGATION=" + delegate}
	client := mcp.NewClient(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	check(err)
	t.Cleanup(func() { session.Close() })
	return func(name string, in Input) Reply {
		t.Helper()
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: in})
		check(err)
		if res.IsError {
			t.Fatalf("MCP %s denied", name)
		}
		content, ok := res.StructuredContent.(map[string]any)
		if !ok {
			t.Fatal("no structured output")
		}
		var out Reply
		check(json.Unmarshal([]byte(content["JSON"].(string)), &out))
		return out
	}
}
