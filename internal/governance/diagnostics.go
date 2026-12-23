package governance

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/dazhongzong/agentflow/internal/routing"
)

// Pool-wide counters only. A pool delegation does not grant tenant access.
type Diagnostics struct {
	PoolID                        string
	Target, Active                int64
	EvidenceID, InvalidReason     string
	Draining                      int
	WindowSeconds, MinimumSuccess int
	Instances                     []routing.Instance
	Windows                       [2]WindowSummary
	Recent                        []RouteSummary
}
type WindowSummary struct {
	End                                                                       time.Time
	Requests, Errors, QuotaDenied, AdmissionErrors, ProviderErrors, TTFTCount int
	MeanTTFTMS                                                                *float64
	Invalid                                                                   bool
	Instances                                                                 map[string]InstanceSummary
}
type InstanceSummary struct {
	Primary, Success, FirstP95MS, Peak int
	Occupancy                          float64
}
type RouteSummary struct {
	ChangeID string `json:",omitempty"`
	Version  int64
	Created  time.Time
	Result   string
	Rollback bool
	Weights  map[string]int
}

func summarize(r Reply, now time.Time) Diagnostics {
	e := r.Evidence
	d := Diagnostics{PoolID: r.PoolID, Target: r.Target, Active: r.Route.Version, Draining: r.Route.Draining, EvidenceID: e.ID, InvalidReason: freshnessReason(e, now), WindowSeconds: int(e.duration().Seconds()), MinimumSuccess: e.minimum(), Instances: r.Route.Instances}
	if d.Target != d.Active || e.Version != d.Active || d.Draining != 0 {
		d.InvalidReason = "version_conflict"
	}
	for i, w := range e.Windows {
		out := WindowSummary{End: w.End, Requests: w.Requests, Errors: w.Errors, QuotaDenied: w.QuotaDenied, AdmissionErrors: w.AdmissionErrors, ProviderErrors: w.ProviderErrors, TTFTCount: w.TTFTCount, Invalid: w.Invalid, Instances: map[string]InstanceSummary{}}
		if w.TTFTCount > 0 {
			mean := w.TTFTMS / float64(w.TTFTCount)
			out.MeanTTFTMS = &mean
		}
		for j, x := range d.Instances {
			st := w.Instances[x.ID]
			if e.PoolID == "" && len(d.Instances) == 2 {
				st = []*Stats{&w.A, &w.B}[j]
			}
			if st == nil || x.Capacity <= 0 {
				continue
			}
			out.Instances[x.ID] = InstanceSummary{Primary: st.Primary, Success: st.Success, FirstP95MS: st.FirstP95MS, Peak: st.Peak, Occupancy: st.HeldMS / float64(e.duration().Milliseconds()) / float64(x.Capacity)}
		}
		d.Windows[i] = out
	}
	return d
}

func inspect(ctx context.Context, tx *sql.Tx, r Reply, now time.Time) (Reply, error) {
	d := summarize(r, now)
	rows, err := tx.QueryContext(ctx, `SELECT v.version,v.created_at,coalesce(c.id::text,''),coalesce(c.verification->>'Result',''),coalesce(c.rollback,false),
 coalesce(v.weights,jsonb_build_object('mock-a',v.a,'mock-b',v.b))
 FROM route_versions v LEFT JOIN route_changes c ON c.pool_id=v.pool_id AND c.applied=v.version
 WHERE v.pool_id=$1 AND v.version<=$2 AND v.created_at>=clock_timestamp()-interval '24 hours'
 ORDER BY v.version DESC LIMIT 5`, r.PoolID, r.Target)
	if err != nil {
		return Reply{}, Denied
	}
	defer rows.Close()
	for rows.Next() {
		var event RouteSummary
		var raw []byte
		if rows.Scan(&event.Version, &event.Created, &event.ChangeID, &event.Result, &event.Rollback, &raw) != nil || json.Unmarshal(raw, &event.Weights) != nil {
			return Reply{}, Denied
		}
		d.Recent = append(d.Recent, event)
	}
	if rows.Err() != nil {
		return Reply{}, Denied
	}
	return Reply{Diagnostics: &d}, nil
}
