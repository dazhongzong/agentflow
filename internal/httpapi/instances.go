package httpapi

import (
	"github.com/dazhongzong/agentflow/internal/routing"
	"github.com/prometheus/client_golang/prometheus"
)

type instances struct {
	pool *routing.Pool
	desc *prometheus.Desc
}

func (m *Metrics) TrackPool(pool *routing.Pool) {
	m.pool = pool
	m.registry.MustRegister(instances{pool, prometheus.NewDesc("agentflow_instance_state", "Current per-instance routing state.", []string{"endpoint", "field"}, nil)})
}
func (i instances) Describe(c chan<- *prometheus.Desc) { c <- i.desc }
func (i instances) Collect(c chan<- prometheus.Metric) {
	flag := func(b bool) float64 {
		if b {
			return 1
		}
		return 0
	}
	for _, s := range i.pool.Snapshot().Instances {
		probe := float64(0)
		if !s.LastProbe.IsZero() {
			probe = float64(s.LastProbe.Unix())
		}
		for field, v := range map[string]float64{"capacity": float64(s.Capacity), "inflight": float64(s.Inflight), "weight": float64(s.Weight), "healthy": flag(s.Healthy), "open": flag(s.Open), "trial": flag(s.Trial), "half_open": flag(s.HalfOpen), "last_probe_seconds": probe, "full": flag(s.Inflight >= s.Capacity)} {
			c <- prometheus.MustNewConstMetric(i.desc, prometheus.GaugeValue, v, s.ID, field)
		}
	}
}

// TrackWorker registers a read-only local snapshot before serving requests.
func (m *Metrics) TrackWorker(model string, snapshot func() (string, int)) {
	if m.workers == nil {
		m.workers = make(map[string]func() (string, int))
	}
	m.workers[model] = snapshot
}
