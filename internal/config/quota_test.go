package config

import "testing"

func TestTrafficDefaultsAndLimits(t *testing.T) {
	for _, name := range []string{"AF_QUOTA_RPM", "AF_QUOTA_TPM", "AF_QUOTA_INFLIGHT", "AF_MOCK_ENDPOINT_CAPACITY"} {
		t.Setenv(name, "")
	}
	cfg, err := loadTraffic()
	if err != nil || cfg != (Traffic{RPM: 60, TPM: 300, Inflight: 4, MockEndpointCapacity: 8}) {
		t.Fatalf("unexpected defaults: %+v (%v)", cfg, err)
	}
	t.Setenv("AF_QUOTA_INFLIGHT", "64")
	t.Setenv("AF_MOCK_ENDPOINT_CAPACITY", "2")
	cfg, err = loadTraffic()
	if err != nil || cfg.Inflight != 64 || cfg.MockEndpointCapacity != 2 {
		t.Fatalf("unexpected overrides: %+v (%v)", cfg, err)
	}
	t.Setenv("AF_QUOTA_INFLIGHT", "65")
	if _, err := loadTraffic(); err == nil {
		t.Fatal("inflight limit above 64 was accepted")
	}
}
