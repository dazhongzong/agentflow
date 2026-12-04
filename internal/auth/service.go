package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

type Service struct {
	store Store
}

func NewService(store Store) *Service {
	return &Service{store: store}
}

func ValidID(s string) bool {
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return false
	}
	var id pgtype.UUID
	return id.Scan(s) == nil && id.Valid
}

func newSecret(prefix string) (string, [32]byte, error) {
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", [32]byte{}, ErrEntropy
	}
	secret := prefix + base64.RawURLEncoding.EncodeToString(entropy[:])
	return secret, sha256.Sum256([]byte(secret)), nil
}

func credentialDigest(secret, prefix string) ([32]byte, error) {
	body, ok := strings.CutPrefix(secret, prefix)
	if !ok || len(body) != base64.RawURLEncoding.EncodedLen(32) {
		return [32]byte{}, ErrUnauthenticated
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(body)
	if err != nil || len(decoded) != 32 {
		return [32]byte{}, ErrUnauthenticated
	}
	return sha256.Sum256([]byte(secret)), nil
}

func (s *Service) AuthenticateKey(ctx context.Context, secret, scope string) (KeyPrincipal, error) {
	digest, err := credentialDigest(secret, keyPrefix)
	if err != nil {
		return KeyPrincipal{}, err
	}
	key, scopes, err := s.store.KeyByDigest(ctx, digest)
	if err != nil {
		return KeyPrincipal{}, err
	}
	if !slices.Contains(scopes, scope) {
		return KeyPrincipal{}, ErrForbidden
	}
	return key, nil
}

func (s *Service) AuthenticateOperator(ctx context.Context, secret, tenantID string) (Operator, error) {
	digest, err := credentialDigest(secret, operatorPrefix)
	if err != nil {
		return Operator{}, err
	}
	if !ValidID(tenantID) {
		return Operator{}, ErrInvalid
	}
	record, err := s.store.OperatorByDigest(ctx, digest, tenantID)
	if err != nil {
		return Operator{}, err
	}
	if record.Role == "" {
		return Operator{}, ErrNotFound
	}
	if record.Role != roleAdmin {
		return Operator{}, ErrForbidden
	}
	return Operator{UserID: record.UserID, TenantID: tenantID, credentialID: record.ID}, nil
}

func canonicalScopes(scopes []string) ([]string, error) {
	if len(scopes) == 0 || len(scopes) > 2 {
		return nil, ErrInvalid
	}
	result := slices.Clone(scopes)
	slices.Sort(result)
	for i, scope := range result {
		if (scope != ScopeModelsRead && scope != ScopeChat) || (i > 0 && result[i-1] == scope) {
			return nil, ErrInvalid
		}
	}
	return result, nil
}

func validOperator(record operatorRecord, now time.Time) error {
	if record.RevokedAt != nil || !now.Before(record.ExpiresAt) {
		return ErrUnauthenticated
	}
	if record.Role == "" {
		return ErrNotFound
	}
	if record.Role != roleAdmin {
		return ErrForbidden
	}
	return nil
}

func lockAdmin(tx Tx, actor Operator) (operatorRecord, time.Time, error) {
	if !ValidID(actor.credentialID) || !ValidID(actor.UserID) || !ValidID(actor.TenantID) {
		return operatorRecord{}, time.Time{}, ErrUnauthenticated
	}
	record, err := tx.LockOperator(actor)
	if err != nil {
		return operatorRecord{}, time.Time{}, err
	}
	now, err := tx.Now()
	if err != nil {
		return operatorRecord{}, time.Time{}, err
	}
	return record, now, validOperator(record, now)
}

func (s *Service) ListKeys(ctx context.Context, actor Operator, after string, limit int) ([]Key, error) {
	if (after != "" && !ValidID(after)) || limit < 1 || limit > 100 {
		return nil, ErrInvalid
	}
	var keys []Key
	err := s.store.InTx(ctx, func(tx Tx) error {
		if _, _, err := lockAdmin(tx, actor); err != nil {
			return err
		}
		var err error
		keys, err = tx.ListKeys(actor.TenantID, after, limit)
		return err
	})
	return keys, err
}

func (s *Service) Issue(ctx context.Context, actor Operator, scopes []string, ttl time.Duration, requestID string) (IssuedKey, error) {
	scopes, err := canonicalScopes(scopes)
	if err != nil || ttl <= 0 || ttl > MaxKeyTTL {
		return IssuedKey{}, ErrInvalid
	}
	secret, digest, err := newSecret(keyPrefix)
	if err != nil {
		return IssuedKey{}, err
	}
	var key Key
	err = s.store.InTx(ctx, func(tx Tx) error {
		_, now, err := lockAdmin(tx, actor)
		if err != nil {
			return err
		}
		key, err = tx.CreateKey(Key{
			TenantID: actor.TenantID, Prefix: keyPrefix, Scopes: scopes, Status: stateActive,
			CreatedAt: now, ExpiresAt: now.Add(ttl),
		}, digest)
		if err != nil {
			return err
		}
		return auditKey(tx, actor, requestID, "key.issue", key.ID, nil, now)
	})
	if err != nil {
		return IssuedKey{}, err
	}
	return IssuedKey{Metadata: key, Secret: secret}, nil
}

func (s *Service) Rotate(ctx context.Context, actor Operator, keyID string, grace time.Duration, requestID string) (IssuedKey, error) {
	if !ValidID(keyID) || grace < 0 || grace > MaxGrace {
		return IssuedKey{}, ErrInvalid
	}
	secret, digest, err := newSecret(keyPrefix)
	if err != nil {
		return IssuedKey{}, err
	}
	var successor Key
	err = s.store.InTx(ctx, func(tx Tx) error {
		old, now, err := lockManagedKey(tx, actor, keyID)
		if err != nil {
			return err
		}
		if old.Status != stateActive || !now.Before(old.ExpiresAt) {
			return ErrConflict
		}
		if old.RotatedFrom != nil {
			usable, err := tx.PredecessorUsable(old.TenantID, *old.RotatedFrom, now)
			if err != nil {
				return err
			}
			if usable {
				return ErrConflict
			}
		}

		successor, err = tx.CreateKey(Key{
			TenantID: old.TenantID, Prefix: keyPrefix, Scopes: old.Scopes, Status: stateActive,
			CreatedAt: now, ExpiresAt: old.ExpiresAt, RotatedFrom: &old.ID,
		}, digest)
		if err != nil {
			return err
		}
		if grace == 0 {
			markRevoked(&old, now)
		} else {
			until := now.Add(grace)
			if old.ExpiresAt.Before(until) {
				until = old.ExpiresAt
			}
			old.Status, old.GraceUntil = stateRetiring, &until
		}
		if err := tx.UpdateKeyState(old); err != nil {
			return err
		}
		return auditKey(tx, actor, requestID, "key.rotate", old.ID, &successor.ID, now)
	})
	if err != nil {
		return IssuedKey{}, err
	}
	return IssuedKey{Metadata: successor, Secret: secret}, nil
}

func (s *Service) Revoke(ctx context.Context, actor Operator, keyID, requestID string) error {
	if !ValidID(keyID) {
		return ErrInvalid
	}
	return s.store.InTx(ctx, func(tx Tx) error {
		key, now, err := lockManagedKey(tx, actor, keyID)
		if err != nil {
			return err
		}
		if key.Status == stateRevoked {
			return nil
		}
		markRevoked(&key, now)
		if err := tx.UpdateKeyState(key); err != nil {
			return err
		}
		return auditKey(tx, actor, requestID, "key.revoke", key.ID, nil, now)
	})
}

func lockManagedKey(tx Tx, actor Operator, id string) (Key, time.Time, error) {
	record, _, err := lockAdmin(tx, actor)
	if err != nil {
		return Key{}, time.Time{}, err
	}
	key, err := tx.LockKey(actor.TenantID, id)
	if err != nil {
		return Key{}, time.Time{}, err
	}
	now, err := tx.Now()
	if err != nil {
		return Key{}, time.Time{}, err
	}
	return key, now, validOperator(record, now)
}

func markRevoked(key *Key, now time.Time) {
	key.Status, key.GraceUntil, key.RevokedAt = stateRevoked, nil, &now
}

func auditKey(tx Tx, actor Operator, requestID, action, targetID string, relatedID *string, now time.Time) error {
	return tx.Audit(auditEvent{
		TenantID: actor.TenantID, ActorUserID: &actor.UserID, Source: "operator", RequestID: &requestID,
		Action: action, TargetID: targetID, RelatedID: relatedID, CreatedAt: now,
	})
}
