package config

import (
	"strings"
	"testing"
	"time"
)

func TestDatabaseConfig(t *testing.T) {
	for _, key := range []string{
		"AF_DB_MAX_OPEN_CONNS", "AF_DB_MAX_IDLE_CONNS", "AF_DB_CONN_MAX_LIFETIME",
		"AF_DB_CONN_MAX_IDLE_TIME", "AF_DB_CONNECT_TIMEOUT", "AF_DB_PING_TIMEOUT",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("AF_DATABASE_URL", "postgres://agentflow@127.0.0.1:5432/agentflow")
	t.Run("defaults", func(t *testing.T) {
		cfg, err := LoadDatabase()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.MaxOpenConns != 20 || cfg.MaxIdleConns != 5 || cfg.ConnMaxLifetime != 30*time.Minute ||
			cfg.ConnMaxIdleTime != 5*time.Minute || cfg.ConnectTimeout != 3*time.Second || cfg.PingTimeout != time.Second {
			t.Fatal("unexpected connection pool defaults")
		}
	})
	t.Run("overrides", func(t *testing.T) {
		t.Setenv("AF_DB_MAX_OPEN_CONNS", "2")
		t.Setenv("AF_DB_MAX_IDLE_CONNS", "0")
		t.Setenv("AF_DB_CONN_MAX_LIFETIME", "20m")
		t.Setenv("AF_DB_CONN_MAX_IDLE_TIME", "2m")
		t.Setenv("AF_DB_CONNECT_TIMEOUT", "2s")
		t.Setenv("AF_DB_PING_TIMEOUT", "100ms")
		cfg, err := LoadDatabase()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.MaxOpenConns != 2 || cfg.MaxIdleConns != 0 || cfg.ConnMaxLifetime != 20*time.Minute ||
			cfg.ConnMaxIdleTime != 2*time.Minute || cfg.ConnectTimeout != 2*time.Second || cfg.PingTimeout != 100*time.Millisecond {
			t.Fatal("unexpected connection pool overrides")
		}
	})
	for _, test := range []struct{ key, value string }{
		{"AF_DATABASE_URL", ""},
		{"AF_DATABASE_URL", "mysql://test:fixture-password@127.0.0.1/agentflow"},
		{"AF_DATABASE_URL", "postgres://127.0.0.1"},
		{"AF_DB_MAX_OPEN_CONNS", "0"},
		{"AF_DB_MAX_IDLE_CONNS", "-1"},
		{"AF_DB_MAX_IDLE_CONNS", "21"},
		{"AF_DB_CONN_MAX_LIFETIME", "0s"},
		{"AF_DB_CONNECT_TIMEOUT", "not-a-duration"},
		{"AF_DB_CONN_MAX_IDLE_TIME", "0s"},
		{"AF_DB_PING_TIMEOUT", "-1s"},
	} {
		t.Run(test.key+"/"+test.value, func(t *testing.T) {
			t.Setenv(test.key, test.value)
			_, err := LoadDatabase()
			if err == nil {
				t.Fatal("expected invalid database configuration to be rejected")
			}
			if strings.Contains(err.Error(), "fixture-password") {
				t.Fatal("configuration error printed DSN password")
			}
		})
	}
}
