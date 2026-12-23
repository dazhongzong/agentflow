package governance

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"math"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/routing"
)

var Denied = errors.New("governance request denied or stale")

type Input struct {
	PoolID   string         `json:",omitempty"`
	Weights  map[string]int `json:",omitempty"`
	Recovery bool           `json:"Recovery,omitempty"`
	Base     int64          `json:"Base,omitempty"`
	A        int            `json:"A,omitempty"`
	B        int            `json:"B,omitempty"`
	Evidence string         `json:"Evidence,omitempty"`
	Nonce    string         `json:"Nonce,omitempty"`
	ID       string         `json:"ID,omitempty"`
	Rollback bool           `json:"Rollback,omitempty"`
}
type Change struct {
	PoolID                       string         `json:",omitempty"`
	Weights                      map[string]int `json:",omitempty"`
	Recovery                     bool
	ProposerGrant                string `json:",omitempty"`
	ID                           string
	Base, Applied                int64
	A, B                         int
	Approved, Rejected, Rollback bool
	Expires                      time.Time
	Evidence                     Evidence
	Verification                 json.RawMessage
}
type Reply struct {
	Diagnostics        *Diagnostics       `json:",omitempty"`
	EstimatedOccupancy map[string]float64 `json:",omitempty"`
	PoolID             string             `json:",omitempty"`
	Pools              []string           `json:",omitempty"`
	Shares             map[string]float64 `json:",omitempty"`
	Polls, FailedPolls int
	Target             int64
	Route              routing.Snapshot
	Evidence           Evidence
	Allowed            bool
	Reason             string
	NextStep           string `json:",omitempty"`
	ShareA             float64
	Change             *Change
}
type Service struct {
	DB   *sql.DB
	Pool *routing.Pool
	Recorder
	write              sync.Mutex
	watermark          time.Time
	polls, failedPolls atomic.Int64
}

func (s *Service) Sync(ctx context.Context) error {
	s.write.Lock()
	defer s.write.Unlock()
	if s.pool != "" {
		return s.syncNamed(ctx)
	}
	var v int64
	var a, b int
	if err := s.DB.QueryRowContext(ctx, "SELECT version,a,b FROM route_versions WHERE pool_id='mock' ORDER BY version DESC LIMIT 1").Scan(&v, &a, &b); err != nil {
		return Denied
	}
	cur := s.Pool.Snapshot()
	aID, bID := s.endpoints()
	if len(cur.Instances) != 2 || cur.Instances[0].ID != aID || cur.Instances[1].ID != bID || cur.Version > v {
		return Denied
	}
	if cur.Version == v {
		if cur.Instances[0].Weight != a || cur.Instances[1].Weight != b {
			return Denied
		}
		return nil
	}
	return s.Pool.Apply(v, map[string]int{aID: a, bID: b})
}
func (s *Service) Run(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			call, cancel := context.WithTimeout(ctx, time.Second)
			err := s.Sync(call)
			s.polls.Add(1)
			cancel()
			snap := s.Pool.Snapshot()
			if err != nil {
				s.failedPolls.Add(1)
				s.dropped.Store(true)
			}
			s.sample(time.Now(), snap)
		}
	}
}

// Enroll runs only from the local database administrator CLI. A grant is
// bound to one existing personnel credential, never to a tenant role.
func Enroll(ctx context.Context, db *sql.DB, credential, capability string) (string, string, error) {
	return EnrollPool(ctx, db, credential, capability, "mock")
}

func EnrollPool(ctx context.Context, db *sql.DB, credential, capability, pool string) (string, string, error) {
	if !validName.MatchString(pool) || !auth.ValidID(credential) {
		return "", "", Denied
	}
	recovery := capability == "approve-recovery"
	if recovery {
		capability = "approve"
	}
	var digest any
	var token, id string
	if capability != "approve" {
		token = "af_delegate_" + rand.Text() + rand.Text()
		d := sha256.Sum256([]byte(token))
		digest = d[:]
	}
	err := db.QueryRowContext(ctx, `INSERT INTO route_grants(credential,capability,delegation,can_recover,pool_id,expires)
 SELECT id,$2,$3,$4,$5,least(expires_at,clock_timestamp()+interval '30 minutes') FROM operator_credentials
 WHERE ($5='mock' OR EXISTS(SELECT 1 FROM route_versions WHERE pool_id=$5)) AND user_id=$1 AND revoked_at IS NULL AND expires_at>clock_timestamp() RETURNING id`, credential, capability, digest, recovery, pool).Scan(&id)
	return id, token, err
}

type actor struct {
	ID, User, Role string
	Recovery       bool
}

func identify(ctx context.Context, tx *sql.Tx, token, pool string) (actor, error) {
	var who actor
	d := sha256.Sum256([]byte(token))
	human := strings.HasPrefix(token, "af_op_")
	err := tx.QueryRowContext(ctx, `SELECT g.id,o.user_id,g.capability,g.can_recover FROM route_grants g JOIN operator_credentials o ON o.id=g.credential
 WHERE g.pool_id=$3 AND (($2 AND g.capability='approve' AND o.digest=$1) OR (NOT $2 AND g.delegation=$1))
 AND NOT g.revoked AND o.revoked_at IS NULL AND least(g.expires,o.expires_at)>clock_timestamp()
 ORDER BY g.expires DESC LIMIT 1 FOR UPDATE OF g,o`, d[:], human, pool).Scan(&who.ID, &who.User, &who.Role, &who.Recovery)
	if err != nil {
		return actor{}, Denied
	}
	return who, nil
}

var nonce = regexp.MustCompile("^[A-Za-z0-9_-]{8,64}$")

func (s *Service) Do(ctx context.Context, token, action string, in Input) (reply Reply, failure error) {
	defer func() {
		if failure != nil {
			switch action {
			case "submit_proposal", "approve", "reject", "apply", "verify":
				slog.Warn("route operation denied or unconfirmed", "action", action)
			}
		}
	}()
	if !s.write.TryLock() {
		return Reply{}, Denied
	}
	defer s.write.Unlock()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Reply{}, Denied
	}
	defer tx.Rollback()
	if (in.PoolID != "" && in.PoolID != s.poolID()) || (s.pool == "" && in.Weights != nil) || (s.pool != "" && (in.A != 0 || in.B != 0 || in.Recovery)) {
		return Reply{}, Denied
	}
	who, err := identify(ctx, tx, token, s.poolID())
	if err != nil {
		return Reply{}, Denied
	}
	defer func() {
		if failure == nil {
			return
		}
		switch action {
		case "submit_proposal", "approve", "reject", "apply", "verify":
			tx.Rollback()
			audit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 500*time.Millisecond)
			defer cancel()
			var id any
			if auth.ValidID(in.ID) {
				id = in.ID
			}
			if _, e := s.DB.ExecContext(audit, "INSERT INTO route_audit(actor,action,change_id) VALUES($1,$2,(SELECT id FROM route_changes WHERE id=$3 AND pool_id=$4))", who.ID, action+"_failed", id, s.poolID()); e != nil {
				slog.Error("route failure audit unavailable", "action", action)
			}
		}
	}()
	r := Reply{PoolID: s.poolID(), Polls: int(s.polls.Load()), FailedPolls: int(s.failedPolls.Load()), Route: s.Pool.Snapshot(), Evidence: s.read()}
	var now time.Time
	if tx.QueryRowContext(ctx, "SELECT max(version),clock_timestamp() FROM route_versions WHERE pool_id=$1", s.poolID()).Scan(&r.Target, &now) != nil || r.Target == 0 {
		return Reply{}, Denied
	}
	dbNow := now
	if s.qwenDemo && s.demoClock != nil {
		now = s.observationTime(time.Now())
	} else if now.Before(s.watermark) || now.Sub(time.Now()).Abs() > 3*time.Second {
		return Reply{}, Denied
	}
	s.watermark = now
	current := r.Target == r.Route.Version && r.Route.Draining == 0
	blockReason := func(base int64, a, b int, weights map[string]int, e Evidence, rollback, recovery bool) string {
		const blocked = "policy_or_evidence_blocked"
		if recovery {
			// Only restore the exact still-serving version, never arbitrary weights.
			x := r.Route
			if !rollback && base == r.Target && base > x.Version && x.Draining == 0 && x.Strategy == routing.Weighted && len(x.Instances) == 2 && x.Instances[0].Weight == a && x.Instances[1].Weight == b {
				return ""
			}
			return blocked
		}
		if !current || base != r.Target {
			return "version_conflict"
		}
		if s.pool != "" {
			if len(r.Route.Instances) < 2 {
				return "diagnosis_only"
			}
			if e.PoolID != s.pool || e.Version != base || e.Real != s.real || e.ID == "" || e.ID != r.Evidence.ID {
				return "stale_evidence"
			}
			if rollback {
				var prev []byte
				var old map[string]int
				if tx.QueryRowContext(ctx, "SELECT weights FROM route_versions WHERE pool_id=$1 AND version=$2", s.pool, base-1).Scan(&prev) != nil || json.Unmarshal(prev, &old) != nil || !maps.Equal(old, weights) || len(weights) != len(s.members) {
					return blocked
				}
				for id := range s.members {
					if weights[id] == 0 {
						return blocked
					}
				}
				if e.Windows[0].Errors > 0 || e.Windows[1].Errors > 0 {
					var degraded bool
					if tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM route_changes
 WHERE pool_id=$1 AND applied=$2 AND verification->>'Result'='degraded')`, s.pool, base).Scan(&degraded) != nil || !degraded {
						return blocked
					}
				}
				return namedReason(r.Route, e, weights, now, true)
			}
		}
		if rollback {
			var ok bool
			if r.Route.Strategy == routing.Weighted && tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM route_versions WHERE pool_id='mock' AND version=$1 AND a=$2 AND b=$3 AND NOT EXISTS (SELECT 1 FROM route_changes WHERE pool_id='mock' AND applied=$1+1 AND recovery))", base-1, a, b).Scan(&ok) == nil && ok {
				return ""
			}
			return blocked
		}
		var pending bool
		if tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM route_changes WHERE pool_id=$2 AND applied=$1 AND NOT recovery AND NOT rollback AND coalesce(verification->>'Result','')!='improved')", base, s.poolID()).Scan(&pending) != nil || pending {
			return blocked
		}
		if e.QwenDemo != s.qwenDemo || e.ID != r.Evidence.ID {
			return blocked
		}
		if s.pool != "" {
			return namedReason(r.Route, e, weights, now, false)
		}
		return adjustmentReason(r.Route, e, a, b, now)
	}
	var change Change
	var proposer string
	switch action {
	case "inspect_pool":
		return inspect(ctx, tx, r, now)
	case "get_route", "compare_instances":
		return r, nil
	case "evaluate_weights", "submit_proposal":
		switch {
		case in.Base != r.Target || (!current && !in.Recovery):
			r.Reason = "version_conflict"
		case in.Evidence != r.Evidence.ID:
			r.Reason = "stale_evidence"
			if r.Evidence.ID == "" && !in.Rollback && !in.Recovery {
				r.Reason = freshnessReason(r.Evidence, now)
			}
		default:
			r.Reason = blockReason(in.Base, in.A, in.B, in.Weights, r.Evidence, in.Rollback, in.Recovery)
			r.Allowed = r.Reason == ""
		}
		if r.Allowed {
			r.Reason = "eligible"
			if s.pool != "" {
				r.forecast(r.Evidence, in.Weights)
			} else {
				r.ShareA = float64(in.A) / float64(in.A+in.B)
			}
		} else {
			r.NextStep = nextStep(r.Reason)
		}
		if action == "evaluate_weights" {
			return r, nil
		}
		if who.Role != "propose" || !nonce.MatchString(in.Nonce) {
			return Reply{}, Denied
		}
		var existing string
		err = tx.QueryRowContext(ctx, "SELECT id FROM route_changes WHERE proposer=$1 AND nonce=$2", who.ID, in.Nonce).Scan(&existing)
		if err == nil {
			in.ID = existing
		} else {
			if !errors.Is(err, sql.ErrNoRows) || !r.Allowed {
				return Reply{}, Denied
			}
			raw, err := json.Marshal(r.Evidence)
			if err != nil {
				return Reply{}, Denied
			}
			if s.pool != "" {
				encoded, _ := json.Marshal(in.Weights)
				err = tx.QueryRowContext(ctx, `INSERT INTO route_changes(pool_id,proposer,nonce,base,weights,rollback,evidence,expires)
 VALUES($1,$2,$3,$4,$5,$6,$7,clock_timestamp()+interval '5 minutes') RETURNING id`, s.pool, who.ID, in.Nonce, in.Base, encoded, in.Rollback, raw).Scan(&in.ID)
			} else {
				err = tx.QueryRowContext(ctx, `INSERT INTO route_changes(proposer,nonce,base,a,b,rollback,evidence,expires,recovery)
 VALUES($1,$2,$3,$4,$5,$6,$7,clock_timestamp()+interval '5 minutes',$8) RETURNING id`, who.ID, in.Nonce, in.Base, in.A, in.B, in.Rollback, raw, in.Recovery).Scan(&in.ID)
			}
			if err != nil {
				return Reply{}, Denied
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO route_audit(actor,action,change_id) VALUES($1,$2,$3)", who.ID, action, in.ID); err != nil {
				return Reply{}, Denied
			}
		}
	case "get_change", "approve", "reject", "apply", "verify":
	default:
		return Reply{}, Denied
	}
	if !auth.ValidID(in.ID) {
		return Reply{}, Denied
	}
	var raw, verified, encoded []byte
	var owner, approval string
	var active bool
	err = tx.QueryRowContext(ctx, `SELECT c.id,c.base,coalesce(c.a,0),coalesce(c.b,0),c.recovery,c.rollback,c.evidence,c.expires,c.rejected,coalesce(c.applied,0),coalesce(c.approver::text,''),c.proposer,o.user_id,
 NOT g.revoked AND o.revoked_at IS NULL AND least(g.expires,o.expires_at)>clock_timestamp(),c.verification,c.pool_id,c.weights
 FROM route_changes c JOIN route_grants g ON g.id=c.proposer JOIN operator_credentials o ON o.id=g.credential
 WHERE c.id=$1 AND c.pool_id=$2 AND g.pool_id=$2 FOR UPDATE OF c,g,o`, in.ID, s.poolID()).Scan(&change.ID, &change.Base, &change.A, &change.B, &change.Recovery, &change.Rollback, &raw, &change.Expires, &change.Rejected, &change.Applied, &approval, &proposer, &owner, &active, &verified, &change.PoolID, &encoded)
	if err != nil || (s.pool != "" && json.Unmarshal(encoded, &change.Weights) != nil) || json.Unmarshal(raw, &change.Evidence) != nil {
		return Reply{}, Denied
	}
	if who.Role == "approve" {
		change.ProposerGrant = proposer
	}
	change.Verification = verified
	change.Approved = approval != "" && !change.Rejected
	r.Change = &change
	if s.pool != "" {
		r.forecast(change.Evidence, change.Weights)
	}
	if action == "submit_proposal" && (proposer != who.ID || !maps.Equal(in.Weights, change.Weights) || change.Base != in.Base || change.A != in.A || change.B != in.B || change.Recovery != in.Recovery || change.Rollback != in.Rollback || change.Evidence.ID != in.Evidence) {
		return Reply{}, Denied
	}
	if action == "get_change" || action == "submit_proposal" {
		return r, tx.Commit()
	}
	if (change.Recovery && !who.Recovery) || who.Role != "approve" || owner == who.User || change.Rejected {
		return Reply{}, Denied
	}
	if action == "apply" && change.Applied != 0 && approval == who.ID {
		return r, nil
	}
	if action == "verify" {
		if !fresh(r.Evidence, now) || !r.Evidence.Windows[1].End.After(change.Evidence.Windows[1].End) || change.Applied == 0 || change.Applied != r.Target || !current || r.Evidence.Version != change.Applied || len(change.Verification) > 0 {
			return Reply{}, Denied
		}
		report := verify(change.Evidence, r.Evidence)
		for _, w := range r.Evidence.Windows {
			if s.pool != "" {
				if !matchesDistribution(w, change.Weights) {
					return Reply{}, Denied
				}
				continue
			}
			if w.Requests == 0 || math.Abs(float64(w.A.Primary)/float64(w.Requests)-float64(change.A)/float64(change.A+change.B)) > .05 {
				return Reply{}, Denied
			}
		}
		if report == "insufficient" {
			return Reply{}, Denied
		}
		payload, _ := json.Marshal(struct {
			Result string
			After  Evidence
		}{report, r.Evidence})
		_, err = tx.ExecContext(ctx, "UPDATE route_changes SET verification=$2 WHERE id=$1", in.ID, payload)
		change.Verification = payload
	} else {
		// Recheck time and both credential chains after acquiring all row locks.
		var authorized bool
		err = tx.QueryRowContext(ctx, `SELECT count(*)=2 AND clock_timestamp()<$3
 FROM route_grants g JOIN operator_credentials o ON g.credential=o.id
 WHERE g.id IN ($1,$2) AND NOT g.revoked AND o.revoked_at IS NULL
 AND least(g.expires,o.expires_at)>clock_timestamp()`, who.ID, proposer, change.Expires).Scan(&authorized)
		if err != nil || !authorized || !active || !dbNow.Before(change.Expires) || change.Applied != 0 {
			return Reply{}, Denied
		}
		r.Route = s.Pool.Snapshot()
		r.Evidence = s.read()
		if action != "reject" && blockReason(change.Base, change.A, change.B, change.Weights, change.Evidence, change.Rollback, change.Recovery) != "" {
			return Reply{}, Denied
		}
		switch action {
		case "approve", "reject":
			if change.Approved {
				return Reply{}, Denied
			}
			change.Rejected = action == "reject"
			change.Approved = !change.Rejected
			_, err = tx.ExecContext(ctx, "UPDATE route_changes SET approver=$1,rejected=$2 WHERE id=$3", who.ID, change.Rejected, in.ID)
		case "apply":
			if approval != who.ID {
				return Reply{}, Denied
			}
			change.Applied = change.Base + 1
			if s.pool != "" {
				_, err = tx.ExecContext(ctx, "INSERT INTO route_versions(pool_id,version,weights) VALUES($1,$2,$3)", s.pool, change.Applied, encoded)
			} else {
				_, err = tx.ExecContext(ctx, "INSERT INTO route_versions(version,a,b) VALUES($1,$2,$3)", change.Applied, change.A, change.B)
			}
			if err == nil {
				_, err = tx.ExecContext(ctx, "UPDATE route_changes SET applied=$1 WHERE id=$2", change.Applied, in.ID)
			}
			r.Target = change.Applied
		default:
			return Reply{}, Denied
		}
	}
	if err != nil {
		return Reply{}, Denied
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO route_audit(actor,action,change_id) VALUES($1,$2,$3)", who.ID, action, in.ID); err != nil {
		return Reply{}, Denied
	}
	return r, tx.Commit()
}

func nextStep(reason string) string {
	switch reason {
	case "quota_denied":
		return "Check tenant quota. Do not move shared traffic for a quota denial."
	case "diagnosis_only":
		return "Single instance: diagnose only. Do not shift traffic."
	case "invalid_weights":
		return "Supply one integer weight from 1 to 1000 for each current instance."
	case "version_conflict":
		return "Read get_route again and evaluate against the active version after synchronization."
	case "stale_evidence":
		return "Discard the old plan. Read compare_instances and evaluate the latest evidence."
	case "clock_anomaly":
		return "Check clock synchronization, then collect two new consecutive windows."
	case "window_discontinuity", "evidence_expired", "invalid_window", "insufficient_samples":
		return "Collect two new consecutive valid windows. Never replay requests with unknown outcomes."
	case "rollback_to_failing_instance":
		return "Do not roll back. The previous weights would maintain or increase traffic to an instance with upstream failures."
	case "unattributed_provider_errors":
		return "Do not roll back. Collect two windows with unambiguous upstream failure attribution."
	case "insufficient_capacity":
		return "Do not shift traffic. Check receiver headroom before collecting new evidence."
	case "instance_unhealthy":
		return "Check health probes and circuit breakers before reevaluating."
	case "invalid_weight_step":
		return "Choose a nonzero traffic shift of at most 20 percentage points."
	case "latency_gap_insufficient":
		return "Keep current weights and observe latency over both windows."
	default:
		return "Check routing policy and previous change verification before reevaluating."
	}
}
