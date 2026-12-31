package governance

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/model"
)

// Business uses a single publisher per gateway, just like the named pool controller.
// A version edits either one tenant or one registered pool member, never both.
type TenantPolicy struct {
	Models []string
	model.Allowance
}
type BusinessConfig struct {
	Tenants map[string]TenantPolicy
	Members map[string]map[string]bool
}
type Edit struct {
	Base                    int64
	Tenant, Model, Instance string
	Policy                  *TenantPolicy
	Enabled                 *bool
	Restore                 int64
}
type Difference struct {
	Tenant, Model, Instance string
	Before, After           *TenantPolicy
	Was, Enabled            *bool
	Restore, Route          int64
}
type Revision struct {
	Version              int64
	Actor, State, Reason string
	Created              time.Time
	Applied              *time.Time
	Diff                 Difference
	Config               BusinessConfig `json:"-"`
}
type Business struct {
	db          *sql.DB
	registry    *model.Registry
	bindings    map[string]model.Binding
	pools       map[string]*Service
	ceiling     model.Allowance
	active      atomic.Int64
	unavailable atomic.Bool
}

var ErrConflict = errors.New("configuration changed or publication pending")

func poolName(m string) string {
	if m == model.MockID {
		return "pool.mock"
	}
	return m
}
func (b *Business) valid(p TenantPolicy) bool {
	if p.RPM < 1 || p.RPM > b.ceiling.RPM || p.TPM < 1 || p.TPM > b.ceiling.TPM || p.Inflight < 1 || p.Inflight > b.ceiling.Inflight || len(p.Models) > len(b.bindings) {
		return false
	}
	for i, id := range p.Models {
		if b.bindings[id].Provider == nil || slices.Contains(p.Models[:i], id) {
			return false
		}
	}
	return true
}
func (b *Business) validate(c BusinessConfig) error {
	if c.Tenants == nil || len(c.Members) != len(b.bindings) {
		return auth.ErrInvalid
	}
	for tenant, p := range c.Tenants {
		if !auth.ValidID(tenant) || !b.valid(p) {
			return auth.ErrInvalid
		}
	}
	for id := range b.bindings {
		svc := b.pools[poolName(id)]
		if svc == nil {
			return auth.ErrInvalid
		}
		xs := svc.Pool.Snapshot().Instances
		if len(xs) != len(c.Members[id]) {
			return auth.ErrInvalid
		}
		serving := false
		for _, x := range xs {
			on, ok := c.Members[id][x.ID]
			if !ok {
				return auth.ErrInvalid
			}
			serving = serving || on
		}
		if !serving {
			return auth.ErrInvalid
		}
	}
	return nil
}

func (b *Business) publish(r Revision) {
	grants := map[string][]string{}
	limits := map[string]model.Allowance{}
	for t, p := range r.Config.Tenants {
		grants[t] = p.Models
		limits[t] = p.Allowance
	}
	b.registry.Publish(b.bindings, grants, limits)
	b.active.Store(r.Version)
}
func OpenBusiness(ctx context.Context, db *sql.DB, registry *model.Registry, bindings map[string]model.Binding, pools map[string]*Service, ceiling model.Allowance, legacy map[string][]string) (*Business, error) {
	b := &Business{db: db, registry: registry, bindings: bindings, pools: pools, ceiling: ceiling}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "LOCK TABLE business_versions IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return nil, err
	}
	r, err := readRevision(ctx, tx, "WHERE state='active'")
	if errors.Is(err, sql.ErrNoRows) {
		c := BusinessConfig{Tenants: map[string]TenantPolicy{}, Members: map[string]map[string]bool{}}
		for id := range bindings {
			s := pools[poolName(id)]
			if s == nil {
				return nil, auth.ErrInvalid
			}
			c.Members[id] = map[string]bool{}
			for _, x := range s.Pool.Snapshot().Instances {
				c.Members[id][x.ID] = true
			}
		}
		rows, e := tx.QueryContext(ctx, "SELECT tenant_id FROM web_accounts")
		if e != nil {
			return nil, e
		}
		for rows.Next() {
			var t string
			if e = rows.Scan(&t); e != nil {
				rows.Close()
				return nil, e
			}
			c.Tenants[t] = TenantPolicy{[]string{model.MockID}, ceiling}
		}
		rows.Close()
		if rows.Err() != nil {
			return nil, rows.Err()
		}
		for t, ids := range legacy {
			var exists bool
			if e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM tenants WHERE id=$1)", t).Scan(&exists); e != nil {
				return nil, e
			}
			if !exists {
				return nil, auth.ErrInvalid
			}
			all := append(slices.Clone(c.Tenants[t].Models), ids...)
			slices.Sort(all)
			c.Tenants[t] = TenantPolicy{slices.Compact(all), ceiling}
		}
		if err = b.validate(c); err != nil {
			return nil, err
		}
		raw, _ := json.Marshal(c)
		if _, err = tx.ExecContext(ctx, "INSERT INTO business_versions(version,actor,config,diff,state,applied_at) VALUES(1,'import',$1,'{}','active',clock_timestamp())", raw); err != nil {
			return nil, err
		}
		r = Revision{Version: 1, Config: c}
	} else if err != nil {
		return nil, err
	}
	if err = b.validate(r.Config); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	for m, members := range r.Config.Members {
		for id, on := range members {
			b.pools[poolName(m)].Pool.SetAvailability(id, on)
		}
	}
	b.publish(r)
	// Finish a previously committed route transition before accepting requests.
	if err = b.Sync(ctx); err != nil {
		return nil, err
	}
	return b, nil
}

const fields = "version,actor,created_at,state,reason,applied_at,diff"

func readRevision(ctx context.Context, tx *sql.Tx, where string, args ...any) (Revision, error) {
	var r Revision
	var raw, d []byte
	err := tx.QueryRowContext(ctx, "SELECT "+fields+",config FROM business_versions "+where+" ORDER BY version DESC LIMIT 1", args...).Scan(&r.Version, &r.Actor, &r.Created, &r.State, &r.Reason, &r.Applied, &d, &raw)
	if err == nil {
		err = json.Unmarshal(raw, &r.Config)
	}
	if err == nil {
		err = json.Unmarshal(d, &r.Diff)
	}
	return r, err
}

type Event struct {
	Version      int64
	Actor, Event string
	Created      time.Time
}
type Dashboard struct {
	Target      Revision
	Active      int64
	Config      BusinessConfig
	Ceiling     model.Allowance
	History     []Revision
	Events      []Event
	Unavailable bool
}

func (b *Business) View(ctx context.Context, tx *sql.Tx) (Dashboard, error) {
	out := Dashboard{Active: b.active.Load(), Ceiling: b.ceiling, Unavailable: b.unavailable.Load()}
	active, err := readRevision(ctx, tx, "WHERE version=$1", out.Active)
	if err != nil {
		return out, err
	}
	out.Config = active.Config
	rows, err := tx.QueryContext(ctx, "SELECT "+fields+" FROM business_versions ORDER BY version DESC LIMIT 20")
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var r Revision
		var d []byte
		if err = rows.Scan(&r.Version, &r.Actor, &r.Created, &r.State, &r.Reason, &r.Applied, &d); err != nil {
			return out, err
		}
		if err = json.Unmarshal(d, &r.Diff); err != nil {
			return out, err
		}
		out.History = append(out.History, r)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	out.Target = out.History[0]
	events, err := tx.QueryContext(ctx, "SELECT version,actor,event,created_at FROM business_events ORDER BY id DESC LIMIT 40")
	if err != nil {
		return out, err
	}
	defer events.Close()
	for events.Next() {
		var e Event
		if err = events.Scan(&e.Version, &e.Actor, &e.Event, &e.Created); err != nil {
			return out, err
		}
		out.Events = append(out.Events, e)
	}
	return out, events.Err()
}

// Serialize writers before reading the head. A row lock alone can miss an
// insert committed by a concurrent publisher while waiting for that lock.
func head(ctx context.Context, tx *sql.Tx) (Revision, error) {
	if _, err := tx.ExecContext(ctx, "LOCK TABLE business_versions IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return Revision{}, err
	}
	return readRevision(ctx, tx, "")
}
func (b *Business) Edit(ctx context.Context, tx *sql.Tx, actor string, in Edit, submit bool) (Difference, error) {
	var d Difference
	h, err := head(ctx, tx)
	if err != nil {
		return d, err
	}
	if h.Version != in.Base || h.State == "queued" || h.State == "draining" || h.State == "review" {
		return d, ErrConflict
	}
	active, err := readRevision(ctx, tx, "WHERE state='active'")
	if err != nil {
		return d, err
	}
	if active.Version != b.active.Load() {
		return d, ErrConflict
	}
	c := active.Config
	var old BusinessConfig
	if in.Restore != 0 {
		if in.Policy != nil || in.Enabled != nil {
			return d, auth.ErrInvalid
		}
		r, e := readRevision(ctx, tx, "WHERE version=$1 AND state='active'", in.Restore)
		if e != nil {
			return d, auth.ErrInvalid
		}
		old = r.Config
		d.Restore = in.Restore
	}
	state := "queued"
	if in.Tenant != "" {
		in.Tenant = strings.ToLower(in.Tenant)
		if !auth.ValidID(in.Tenant) || in.Model != "" || in.Instance != "" || in.Enabled != nil {
			return d, auth.ErrInvalid
		}
		var exists bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM tenants WHERE id=$1)", in.Tenant).Scan(&exists); err != nil {
			return d, err
		}
		if !exists {
			return d, auth.ErrInvalid
		}
		before, ok := c.Tenants[in.Tenant]
		if !ok {
			before.Allowance = b.ceiling
		}
		if in.Restore != 0 {
			p, ok := old.Tenants[in.Tenant]
			if !ok {
				p.Allowance = b.ceiling
			}
			p.Models = slices.DeleteFunc(p.Models, func(m string) bool { return !slices.Contains(before.Models, m) })
			in.Policy = &p
		}
		if in.Policy == nil || !b.valid(*in.Policy) {
			return d, auth.ErrInvalid
		}
		slices.Sort(in.Policy.Models)
		if before.Allowance == in.Policy.Allowance && slices.Equal(before.Models, in.Policy.Models) {
			return d, auth.ErrInvalid
		}
		d.Tenant = in.Tenant
		d.Before = &before
		d.After = in.Policy
		c.Tenants[in.Tenant] = *in.Policy
	} else {
		was, ok := c.Members[in.Model][in.Instance]
		if !ok || in.Policy != nil {
			return d, auth.ErrInvalid
		}
		if in.Restore != 0 {
			on, found := old.Members[in.Model][in.Instance]
			if !found {
				return d, auth.ErrInvalid
			}
			in.Enabled = &on
		}
		if in.Enabled == nil || *in.Enabled == was {
			return d, auth.ErrInvalid
		}
		state = "review"
		d.Model = in.Model
		d.Instance = in.Instance
		d.Was = &was
		d.Enabled = in.Enabled
		d.Route = b.pools[poolName(in.Model)].Pool.Snapshot().Version
		c.Members[in.Model][in.Instance] = *in.Enabled
	}
	if err = b.validate(c); err != nil {
		return d, err
	}
	if submit {
		raw, _ := json.Marshal(c)
		delta, _ := json.Marshal(d)
		_, err = tx.ExecContext(ctx, "INSERT INTO business_versions(version,actor,config,diff,state) VALUES($1,$2,$3,$4,$5)", h.Version+1, actor, raw, delta, state)
		if err == nil {
			err = event(ctx, tx, h.Version+1, actor, state)
		}
	}
	return d, err
}
func event(ctx context.Context, tx *sql.Tx, v int64, actor, state string) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO business_events(version,actor,event) VALUES($1,$2,$3)", v, actor, state)
	return err
}
func transition(ctx context.Context, tx *sql.Tx, v int64, actor, state, reason string) error {
	_, err := tx.ExecContext(ctx, "UPDATE business_versions SET state=$2,reason=$3,applied_at=CASE WHEN $2='active' THEN clock_timestamp() END WHERE version=$1", v, state, reason)
	if err != nil {
		return err
	}
	return event(ctx, tx, v, actor, state)
}

// Withdraw only cancels a pending proposal. It cannot publish or grant permissions.
func (b *Business) Withdraw(ctx context.Context, tx *sql.Tx, actor string, v int64) error {
	r, err := head(ctx, tx)
	if err != nil {
		return err
	}
	if r.Version != v || r.State != "review" {
		return ErrConflict
	}
	return transition(ctx, tx, v, actor, "rejected", "withdrawn")
}

// Review accepts only an existing human approval credential for this exact pool.
// Neither platform identity nor a delegated MCP token can confer that capability.
func (b *Business) Review(ctx context.Context, tx *sql.Tx, token string, version int64, decision string) (Revision, error) {
	r, err := head(ctx, tx)
	if err != nil {
		return Revision{}, err
	}
	if r.State != "review" || r.Diff.Enabled == nil {
		return Revision{}, Denied
	}
	who, err := identify(ctx, tx, token, poolName(r.Diff.Model))
	if err != nil || who.Role != "approve" || who.User == r.Actor {
		return Revision{}, Denied
	}
	switch decision {
	case "inspect":
		return r, nil
	case "approve", "reject":
		if r.Version != version {
			return Revision{}, ErrConflict
		}
		state := "queued"
		if decision == "reject" {
			state = "rejected"
		}
		if err = transition(ctx, tx, r.Version, who.User, state, ""); err != nil {
			return Revision{}, err
		}
		r.State = state
		return r, nil
	default:
		return Revision{}, Denied
	}
}

func (b *Business) Run(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			call, cancel := context.WithTimeout(ctx, 3*time.Second)
			err := b.Sync(call)
			cancel()
			b.unavailable.Store(err != nil)
		}
	}
}

func (b *Business) Sync(ctx context.Context) error {
	var v int64
	var state string
	if err := b.db.QueryRowContext(ctx, "SELECT version,state FROM business_versions ORDER BY version DESC LIMIT 1").Scan(&v, &state); err != nil {
		return err
	}
	if state == "review" || state == "failed" || state == "rejected" || v == b.active.Load() {
		return nil
	}
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := head(ctx, tx)
	if err != nil {
		return err
	}
	if r.Version != v || r.State != state {
		return ErrConflict
	}
	if err = b.validate(r.Config); err != nil {
		if state == "queued" {
			if e := transition(ctx, tx, v, "gateway", "failed", "invalid_config"); e != nil {
				return e
			}
			return tx.Commit()
		}
		return err
	}
	finish := func(status, reason string) error {
		if err := transition(ctx, tx, v, "gateway", status, reason); err != nil {
			return err
		}
		return tx.Commit()
	}
	d := r.Diff
	if d.Enabled != nil {
		svc := b.pools[poolName(d.Model)]
		svc.write.Lock()
		defer svc.write.Unlock()
		if state == "queued" {
			snap := svc.Pool.Snapshot()
			var target int64
			if err = tx.QueryRowContext(ctx, "SELECT max(version) FROM route_versions WHERE pool_id=$1", svc.poolID()).Scan(&target); err != nil {
				return err
			}
			if target != d.Route || snap.Version != target || snap.Draining != 0 {
				return finish("failed", "route_changed")
			}
			probe, cancel := context.WithTimeout(ctx, time.Second)
			err = svc.Pool.CheckAvailability(probe, d.Instance, *d.Enabled)
			cancel()
			if err != nil {
				return finish("failed", "probe_failed")
			}
			// Keep the same weights. A new routing epoch invalidates prior MCP
			// proposals and observations even after a stop/start cycle.
			if _, err = tx.ExecContext(ctx, "INSERT INTO route_versions(pool_id,version,weights) SELECT pool_id,version+1,weights FROM route_versions WHERE pool_id=$1 AND version=$2", svc.poolID(), target); err != nil {
				return err
			}
			if err = finish("draining", ""); err != nil {
				return err
			}
			if err = svc.syncNamed(ctx); err != nil {
				return err
			}
			svc.Pool.SetAvailability(d.Instance, *d.Enabled)
			return nil
		}
		if state == "draining" {
			// On restart OpenPool restores the route epoch. A failed local
			// install is retried by the pool worker without a nested DB checkout.
			if svc.Pool.Snapshot().Version <= d.Route {
				return ErrConflict
			}
			if !svc.Pool.SetAvailability(d.Instance, *d.Enabled) {
				return nil
			}
		}
	}
	if state == "active" {
		if err = tx.Commit(); err != nil {
			return err
		}
	} else if err = finish("active", ""); err != nil {
		return err
	}
	b.publish(r)
	return nil
}
