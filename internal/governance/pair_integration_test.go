//go:build integration

package governance

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/billing"
	"github.com/dazhongzong/agentflow/internal/config"
	"github.com/dazhongzong/agentflow/internal/gateway"
	"github.com/dazhongzong/agentflow/internal/httpapi"
	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/dazhongzong/agentflow/internal/platform/db"
	"github.com/dazhongzong/agentflow/internal/platform/redis"
	"github.com/dazhongzong/agentflow/internal/quota"
	"github.com/dazhongzong/agentflow/internal/qwen"
	"github.com/dazhongzong/agentflow/internal/routing"
)

// Inject only on the SSE path, never on probes. The fault stays on for
// baseline, candidate and rollback. The provider still generates every token.
type slowEndpoint struct{ *qwen.Resident }

func (p slowEndpoint) OpenStream(ctx context.Context, r model.CompletionRequest) (model.Stream, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(750 * time.Millisecond):
		return p.Resident.OpenStream(ctx, r)
	}
}

func TestQwenPair(t *testing.T) {
	if os.Getenv("AF_TEST_QWEN_PAIR") != "1" {
		t.Skip("make qwen-pair")
	}
	bin := os.Getenv("AF_AGENT_BIN")
	limit := 240 * time.Second
	if bin != "" {
		limit = 20 * time.Minute
	}
	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load()
	check(err)
	pg, rd := os.Getenv("AF_POSTGRES_PORT"), os.Getenv("AF_REDIS_PORT")
	if !strings.HasPrefix(os.Getenv("AF_TEST_COMPOSE_PROJECT"), "agentflow-af01c-") || pg == "" || rd == "" || !strings.HasSuffix(strings.SplitN(cfg.Database.URL, "?", 2)[0], "@127.0.0.1:"+pg+"/agentflow") || os.Getenv("AF_REDIS_ADDR") != "127.0.0.1:"+rd {
		t.Fatal("requires disposable Compose project")
	}
	d, err := db.Open(ctx, cfg.Database)
	check(err)
	defer d.SQL.Close()
	cache, err := redis.Open(ctx, cfg.Redis)
	check(err)
	defer cache.Close()
	limiter, err := quota.New(cache.Redis, quota.Limits{RPM: 60, TPM: 20000, Inflight: 1, GlobalInflight: 64})
	check(err)
	users := auth.NewService(auth.NewPostgresStore(d.GORM))
	user := func() auth.IssuedOperator {
		u, err := users.Bootstrap(ctx, strings.ToLower(rand.Text()), rand.Text(), time.Hour)
		check(err)
		return u
	}
	web := bin != "" && os.Getenv("AF_AGENT_WEB") == "1"
	browserMode := bin == "" && os.Getenv("AF_TEST_WEB_PAIR") == "1"
	proposer := user()
	sender := proposer
	if browserMode {
		sender = user()
	}
	var human auth.IssuedOperator
	actor, err := users.AuthenticateOperator(ctx, sender.Credential, sender.TenantID)
	check(err)
	key, err := users.Issue(ctx, actor, []string{auth.ScopeChat}, time.Hour, rand.Text())
	check(err)
	tenant := sender.TenantID
	ledger := billing.New(d.GORM)
	_, err = ledger.OpenAccount(ctx, tenant, 100000)
	check(err)
	provider, err := qwen.New(os.Getenv("AF_QWEN_PYTHON"), os.Getenv("AF_QWEN_DIR"))
	check(err)
	a, err := provider.Start(ctx)
	check(err)
	defer a.Close()
	b, err := provider.Start(ctx)
	check(err)
	defer b.Close()
	pool, err := routing.New([]routing.Endpoint{
		{ID: "qwen-a", Weight: 2, Capacity: 1, Provider: slowEndpoint{a}, Probe: a.Probe},
		{ID: "qwen-b", Weight: 1, Capacity: 1, Provider: b, Probe: b.Probe},
	}, routing.Weighted, nil)
	check(err)
	probe, stop := context.WithCancel(ctx)
	defer stop()
	go pool.Probe(probe)
	s, err := OpenPool(ctx, d.SQL, model.QwenID, pool, true)
	check(err)
	s.qwenDemo = true
	_, delegate, err := EnrollPool(ctx, d.SQL, proposer.UserID, "propose", model.QwenID)
	check(err)
	if !web {
		human = user()
	}
	if !web && !browserMode {
		_, _, err = EnrollPool(ctx, d.SQL, human.UserID, "approve", model.QwenID)
		check(err)
	}

	if os.Getenv("WSL_DISTRO_NAME") != "" {
		t.Log("WSL demo: using monotonic elapsed time for evidence; database expiry and Redis admission remain unchanged")
		anchor := time.Now()
		var lastOffset atomic.Int64
		s.demoClock = func(raw time.Time) time.Time {
			normalized := anchor.Add(raw.Sub(anchor))
			offset := raw.Round(0).Sub(normalized.Round(0))
			previous := time.Duration(lastOffset.Load())
			if (offset-previous).Abs() > time.Second && lastOffset.CompareAndSwap(int64(previous), int64(offset)) {
				t.Logf("WSL wall clock jump: delta=%s offset=%s", offset-previous, offset)
			}
			return normalized
		}
	}
	check(s.Sync(ctx))
	metrics := httpapi.NewMetrics(d.SQL)
	metrics.OnQwen = func(trace routing.Trace, mode, outcome string, ttft, total, ledger, admit, write time.Duration, cleanupFailed bool) {
		s.Record(trace, mode, outcome, ttft, total, ledger, admit, write, cleanupFailed)
		if cleanupFailed || outcome != "ok" || ledger > 100*time.Millisecond || admit > 50*time.Millisecond || write > 50*time.Millisecond {
			t.Logf("v%d outcome=%s cleanupFailed=%t ledger=%s admit=%s write=%s", trace.Version, outcome, cleanupFailed, ledger, admit, write)
		}
	}
	router := httpapi.NewObservedRouter(slog.New(slog.DiscardHandler), new(atomic.Bool), metrics)
	s.Register(router)
	registry := model.NewRegistry(map[string]model.Binding{model.QwenID: {Upstream: model.QwenID, Provider: pool}}, map[string][]string{tenant: {model.QwenID}})
	httpapi.RegisterInferenceRoutes(router, httpapi.GatewayLimit(64, nil), users, gateway.NewService(registry, 30*time.Second), limiter, ledger)
	if web || browserMode {
		httpapi.RegisterAuthRoutes(router, users)
		check(httpapi.RegisterWeb(router, d.GORM, registry, users, metrics))
	}
	host := httptest.NewServer(router)
	defer host.Close()
	addr := strings.TrimPrefix(host.URL, "http://")
	var browser func(any, any)
	if browserMode {
		_, err = ledger.OpenAccount(ctx, human.TenantID, 100000)
		check(err)
		browser = pairBrowser(t, ctx, d.SQL, addr, sender, human)
		_, _, err = EnrollPool(ctx, d.SQL, human.UserID, "approve", model.QwenID)
		check(err)
		t.Log("Web workspace and independent approval session ready")
	}
	call := func(token, action string, in Input) Reply {
		if browserMode && token == human.Credential {
			var result Reply
			browser(map[string]any{"action": action, "id": in.ID, "version": pool.Snapshot().Version}, &result)
			t.Logf("Web %s pool=%s target=v%d", action, result.PoolID, result.Target)
			return result
		}
		t.Helper()
		in.PoolID = model.QwenID
		r, err := Call(ctx, addr, token, action, in)
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		return r
	}
	for {
		instances := pool.Snapshot().Instances
		if !instances[0].LastProbe.IsZero() && !instances[1].LastProbe.IsZero() {
			break
		}
		check(ctx.Err())
		time.Sleep(time.Millisecond)
	}
	var spent, tokens, settled, output int
	resample := web || (bin == "" && s.demoClock != nil)
	infer := func() bool {
		t.Helper()
		var res *http.Response
		if browserMode {
			var reply struct {
				Status   int
				ID, Body string
			}
			browser(map[string]string{"action": "infer"}, &reply)
			res = &http.Response{StatusCode: reply.Status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(reply.Body))}
			res.Header.Set("X-Ledger-ID", reply.ID)
		} else {
			req, err := http.NewRequestWithContext(ctx, "POST", host.URL+"/v1/chat/completions", strings.NewReader(`{"model":"qwen3-0.6b","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"Repeat exactly this word: Hello"}]}`))
			check(err)
			req.Header.Set("Authorization", "Bearer "+key.Secret)
			req.Header.Set("Content-Type", "application/json")
			res, err = host.Client().Do(req)
			check(err)
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			var problem struct{ Error struct{ Code string } }
			check(json.NewDecoder(res.Body).Decode(&problem))
			if resample && res.StatusCode == 503 && problem.Error.Code == "quota_unavailable" {
				// This code is emitted only before budget reservation and dispatch.
				t.Log("quota admission unavailable; discarding this measurement")
				return false
			}
			t.Fatalf("inference %d %s", res.StatusCode, problem.Error.Code)
		}
		stream := model.NewSSEStream(res.Body)
		var end model.StreamEnd
		var answer string
		var usage *model.Usage
		for {
			chunk, err := stream.Recv(ctx)
			check(err)
			if !end.Accept(chunk) {
				t.Fatal("invalid stream")
			}
			answer += chunk.Content
			if chunk.Usage != nil {
				usage = chunk.Usage
			}
			if chunk.Done {
				break
			}
		}
		if strings.TrimSpace(answer) == "" || usage == nil || usage.PromptTokens < 1 || usage.PromptTokens > 256 || usage.CompletionTokens < 1 || usage.CompletionTokens > 32 || usage.TotalTokens != usage.PromptTokens+usage.CompletionTokens {
			t.Fatal("invalid Qwen output")
		}
		if tokens == 0 {
			t.Logf("answer=%q input=%d output=%d", answer, usage.PromptTokens, usage.CompletionTokens)
		}
		ledgerID := res.Header.Get("X-Request-ID")
		if browserMode {
			ledgerID = res.Header.Get("X-Ledger-ID")
		}
		cost := 2*usage.PromptTokens + 8*usage.CompletionTokens
		var valid bool
		check(d.SQL.QueryRowContext(ctx, `SELECT count(*)=1 FROM requests q JOIN reservations r USING(tenant_id,request_id)
 JOIN usage_records u USING(tenant_id,request_id) JOIN ledger_entries l USING(tenant_id,request_id)
 WHERE q.tenant_id=$1 AND q.request_id=$2 AND q.model='qwen3-0.6b' AND q.price_version='qwen3-local-v1'
 AND r.state='settled' AND r.amount=768 AND r.charge=$3 AND l.kind='settle' AND l.spent_delta=$3
 AND u.source='provider' AND u.input_tokens=$4 AND u.output_tokens=$5`, tenant, ledgerID, cost, usage.PromptTokens, usage.CompletionTokens).Scan(&valid))
		if !valid {
			t.Fatal("request ledger mismatch")
		}
		settled++
		output += usage.CompletionTokens
		tokens += usage.TotalTokens
		spent += cost
		return true
	}
	sample := func() {
		snap := pool.Snapshot()
		now := time.Now()
		previous := s.lastSample
		s.sample(now, snap)
		if s.start.Equal(now) && s.latest.ID == "" {
			t.Logf("sampling reset: monotonic=%s wall=%s version=%d draining=%d reason=%s", now.Sub(previous), now.Round(0).Sub(previous.Round(0)), snap.Version, snap.Draining, freshnessReason(s.readAt(now), now))
		}
		for _, x := range snap.Instances {
			if !x.Healthy || x.Open || x.HalfOpen || x.Trial || now.Sub(x.LastProbe) > 12*time.Second {
				t.Logf("invalid probe: %+v", x)
			}
		}
	}
	// A WSL wall-clock step can put Redis behind its last admission.
	// Do not dispatch, touch lease state or count a paused window as evidence.
	waitForRedis := func() bool {
		if s.demoClock == nil {
			return false
		}
		started := time.Now()
		waited := false
		for {
			lag, err := cache.Redis.Eval(ctx, `local t=redis.call('TIME')
 local watermark=tonumber(redis.call('HGET',KEYS[1],'clock') or '0')
 return watermark-tonumber(t[1])*1000-math.floor(tonumber(t[2])/1000)`, []string{"af:quota:{" + tenant + "}:windows"}).Int64()
			check(err)
			if lag <= 0 {
				return waited
			}
			if !waited {
				t.Logf("WSL Redis behind admission watermark by %dms; waiting before dispatch", lag)
			}
			waited = true
			if time.Since(started) > 15*time.Second {
				t.Fatal("Redis clock did not recover")
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	measure := func(version int64, first int) Evidence {
		t.Helper()
		snap := pool.Snapshot()
		if snap.Version != version || snap.Draining != 0 {
			t.Fatal("version not effective")
		}
		waitForRedis()
		s.sample(time.Now(), snap)
		for range 2 {
			start := time.Now()
			initialOutput := output
			for i := range 6 {
				if i != 0 {
					sample()
				}
				if waitForRedis() || !infer() {
					return Evidence{}
				}
				next := start.Add(time.Duration(i+1) * 2 * time.Second)
				if time.Until(next) <= 0 {
					if resample {
						t.Log("discarding late settled sample")
						return Evidence{}
					}
					t.Fatal("request exceeded fixed arrival interval")
				}
				time.Sleep(time.Until(next))
			}
			sample()
			e := s.read()
			w := e.Windows[1]
			if w.End.IsZero() {
				t.Logf("missing window: v%d elapsed=%s reason=%s", version, time.Since(start), freshnessReason(e, s.observationTime(time.Now())))
				if resample {
					return Evidence{}
				}
				t.Fatal("no completed measurement window")
			}
			w.A, w.B = *w.Instances["qwen-a"], *w.Instances["qwen-b"]
			t.Logf("v%d A:B=%d:%d upstream P95 bins(ms)=%d:%d TTFT mean=%.2fms occupied=%.1f%%/%.1f%% invalid=%t", version, w.A.Primary, w.B.Primary, w.A.FirstP95MS, w.B.FirstP95MS, w.TTFTMS/6, w.A.HeldMS/120, w.B.HeldMS/120, w.Invalid)
			t.Logf("v%d requests=%d errors=%d output_tokens=%d output_tokens_per_second=%.2f", version, w.Requests, w.Errors, output-initialOutput, float64(output-initialOutput)/time.Since(start).Seconds())
			if resample && (w.Invalid || w.Requests != 6 || w.TTFTCount != 6) {
				return Evidence{}
			}
			if w.Invalid || (first >= 0 && (w.A.Primary != first || w.B.Primary != 6-first)) {
				t.Fatalf("invalid window: elapsed=%s requests=%d errors=%d ttftCount=%d", w.End.Sub(start), w.Requests, w.Errors, w.TTFTCount)
			}
		}
		if resample {
			e := s.read()
			if e.Version != version || !fresh(e, s.observationTime(time.Now())) {
				return Evidence{}
			}
			return e
		}
		e := call(delegate, "compare_instances", Input{}).Evidence
		if !fresh(e, s.observationTime(time.Now())) || e.Version != version {
			t.Fatal("invalid evidence")
		}
		return e
	}
	if web {
		reviewWeb(t, ctx, bin, addr, delegate, s, measure)
		return
	}
	if bin != "" {
		reviewPair(t, ctx, bin, addr, delegate, human.Credential, s, measure)
		return
	}
	tool := connectMCP(t, ctx, addr, delegate)
	if ids := tool("list_pools", Input{}).Pools; len(ids) != 1 || ids[0] != model.QwenID {
		t.Fatal("pool discovery", ids)
	}
	collect := func(version int64, first int) Evidence {
		attempts := 3
		if s.demoClock != nil {
			attempts = 6
		}
		for attempt := 1; attempt <= attempts; attempt++ {
			e := measure(version, first)
			if e.ID != "" {
				remote := tool("compare_instances", Input{PoolID: model.QwenID})
				if remote.Target != version || remote.Route.Version != version || remote.Evidence.ID != e.ID || !fresh(remote.Evidence, s.observationTime(time.Now())) {
					t.Fatal("MCP evidence mismatch")
				}
				return remote.Evidence
			}
			if !resample || attempt == attempts {
				t.Fatal("no valid pair of windows")
			}
			t.Logf("discarding v%d measurement %d; collecting two new windows after cooldown", version, attempt)
			s.mu.Lock()
			s.start = time.Time{}
			s.latest = Evidence{}
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(time.Second):
			}
		}
		panic("unreachable")
	}
	publish := func(e Evidence, weight int, rollback bool) Input {
		in := Input{PoolID: model.QwenID, Base: e.Version, Weights: map[string]int{"qwen-a": weight, "qwen-b": 1}, Evidence: e.ID, Nonce: rand.Text(), Rollback: rollback}
		if r := tool("evaluate_weights", in); !r.Allowed {
			t.Fatal(r.Reason)
		}
		id := Input{PoolID: model.QwenID, ID: tool("submit_proposal", in).Change.ID}
		if _, err := Call(ctx, addr, delegate, "approve", id); err == nil {
			t.Fatal("delegation approved its own proposal")
		}
		call(human.Credential, "approve", id)
		result := call(human.Credential, "apply", id)
		check(s.Sync(ctx))
		t.Logf("change=%s target=v%d rollback=%t", id.ID, result.Target, rollback)
		return id
	}
	baseline := collect(1, 4)
	change := publish(baseline, 1, false)
	candidate := collect(2, 3)
	report := call(human.Credential, "verify", change)
	var verdict struct{ Result string }
	check(json.Unmarshal(report.Change.Verification, &verdict))
	readback := tool("get_change", change)
	var confirmed struct {
		Result string
		After  Evidence
	}
	check(json.Unmarshal(readback.Change.Verification, &confirmed))
	if confirmed.Result != verdict.Result || confirmed.After.ID != candidate.ID || readback.Change.Applied != 2 {
		t.Fatal("MCP verification mismatch")
	}
	t.Log("MCP verification", verdict.Result)
	publish(candidate, 2, true)
	restored := collect(3, 4)
	mean := func(e Evidence) float64 { return (e.Windows[0].TTFTMS + e.Windows[1].TTFTMS) / 12 }
	t.Logf("gateway mean TTFT(ms) baseline=%.2f adjusted=%.2f restored=%.2f", mean(baseline), mean(candidate), mean(restored))
	var valid bool
	check(d.SQL.QueryRowContext(ctx, `SELECT held=0 AND spent=$2 AND available=initial-spent
 AND (SELECT count(*) FROM requests WHERE tenant_id=$1)=$3
 AND (SELECT count(*) FROM route_audit WHERE action='apply')=2
 AND (SELECT count(*) FROM route_audit WHERE action='approve')=2
 AND (SELECT count(*) FROM route_audit WHERE action='verify')=1 FROM accounts WHERE tenant_id=$1`, tenant, spent, settled).Scan(&valid))
	prefix := "af:quota:{" + tenant + "}:"
	counters, err := cache.Redis.HGetAll(ctx, prefix+"windows").Result()
	check(err)
	var rpm, tpm int
	for k, v := range counters {
		if k != "clock" {
			var n, p int
			_, err := fmt.Sscanf(v, "%d:%d", &n, &p)
			check(err)
			rpm += n
			tpm += p
		}
	}
	n, err := cache.Redis.ZCard(ctx, prefix+"inflight").Result()
	check(err)
	if !valid || n != 0 || settled < 36 || rpm != settled || tpm != tokens {
		t.Fatal("audit, account or quota mismatch")
	}
	t.Logf("settled=%d tokens=%d spent=%d held=0 inflight=0", rpm, tokens, spent)
}
