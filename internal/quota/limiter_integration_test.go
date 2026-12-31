//go:build integration

package quota

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func redisClient(t *testing.T) *redis.Client {
	t.Helper()
	addr := os.Getenv("AF_REDIS_ADDR")
	if addr == "" {
		t.Fatal("AF_REDIS_ADDR is required for Redis integration tests")
	}
	client := redis.NewClient(&redis.Options{
		Addr: addr, Password: os.Getenv("AF_REDIS_PASSWORD"), Protocol: 2,
		MaxRetries: -1, ContextTimeoutEnabled: true,
	})
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func tenantKey(t *testing.T, client *redis.Client) string {
	t.Helper()
	tenant := rand.Text()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := client.Del(ctx, tenantKeys(tenant)...).Err(); err != nil {
			t.Errorf("clean Redis quota keys: %v", err)
		}
	})
	return tenant
}

func limiter(t *testing.T, client *redis.Client, limits Limits) *Limiter {
	t.Helper()
	l, err := New(client, limits)
	if err != nil {
		t.Fatal(err)
	}
	// Never clean up or advance the clock of a shared production lease set.
	globalKey := "af:test:global:" + rand.Text()
	l.globalKey = globalKey
	t.Cleanup(func() {
		if err := client.Del(context.Background(), globalKey).Err(); err != nil {
			t.Error(err)
		}
	})
	return l
}

func TestQuotaTightenWithLiveLease(t *testing.T) {
	ctx := t.Context()
	client := redisClient(t)
	tenant := tenantKey(t, client)
	l := limiter(t, client, Limits{60, 300, 4, 64})
	if err := l.Reserve(ctx, tenant, "before"); err != nil {
		t.Fatal(err)
	}
	strict := l.WithLimits(60, 300, 1)
	if err := strict.Reserve(ctx, tenant, "during"); !errors.Is(err, ErrExceeded) {
		t.Fatalf("lost live lease: %v", err)
	}
	if err := l.Settle(ctx, tenant, "before", 3); err != nil {
		t.Fatal(err)
	}
	if err := strict.Reserve(ctx, tenant, "after"); err != nil {
		t.Fatal(err)
	}
	if err := strict.Settle(ctx, tenant, "after", 3); err != nil {
		t.Fatal(err)
	}
	if relaxed := l.WithLimits(100, 500, 8); relaxed.limits != l.limits {
		t.Fatal("exceeded deployment ceilings")
	}
}

func TestQuotaMultiReplicaCompetition(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, b := redisClient(t), redisClient(t)
	tenant, other := tenantKey(t, a), tenantKey(t, a)
	replicas := []*Limiter{limiter(t, a, Limits{60, 300, 4, 64}), limiter(t, b, Limits{60, 300, 4, 64})}
	replicas[1].globalKey = replicas[0].globalKey
	var workers sync.WaitGroup
	var admitted atomic.Int32
	var firstID atomic.Pointer[string]
	start := make(chan struct{})
	for i := range 64 {
		workers.Go(func() {
			<-start
			id := strconv.Itoa(i)
			switch err := replicas[i%2].Reserve(ctx, tenant, id); {
			case err == nil:
				firstID.CompareAndSwap(nil, &id)
				admitted.Add(1)
			case errors.Is(err, ErrExceeded):
			default:
				t.Errorf("reserve %s: %v", id, err)
			}
		})
	}
	close(start)
	workers.Wait()
	if got := admitted.Load(); got != 4 {
		t.Fatalf("admitted %d across replicas, want 4", got)
	}
	if err := replicas[1].Reserve(ctx, other, "same-request"); err != nil {
		t.Fatalf("unrelated tenant denied: %v", err)
	}
	id := *firstID.Load()
	if err := replicas[1].Reserve(ctx, tenant, id); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate active request: %v", err)
	}
	if err := replicas[1].Settle(ctx, tenant, id, UnknownUsage); err != nil {
		t.Fatal(err)
	}
	if err := replicas[0].Settle(ctx, tenant, id, 0); err != nil {
		t.Fatal(err)
	}
	if err := replicas[0].Reserve(ctx, tenant, id); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate settled request: %v", err)
	}
	if err := replicas[0].Reserve(ctx, tenant, "replacement"); err != nil {
		t.Fatalf("slot not recovered: %v", err)
	}
}

func TestQuotaGlobalCompetition(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, b := redisClient(t), redisClient(t)
	limits := Limits{RPM: 60, TPM: 300, Inflight: 4, GlobalInflight: 3}
	x, y := limiter(t, a, limits), limiter(t, b, limits)
	y.globalKey = x.globalKey
	// An expired backlog larger than one reclamation batch must not block admission.
	var expired []redis.Z
	for i := range 80 {
		expired = append(expired, redis.Z{Member: strconv.Itoa(i), Score: 1})
	}
	if err := a.ZAdd(ctx, x.globalKey, expired...).Err(); err != nil {
		t.Fatal(err)
	}
	probe := tenantKey(t, a)
	if err := x.Reserve(ctx, probe, "probe"); err != nil {
		t.Fatalf("expired backlog blocked admission: %v", err)
	}
	if err := y.Settle(ctx, probe, "probe", 0); err != nil {
		t.Fatal(err)
	}
	const id = "same-id"
	start := make(chan struct{})
	winners := make(chan string, 32)
	var wg sync.WaitGroup
	for i := range cap(winners) {
		tenant := tenantKey(t, a)
		replica := []*Limiter{x, y}[i%2]
		wg.Go(func() {
			<-start
			err := replica.Reserve(ctx, tenant, id)
			if err == nil {
				winners <- tenant
				return
			}
			if !errors.Is(err, ErrGlobalExceeded) {
				t.Errorf("unexpected rejection: %v", err)
			}
		})
	}
	close(start)
	wg.Wait()
	if len(winners) != limits.GlobalInflight {
		t.Fatalf("admitted %d requests", len(winners))
	}
	other := tenantKey(t, a)
	if err := x.Reserve(ctx, other, id); !errors.Is(err, ErrGlobalExceeded) {
		t.Fatalf("full cluster: %v", err)
	}
	k := x.keys(other)
	if n, err := a.Exists(ctx, k[1], k[2]).Result(); err != nil || n != 0 {
		t.Fatalf("denial wrote request or lease: %d (%v)", n, err)
	}
	if n, err := a.HLen(ctx, k[0]).Result(); err != nil || n != 1 {
		t.Fatalf("expected only clock, got %d fields (%v)", n, err)
	}
	winner := <-winners
	for _, replica := range []*Limiter{y, x} {
		if err := replica.Settle(ctx, winner, id, UnknownUsage); err != nil {
			t.Fatal(err)
		}
	}
	if err := x.Reserve(ctx, other, id); err != nil {
		t.Fatalf("released slot unavailable: %v", err)
	}
	if err := y.Reserve(ctx, other, "next"); !errors.Is(err, ErrGlobalExceeded) {
		t.Fatalf("double release: %v", err)
	}
	if ttl, err := a.PTTL(ctx, x.globalKey).Result(); err != nil || ttl <= 0 || ttl > 180*time.Second {
		t.Fatalf("global TTL %v (%v)", ttl, err)
	}
}

func TestQuotaWindowsExpiryAndStateLoss(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := redisClient(t)
	tenant := tenantKey(t, client)
	l := limiter(t, client, Limits{2, 16, 2, 3})
	k := l.keys(tenant)
	redisTime, err := client.Time(ctx).Result()
	if err != nil {
		t.Fatal(err)
	}
	// Evaluate the production admission program with an injected Redis TIME
	// result on real Redis, without changing the test host's wall clock.
	window := redisTime.Unix() / 60
	now := window*60 + 59
	reserveAt := func(sec int64, id string, want int) {
		t.Helper()
		lua := strings.Replace(admitLua, "redis.call('TIME')", fmt.Sprintf("{%d, 0}", sec), 1)
		got, err := redis.NewScript(lua).Run(ctx, client, k, id, 2, 16, 2, MockEstimate, l.limits.GlobalInflight).Int()
		if err != nil || got != want {
			t.Fatalf("reserve %s at %d: got %d, want %d, err=%v", id, sec, got, want, err)
		}
	}
	checkWindow := func(window int64, want string) {
		t.Helper()
		got, err := client.HGet(ctx, k[0], strconv.FormatInt(window, 10)).Result()
		if err != nil || got != want {
			t.Fatalf("window counters = %q want %q (err=%v)", got, want, err)
		}
	}

	reserveAt(now, "original", 1)
	if ttl, err := client.PTTL(ctx, k[2]).Result(); err != nil || ttl <= 0 || ttl > 180*time.Second {
		t.Fatalf("unexpected lease TTL %v (%v)", ttl, err)
	}
	if ttl, err := client.Do(ctx, "HPTTL", k[1], "FIELDS", 1, "original").Int64Slice(); err != nil || len(ttl) != 1 || ttl[0] <= 0 || ttl[0] > 240000 {
		t.Fatalf("unexpected idempotency TTL %v (%v)", ttl, err)
	}
	reserveAt(now, "crashed", 1)
	reserveAt(now, "full", 0)
	checkWindow(window, "2:16")
	reserveAt(now+1, "concurrency-only", 0) // New time window, but old leases remain.
	if err := l.Settle(ctx, tenant, "original", 3); err != nil {
		t.Fatal(err)
	}
	if err := l.Settle(ctx, tenant, "original", 0); err != nil {
		t.Fatal(err)
	}
	reserveAt(now+1, "new-window", 1)
	checkWindow(window, "2:11")
	checkWindow(window+1, "1:8")
	reserveAt(now, "rollback", -1)
	if err := l.Settle(ctx, tenant, "new-window", 0); err != nil {
		t.Fatal(err)
	}
	checkWindow(window+1, "1:0")
	reserveAt(now+180, "crash-recovered", 1)
	if got, err := client.ZCard(ctx, k[2]).Result(); err != nil || got != 1 {
		t.Fatalf("expired leases were not reclaimed: %d (%v)", got, err)
	}
	if got, err := client.ZCard(ctx, k[3]).Result(); err != nil || got != 1 {
		t.Fatalf("global leases after expiry = %d (%v)", got, err)
	}
	reserveAt(now+180, "crashed", -2) // The 240s receipt outlives the 180s lease.
	if err := client.Del(ctx, k...).Err(); err != nil {
		t.Fatal(err)
	}
	reserveAt(now+180, "after-state-loss", 1)
	checkWindow(window+3, "1:8")
}

func TestQuotaRPMAndTPMLimits(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := redisClient(t)
	for _, tc := range []struct {
		name   string
		limits Limits
	}{
		{"rpm", Limits{1, 300, 4, 64}},
		{"tpm", Limits{60, 8, 4, 64}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tenant := tenantKey(t, client)
			l := limiter(t, client, tc.limits)
			// Pin the Redis script to the same second to avoid a minute boundary.
			lua := strings.Replace(admitLua, "redis.call('TIME')", "{120, 0}", 1)
			s := redis.NewScript(lua)
			reserve := func(id string) int {
				t.Helper()
				v, err := s.Run(ctx, client, l.keys(tenant), id, tc.limits.RPM, tc.limits.TPM, tc.limits.Inflight, MockEstimate, l.limits.GlobalInflight).Int()
				if err != nil {
					t.Fatal(err)
				}
				return v
			}
			if reserve("first") != 1 {
				t.Fatal("first admission was denied")
			}
			if err := l.Settle(ctx, tenant, "first", UnknownUsage); err != nil {
				t.Fatal(err)
			}
			if reserve("next") != 0 {
				t.Fatal("admission exceeded the selected limit")
			}
			if n, err := client.ZCard(ctx, l.keys(tenant)[2]).Result(); err != nil || n != 0 {
				t.Fatalf("denial left inflight state: %d (%v)", n, err)
			}
		})
	}
}
