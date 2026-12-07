package model

import (
	"sync"
	"testing"
)

func TestRegistryConcurrentTenantReads(t *testing.T) {
	models := map[string]Binding{"mock": {Upstream: "local", Provider: Mock{}}}
	grants := map[string][]string{"tenant-a": {"mock"}}
	registry := NewRegistry(models, grants)
	delete(models, "mock")
	grants["tenant-a"][0] = "other"
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 100 {
				ids := registry.IDs("tenant-a")
				binding, ok := registry.Lookup("tenant-a", "mock")
				if !ok || binding.Upstream != "local" || len(ids) != 1 || ids[0] != "mock" {
					t.Error("authorized model missing")
					return
				}
				ids[0] = "mutated"
				if _, ok := registry.Lookup("tenant-b", "mock"); ok || len(registry.IDs("tenant-b")) != 0 {
					t.Error("unauthorized model exposed")
					return
				}
			}
		})
	}
	wg.Wait()
}
