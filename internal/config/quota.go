package config

import (
	"fmt"
	"os"
	"strconv"
)

type Traffic struct {
	RPM, TPM, Inflight   int
	MockEndpointCapacity int
	GatewayMaxInflight   int
	GlobalInflight       int
}

func loadTraffic() (Traffic, error) {
	cfg := Traffic{RPM: 60, TPM: 300, Inflight: 4, MockEndpointCapacity: 8, GatewayMaxInflight: 128, GlobalInflight: 64}
	for _, value := range []struct {
		name   string
		target *int
		max    int
	}{
		{"AF_GATEWAY_MAX_INFLIGHT", &cfg.GatewayMaxInflight, 1_000_000_000},
		{"AF_QUOTA_GLOBAL_INFLIGHT", &cfg.GlobalInflight, 1_000_000_000},
		{"AF_QUOTA_RPM", &cfg.RPM, 1_000_000_000},
		{"AF_QUOTA_TPM", &cfg.TPM, 1_000_000_000},
		{"AF_QUOTA_INFLIGHT", &cfg.Inflight, 64},
		{"AF_MOCK_ENDPOINT_CAPACITY", &cfg.MockEndpointCapacity, 8},
	} {
		if raw := os.Getenv(value.name); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > value.max {
				return Traffic{}, fmt.Errorf("%s must be between 1 and %d", value.name, value.max)
			}
			*value.target = n
		}
	}
	return cfg, nil
}
