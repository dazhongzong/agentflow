package auth

import (
	"context"
	"errors"
	"strings"
	"time"
)

const (
	ScopeModelsRead = "models:read"
	ScopeChat       = "chat:completions"

	keyPrefix      = "af_key_"
	operatorPrefix = "af_op_"
	stateActive    = "active"
	stateRetiring  = "retiring"
	stateRevoked   = "revoked"
	roleAdmin      = "admin"

	DefaultOperatorTTL = 24 * time.Hour
	MaxOperatorTTL     = 7 * 24 * time.Hour
	DefaultKeyTTL      = 30 * 24 * time.Hour
	MaxKeyTTL          = 90 * 24 * time.Hour
	MaxGrace           = 5 * time.Minute
)

var (
	ErrInvalid         = errors.New("invalid input")
	ErrUnauthenticated = errors.New("invalid or expired credential")
	ErrForbidden       = errors.New("permission denied")
	ErrNotFound        = errors.New("resource not found")
	ErrConflict        = errors.New("operation conflicts with current state")
	ErrUnavailable     = errors.New("authentication store unavailable")
	ErrEntropy         = errors.New("credential generation failed")
)

// Key carries only public metadata. Digests are private to the store.
type Key struct {
	ID          string     `json:"id" gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
	TenantID    string     `json:"tenant_id"`
	Prefix      string     `json:"prefix"`
	Scopes      []string   `json:"scopes" gorm:"type:jsonb;serializer:json"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at" gorm:"autoCreateTime:false"`
	ExpiresAt   time.Time  `json:"expires_at"`
	GraceUntil  *time.Time `json:"grace_until,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	RotatedFrom *string    `json:"rotated_from,omitempty"`
}

type IssuedKey struct {
	Metadata Key    `json:"metadata"`
	Secret   string `json:"key"`
}

type KeyPrincipal struct {
	Blocked  string
	KeyID    string
	TenantID string
}

type Operator struct {
	UserID       string
	TenantID     string
	credentialID string
}

type IssuedOperator struct {
	TenantID   string    `json:"tenant_id"`
	UserID     string    `json:"user_id"`
	ExpiresAt  time.Time `json:"expires_at"`
	Credential string    `json:"credential"`
}

type operatorRecord struct {
	ID        string
	UserID    string
	Role      string
	ExpiresAt time.Time
	RevokedAt *time.Time
}

type auditEvent struct {
	TenantID    string
	ActorUserID *string
	Source      string
	Action      string
	TargetID    string
	RelatedID   *string
	RequestID   *string
	CreatedAt   time.Time `gorm:"autoCreateTime:false"`
}

// Store is the auth service's persistence contract. It owns neither HTTP nor CLI state.
type Store interface {
	KeyByDigest(context.Context, [32]byte) (KeyPrincipal, []string, error)
	OperatorByDigest(context.Context, [32]byte, string) (operatorRecord, error)
	InTx(context.Context, func(Tx) error) error
}

// Tx supplies tenant-scoped operations within one use-case transaction.
type Tx interface {
	Now() (time.Time, error)
	LockOperator(Operator) (operatorRecord, error)
	ListKeys(tenantID, after string, limit int) ([]Key, error)
	LockKey(tenantID, id string) (Key, error)
	PredecessorUsable(tenantID, id string, now time.Time) (bool, error)
	CreateKey(Key, [32]byte) (Key, error)
	UpdateKeyState(Key) error
	Audit(auditEvent) error
	CreateTenant(slug string) (string, error)
	CreateUser(name string) (string, error)
	AddAdmin(tenantID, userID string) error
	LockUserInTenant(tenantID, userID string) error
	LockCurrentCredential(userID string) (string, error)
	RevokeCredential(id string, now time.Time) error
	CreateCredential(userID string, digest [32]byte, now, expiresAt time.Time) error
}

// Blocks checks the deployment's additional restrictions on a Web tenant.
func (k KeyPrincipal) Blocks(id string) bool {
	return strings.Contains(","+k.Blocked+",", ","+id+",")
}
