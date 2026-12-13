package quota

import (
	"context"
	_ "embed"
	"errors"

	"github.com/redis/go-redis/v9"
)

const (
	MockEstimate = 8
	UnknownUsage = -1
	MaxInflight  = 64
	MaxTokens    = 1_000_000_000
)

var (
	ErrExceeded    = errors.New("tenant quota exceeded")
	ErrDuplicate   = errors.New("request quota already reserved or settled")
	ErrUnavailable = errors.New("tenant quota unavailable")
)

//go:embed admit.lua
var admitLua string

//go:embed settle.lua
var settleLua string

var admitScript = redis.NewScript(admitLua)
var settleScript = redis.NewScript(settleLua)

type Limits struct {
	RPM, TPM, Inflight int
}

type Limiter struct {
	client redis.Scripter
	limits Limits
}

func New(client redis.Scripter, limits Limits) (*Limiter, error) {
	if limits.RPM < 1 || limits.RPM > MaxTokens || limits.TPM < 1 || limits.TPM > MaxTokens ||
		limits.Inflight < 1 || limits.Inflight > MaxInflight {
		return nil, errors.New("invalid tenant quota limits")
	}
	return &Limiter{client: client, limits: limits}, nil
}

func keys(tenant string) []string {
	prefix := "af:quota:{" + tenant + "}:"
	return []string{prefix + "windows", prefix + "requests", prefix + "inflight"}
}

// Reserve grants execution at most once per server-generated request ID.
func (l *Limiter) Reserve(ctx context.Context, tenant, id string) error {
	return l.ReserveTokens(ctx, tenant, id, MockEstimate)
}
func (l *Limiter) ReserveTokens(ctx context.Context, tenant, id string, estimate int) error {
	if estimate < 1 || estimate > MaxTokens {
		return ErrUnavailable
	}
	result, err := admitScript.Run(ctx, l.client, keys(tenant), id, l.limits.RPM, l.limits.TPM, l.limits.Inflight, estimate).Int()
	if err != nil {
		return ErrUnavailable
	}
	switch result {
	case 1:
		return nil
	case 0:
		return ErrExceeded
	case -2:
		return ErrDuplicate
	default:
		return ErrUnavailable
	}
}

// Settle releases the lease and reconciles TPM in the original window.
// UnknownUsage retains the estimate. Zero refunds it when execution is ruled out.
func (l *Limiter) Settle(ctx context.Context, tenant, id string, actual int) error {
	if actual < UnknownUsage || actual > MaxTokens {
		return errors.New("invalid quota settlement")
	}
	if err := settleScript.Run(ctx, l.client, keys(tenant), id, actual).Err(); err != nil {
		return ErrUnavailable
	}
	return nil
}
