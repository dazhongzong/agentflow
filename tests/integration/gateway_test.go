//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/billing"
	"github.com/dazhongzong/agentflow/internal/config"
	"github.com/dazhongzong/agentflow/internal/platform/db"
	"github.com/dazhongzong/agentflow/internal/platform/redis"
	"github.com/dazhongzong/agentflow/internal/quota"
	"github.com/prometheus/common/expfmt"
	prommodel "github.com/prometheus/common/model"
)

const chat = "/v1/chat/completions"
const prompt = "private-test-prompt"
const ordinary = `{"model":"mock","messages":[{"role":"user","content":"` + prompt + `"}]}`
const streaming = `{"model":"mock","messages":[{"role":"user","content":"` + prompt + `"}],"stream":true,"stream_options":{"include_usage":true}}`

type fixture struct {
	url, token string
	client     *http.Client
	db         *db.Database
	redis      *redis.Client
	admin      auth.IssuedOperator
	key        auth.IssuedKey
	peer       *fixture
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Start the real API only against the disposable Compose project created by smoke.sh.
func start(t *testing.T, inflight int) *fixture {
	return startWith(t, inflight, "")
}
func startWith(t *testing.T, inflight int, scenario string) *fixture {
	t.Helper()
	cfg, err := config.Load()
	check(t, err)
	pg, rd := os.Getenv("AF_POSTGRES_PORT"), os.Getenv("AF_REDIS_PORT")
	if !strings.HasPrefix(os.Getenv("AF_TEST_COMPOSE_PROJECT"), "agentflow-af01c-") || pg == "" || rd == "" ||
		!strings.HasSuffix(strings.SplitN(cfg.Database.URL, "?", 2)[0], "@127.0.0.1:"+pg+"/agentflow") ||
		os.Getenv("AF_REDIS_ADDR") != "127.0.0.1:"+rd {
		t.Fatal("requires disposable Compose dependencies")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	database, err := db.Open(ctx, cfg.Database)
	check(t, err)
	t.Cleanup(func() { db.Close(database.SQL) })
	cache, err := redis.Open(ctx, cfg.Redis)
	check(t, err)
	t.Cleanup(func() { cache.Close() })
	svc := auth.NewService(auth.NewPostgresStore(database.GORM))
	admin, err := svc.Bootstrap(ctx, strings.ToLower(rand.Text()), rand.Text(), time.Hour)
	check(t, err)
	var secret [32]byte
	rand.Read(secret[:])
	f := &fixture{token: hex.EncodeToString(secret[:]), db: database, redis: cache, admin: admin,
		client: &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 32}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	log, err := os.CreateTemp(t.TempDir(), "api")
	check(t, err)
	child, stop := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(stop)
	cmd := exec.CommandContext(child, os.Getenv("AF_TEST_BINARY"))
	cmd.Env = append(os.Environ(), "AF_HTTP_ADDR=127.0.0.1:0", "AF_METRICS_TOKEN="+f.token, "AF_MOCK_TENANTS="+admin.TenantID,
		"AF_MOCK_ROUTING=weighted", "AF_MOCK_ENDPOINT_CAPACITY=8", "AF_QUOTA_RPM=1000000", "AF_QUOTA_TPM=10000000", fmt.Sprintf("AF_QUOTA_INFLIGHT=%d", inflight))
	if os.Getenv("AF_WEB") == "1" {
		cmd.Env = append(cmd.Env, "AF_PLATFORM_ADMIN_ID="+admin.UserID)
	}
	if os.Getenv("AF_TEST_QWEN") == "1" {
		cmd.Env = append(cmd.Env, "AF_QWEN_TENANTS="+admin.TenantID)
		f.client.Timeout = 35 * time.Second
	}
	if scenario != "" {
		other, e := svc.Bootstrap(ctx, strings.ToLower(rand.Text()), rand.Text(), time.Hour)
		check(t, e)
		f.peer = &fixture{client: f.client, db: database, redis: cache, admin: other}
		cmd.Env = append(cmd.Env, "AF_MOCK_TENANTS="+admin.TenantID+","+other.TenantID)
		if scenario != "off" {
			cmd.Env = append(cmd.Env, "AF_GOVERNANCE=single-mock")
		}
	}
	cmd.Stdout = log
	cmd.Stderr = log
	check(t, cmd.Start())

	t.Cleanup(func() {
		f.client.CloseIdleConnections()
		_ = cmd.Process.Signal(syscall.SIGTERM)
		if err := cmd.Wait(); err != nil {
			t.Errorf("API exit: %v", err)
		}
		log.Close()
		data, err := os.ReadFile(log.Name())
		check(t, err)
		for _, private := range []string{f.token, admin.Credential, f.key.Secret, prompt, admin.TenantID, "spoofed"} {
			if private != "" && bytes.Contains(data, []byte(private)) {
				t.Error("private data in application logs")
			}
		}
	})
	addr := regexp.MustCompile(`"addr":"(127\.0\.0\.1:[0-9]+)"`)
	for i := 0; i < 100; i++ {
		data, err := os.ReadFile(log.Name())
		check(t, err)
		if match := addr.FindSubmatch(data); match != nil {
			f.url = "http://" + string(match[1])
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if f.url == "" {
		t.Fatal("no local listener")
	}
	f.expect(t, "GET", "/readyz", "", "", 200)
	body := f.expect(t, "POST", "/api/v1/keys?tenant_id="+admin.TenantID, admin.Credential, `{"scopes":["models:read","chat:completions"]}`, 201)
	check(t, json.Unmarshal(body, &f.key))
	if f.peer != nil {
		f.peer.url = f.url
		body = f.expect(t, "POST", "/api/v1/keys?tenant_id="+f.peer.admin.TenantID, f.peer.admin.Credential, `{"scopes":["chat:completions"]}`, 201)
		check(t, json.Unmarshal(body, &f.peer.key))
	}
	return f
}

func (f *fixture) request(method, path, secret, body string) (*http.Response, error) {
	req, err := http.NewRequest(method, f.url+path, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("X-Trace-ID", "spoofed")
	req.Header.Set("Content-Type", "application/json")
	return f.client.Do(req)
}

func (f *fixture) expect(t *testing.T, method, path, secret, body string, status int) []byte {
	t.Helper()
	res, err := f.request(method, path, secret, body)
	check(t, err)
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	check(t, err)
	if res.StatusCode != status || res.Header.Get("X-Request-ID") == "" || len(res.Header.Get("X-Trace-ID")) != 32 {
		t.Fatalf("unexpected response for %s, status %d (want %d)", method, res.StatusCode, status)
	}
	return b
}

// Read numeric samples through Prometheus' own exposition parser.
func (f *fixture) snapshot(t *testing.T) map[string]float64 {
	t.Helper()
	body := f.expect(t, "GET", "/metrics", f.token, "", 200)
	for _, s := range []string{prompt, f.admin.TenantID, f.token, f.key.Secret, f.admin.Credential, "spoofed"} {
		if bytes.Contains(body, []byte(s)) {
			t.Fatal("sensitive metric")
		}
	}
	parser := expfmt.NewTextParser(prommodel.LegacyValidation)
	families, err := parser.TextToMetricFamilies(bytes.NewReader(body))
	check(t, err)
	out := map[string]float64{}
	for name, family := range families {
		for _, sample := range family.Metric {
			value := sample.GetCounter().GetValue() + sample.GetGauge().GetValue() + float64(sample.GetHistogram().GetSampleCount())
			out[name] += value
			for _, l := range sample.Label {
				out[name+"/"+l.GetValue()] += value
				if l.GetName() == "stage" {
					out[name+"_sum/"+l.GetValue()] += sample.GetHistogram().GetSampleSum()
				}
			}
		}
	}
	if out["agentflow_billing_snapshot_up"] != 1 {
		t.Fatal("missing account snapshot")
	}
	return out
}

// Drain deferred Redis cleanup after the client has seen DONE.
func (f *fixture) idle(t *testing.T) map[string]float64 {
	t.Helper()
	for range 40 {
		m := f.snapshot(t)
		if m["agentflow_chat_inflight"] == 0 {
			return m
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("handlers did not drain")
	return nil
}

func (f *fixture) open(t *testing.T) {
	_, err := billing.New(f.db.GORM).OpenAccount(t.Context(), f.admin.TenantID, 100000000)
	check(t, err)
}

func (f *fixture) verify(t *testing.T, before map[string]float64, success, sse, extraRPM int) {
	t.Helper()
	m := f.idle(t)
	for name, want := range map[string]int{
		"agentflow_chat_requests_total/ok":             success,
		"agentflow_chat_ttft_seconds":                  sse,
		"agentflow_chat_tokens_total/input":            success,
		"agentflow_chat_tokens_total/output":           success * 2,
		"agentflow_billing_results_total/acknowledged": success,
		"agentflow_billing_spent_microunits":           success * 18,
		"agentflow_billing_held_microunits":            0,
		"agentflow_log_dropped_total":                  0,
		"agentflow_quota_cleanup_errors_total":         0,
	} {
		if got := m[name] - before[name]; got != float64(want) {
			t.Errorf("%s delta=%v want=%d", name, got, want)
		}
	}
	f.verifyTenant(t, success, extraRPM)
}
func (f *fixture) verifyTenant(t *testing.T, success, extraRPM int) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	tenant := f.admin.TenantID
	var valid bool
	err := f.db.SQL.QueryRowContext(ctx, `SELECT held=0 AND spent=$2*18 AND available=initial-spent
 AND (SELECT count(*) FROM requests WHERE tenant_id=$1)=$2
 AND (SELECT count(*) FROM reservations JOIN usage_records USING(tenant_id,request_id)
 WHERE tenant_id=$1 AND state='settled' AND charge=18 AND source='provider' AND input_tokens=1 AND output_tokens=2)=$2
 AND (SELECT count(*) FROM ledger_entries WHERE tenant_id=$1 AND kind='settle' AND spent_delta=18)=$2
 FROM accounts WHERE tenant_id=$1`, tenant, success).Scan(&valid)
	check(t, err)
	if !valid {
		t.Fatal("account, request, evidence or ledger mismatch")
	}
	prefix := "af:quota:{" + tenant + "}:"
	n, err := f.redis.Redis.ZCard(ctx, prefix+"inflight").Result()
	check(t, err)
	counters, err := f.redis.Redis.HGetAll(ctx, prefix+"windows").Result()
	check(t, err)
	var rpm, tpm int
	for k, v := range counters {
		if k == "clock" {
			continue
		}
		var r, p int
		_, err := fmt.Sscanf(v, "%d:%d", &r, &p)
		check(t, err)
		rpm += r
		tpm += p
	}
	if n != 0 || rpm != success+extraRPM || tpm != success*3 {
		t.Fatalf("leases=%d rpm=%d tpm=%d", n, rpm, tpm)
	}
}

func TestGateway(t *testing.T) {
	f := start(t, 1)
	key := f.key.Secret
	for _, secret := range []string{"", key, f.admin.Credential} {
		f.expect(t, "GET", "/metrics", secret, "", 401)
	}
	if !bytes.Contains(f.expect(t, "GET", "/v1/models", key, "", 200), []byte(`"id":"mock"`)) {
		t.Fatal("model unavailable")
	}
	before := f.snapshot(t)
	f.expect(t, "POST", chat, f.admin.Credential, ordinary, 401)
	f.expect(t, "POST", chat, key, strings.Replace(ordinary, "mock", "private-model", 1), 404)
	f.expect(t, "POST", chat, key, ordinary, 402)
	f.open(t)
	// Occupy the sole slot via the public limiter in this isolated test tenant.
	limiter, err := quota.New(f.redis.Redis, quota.Limits{RPM: 1000000, TPM: 10000000, Inflight: 1, GlobalInflight: 64})
	check(t, err)
	id := rand.Text()
	check(t, limiter.Reserve(t.Context(), f.admin.TenantID, id))
	f.expect(t, "POST", chat, key, ordinary, 429)
	check(t, limiter.Settle(t.Context(), f.admin.TenantID, id, 0))
	for _, body := range []string{ordinary, streaming} {
		sample := f.call(body)
		if sample.outcome != "ok" {
			t.Fatalf("unexpected result %s", sample.outcome)
		}
		f.idle(t)
	}
	f.expect(t, "POST", "/api/v1/keys/"+f.key.Metadata.ID+"/revoke?tenant_id="+f.admin.TenantID, f.admin.Credential, "", 204)
	f.expect(t, "POST", chat, key, ordinary, 401)
	f.verify(t, before, 2, 1, 2)
	m := f.snapshot(t)
	for code, n := range map[string]int{"invalid_credential": 2, "quota_exceeded": 1, "model_not_found": 1, "insufficient_budget": 1} {
		if m["agentflow_chat_requests_total/"+code] != float64(n) {
			t.Errorf("missing outcome %s", code)
		}
	}
}

func TestWeb(t *testing.T) {
	t.Setenv("AF_WEB", "1")
	f := start(t, 4)
	paths := []string{"/", "/register", "/models", "/keys", "/billing", "/settings", "/admin", "/admin/members", "/admin/permissions", "/admin/budgets", "/admin/audit", "/governance"}
	for i := 0; i < len(paths); i++ {
		path := paths[i]
		res, err := f.request("GET", path, "", "")
		check(t, err)
		content, err := io.ReadAll(res.Body)
		res.Body.Close()
		check(t, err)
		if res.StatusCode != 200 || len(content) == 0 || res.Header.Get("Cache-Control") != "no-store" ||
			!strings.Contains(res.Header.Get("Content-Security-Policy"), "default-src 'self'") {
			t.Fatalf("missing or unprotected console asset %s", path)
		}
		if path == "/" {
			var js, css bool
			for _, match := range regexp.MustCompile(`(?:src|href)="(/assets/[a-zA-Z0-9_.-]+)"`).FindAllSubmatch(content, -1) {
				resource := string(match[1])
				paths = append(paths, resource)
				js = js || strings.HasSuffix(resource, ".js")
				css = css || strings.HasSuffix(resource, ".css")
			}
			if !js || !css {
				t.Fatal("missing bundled console entry points")
			}
		}
		mime := "text/html"
		if strings.HasSuffix(path, ".js") {
			mime = "text/javascript"
		} else if strings.HasSuffix(path, ".css") {
			mime = "text/css"
		}
		if !strings.HasPrefix(res.Header.Get("Content-Type"), mime) {
			t.Fatalf("incorrect content type %s", path)
		}
	}
	account := fmt.Sprintf(`{"name":"%s","password":"%s"}`, rand.Text(), rand.Text())
	var user auth.IssuedOperator
	check(t, json.Unmarshal(f.expect(t, "POST", "/api/v1/register", "", account, 200), &user))
	old := user.Credential
	f.expect(t, "POST", "/api/v1/register", "", account, 409)
	f.expect(t, "POST", "/api/v1/login", "", strings.Replace(account, `"password":"`, `"password":"x`, 1), 401)
	check(t, json.Unmarshal(f.expect(t, "POST", "/api/v1/login", "", account, 200), &user))
	query := "?tenant_id=" + user.TenantID
	bill := "/api/v1/billing" + query
	f.expect(t, "GET", bill, old, "", 401)
	f.expect(t, "GET", bill, f.admin.Credential, "", 404)
	var key auth.IssuedKey
	check(t, json.Unmarshal(f.expect(t, "POST", "/api/v1/keys"+query, user.Credential, `{"scopes":["chat:completions"],"ttl_seconds":3600}`, 201), &key))
	if key.Metadata.ExpiresAt.Sub(key.Metadata.CreatedAt) != time.Hour || len(key.Metadata.Scopes) != 1 || key.Metadata.Scopes[0] != "chat:completions" {
		t.Fatal("unexpected workspace key lifetime or scope")
	}
	f.expect(t, "GET", "/v1/models", key.Secret, "", 403)
	// A tenant hint must not be ambiguous, on either inference route.
	send := func(path, secret string, tenants, ids []string, want int) {
		t.Helper()
		method, body := "POST", ordinary
		if path != chat {
			method, body = "GET", ""
		}
		req, err := http.NewRequest(method, f.url+path, strings.NewReader(body))
		check(t, err)
		req.Header.Set("Authorization", "Bearer "+secret)
		for _, v := range tenants {
			req.Header.Add("X-Tenant-ID", v)
		}
		for _, v := range ids {
			req.Header.Add("Idempotency-Key", v)
		}
		res, err := f.client.Do(req)
		check(t, err)
		defer res.Body.Close()
		_, err = io.Copy(io.Discard, res.Body)
		check(t, err)
		if res.StatusCode != want {
			t.Fatalf("got %d want %d", res.StatusCode, want)
		}
	}
	send("/v1/models", f.key.Secret, []string{user.TenantID}, nil, 403)
	send(chat, key.Secret, []string{user.TenantID, f.admin.TenantID}, nil, 403)
	send(chat, key.Secret, nil, []string{user.UserID, user.UserID}, 400)
	send(chat, key.Secret, nil, []string{"not-a-uuid"}, 400)
	results := make(chan int, 4)
	for _, body := range []string{ordinary, ordinary, streaming, streaming} {
		req, err := http.NewRequest("POST", f.url+chat, strings.NewReader(body))
		check(t, err)
		req.Header.Set("Authorization", "Bearer "+key.Secret)
		req.Header.Set("Idempotency-Key", user.UserID)
		go func() {
			res, err := f.client.Do(req)
			if err != nil {
				results <- 0
				return
			}
			_, _ = io.Copy(io.Discard, res.Body)
			res.Body.Close()
			results <- res.StatusCode
		}()
	}
	counts := map[int]int{}
	for range 4 {
		counts[<-results]++
	}
	if counts[200] != 1 || counts[409] != 3 {
		t.Fatal(counts)
	}
	send(chat, key.Secret, nil, []string{strings.ToUpper(user.UserID)}, 409)
	f.open(t)
	send(chat, f.key.Secret, []string{f.admin.TenantID}, []string{user.UserID}, 200)
	var got struct {
		Account billing.Account
		Rows    []struct {
			State  string
			Charge int64
		}
	}
	check(t, json.Unmarshal(f.expect(t, "GET", bill, user.Credential, "", 200), &got))
	if len(got.Rows) != 1 || got.Rows[0].State != "settled" || got.Account.Held != 0 || got.Account.Spent <= 0 || got.Account.Spent != got.Rows[0].Charge {
		t.Fatal("duplicate or incomplete accounting")
	}
	// A concurrent account writer must not block the dashboard's committed snapshot.
	func() {
		tx, err := f.db.SQL.BeginTx(t.Context(), nil)
		check(t, err)
		defer tx.Rollback()
		_, err = tx.ExecContext(t.Context(), "SELECT tenant_id FROM accounts WHERE tenant_id=$1 FOR UPDATE", user.TenantID)
		check(t, err)
		f.expect(t, "GET", bill, user.Credential, "", 200)
	}()
	f.expect(t, "GET", bill+"&state=bad", user.Credential, "", 400)
	f.expect(t, "GET", bill+"&state=pending", f.admin.Credential, "", 404)
	store := billing.New(f.db.GORM)
	check(t, store.Reserve(t.Context(), user.TenantID, "review", billing.MockModel, billing.MockPriceVersion))
	check(t, store.Finish(t.Context(), user.TenantID, "review", billing.Evidence{Kind: billing.Unknown}))
	for _, state := range []string{"pending", "settled", "released"} {
		check(t, json.Unmarshal(f.expect(t, "GET", bill+"&state="+state, user.Credential, "", 200), &got))
		if got.Account.Held != billing.MockHold || (state == "released" && len(got.Rows) != 0) ||
			(state != "released" && (len(got.Rows) != 1 || got.Rows[0].State != state)) {
			t.Fatal("billing state filter or held amount mismatch", state)
		}
	}
	platform := "/api/v1/platform/"
	rootQuery := "?tenant_id=" + f.admin.TenantID
	f.expect(t, "GET", platform+"overview"+query, user.Credential, "", 403)
	f.expect(t, "GET", platform+"traffic"+query, user.Credential, "", 403)
	f.expect(t, "GET", platform+"traffic"+rootQuery, f.admin.Credential, "", 200)
	f.expect(t, "GET", platform+"diagnostics"+query, user.Credential, "", 403)
	raw := f.expect(t, "GET", platform+"diagnostics"+rootQuery, f.admin.Credential, "", 200)
	var diagnostic struct {
		Route struct {
			Instances []struct {
				ID       string
				Capacity int
			}
		}
	}
	check(t, json.Unmarshal(raw, &diagnostic))
	if len(diagnostic.Route.Instances) != 2 || diagnostic.Route.Instances[0].Capacity != 8 ||
		bytes.Contains(raw, []byte(user.TenantID)) || bytes.Contains(raw, []byte(user.UserID)) {
		t.Fatal("invalid diagnostics snapshot")
	}
	denied := 403
	set := func(resource string, block bool, status int) {
		t.Helper()
		body := fmt.Sprintf(`{"tenant":"%s","resource":"%s","blocked":%t}`, user.TenantID, resource, block)
		f.expect(t, "POST", platform+"policy"+query, user.Credential, body, denied)
		f.expect(t, "POST", platform+"policy"+rootQuery, f.admin.Credential, body, status)
	}
	set("qwen3-4b", false, 400)
	set("mock", true, 204)
	f.expect(t, "POST", chat, key.Secret, ordinary, 404)
	set("mock", false, 204)
	f.expect(t, "POST", chat, key.Secret, ordinary, 200)
	set("inference", true, 204)
	f.expect(t, "POST", chat, key.Secret, ordinary, 401)
	f.expect(t, "GET", bill, user.Credential, "", 200)
	set("inference", false, 204)
	set("login", true, 204)
	f.expect(t, "GET", bill, user.Credential, "", 401)
	f.expect(t, "POST", chat, key.Secret, ordinary, 401)
	f.expect(t, "POST", "/api/v1/login", "", account, 401)
	denied = 401 // The disabled account no longer has an authenticated session.
	set("login", false, 204)
	f.expect(t, "GET", bill, user.Credential, "", 401)
	var overview struct {
		Audit []struct{ Actor, Resource, TenantID string }
	}
	check(t, json.Unmarshal(f.expect(t, "GET", platform+"overview"+rootQuery, f.admin.Credential, "", 200), &overview))
	if len(overview.Audit) < 6 || overview.Audit[0].Actor != f.admin.UserID || overview.Audit[0].TenantID != user.TenantID {
		t.Fatal("policy audit missing")
	}
	check(t, json.Unmarshal(f.expect(t, "POST", "/api/v1/login", "", account, 200), &user))
	f.expect(t, "POST", "/api/v1/logout"+query, user.Credential, "{}", 204)
	f.expect(t, "GET", bill, user.Credential, "", 401)
}
