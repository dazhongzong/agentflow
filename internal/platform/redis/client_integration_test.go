//go:build integration

package redis

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/config"
	goredis "github.com/redis/go-redis/v9"
)

func isolatedRedis(t *testing.T) (context.Context, config.Redis, []string) {
	t.Helper()
	project, file := os.Getenv("AF_TEST_COMPOSE_PROJECT"), os.Getenv("AF_TEST_COMPOSE_FILE")
	if !strings.HasPrefix(project, "agentflow-af01c-") || file == "" {
		t.Fatal("use make test-db to provision an isolated Redis")
	}
	cfg, err := config.LoadRedis()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	t.Cleanup(cancel)
	compose := []string{"compose", "--env-file", "/dev/null", "-f", file, "-p", project}
	port, err := exec.CommandContext(ctx, "docker", append(compose, "port", "redis", "6379")...).Output()
	if err != nil || !strings.HasPrefix(cfg.Addr, "127.0.0.1:") || strings.TrimSpace(string(port)) != cfg.Addr {
		t.Fatal("configured Redis address does not belong to the isolated Compose service")
	}
	return ctx, cfg, compose
}

func openTestClient(t *testing.T, ctx context.Context, cfg config.Redis) *Client {
	t.Helper()
	client, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	return client
}

func TestRedisAuthenticationCommandsAndExpiry(t *testing.T) {
	ctx, cfg, _ := isolatedRedis(t)
	client := openTestClient(t, ctx, cfg)
	for _, test := range []struct{ password, prefix string }{
		{"", "NOAUTH"},
		{"not-the-test-credential", "WRONGPASS"},
	} {
		raw := goredis.NewClient(&goredis.Options{
			Addr: cfg.Addr, Password: test.password, Protocol: 2,
			DialTimeout: time.Second, ReadTimeout: time.Second, WriteTimeout: time.Second,
			MaxRetries: -1, DialerRetries: 1, PipelinePoolSize: -1, ContextTimeoutEnabled: true,
		})
		err := raw.Ping(ctx).Err()
		if closeErr := raw.Close(); closeErr != nil {
			t.Fatal("close unauthenticated test connection failed")
		}
		if err == nil || !strings.Contains(err.Error(), test.prefix) {
			t.Fatalf("expected server to reject Redis PING with %s", test.prefix)
		}
	}

	const key = "af01c:commands"
	if err := client.Redis.Set(ctx, key, "value", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if value, err := client.Redis.Get(ctx, key).Result(); err != nil || value != "value" {
		t.Fatalf("GET after SET failed: %v", err)
	}
	if count, err := client.Redis.Del(ctx, key).Result(); err != nil || count != 1 {
		t.Fatalf("DEL returned count=%d, error=%v", count, err)
	}
	if err := client.Redis.Get(ctx, key).Err(); !errors.Is(err, goredis.Nil) {
		t.Fatalf("GET missing key: %v", err)
	}
	if err := client.Redis.Set(ctx, key, "expires", 500*time.Millisecond).Err(); err != nil {
		t.Fatal(err)
	}
	if ttl, err := client.Redis.PTTL(ctx, key).Result(); err != nil || ttl <= 0 || ttl > 500*time.Millisecond {
		t.Fatalf("unexpected key TTL %v: %v", ttl, err)
	}
	// Redis expiry uses wall time, which can step backward in WSL.
	const expiryWait = 12 * time.Second
	expiryCtx, cancel := context.WithTimeout(ctx, expiryWait)
	defer cancel()
	for {
		err := client.Redis.Get(expiryCtx, key).Err()
		if errors.Is(err, goredis.Nil) {
			break
		}
		if expiryCtx.Err() != nil {
			remaining, ttlErr := client.Redis.PTTL(ctx, key).Result()
			t.Fatalf("key expiry not confirmed after %s: GET error=%v, PTTL=%s, PTTL error=%v", expiryWait, err, remaining, ttlErr)
		}
		if err != nil {
			t.Fatalf("GET while waiting for expiration: %v", err)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestRedisPoolCapacityTimeoutAndCancel(t *testing.T) {
	ctx, cfg, _ := isolatedRedis(t)
	cfg.PoolSize, cfg.MaxActiveConns, cfg.MaxIdleConns = 2, 2, 1
	cfg.PoolTimeout = 200 * time.Millisecond
	client := openTestClient(t, ctx, cfg)

	first, second := client.Redis.Conn(), client.Redis.Conn()
	defer second.Close()
	defer first.Close()
	for _, conn := range []*goredis.Conn{first, second} {
		if err := conn.Ping(ctx).Err(); err != nil {
			t.Fatal(err)
		}
	}
	if stats := client.Redis.PoolStats(); stats.TotalConns != 2 || stats.IdleConns != 0 {
		t.Fatalf("expected two occupied Redis connections, got %+v", stats)
	}

	started := time.Now()
	err := client.Redis.Ping(ctx).Err()
	if elapsed := time.Since(started); !errors.Is(err, goredis.ErrPoolTimeout) ||
		elapsed < cfg.PoolTimeout/2 || elapsed > 2*time.Second {
		t.Fatalf("saturated Redis pool wait was %v: %v", elapsed, err)
	}
	wait, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(40*time.Millisecond, cancel)
	err = client.PingContext(wait)
	timer.Stop()
	cancel()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Redis pool wait returned %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := client.PingContext(ctx); err != nil {
		t.Fatalf("Redis failed after returning a held connection: %v", err)
	}
}

func TestRedisCloseAndFailedInitialization(t *testing.T) {
	ctx, cfg, _ := isolatedRedis(t)
	control := openTestClient(t, ctx, cfg)
	count := func() int {
		t.Helper()
		clients, err := control.Redis.ClientList(ctx).Result()
		if err != nil {
			t.Fatal(err)
		}
		return len(strings.FieldsFunc(clients, func(r rune) bool { return r == '\n' }))
	}
	baseline := count()
	client, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	id, err := client.Redis.ClientID(ctx).Result()
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	if err := client.Redis.Ping(ctx).Err(); !errors.Is(err, goredis.ErrClosed) {
		t.Fatalf("closed client still usable: %v", err)
	}
	bad := cfg
	bad.Password += "-invalid"
	failed, err := Open(ctx, bad)
	if failed != nil {
		failed.Close()
	}
	if err == nil || failed != nil || strings.Contains(err.Error(), cfg.Password) {
		t.Fatal("failed Redis initialization did not return a redacted error and nil client")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		connection, err := control.Redis.Do(ctx, "CLIENT", "LIST", "ID", id).Text()
		if err != nil {
			t.Fatal(err)
		}
		if connection == "" && count() <= baseline {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Redis connection remained open after client shutdown or failed initialization")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestRedisRestartPreservesAOFAndClient(t *testing.T) {
	ctx, cfg, compose := isolatedRedis(t)
	client := openTestClient(t, ctx, cfg)
	info, err := client.Redis.Info(ctx, "server").Result()
	if err != nil || !strings.Contains(info, "\nredis_version:8.2.11\r\n") {
		t.Fatal("expected Redis server 8.2.11")
	}
	for key, want := range map[string]string{
		"appendonly": "yes", "appendfsync": "everysec", "maxmemory": "134217728", "maxmemory-policy": "noeviction",
	} {
		values, err := client.Redis.ConfigGet(ctx, key).Result()
		if err != nil || values[key] != want {
			t.Fatalf("Redis config %s must be %s", key, want)
		}
	}
	const key = "af01c:aof"
	if err := client.Redis.Set(ctx, key, "persisted", 0).Err(); err != nil {
		t.Fatal(err)
	}

	docker := func(args ...string) {
		t.Helper()
		if err := exec.CommandContext(ctx, "docker", append(compose, args...)...).Run(); err != nil {
			t.Fatalf("isolated Redis Compose %s failed: %v", args[0], err)
		}
	}
	docker("stop", "redis")
	probe, cancel := context.WithTimeout(ctx, cfg.PingTimeout)
	started := time.Now()
	err = client.PingContext(probe)
	cancel()
	if err == nil || time.Since(started) > cfg.PingTimeout+time.Second {
		t.Fatal("Redis PING during outage was not rejected within its bound")
	}
	docker("up", "-d", "--wait", "--wait-timeout", "25", "redis")
	if err := client.PingContext(ctx); err != nil {
		t.Fatalf("original client did not recover: %v", err)
	}
	if value, err := client.Redis.Get(ctx, key).Result(); err != nil || value != "persisted" {
		t.Fatalf("key did not survive Redis stop/start: %v", err)
	}
}
