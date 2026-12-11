package billing

import (
	"context"
	"time"

	"gorm.io/gorm"
)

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
	}
	return s.transaction(ctx, func(tx *gorm.DB) error {
		// All writers lock the tenant account before accessing reservations.
		if err := lockAccount(tx, tenant, new(Account)); err != nil {
			return err
		}
		var row reservation
		if err := loadReservation(tx, tenant, id, &row); err != nil {
			return err
		}
		var old Evidence
		q := tx.Raw(`SELECT kind, coalesce(input_tokens, 0) AS input, coalesce(output_tokens, 0) AS output, evidence_ref AS ref
			FROM usage_records WHERE tenant_id = ? AND request_id = ? AND source = ?`, tenant, id, source).Scan(&old)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 0 {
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
		if err := tx.Exec(`INSERT INTO usage_records (tenant_id, request_id, source, kind, input_tokens, output_tokens, evidence_ref)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, tenant, id, source, e.Kind, input, output, e.Ref).Error; err != nil {
			return err
		}
		if state == Pending {
			return tx.Exec("UPDATE reservations SET state = ?, reason = ? WHERE tenant_id = ? AND request_id = ?",
				state, reason, tenant, id).Error
		}
		if err := tx.Exec("UPDATE reservations SET state = ?, charge = ?, reason = ? WHERE tenant_id = ? AND request_id = ?",
			state, charge, reason, tenant, id).Error; err != nil {
			return err
		}
		refund := row.Amount - charge
		if err := tx.Exec("UPDATE accounts SET available = available + ?, held = held - ?, spent = spent + ? WHERE tenant_id = ?",
			refund, row.Amount, charge, tenant).Error; err != nil {
			return err
		}
		return appendLedger(tx, tenant, id, kind, refund, -row.Amount, charge)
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
