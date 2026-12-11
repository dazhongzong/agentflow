package main

import (
	"context"
	"flag"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/billing"
)

type billingCommand func(context.Context, *billing.Store) (any, error)

func parseBilling(command string, flags *flag.FlagSet) billingCommand {
	tenant := flags.String("tenant-id", "", "tenant UUID")
	var execute billingCommand
	switch command {
	case "open-account":
		amount := flags.Int64("amount", -1, "initial simulated budget")
		execute = func(ctx context.Context, store *billing.Store) (any, error) {
			return store.OpenAccount(ctx, *tenant, *amount)
		}
	case "pending-billing":
		after := flags.String("after", "", "exclusive request cursor")
		limit := flags.Int("limit", 25, "page size, at most 100")
		execute = func(ctx context.Context, store *billing.Store) (any, error) {
			return store.ListPending(ctx, *tenant, *after, *limit)
		}
	case "recover-billing":
		id := flags.String("request-id", "", "gateway request ID")
		execute = func(ctx context.Context, store *billing.Store) (any, error) {
			return nil, store.Recover(ctx, *tenant, *id)
		}
	case "settle-billing":
		id := flags.String("request-id", "", "gateway request ID")
		input := flags.Int64("input-tokens", -1, "verified input tokens")
		output := flags.Int64("output-tokens", -1, "verified output tokens")
		ref := flags.String("evidence-ref", "", "reference to trusted usage evidence")
		execute = func(ctx context.Context, store *billing.Store) (any, error) {
			return nil, store.Reconcile(ctx, *tenant, *id, billing.Evidence{
				Kind: billing.Known, Input: *input, Output: *output, Ref: *ref,
			})
		}
	case "release-billing":
		id := flags.String("request-id", "", "gateway request ID")
		ref := flags.String("evidence-ref", "", "reference to verified non-execution evidence")
		execute = func(ctx context.Context, store *billing.Store) (any, error) {
			return nil, store.Reconcile(ctx, *tenant, *id, billing.Evidence{Kind: billing.NotExecuted, Ref: *ref})
		}
	default:
		return nil
	}
	return func(ctx context.Context, store *billing.Store) (any, error) {
		if !auth.ValidID(*tenant) {
			return nil, billing.ErrInvalid
		}
		return execute(ctx, store)
	}
}
