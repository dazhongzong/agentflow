package config

import "testing"

func TestTrafficDefaultsAndLimits(t *testing.T) {
	for _, name := range []string{"AF_GATEWAY_MAX_INFLIGHT", "AF_QUOTA_GLOBAL_INFLIGHT", "AF_QUOTA_RPM", "AF_QUOTA_TPM", "AF_QUOTA_INFLIGHT", "AF_MOCK_ENDPOINT_CAPACITY"} {
		t.Setenv(name, "")
	}
	cfg, err := loadTraffic()
	if err != nil || cfg != (Traffic{RPM: 60, TPM: 300, Inflight: 4, MockEndpointCapacity: 8, GatewayMaxInflight: 128, GlobalInflight: 64}) {
		t.Fatalf("unexpected defaults: %+v (%v)", cfg, err)
	}
	for _, name := range []string{"AF_GATEWAY_MAX_INFLIGHT", "AF_QUOTA_GLOBAL_INFLIGHT"} {
		for _, invalid := range []string{"0", "-1", "abc", "1000000001"} {
			t.Setenv(name, invalid)
			if _, err := loadTraffic(); err == nil {
				t.Fatalf("accepted %s=%q", name, invalid)
			}
		}
		t.Setenv(name, "")
	}
	t.Setenv("AF_QUOTA_GLOBAL_INFLIGHT", "7")
	t.Setenv("AF_GATEWAY_MAX_INFLIGHT", "2")
	t.Setenv("AF_QUOTA_INFLIGHT", "64")
	t.Setenv("AF_MOCK_ENDPOINT_CAPACITY", "2")
	cfg, err = loadTraffic()
	if err != nil || cfg.GlobalInflight != 7 || cfg.GatewayMaxInflight != 2 || cfg.Inflight != 64 || cfg.MockEndpointCapacity != 2 {
		t.Fatalf("unexpected overrides: %+v (%v)", cfg, err)
	}
	t.Setenv("AF_QUOTA_INFLIGHT", "65")
	if _, err := loadTraffic(); err == nil {
		t.Fatal("inflight limit above 64 was accepted")
	}
}
