package auth

import (
	"context"
	"regexp"
	"time"
)

var (
	tenantSlug   = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,62}$")
	operatorName = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.@-]{0,63}$")
)

func (s *Service) Bootstrap(ctx context.Context, slug, userName string, ttl time.Duration) (IssuedOperator, error) {
	if !tenantSlug.MatchString(slug) || !operatorName.MatchString(userName) || !validOperatorTTL(ttl) {
		return IssuedOperator{}, ErrInvalid
	}
	secret, digest, err := newSecret(operatorPrefix)
	if err != nil {
		return IssuedOperator{}, err
	}
	var issued IssuedOperator
	err = s.store.InTx(ctx, func(tx Tx) error {
		tenantID, err := tx.CreateTenant(slug)
		if err != nil {
			return err
		}
		userID, err := tx.CreateUser(userName)
		if err != nil {
			return err
		}
		if err := tx.AddAdmin(tenantID, userID); err != nil {
			return err
		}
		now, err := tx.Now()
		if err != nil {
			return err
		}
		issued, err = issueOperator(tx, tenantID, userID, secret, digest, now, ttl)
		if err != nil {
			return err
		}
		return auditOperator(tx, tenantID, userID, "operator.bootstrap", now)
	})
	if err != nil {
		return IssuedOperator{}, err
	}
	return issued, nil
}

func (s *Service) ReissueOperator(ctx context.Context, tenantID, userID string, ttl time.Duration) (IssuedOperator, error) {
	if !ValidID(tenantID) || !ValidID(userID) || !validOperatorTTL(ttl) {
		return IssuedOperator{}, ErrInvalid
	}
	secret, digest, err := newSecret(operatorPrefix)
	if err != nil {
		return IssuedOperator{}, err
	}
	var issued IssuedOperator
	err = s.store.InTx(ctx, func(tx Tx) error {
		now, _, err := revokeCurrentOperator(tx, tenantID, userID)
		if err != nil {
			return err
		}
		issued, err = issueOperator(tx, tenantID, userID, secret, digest, now, ttl)
		if err != nil {
			return err
		}
		return auditOperator(tx, tenantID, userID, "operator.reissue", now)
	})
	if err != nil {
		return IssuedOperator{}, err
	}
	return issued, nil
}

func (s *Service) RevokeOperator(ctx context.Context, tenantID, userID string) error {
	if !ValidID(tenantID) || !ValidID(userID) {
		return ErrInvalid
	}
	return s.store.InTx(ctx, func(tx Tx) error {
		now, changed, err := revokeCurrentOperator(tx, tenantID, userID)
		if err != nil || !changed {
			return err
		}
		return auditOperator(tx, tenantID, userID, "operator.revoke", now)
	})
}

func revokeCurrentOperator(tx Tx, tenantID, userID string) (time.Time, bool, error) {
	if err := tx.LockUserInTenant(tenantID, userID); err != nil {
		return time.Time{}, false, err
	}
	id, err := tx.LockCurrentCredential(userID)
	if err != nil {
		return time.Time{}, false, err
	}
	now, err := tx.Now()
	if err != nil || id == "" {
		return now, false, err
	}
	return now, true, tx.RevokeCredential(id, now)
}

func issueOperator(tx Tx, tenantID, userID, secret string, digest [32]byte, now time.Time, ttl time.Duration) (IssuedOperator, error) {
	expiresAt := now.Add(ttl)
	if err := tx.CreateCredential(userID, digest, now, expiresAt); err != nil {
		return IssuedOperator{}, err
	}
	return IssuedOperator{TenantID: tenantID, UserID: userID, ExpiresAt: expiresAt, Credential: secret}, nil
}

func validOperatorTTL(ttl time.Duration) bool {
	return ttl >= time.Second && ttl <= MaxOperatorTTL
}

func auditOperator(tx Tx, tenantID, userID, action string, now time.Time) error {
	return tx.Audit(auditEvent{
		TenantID: tenantID, Source: "local_cli", Action: action, TargetID: userID, CreatedAt: now,
	})
}

// Logout only revokes the presented credential. A concurrent login may
// already have installed a newer credential for this user.
func (s *Service) Logout(ctx context.Context, actor Operator) error {
	return s.store.InTx(ctx, func(tx Tx) error {
		if err := tx.LockUserInTenant(actor.TenantID, actor.UserID); err != nil {
			return err
		}
		_, now, err := lockAdmin(tx, actor)
		if err != nil {
			return err
		}
		if err := tx.RevokeCredential(actor.credentialID, now); err != nil {
			return err
		}
		return auditOperator(tx, actor.TenantID, actor.UserID, "operator.revoke", now)
	})
}
