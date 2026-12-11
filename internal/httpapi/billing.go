package httpapi

import (
	"context"
	"log/slog"
	"time"

	"github.com/dazhongzong/agentflow/internal/billing"
)

type budgetStore interface {
	Reserve(context.Context, string, string, string, string) error
	Finish(context.Context, string, string, billing.Evidence) error
}

type requestAccounting struct {
	request    context.Context
	budget     budgetStore
	tenant, id string
	evidence   billing.Evidence
	attempted  bool
}

func (a *requestAccounting) persist() error {
	if a.budget == nil || a.attempted {
		return nil
	}
	a.attempted = true
	ctx, cancel := context.WithTimeout(context.WithoutCancel(a.request), time.Second)
	defer cancel()
	if err := a.budget.Finish(ctx, a.tenant, a.id, a.evidence); err != nil {
		slog.WarnContext(ctx, "billing settlement failed", "request_id", a.id)
		return billing.ErrUnavailable
	}
	return nil
}

func (a *requestAccounting) cleanup() { _ = a.persist() }
