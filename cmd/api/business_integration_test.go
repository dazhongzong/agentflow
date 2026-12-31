//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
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
	"github.com/dazhongzong/agentflow/internal/config"
	"github.com/dazhongzong/agentflow/internal/gateway"
	"github.com/dazhongzong/agentflow/internal/governance"
	"github.com/dazhongzong/agentflow/internal/httpapi"
	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/dazhongzong/agentflow/internal/platform/db"
	"github.com/dazhongzong/agentflow/internal/platform/redis"
	"github.com/dazhongzong/agentflow/internal/quota"
	"github.com/dazhongzong/agentflow/internal/routing"
)

func TestBusiness(t *testing.T) {
	ctx := t.Context()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	cfg, err := config.LoadDatabase()
	must(err)
	if !strings.HasPrefix(os.Getenv("AF_TEST_COMPOSE_PROJECT"), "agentflow-af01c-") || !strings.HasSuffix(strings.SplitN(cfg.URL, "?", 2)[0], "@127.0.0.1:"+os.Getenv("AF_POSTGRES_PORT")+"/agentflow") {
		t.Fatal("use make test-db")
	}
	database, err := db.Open(ctx, cfg)
	must(err)
	defer database.SQL.Close()
	rc, err := config.LoadRedis()
	must(err)
	cache, err := redis.Open(ctx, rc)
	must(err)
	defer cache.Close()
	lim, err := quota.New(cache.Redis, quota.Limits{RPM: 60, TPM: 300, Inflight: 4, GlobalInflight: 64})
	must(err)
	users := auth.NewService(auth.NewPostgresStore(database.GORM))
	user := func() auth.IssuedOperator {
		u, e := users.Bootstrap(ctx, strings.ToLower(rand.Text()), rand.Text(), time.Hour)
		must(e)
		return u
	}
	a, b, client, other := user(), user(), user(), user()
	t.Setenv("AF_PLATFORM_ADMIN_ID", a.UserID+","+b.UserID)
	key := func(u auth.IssuedOperator) string {
		op, e := users.AuthenticateOperator(ctx, u.Credential, u.TenantID)
		must(e)
		k, e := users.Issue(ctx, op, []string{auth.ScopeChat, auth.ScopeModelsRead}, time.Hour, rand.Text())
		must(e)
		return k.Secret
	}
	old, alien := key(client), key(other)
	var fail atomic.Bool
	probe := func(ctx context.Context) error {
		if fail.Load() {
			return errors.New("cold")
		}
		return nil
	}
	var pool *routing.Pool
	var biz *governance.Business
	var server *httptest.Server
	start := func(imported map[string][]string) {
		var e error
		pool, e = routing.New([]routing.Endpoint{{ID: "test-a", Provider: model.Mock{}, Weight: 2, Probe: probe}, {ID: "test-b", Provider: model.Mock{}, Weight: 1, Probe: func(context.Context) error { return nil }}}, routing.Weighted, nil)
		must(e)
		ctrl, e := governance.OpenPool(ctx, database.SQL, "pool.mock", pool, false)
		must(e)
		bindings := map[string]model.Binding{"mock": {Provider: pool, Upstream: "mock-local"}}
		registry := model.NewRegistry(bindings, imported)
		biz, e = governance.OpenBusiness(ctx, database.SQL, registry, bindings, map[string]*governance.Service{"pool.mock": ctrl}, model.Allowance{RPM: 60, TPM: 300, Inflight: 4}, imported)
		must(e)
		router := httpapi.NewRouter(slog.New(slog.DiscardHandler), new(atomic.Bool))
		must(httpapi.RegisterWeb(router, database.GORM, registry, users, httpapi.NewMetrics(database.SQL), businessRoutes(database.GORM, biz)))
		httpapi.RegisterInferenceRoutes(router, httpapi.GatewayLimit(10, nil), users, gateway.NewService(registry, time.Second), lim, nil)
		server = httptest.NewServer(router)
	}
	start(map[string][]string{a.TenantID: {"mock"}})
	defer func() { server.Close() }()
	call := func(secret, path string, body any, want int) []byte {
		t.Helper()
		method := "GET"
		var buf bytes.Buffer
		if body != nil {
			method = "POST"
			must(json.NewEncoder(&buf).Encode(body))
		}
		req, e := http.NewRequestWithContext(ctx, method, server.URL+path, &buf)
		must(e)
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Content-Type", "application/json")
		resp, e := http.DefaultClient.Do(req)
		must(e)
		defer resp.Body.Close()
		raw, e := io.ReadAll(resp.Body)
		must(e)
		if resp.StatusCode != want {
			t.Fatalf("%s: got %d want %d %.180s", path, resp.StatusCode, want, raw)
		}
		return raw
	}
	api := func(u auth.IssuedOperator, path string, body any, want int) []byte {
		t.Helper()
		return call(u.Credential, "/api/v1/"+path+"?tenant_id="+u.TenantID, body, want)
	}
	const root = "platform/config"
	read := func() governance.Dashboard {
		var out governance.Dashboard
		must(json.Unmarshal(api(a, root, nil, 200), &out))
		return out
	}
	submit := func(u auth.IssuedOperator, in any, want int) { t.Helper(); api(u, root+"/submit", in, want) }
	chat := func(secret string, want int) {
		t.Helper()
		call(secret, "/v1/chat/completions", map[string]any{"model": "mock", "messages": []any{map[string]string{"role": "user", "content": "hello"}}}, want)
	}
	syncNow := func() { must(biz.Sync(ctx)) }
	chat(old, 404)
	api(client, root, nil, 403)
	if len(read().Config.Tenants[a.TenantID].Models) != 1 {
		t.Fatal("legacy import missing")
	}
	_, err = database.SQL.ExecContext(ctx, "INSERT INTO web_accounts(user_id,tenant_id,password_hash) VALUES($1,$2,$3)", client.UserID, client.TenantID, []byte("test"))
	must(err)
	policy := governance.TenantPolicy{Models: []string{"mock"}, Allowance: model.Allowance{RPM: 30, TPM: 200, Inflight: 3}}
	edit := governance.Edit{Base: 1, Tenant: client.TenantID, Policy: &policy}
	submit(a, map[string]any{"Base": 1, "Weights": map[string]int{"test-a": 100}}, 400)
	submit(a, map[string]any{"Base": 1, "Capability": "approve"}, 400)
	policy.RPM = 61
	submit(a, edit, 400)
	policy.RPM = 30
	api(a, root+"/preview", edit, 200)
	chat(old, 404)
	submit(a, edit, 200)
	if d := read(); d.Active != 1 || d.Target.State != "queued" {
		t.Fatal("preview/publication")
	}
	syncNow()
	// Exercise a fixed-window RPM change away from the Redis minute boundary.
	now, e := cache.Redis.Time(ctx).Result()
	must(e)
	if now.Second() >= 57 {
		time.Sleep(time.Duration(61-now.Second()) * time.Second)
	}
	chat(old, 200)
	chat(alien, 404)
	policy.RPM = 1
	submit(b, edit, 409)
	edit.Base = 2
	submit(b, edit, 200)
	syncNow()
	chat(old, 429)
	policy.Models = nil
	policy.RPM = 12
	edit.Base = 3
	submit(a, edit, 200)
	syncNow()
	chat(old, 404)
	submit(a, governance.Edit{Tenant: client.TenantID, Base: 4, Restore: 2}, 200)
	syncNow()
	chat(old, 404)
	server.Close()
	start(map[string][]string{client.TenantID: {"mock"}})
	chat(old, 404)
	if d := read(); d.Active != 5 || len(d.History) != 5 || len(d.Events) < 8 || d.History[2].Actor != b.UserID {
		t.Fatal("history lost")
	}
	edit.Base = 5
	policy.Models = []string{"mock"}
	submit(a, edit, 200)
	syncNow()
	chat(old, 200)
	block := func(resource string, on bool) {
		api(a, "platform/policy", map[string]any{"Tenant": client.TenantID, "Resource": resource, "Blocked": on}, 204)
	}
	block("mock", true)
	chat(old, 404)
	block("mock", false)
	block("inference", true)
	chat(old, 401)
	block("inference", false)
	block("login", true)
	chat(old, 401)
	block("login", false)
	chat(old, 200)
	off := false
	change := governance.Edit{Base: 6, Model: "mock", Instance: "test-a", Enabled: &off}
	submit(a, change, 200)
	review := func(u auth.IssuedOperator, v int, want int) {
		t.Helper()
		api(u, "config/review", map[string]any{"Version": v, "Decision": "approve"}, want)
	}
	review(b, 7, 403)
	for _, u := range []auth.IssuedOperator{a, b} {
		_, _, e := governance.EnrollPool(ctx, database.SQL, u.UserID, "approve", "pool.mock")
		must(e)
	}
	review(a, 7, 403)
	raw := api(b, "config/review", map[string]string{"Decision": "inspect"}, 200)
	if bytes.Contains(raw, []byte(client.TenantID)) || !bytes.Contains(raw, []byte("test-a")) {
		t.Fatal("approval scope")
	}
	if read().Target.State != "review" {
		t.Fatal("approval bypass")
	}
	review(b, 7, 200)
	// Pin a live call on the retiring worker before publication.
	var streams []model.Stream
	for pool.Snapshot().Instances[0].Inflight == 0 && len(streams) < 4 {
		s, e := pool.OpenStream(ctx, model.CompletionRequest{})
		must(e)
		streams = append(streams, s)
	}
	if pool.Snapshot().Instances[0].Inflight == 0 {
		t.Fatal("no live lease")
	}
	syncNow()
	syncNow()
	if read().Target.State != "draining" {
		t.Fatal("did not drain")
	}
	for range 6 {
		var tr routing.Trace
		_, e := pool.Complete(routing.WithTrace(ctx, &tr), model.CompletionRequest{})
		must(e)
		if tr.Attempts[0].Endpoint != "test-b" {
			t.Fatal("routed to disabled instance")
		}
	}
	for _, s := range streams {
		for {
			chunk, e := s.Recv(ctx)
			must(e)
			if chunk.Done {
				break
			}
		}
		must(s.Close())
	}
	syncNow()
	if read().Active != 7 {
		t.Fatal("drain incomplete")
	}
	change.Enabled = nil
	change.Restore = 6
	change.Base = 7
	fail.Store(true)
	submit(a, change, 200)
	review(b, 8, 200)
	syncNow()
	if d := read(); d.Target.State != "failed" || d.Active != 7 || d.Target.Reason != "probe_failed" || pool.Snapshot().Instances[0].Healthy {
		t.Fatal("bad warmup published")
	}
	chat(old, 200)
	fail.Store(false)
	change.Base = 8
	submit(a, change, 200)
	review(b, 9, 200)
	syncNow()
	syncNow()
	if d := read(); d.Active != 9 || !pool.Snapshot().Instances[0].Healthy || pool.Snapshot().Instances[0].Weight != 2 {
		t.Fatal("restore failed")
	}
	change = governance.Edit{Base: 9, Model: "mock", Instance: "test-a", Enabled: &off}
	submit(a, change, 200)
	// Disabling the account revoked its operator session, even after reactivation.
	api(client, root+"/withdraw", map[string]int{"Version": 10}, 401)
	api(other, root+"/withdraw", map[string]int{"Version": 10}, 403)
	api(b, root+"/withdraw", map[string]int{"Version": 9}, 409)
	api(a, root+"/withdraw", map[string]int{"Version": 10}, 200)
	review(b, 10, 403)
	if read().Target.Reason != "withdrawn" {
		t.Fatal("withdrawal not recorded")
	}
	// Two independent sessions race from the same base. Exactly one revision wins.
	codes := make(chan int, 2)
	for i, u := range []auth.IssuedOperator{a, b} {
		p := policy
		p.RPM = 21 + i
		raw, e := json.Marshal(governance.Edit{Base: 10, Tenant: client.TenantID, Policy: &p})
		must(e)
		req, e := http.NewRequestWithContext(ctx, "POST", server.URL+"/api/v1/"+root+"/submit?tenant_id="+u.TenantID, bytes.NewReader(raw))
		must(e)
		req.Header.Set("Authorization", "Bearer "+u.Credential)
		go func() {
			resp, e := http.DefaultClient.Do(req)
			if e != nil {
				codes <- 0
				return
			}
			resp.Body.Close()
			codes <- resp.StatusCode
		}()
	}
	x, y := <-codes, <-codes
	if min(x, y) != 200 || max(x, y) != 409 {
		t.Fatalf("concurrent writes: %d %d", x, y)
	}
	worker, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); biz.Run(worker) }()
	deadline := time.Now().Add(5 * time.Second)
	for read().Active != 11 {
		if time.Now().After(deadline) {
			t.Fatal("poll timeout")
		}
		time.Sleep(100 * time.Millisecond)
	}
	cancel()
	<-done
	if d := read(); d.Config.Tenants[client.TenantID].RPM < 21 || d.Target.Applied == nil {
		t.Fatal("wrong winner")
	}
}
