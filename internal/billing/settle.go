package billing

import (
	"context"
	"time"

	"gorm.io/gorm"
)

// The account row serializes writes. Allow one settlement to wait in
// PostgreSQL behind another. Other waiters keep their original deadline
// but do not occupy SQL connections or compete with new reservations.
type finishQueue struct {
	slots chan struct{}
	refs  int
}

func (s *Store) queueFinish(ctx context.Context, tenant string) (func(), error) {
	s.mu.Lock()
	q := s.finishing[tenant]
	if q == nil {
		q = &finishQueue{slots: make(chan struct{}, 2)}
		s.finishing[tenant] = q
	}
	q.refs++
	s.mu.Unlock()
	drop := func() {
		s.mu.Lock()
		q.refs--
		if q.refs == 0 {
			delete(s.finishing, tenant)
		}
		s.mu.Unlock()
	}
	select {
	case q.slots <- struct{}{}:
		return func() { <-q.slots; drop() }, nil
	case <-ctx.Done():
		drop()
		return nil, ErrUnavailable
	}
}

func (s *Store) Finish(ctx context.Context, tenant, id string, e Evidence) error {
	return s.finish(ctx, tenant, id, e, false)
}

func (s *Store) Reconcile(ctx context.Context, tenant, id string, e Evidence) error {
	return s.finish(ctx, tenant, id, e, true)
}

func (s *Store) finish(ctx context.Context, tenant, id string, e Evidence, reconcile bool) error {
	if tenant == "" || id == "" || !e.valid(reconcile) {
		return ErrInvalid
	}
	source := "provider"
	if reconcile {
		source = "reconcile"
	} else {
		release, err := s.queueFinish(ctx, tenant)
		if err != nil {
			return err
		}
		defer release()
	}
	return s.transaction(ctx, func(tx *gorm.DB) error {
		// All writers lock the tenant account before accessing reservations.
		if err := lockAccount(tx, tenant, new(Account)); err != nil {
			return err
		}
		var row struct {
			State, Reason, Kind, Ref                     string
			Amount, InputRate, OutputRate, Input, Output int64
		}
		q := tx.Raw(`SELECT v.state, v.reason, v.amount, p.input_rate, p.output_rate,
			coalesce(u.kind, '') AS kind, coalesce(u.input_tokens, 0) AS input,
			coalesce(u.output_tokens, 0) AS output, coalesce(u.evidence_ref, '') AS ref
			FROM reservations v JOIN requests r USING (tenant_id, request_id)
			JOIN price_versions p ON (p.tenant_id, p.model, p.version) = (r.tenant_id, r.model, r.price_version)
			LEFT JOIN usage_records u ON (u.tenant_id, u.request_id) = (v.tenant_id, v.request_id) AND u.source = ?
			WHERE v.tenant_id = ? AND v.request_id = ?`, source, tenant, id).Scan(&row)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected == 0 {
			return ErrNotFound
		}
		if row.Kind != "" {
			old := Evidence{Kind: row.Kind, Input: row.Input, Output: row.Output, Ref: row.Ref}
			if old != e {
				return ErrConflict
			}
			return nil
		}
		if row.State == Settled || row.State == Released || reconcile && row.State != Pending ||
			reconcile && e.Kind == NotExecuted && row.Reason == "over_reservation" {
			return ErrConflict
		}

		state, kind, reason := Released, "release", "not_executed"
		var charge int64
		var input, output any
		switch e.Kind {
		case Unknown:
			state, reason = Pending, "unknown_usage"
		case Known:
			input, output = e.Input, e.Output
			value, ok := cost(e, row.InputRate, row.OutputRate)
			if !ok || value > row.Amount {
				if reconcile {
					return ErrConflict
				}
				state, reason = Pending, "over_reservation"
			} else {
				charge, state, kind, reason = value, Settled, "settle", ""
			}
		}
		// Insert evidence and transition its reservation in the same statement.
		const transition = `WITH evidence AS (
			INSERT INTO usage_records (tenant_id, request_id, source, kind, input_tokens, output_tokens, evidence_ref)
			VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING tenant_id, request_id
		)`
		args := []any{tenant, id, source, e.Kind, input, output, e.Ref, state, reason}
		if state == Pending {
			result := tx.Exec(transition+` UPDATE reservations v SET state = ?, reason = ?
				FROM evidence e WHERE (v.tenant_id,v.request_id) = (e.tenant_id,e.request_id)`, args...)
			if result.Error != nil || result.RowsAffected != 1 {
				return ErrUnavailable
			}
			return nil
		}
		result := tx.Exec(transition+`, closed AS (
			UPDATE reservations v SET state = ?, reason = ?, charge = ?
			FROM evidence e WHERE (v.tenant_id,v.request_id) = (e.tenant_id,e.request_id)
			RETURNING v.tenant_id, v.request_id, v.amount, v.charge
		), balance AS (
			UPDATE accounts a SET available = a.available + (r.amount - r.charge),
				held = a.held - r.amount, spent = a.spent + r.charge
			FROM closed r WHERE a.tenant_id = r.tenant_id
			RETURNING a.tenant_id, r.request_id, r.amount, r.charge
		)
		INSERT INTO ledger_entries (tenant_id, request_id, kind, available_delta, held_delta, spent_delta)
		SELECT tenant_id, request_id, ?, amount - charge, -amount, charge FROM balance`,
			append(args, charge, kind)...)
		if result.Error != nil || result.RowsAffected != 1 {
			return ErrUnavailable
		}
		return nil
	})
}

type PendingRecord struct {
	RequestID                 string
	Model                     string
	PriceVersion              string
	State                     string
	Reason                    string
	Amount                    int64
	CreatedAt                 time.Time
	ProviderKind              *string
	InputTokens, OutputTokens *int64
}

func (s *Store) ListPending(ctx context.Context, tenant, after string, limit int) ([]PendingRecord, error) {
	if tenant == "" || limit < 1 || limit > 100 || len(after) > 100 {
		return nil, ErrInvalid
	}
	records := make([]PendingRecord, 0)
	if err := s.db.WithContext(ctx).Raw(`SELECT r.request_id, r.model, r.price_version, v.state, v.reason, v.amount, r.created_at,
		u.kind AS provider_kind, u.input_tokens, u.output_tokens
		FROM reservations v JOIN requests r USING (tenant_id, request_id)
		LEFT JOIN usage_records u ON (u.tenant_id, u.request_id) = (v.tenant_id, v.request_id) AND u.source = 'provider'
		WHERE v.tenant_id = ? AND v.request_id > ? AND v.state IN ('reserved', 'pending')
		ORDER BY v.request_id LIMIT ?`, tenant, after, limit).Scan(&records).Error; err != nil {
		return nil, ErrUnavailable
	}
	return records, nil
}

// Recover makes an old reservation eligible for manual reconciliation without
// inventing usage, changing balances or granting another inference attempt.
func (s *Store) Recover(ctx context.Context, tenant, id string) error {
	if tenant == "" || id == "" {
		return ErrInvalid
	}
	return s.transaction(ctx, func(tx *gorm.DB) error {
		if err := lockAccount(tx, tenant, new(Account)); err != nil {
			return err
		}
		var row reservation
		if err := loadReservation(tx, tenant, id, &row); err != nil {
			return err
		}
		if row.State == Pending {
			return nil
		}
		if row.State != Reserved {
			return ErrConflict
		}
		q := tx.Exec(`UPDATE reservations v SET state = 'pending', reason = 'recovery'
			FROM requests r WHERE (r.tenant_id, r.request_id) = (v.tenant_id, v.request_id)
			AND v.tenant_id = ? AND v.request_id = ?
			AND r.created_at <= statement_timestamp() - interval '180 seconds'`, tenant, id)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return ErrConflict
		}
		return nil
	})
}
