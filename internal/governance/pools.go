package governance

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"math"
	"regexp"
	"time"

	"github.com/dazhongzong/agentflow/internal/routing"
)

var validName = regexp.MustCompile("^[a-z0-9][a-z0-9._-]{0,47}$")

func (s *Service) poolID() string {
	if s.pool == "" {
		return "mock"
	}
	return s.pool
}

func weightsOf(s routing.Snapshot) map[string]int {
	out := make(map[string]int, len(s.Instances))
	for _, x := range s.Instances {
		out[x.ID] = x.Weight
	}
	return out
}

// OpenPool runs once at startup before serving requests. A membership
// transition gets a new version, including a return to an earlier member set.
func OpenPool(ctx context.Context, db *sql.DB, name string, p *routing.Pool, real bool) (*Service, error) {
	if !validName.MatchString(name) || name == "mock" || p == nil {
		return nil, Denied
	}
	snap := p.Snapshot()
	if snap.Strategy != routing.Weighted || len(snap.Instances) > 16 {
		return nil, Denied
	}
	weights := weightsOf(snap)
	for id := range weights {
		if !validName.MatchString(id) {
			return nil, Denied
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var version int64
	var raw []byte
	err = tx.QueryRowContext(ctx, "SELECT version,weights FROM route_versions WHERE pool_id=$1 ORDER BY version DESC LIMIT 1 FOR UPDATE", name).Scan(&version, &raw)
	var prior map[string]int
	if err != sql.ErrNoRows && (err != nil || json.Unmarshal(raw, &prior) != nil) {
		return nil, Denied
	}
	changed := len(prior) != len(weights)
	for id := range weights {
		if w, ok := prior[id]; ok {
			weights[id] = w
		} else {
			changed = true
		}
	}
	if changed {
		version++
		raw, err = json.Marshal(weights)
		if err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO route_versions(pool_id,version,weights) VALUES($1,$2,$3)", name, version, raw); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	s := &Service{DB: db, Pool: p, Recorder: Recorder{pool: name, members: weights, real: real}}
	if err = p.Initialize(version, weights); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) syncNamed(ctx context.Context) error {
	var version int64
	var raw []byte
	if err := s.DB.QueryRowContext(ctx, "SELECT version,weights FROM route_versions WHERE pool_id=$1 ORDER BY version DESC LIMIT 1", s.pool).Scan(&version, &raw); err != nil {
		return err
	}
	var weights map[string]int
	if json.Unmarshal(raw, &weights) != nil {
		return Denied
	}
	cur := s.Pool.Snapshot()
	if version == cur.Version && maps.Equal(weights, weightsOf(cur)) {
		return nil
	}
	return s.Pool.Apply(version, weights)
}

func shares(weights map[string]int) map[string]float64 {
	total := 0
	for _, v := range weights {
		if v < 1 || v > 1000 {
			return nil
		}
		total += v
	}
	out := make(map[string]float64, len(weights))
	for id, v := range weights {
		out[id] = float64(v) / float64(total)
	}
	return out
}

func namedReason(s routing.Snapshot, e Evidence, weights map[string]int, now time.Time, rollback bool) string {
	if len(s.Instances) < 2 {
		return "diagnosis_only"
	}
	if s.Version != e.Version || s.Draining != 0 {
		return "version_conflict"
	}
	if reason := freshnessReason(e, now); reason != "" {
		return reason
	}
	prev, next := shares(weightsOf(s)), shares(weights)
	if s.Strategy != routing.Weighted || len(next) != len(prev) {
		return "invalid_weights"
	}
	var shift float64
	for _, x := range s.Instances {
		if next[x.ID] == 0 {
			return "invalid_weights"
		}
		if !x.Healthy || x.Open || x.HalfOpen || x.Trial || x.LastProbe.After(now) || now.Sub(x.LastProbe) > 12*time.Second {
			return "instance_unhealthy"
		}
		shift += max(0, next[x.ID]-prev[x.ID])
	}
	if shift <= 0 || shift > 0.2+1e-12 {
		return "invalid_weight_step"
	}
	for _, w := range e.Windows {
		if w.QuotaDenied > 0 {
			return "quota_denied"
		}
		// A rollback may use routed provider failures after a verified regression.
		// Admission failures, missing attribution and mixed errors remain disqualifying.
		if w.Errors != 0 && (!rollback || w.ProviderErrors != w.Errors || w.AdmissionErrors != 0 || !completeSample(w, e, true)) {
			return "invalid_window"
		}
		if w.Requests == 0 || len(w.Instances) != len(prev) {
			return "invalid_window"
		}
		if rollback && w.ProviderErrors > 0 {
			attributed := 0
			for id, st := range w.Instances {
				if st == nil || st.ProviderErrors < 0 || st.ProviderErrors > st.Primary {
					return "unattributed_provider_errors"
				}
				attributed += st.ProviderErrors
				if st.ProviderErrors > 0 && next[id] >= prev[id] {
					return "rollback_to_failing_instance"
				}
			}
			if attributed != w.ProviderErrors {
				return "unattributed_provider_errors"
			}
		}
		slowestReceiver, fastestDonor := -1, 202
		for _, x := range s.Instances {
			id := x.ID
			st := w.Instances[id]
			if st == nil || st.Attempts == 0 || st.Success < e.minimum() {
				return "insufficient_samples"
			}
			if next[id] < prev[id] {
				fastestDonor = min(fastestDonor, st.First.P95())
			}
			if next[id] <= prev[id] {
				continue
			}
			slowestReceiver = max(slowestReceiver, st.First.P95())
			expected := predictedOccupancy(e, w, st, next[id], x.Capacity)
			if x.Capacity <= 0 || x.Inflight*4 >= x.Capacity*3 || st.HeldMS <= 0 || expected >= .75 ||
				(e.Real && st.HeldMS >= .75*float64(x.Capacity)*float64(e.duration().Milliseconds())) || (!e.Real && st.Peak*4 >= x.Capacity*3) {
				return "insufficient_capacity"
			}
		}
		if !rollback && (slowestReceiver == 201 || (fastestDonor-slowestReceiver-1)*e.binMS() < 50) {
			return "latency_gap_insufficient"
		}
	}
	return ""
}

func matchesDistribution(w Window, weights map[string]int) bool {
	if w.Requests == 0 || len(weights) == 0 || len(weights) != len(w.Instances) {
		return false
	}
	portion := shares(weights)
	if portion == nil {
		return false
	}
	for id, share := range portion {
		if st := w.Instances[id]; st == nil || math.Abs(float64(st.Primary)/float64(w.Requests)-share) > .05 {
			return false
		}
	}
	return true
}

func predictedOccupancy(e Evidence, w Window, st *Stats, share float64, capacity int) float64 {
	if capacity <= 0 || st == nil || st.Attempts <= 0 {
		return 1
	}
	return float64(w.Requests) * share * st.HeldMS / float64(st.Attempts) / float64(e.duration().Milliseconds()) / float64(capacity)
}

// Use the higher of the two window estimates, not an average that hides a peak.
func (r *Reply) forecast(e Evidence, weights map[string]int) {
	r.Shares = shares(weights)
	r.EstimatedOccupancy = map[string]float64{}
	for _, x := range r.Route.Instances {
		for _, w := range e.Windows {
			st := w.Instances[x.ID]
			if st != nil && st.Attempts > 0 && x.Capacity > 0 {
				r.EstimatedOccupancy[x.ID] = max(r.EstimatedOccupancy[x.ID], predictedOccupancy(e, w, st, r.Shares[x.ID], x.Capacity))
			}
		}
	}
}
