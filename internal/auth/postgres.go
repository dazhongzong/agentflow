package auth

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type PostgresStore struct {
	db *gorm.DB
}

func NewPostgresStore(db *gorm.DB) *PostgresStore {
	return &PostgresStore{db: db}
}

func (s *PostgresStore) KeyByDigest(ctx context.Context, digest [32]byte) (KeyPrincipal, []string, error) {
	var key struct {
		Key
		Blocked string
	}
	err := s.db.WithContext(ctx).Table("api_keys AS k").Select("k.id,k.tenant_id,k.scopes,coalesce(array_to_string(w.blocked,','),'') AS blocked").
		Joins("LEFT JOIN web_accounts w ON w.tenant_id=k.tenant_id").
		Where("NOT coalesce(w.paused,false) AND NOT coalesce(w.disabled,false)").
		Where("digest = ? AND expires_at > statement_timestamp()", digest[:]).
		Where("(status = 'active' OR (status = 'retiring' AND grace_until > statement_timestamp()))").
		Take(&key).Error
	return KeyPrincipal{Blocked: key.Blocked, KeyID: key.ID, TenantID: key.TenantID}, key.Scopes, lookupError(err, ErrUnauthenticated)
}

func (s *PostgresStore) OperatorByDigest(ctx context.Context, digest [32]byte, tenantID string) (operatorRecord, error) {
	var record operatorRecord
	err := s.db.WithContext(ctx).Table("operator_credentials AS oc").
		Select("oc.id, oc.user_id, oc.expires_at, oc.revoked_at, COALESCE(m.role, '') AS role").
		Joins("LEFT JOIN memberships AS m ON m.user_id = oc.user_id AND m.tenant_id = ?", tenantID).
		Where("oc.digest = ? AND oc.revoked_at IS NULL AND oc.expires_at > statement_timestamp()", digest[:]).
		Take(&record).Error
	return record, lookupError(err, ErrUnauthenticated)
}

func (s *PostgresStore) InTx(ctx context.Context, fn func(Tx) error) error {
	return dbError(s.db.WithContext(ctx).Transaction(func(db *gorm.DB) error {
		return fn(&postgresTx{db: db})
	}))
}

const keyMetadataColumns = "id, tenant_id, prefix, scopes, status, created_at, expires_at, grace_until, revoked_at, rotated_from"

type postgresTx struct {
	db *gorm.DB
}

func (t *postgresTx) Now() (time.Time, error) {
	var now time.Time
	err := t.db.Raw("SELECT clock_timestamp()").Scan(&now).Error
	return now.UTC(), dbError(err)
}

func (t *postgresTx) LockOperator(actor Operator) (operatorRecord, error) {
	var record operatorRecord
	err := t.db.Table("operator_credentials").Select("id", "user_id", "expires_at", "revoked_at").Clauses(clause.Locking{Strength: "SHARE"}).
		Where("id = ? AND user_id = ?", actor.credentialID, actor.UserID).Take(&record).Error
	if err != nil {
		return operatorRecord{}, lookupError(err, ErrUnauthenticated)
	}
	var membership struct{ Role string }
	err = t.db.Table("memberships").Select("role").Clauses(clause.Locking{Strength: "SHARE"}).
		Where("tenant_id = ? AND user_id = ?", actor.TenantID, actor.UserID).Take(&membership).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return operatorRecord{}, dbError(err)
	}
	record.Role = membership.Role
	return record, nil
}

func (t *postgresTx) ListKeys(tenantID, after string, limit int) ([]Key, error) {
	keys := []Key{}
	query := t.db.Table("api_keys").Select(keyMetadataColumns).Where("tenant_id = ?", tenantID)
	if after != "" {
		query = query.Where("id > ?", after)
	}
	err := query.Order("id ASC").Limit(limit).Find(&keys).Error
	return keys, dbError(err)
}

func (t *postgresTx) LockKey(tenantID, id string) (Key, error) {
	var key Key
	err := t.db.Table("api_keys").Select(keyMetadataColumns).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("tenant_id = ? AND id = ?", tenantID, id).Take(&key).Error
	return key, lookupError(err, ErrNotFound)
}

func (t *postgresTx) PredecessorUsable(tenantID, id string, now time.Time) (bool, error) {
	var usable bool
	err := t.db.Raw(`SELECT EXISTS (
		SELECT 1 FROM api_keys WHERE tenant_id = ? AND id = ? AND expires_at > ?
		AND (status = 'active' OR (status = 'retiring' AND grace_until > ?))
	)`, tenantID, id, now, now).Scan(&usable).Error
	return usable, dbError(err)
}

func (t *postgresTx) CreateKey(key Key, digest [32]byte) (Key, error) {
	row := struct {
		Key    `gorm:"embedded"`
		Digest []byte
	}{Key: key, Digest: digest[:]}
	err := t.db.Table("api_keys").Create(&row).Error
	return row.Key, dbError(err)
}

func (t *postgresTx) UpdateKeyState(key Key) error {
	return dbError(t.db.Table("api_keys").Where("tenant_id = ? AND id = ?", key.TenantID, key.ID).
		Updates(map[string]any{"status": key.Status, "grace_until": key.GraceUntil, "revoked_at": key.RevokedAt}).Error)
}

func (t *postgresTx) Audit(event auditEvent) error {
	return dbError(t.db.Table("audit_events").Create(&event).Error)
}

func (t *postgresTx) CreateTenant(slug string) (string, error) {
	var id string
	err := t.db.Raw("INSERT INTO tenants (slug) VALUES (?) RETURNING id", slug).Scan(&id).Error
	return id, dbError(err)
}

func (t *postgresTx) CreateUser(name string) (string, error) {
	var id string
	err := t.db.Raw("INSERT INTO users (name) VALUES (?) RETURNING id", name).Scan(&id).Error
	return id, dbError(err)
}

func (t *postgresTx) AddAdmin(tenantID, userID string) error {
	return dbError(t.db.Exec("INSERT INTO memberships (tenant_id, user_id, role) VALUES (?, ?, ?)",
		tenantID, userID, roleAdmin).Error)
}

func (t *postgresTx) LockUserInTenant(tenantID, userID string) error {
	// Serialize local credential changes without blocking audit foreign-key checks.
	var id string
	query := t.db.Raw(`SELECT u.id FROM users AS u JOIN memberships AS m ON m.user_id = u.id
		WHERE m.tenant_id = ? AND u.id = ? FOR NO KEY UPDATE OF u FOR SHARE OF m`, tenantID, userID).Scan(&id)
	if query.Error == nil && query.RowsAffected == 0 {
		return ErrNotFound
	}
	return dbError(query.Error)
}

func (t *postgresTx) LockCurrentCredential(userID string) (string, error) {
	var record struct{ ID string }
	err := t.db.Table("operator_credentials").Select("id").Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND revoked_at IS NULL", userID).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	return record.ID, dbError(err)
}

func (t *postgresTx) RevokeCredential(id string, now time.Time) error {
	return dbError(t.db.Exec("UPDATE operator_credentials SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL", now, id).Error)
}

func (t *postgresTx) CreateCredential(userID string, digest [32]byte, now, expiresAt time.Time) error {
	return dbError(t.db.Exec("INSERT INTO operator_credentials (user_id, digest, created_at, expires_at) VALUES (?, ?, ?, ?)",
		userID, digest[:], now, expiresAt).Error)
}

func lookupError(err, missing error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return missing
	}
	return dbError(err)
}

func dbError(err error) error {
	switch err {
	case nil, ErrInvalid, ErrUnauthenticated, ErrForbidden, ErrNotFound, ErrConflict, ErrUnavailable, ErrEntropy:
		return err
	}
	var postgres *pgconn.PgError
	if errors.As(err, &postgres) && postgres.Code == "23505" {
		return ErrConflict
	}
	return ErrUnavailable
}

// CheckAdmin retains the credential and membership locks until the caller's
// transaction ends, including while a platform policy is written and audited.
func (s *PostgresStore) CheckAdmin(ctx context.Context, actor Operator) error {
	_, _, err := lockAdmin(&postgresTx{db: s.db.WithContext(ctx)}, actor)
	return err
}
