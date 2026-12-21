//go:build integration

package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/billing"
	"github.com/dazhongzong/agentflow/internal/config"
	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/dazhongzong/agentflow/internal/platform/db"
	"github.com/dazhongzong/agentflow/internal/quota"
	"github.com/redis/go-redis/v9"
)

type billingFixture struct {
	ctx    context.Context
	db     *db.Database
	store  *billing.Store
	quota  *quota.Limiter
	redis  *redis.Client
	tenant string
}

func newBillingFixture(t *testing.T, amount int64) billingFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	cfg, err := config.LoadDatabase()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(os.Getenv("AF_TEST_COMPOSE_PROJECT"), "agentflow-af01c-") ||
		os.Getenv("AF_POSTGRES_PORT") == "" ||
		!strings.HasSuffix(strings.SplitN(cfg.URL, "?", 2)[0], "@127.0.0.1:"+os.Getenv("AF_POSTGRES_PORT")+"/agentflow") {
		t.Fatal("use make test-db to provision isolated billing dependencies")
	}
	database, err := db.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(database.SQL) })
	var tenant string
	err = database.SQL.QueryRowContext(ctx, "INSERT INTO tenants(slug) VALUES($1) RETURNING id", strings.ToLower(rand.Text())).Scan(&tenant)
	if err != nil {
		t.Fatal(err)
	}
	store := billing.New(database.GORM)
	if _, err := store.OpenAccount(ctx, tenant, amount); err != nil {
		t.Fatal(err)
	}
	addr := os.Getenv("AF_REDIS_ADDR")
	if addr == "" {
		t.Fatal("isolated Redis is required")
	}
	r := redis.NewClient(&redis.Options{Addr: addr, Password: os.Getenv("AF_REDIS_PASSWORD"), Protocol: 2, MaxRetries: -1, ContextTimeoutEnabled: true})
	t.Cleanup(func() { _ = r.Close() })
	q, err := quota.New(r, quota.Limits{RPM: 60, TPM: 300, Inflight: 1, GlobalInflight: 64})
	if err != nil {
		t.Fatal(err)
	}
	return billingFixture{ctx: ctx, db: database, store: store, quota: q, redis: r, tenant: tenant}
}

func (f billingFixture) check(t *testing.T, id, state string, available, held, spent int64) {
	t.Helper()
	var got string
	var a, h, s int64
	err := f.db.SQL.QueryRowContext(f.ctx, "SELECT state,available,held,spent FROM reservations JOIN accounts USING(tenant_id) WHERE tenant_id=$1 AND request_id=$2", f.tenant, id).Scan(&got, &a, &h, &s)
	if err != nil || got != state || a != available || h != held || s != spent {
		t.Fatalf("state=%s balance=(%d,%d,%d) err=%v", got, a, h, s, err)
	}
}

func TestBillingSSESettlementAndCancellation(t *testing.T) {
	f := newBillingFixture(t, 128)
	closed := make(chan struct{})
	var opens atomic.Int32
	provider := streamProvider{open: func(ctx context.Context, req model.CompletionRequest) (model.Stream, error) {
		if opens.Add(1) > 1 {
			return (model.Mock{}).OpenStream(ctx, req)
		}
		first := true
		return &testStream{closed: closed, recv: func(ctx context.Context) (model.Chunk, error) {
			if first {
				first = false
				return model.Chunk{Content: "partial"}, nil
			}
			<-ctx.Done()
			return model.Chunk{}, ctx.Err()
		}}, nil
	}}
	server := newInferenceTestServer(t, provider, f.tenant, f.quota, f.store)
	ctx, abort := context.WithCancel(f.ctx)
	defer abort()
	stream := quotaPost(t, ctx, server, streamRequest)
	if stream.StatusCode != 200 {
		t.Fatalf("status=%d", stream.StatusCode)
	}
	id := stream.Header.Get("X-Request-ID")
	f.check(t, id, billing.Reserved, 64, 64, 0)
	abort()
	awaitSignal(t, closed)
	f.check(t, id, billing.Pending, 64, 64, 0)
	for {
		count, err := f.redis.ZCard(f.ctx, "af:quota:{"+f.tenant+"}:inflight").Result()
		if err != nil {
			t.Fatal(err)
		}
		if count == 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	res := quotaPost(t, f.ctx, server, strings.Replace(streamRequest, "\"include_usage\":true", "\"include_usage\":false", 1))
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 || !strings.Contains(string(body), "data: [DONE]") || strings.Contains(string(body), "\"usage\"") {
		t.Fatalf("status=%d body=%q err=%v", res.StatusCode, body, err)
	}
	f.check(t, res.Header.Get("X-Request-ID"), billing.Settled, 46, 64, 18)
	noBudget := quotaPost(t, f.ctx, server, quotaRequest)
	var budgetError struct {
		Error struct{ Code string }
	}
	if err := json.NewDecoder(noBudget.Body).Decode(&budgetError); err != nil ||
		noBudget.StatusCode != http.StatusPaymentRequired || budgetError.Error.Code != "insufficient_budget" {
		t.Fatalf("budget response: status=%d code=%q err=%v", noBudget.StatusCode, budgetError.Error.Code, err)
	}
}

type lostBillingReply struct {
	*billing.Store
	reserve, finish bool
}

func (s lostBillingReply) Reserve(ctx context.Context, tenant, id, model, version string) error {
	err := s.Store.Reserve(ctx, tenant, id, model, version)
	if err == nil && s.reserve {
		return billing.ErrUnavailable
	}
	return err
}
func (s lostBillingReply) Finish(ctx context.Context, tenant, id string, e billing.Evidence) error {
	err := s.Store.Finish(ctx, tenant, id, e)
	if err == nil && s.finish {
		return billing.ErrUnavailable
	}
	return err
}

func TestBillingUnknownReserveAndFinishResponses(t *testing.T) {
	t.Run("unknown reserve prevents any dispatch", func(t *testing.T) {
		f := newBillingFixture(t, 128)
		var calls atomic.Int32
		provider := providerFunc(func(context.Context, model.CompletionRequest) (model.CompletionResponse, error) {
			calls.Add(1)
			return model.CompletionResponse{}, nil
		})
		server := newInferenceTestServer(t, provider, f.tenant, f.quota, lostBillingReply{Store: f.store, reserve: true})
		res := quotaPost(t, f.ctx, server, quotaRequest)
		if _, err := io.Copy(io.Discard, res.Body); err != nil || res.StatusCode != 503 || calls.Load() != 0 {
			t.Fatalf("status=%d calls=%d err=%v", res.StatusCode, calls.Load(), err)
		}
		f.check(t, res.Header.Get("X-Request-ID"), billing.Reserved, 64, 64, 0)
	})
	t.Run("unknown settlement suppresses success", func(t *testing.T) {
		f := newBillingFixture(t, 128)
		server := newInferenceTestServer(t, model.Mock{}, f.tenant, f.quota, lostBillingReply{Store: f.store, finish: true})
		res := quotaPost(t, f.ctx, server, streamRequest)
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 || strings.Contains(string(body), "[DONE]") || !strings.Contains(string(body), "billing_unavailable") {
			t.Fatalf("status=%d body=%q err=%v", res.StatusCode, body, err)
		}
		f.check(t, res.Header.Get("X-Request-ID"), billing.Settled, 110, 0, 18)
		unary := quotaPost(t, f.ctx, server, quotaRequest)
		if _, err := io.Copy(io.Discard, unary.Body); err != nil || unary.StatusCode != 503 {
			t.Fatalf("status=%d err=%v", unary.StatusCode, err)
		}
		f.check(t, unary.Header.Get("X-Request-ID"), billing.Settled, 92, 0, 36)
	})
}
