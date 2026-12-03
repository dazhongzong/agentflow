package config

import "testing"

func TestLoad(t *testing.T) {
	t.Setenv("AF_REDIS_PASSWORD", "example-test-value")
	t.Setenv("AF_DATABASE_URL", "postgres://agentflow@127.0.0.1/agentflow")
	for _, test := range []struct {
		name, value, want string
	}{
		{"default", "", "127.0.0.1:8080"},
		{"ephemeral port", "127.0.0.1:0", "127.0.0.1:0"},
		{"IPv6 loopback", "[::1]:8080", "[::1]:8080"},
		{"other IPv4 loopback", "127.0.0.2:8080", "127.0.0.2:8080"},
		{"localhost", "localhost:8080", "127.0.0.1:8080"},
		{"wildcard", "0.0.0.0:8080", ""},
		{"unspecified IPv6", "[::]:8080", ""},
		{"empty host", ":8080", ""},
		{"non-loopback IP", "192.0.2.1:8080", ""},
		{"non-numeric port", "127.0.0.1:http", ""},
		{"port out of range", "127.0.0.1:65536", ""},
		{"missing port", "127.0.0.1", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("AF_HTTP_ADDR", test.value)
			cfg, err := Load()
			if test.want == "" {
				if err == nil {
					t.Fatal("expected invalid address to be rejected")
				}
				return
			}
			if err != nil || cfg.HTTPAddr != test.want {
				t.Fatalf("Load() = (%+v, %v), want address %q", cfg, err, test.want)
			}
		})
	}
}
