package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/billing"
	"github.com/dazhongzong/agentflow/internal/config"
	"github.com/dazhongzong/agentflow/internal/platform/db"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, output io.Writer) (err error) {
	if len(args) == 0 {
		return usage()
	}
	flags := flag.NewFlagSet("agentflow-admin", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var execute func(context.Context, *auth.Service) (any, error)
	var executeBilling billingCommand
	switch args[0] {
	case "bootstrap":
		slug := flags.String("tenant", "", "new tenant slug")
		name := flags.String("user", "", "new operator name")
		ttl := flags.Duration("ttl", auth.DefaultOperatorTTL, "operator credential duration")
		execute = func(ctx context.Context, service *auth.Service) (any, error) {
			return service.Bootstrap(ctx, *slug, *name, *ttl)
		}
	case "reissue-operator":
		tenant := flags.String("tenant-id", "", "tenant UUID")
		user := flags.String("user-id", "", "operator UUID")
		ttl := flags.Duration("ttl", auth.DefaultOperatorTTL, "operator credential duration")
		execute = func(ctx context.Context, service *auth.Service) (any, error) {
			return service.ReissueOperator(ctx, *tenant, *user, *ttl)
		}
	case "revoke-operator":
		tenant := flags.String("tenant-id", "", "tenant UUID")
		user := flags.String("user-id", "", "operator UUID")
		execute = func(ctx context.Context, service *auth.Service) (any, error) {
			return nil, service.RevokeOperator(ctx, *tenant, *user)
		}
	default:
		executeBilling = parseBilling(args[0], flags)
		if executeBilling == nil {
			return usage()
		}
	}
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return usage()
	}

	cfg, err := config.LoadDatabase()
	if err != nil {
		return err
	}
	database, err := db.Open(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close(database.SQL)) }()
	call, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if executeBilling != nil {
		result, err := executeBilling(call, billing.New(database.GORM))
		if err != nil || result == nil {
			return err
		}
		return json.NewEncoder(output).Encode(result)
	}
	result, err := execute(call, auth.NewService(auth.NewPostgresStore(database.GORM)))
	if err != nil || result == nil {
		return err
	}
	if err := json.NewEncoder(output).Encode(result); err != nil {
		return errors.New("write issued credential failed; revoke or reissue using the operator IDs")
	}
	return nil
}

func usage() error {
	return errors.New("usage: agentflow-admin bootstrap --tenant SLUG --user NAME [--ttl DURATION] | reissue-operator --tenant-id UUID --user-id UUID [--ttl DURATION] | revoke-operator --tenant-id UUID --user-id UUID | open-account | pending-billing | recover-billing | settle-billing | release-billing (see AF-07 task card)")
}
