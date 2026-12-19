package billing

import (
	"context"
	"errors"
	"math"
	"regexp"
	"sync"

	"github.com/dazhongzong/agentflow/internal/model"
	"gorm.io/gorm"
)

const (
	QwenVersion            = "qwen3-local-v1"
	QwenHold         int64 = model.QwenInput*2 + model.QwenOutput*8
	MockModel              = "mock"
	MockPriceVersion       = "mock-v1"
	MockHold         int64 = 64
	MaxTokens        int64 = 1_000_000_000

	Reserved = "reserved"
	Pending  = "pending"
	Settled  = "settled"
	Released = "released"

	Known       = "known"
	Unknown     = "unknown"
	NotExecuted = "not_executed"
)

var (
	ErrBudget      = errors.New("insufficient mock budget")
	ErrUnavailable = errors.New("billing unavailable")
	ErrReplay      = errors.New("budget request already exists")
	ErrConflict    = errors.New("billing parameters conflict")
	ErrNotFound    = errors.New("billing record not found")
	ErrInvalid     = errors.New("invalid billing parameters or evidence")
	evidenceRef    = regexp.MustCompile("^[A-Za-z0-9._:-]{1,120}$")
)

type Evidence struct {
	Kind          string
	Input, Output int64
	Ref           string
}

func (e Evidence) valid(reconcile bool) bool {
	if reconcile && (!evidenceRef.MatchString(e.Ref) || e.Kind == Unknown) || !reconcile && e.Ref != "" {
		return false
	}
	switch e.Kind {
	case Known:
		return e.Input >= 0 && e.Input <= MaxTokens && e.Output >= 0 &&
			e.Output <= MaxTokens-e.Input && e.Input+e.Output > 0
	case Unknown, NotExecuted:
		return e.Input == 0 && e.Output == 0
	default:
		return false
	}
}

// Store shares the platform GORM pool. Its transactions contain only SQL.
type Store struct {
	db        *gorm.DB
	mu        sync.Mutex
	finishing map[string]*finishQueue
}

func New(db *gorm.DB) *Store { return &Store{db: db, finishing: make(map[string]*finishQueue)} }

type Account struct {
	Initial   int64
	Available int64
	Held      int64
	Spent     int64
}

func lockAccount(tx *gorm.DB, tenant string, account *Account) error {
	q := tx.Raw("SELECT initial, available, held, spent FROM accounts WHERE tenant_id = ? FOR UPDATE", tenant).Scan(account)
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) transaction(ctx context.Context, fn func(*gorm.DB) error) error {
	err := s.db.WithContext(ctx).Transaction(fn)
	switch {
	case err == nil, errors.Is(err, ErrBudget), errors.Is(err, ErrConflict),
		errors.Is(err, ErrReplay), errors.Is(err, ErrNotFound):
		return err
	default:
		// Includes an uncertain COMMIT. Callers must not treat it as rollback.
		return ErrUnavailable
	}
}

func (s *Store) OpenAccount(ctx context.Context, tenant string, amount int64) (Account, error) {
	if tenant == "" || amount < 0 {
		return Account{}, ErrInvalid
	}
	var account Account
	err := s.transaction(ctx, func(tx *gorm.DB) error {
		created := tx.Exec("INSERT INTO accounts (tenant_id, initial, available) VALUES (?, ?, ?) ON CONFLICT DO NOTHING",
			tenant, amount, amount)
		if created.Error != nil {
			return created.Error
		}
		if err := lockAccount(tx, tenant, &account); err != nil {
			return err
		}
		if account.Initial != amount {
			return ErrConflict
		}
		if created.RowsAffected == 0 {
			return nil
		}
		if err := tx.Exec("INSERT INTO price_versions (tenant_id, model, version, input_rate, output_rate) VALUES (?, ?, ?, 2, 8)",
			tenant, MockModel, MockPriceVersion).Error; err != nil {
			return err
		}
		return appendLedger(tx, tenant, nil, "open", amount, 0, 0)
	})
	return account, err
}

type reservation struct {
	Model, PriceVersion, State, Reason string
	Amount, InputRate, OutputRate      int64
}

func loadReservation(tx *gorm.DB, tenant, id string, row *reservation) error {
	q := tx.Raw(`SELECT r.model, r.price_version, v.state, v.reason, v.amount, p.input_rate, p.output_rate
		FROM requests r JOIN reservations v USING (tenant_id, request_id)
		JOIN price_versions p ON (p.tenant_id, p.model, p.version) = (r.tenant_id, r.model, r.price_version)
		WHERE r.tenant_id = ? AND r.request_id = ?`, tenant, id).Scan(row)
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) Reserve(ctx context.Context, tenant, id, name, version string) error {
	if tenant == "" || id == "" || len(id) > 100 || name == "" || version == "" {
		return ErrInvalid
	}
	hold := MockHold
	if model.IsQwen(name) {
		if version != QwenVersion {
			return ErrInvalid
		}
		hold = QwenHold
	}
	return s.transaction(ctx, func(tx *gorm.DB) error {
		var account Account
		if err := lockAccount(tx, tenant, &account); err != nil {
			if errors.Is(err, ErrNotFound) {
				return ErrBudget
			}
			return err
		}
		if account.Available < hold {
			return existingRequest(tx, tenant, id, name, version, hold, ErrBudget)
		}
		if model.IsQwen(name) {
			// Existing tenants acquire this immutable price on first use.
			if err := tx.Exec("INSERT INTO price_versions (tenant_id, model, version, input_rate, output_rate) VALUES (?, ?, ?, 2, 8) ON CONFLICT DO NOTHING", tenant, name, version).Error; err != nil {
				return err
			}
			var valid bool
			if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM price_versions WHERE tenant_id=? AND model=? AND version=? AND input_rate=2 AND output_rate=8)", tenant, name, version).Scan(&valid).Error; err != nil || !valid {
				return ErrConflict
			}
		}
		// Only a newly inserted request can move funds. Classify a conflict
		// in a fresh statement after waiting for the previous writer.
		result := tx.Exec(`WITH req AS (
			INSERT INTO requests (tenant_id, request_id, model, price_version)
			VALUES (?, ?, ?, ?) ON CONFLICT (tenant_id, request_id) DO NOTHING
			RETURNING tenant_id, request_id
		), held_request AS (
			INSERT INTO reservations (tenant_id, request_id, amount, state)
			SELECT tenant_id, request_id, ?, ? FROM req
			RETURNING tenant_id, request_id, amount
		), balance AS (
			UPDATE accounts a SET available = a.available - r.amount, held = a.held + r.amount
			FROM held_request r WHERE a.tenant_id = r.tenant_id
			RETURNING a.tenant_id, r.request_id, r.amount
		)
		INSERT INTO ledger_entries (tenant_id, request_id, kind, available_delta, held_delta, spent_delta)
		SELECT tenant_id, request_id, 'reserve', -amount, amount, 0 FROM balance`,
			tenant, id, name, version, hold, Reserved)
		if result.Error == nil && result.RowsAffected == 0 {
			return existingRequest(tx, tenant, id, name, version, hold, ErrUnavailable)
		}
		if result.Error != nil || result.RowsAffected != 1 {
			return ErrUnavailable
		}
		return nil
	})
}

func existingRequest(tx *gorm.DB, tenant, id, name, version string, hold int64, missing error) error {
	var old reservation
	err := loadReservation(tx, tenant, id, &old)
	if errors.Is(err, ErrNotFound) {
		return missing
	}
	if err != nil {
		return err
	}
	if old.Model != name || old.PriceVersion != version || old.Amount != hold {
		return ErrConflict
	}
	return ErrReplay
}

func appendLedger(tx *gorm.DB, tenant string, id any, kind string, available, held, spent int64) error {
	return tx.Exec(`INSERT INTO ledger_entries (tenant_id, request_id, kind, available_delta, held_delta, spent_delta)
		VALUES (?, ?, ?, ?, ?, ?)`, tenant, id, kind, available, held, spent).Error
}

func cost(e Evidence, inputRate, outputRate int64) (int64, bool) {
	if inputRate < 0 || outputRate < 0 ||
		e.Input != 0 && inputRate > math.MaxInt64/e.Input ||
		e.Output != 0 && outputRate > math.MaxInt64/e.Output {
		return 0, false
	}
	input, output := e.Input*inputRate, e.Output*outputRate
	if output > math.MaxInt64-input {
		return 0, false
	}
	return input + output, true
}
