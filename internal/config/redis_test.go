package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoadRedis(t *testing.T) {
	for _, key := range []string{
		"AF_REDIS_ADDR", "AF_REDIS_POOL_SIZE", "AF_REDIS_MAX_ACTIVE_CONNS", "AF_REDIS_MAX_IDLE_CONNS",
		"AF_REDIS_DIAL_TIMEOUT", "AF_REDIS_READ_TIMEOUT", "AF_REDIS_WRITE_TIMEOUT",
		"AF_REDIS_POOL_TIMEOUT", "AF_REDIS_PING_TIMEOUT",
	} {
		t.Setenv(key, "")
	}
	const fixture = "fixture-example"
	t.Setenv("AF_REDIS_PASSWORD", fixture)
	t.Run("defaults", func(t *testing.T) {
		cfg, err := LoadRedis()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Addr != "127.0.0.1:6379" || cfg.Password != fixture ||
			cfg.PoolSize != 20 || cfg.MaxActiveConns != 20 || cfg.MaxIdleConns != 5 ||
			cfg.DialTimeout != 2*time.Second || cfg.ReadTimeout != time.Second ||
			cfg.WriteTimeout != time.Second || cfg.PoolTimeout != time.Second || cfg.PingTimeout != time.Second {
			t.Fatal("unexpected Redis defaults")
		}
	})
	t.Run("overrides", func(t *testing.T) {
		t.Setenv("AF_REDIS_ADDR", "[::1]:6380")
		t.Setenv("AF_REDIS_POOL_SIZE", "6")
		t.Setenv("AF_REDIS_MAX_ACTIVE_CONNS", "8")
		t.Setenv("AF_REDIS_MAX_IDLE_CONNS", "2")
		t.Setenv("AF_REDIS_DIAL_TIMEOUT", "3s")
		t.Setenv("AF_REDIS_READ_TIMEOUT", "200ms")
		t.Setenv("AF_REDIS_WRITE_TIMEOUT", "300ms")
		t.Setenv("AF_REDIS_POOL_TIMEOUT", "400ms")
		t.Setenv("AF_REDIS_PING_TIMEOUT", "500ms")
		cfg, err := LoadRedis()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Addr != "[::1]:6380" || cfg.PoolSize != 6 || cfg.MaxActiveConns != 8 || cfg.MaxIdleConns != 2 ||
			cfg.DialTimeout != 3*time.Second || cfg.ReadTimeout != 200*time.Millisecond ||
			cfg.WriteTimeout != 300*time.Millisecond || cfg.PoolTimeout != 400*time.Millisecond || cfg.PingTimeout != 500*time.Millisecond {
			t.Fatal("unexpected Redis overrides")
		}
	})
	for _, test := range []struct{ key, value string }{
		{"AF_REDIS_PASSWORD", ""},
		{"AF_REDIS_ADDR", "127.0.0.1"},
		{"AF_REDIS_ADDR", ":6379"},
		{"AF_REDIS_ADDR", "127.0.0.1:0"},
		{"AF_REDIS_ADDR", "127.0.0.1:65536"},
		{"AF_REDIS_ADDR", "redis://invalid:6379"},
		{"AF_REDIS_POOL_SIZE", "0"},
		{"AF_REDIS_POOL_SIZE", "21"},
		{"AF_REDIS_MAX_ACTIVE_CONNS", "-1"},
		{"AF_REDIS_MAX_ACTIVE_CONNS", "2147483648"},
		{"AF_REDIS_MAX_IDLE_CONNS", "0"},
		{"AF_REDIS_MAX_IDLE_CONNS", "21"},
		{"AF_REDIS_DIAL_TIMEOUT", "-1s"},
		{"AF_REDIS_READ_TIMEOUT", "0s"},
		{"AF_REDIS_WRITE_TIMEOUT", "invalid"},
		{"AF_REDIS_POOL_TIMEOUT", "0s"},
		{"AF_REDIS_PING_TIMEOUT", "-1s"},
	} {
		t.Run(test.key+"/"+test.value, func(t *testing.T) {
			t.Setenv(test.key, test.value)
			_, err := LoadRedis()
			if err == nil {
				t.Fatal("expected invalid Redis configuration to be rejected")
			}
			if strings.Contains(err.Error(), fixture) {
				t.Fatal("configuration error printed the credential")
			}
		})
	}
}
