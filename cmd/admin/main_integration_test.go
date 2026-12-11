//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/billing"
	"github.com/dazhongzong/agentflow/internal/config"
	"github.com/dazhongzong/agentflow/internal/platform/db"
)

func TestOperatorCLI(t *testing.T) {
	project, file := os.Getenv("AF_TEST_COMPOSE_PROJECT"), os.Getenv("AF_TEST_COMPOSE_FILE")
	if !strings.HasPrefix(project, "agentflow-af01c-") || file == "" {
		t.Fatal("use make test-db to provision an isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cfg, err := config.LoadDatabase()
	if err != nil {
		t.Fatal(err)
	}
	port, err := exec.CommandContext(ctx, "docker", "compose", "--env-file", "/dev/null", "-f", file, "-p", project, "port", "postgres", "5432").Output()
	addr := strings.TrimSpace(string(port))
	if err != nil || !strings.HasPrefix(addr, "127.0.0.1:") ||
		!strings.HasSuffix(strings.SplitN(cfg.URL, "?", 2)[0], "@"+addr+"/agentflow") {
		t.Fatal("database configuration does not target the isolated PostgreSQL")
	}
	database, err := db.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(database.SQL)
	service := auth.NewService(auth.NewPostgresStore(database.GORM))

	var out bytes.Buffer
	bootstrap := []string{"bootstrap", "--tenant", "cli-tenant", "--user", "cli-operator"}
	if err := run(ctx, bootstrap, &out); err != nil {
		t.Fatal(err)
	}
	var original auth.IssuedOperator
	if err := json.Unmarshal(out.Bytes(), &original); err != nil || !strings.HasPrefix(original.Credential, "af_op_") {
		t.Fatal("bootstrap did not issue an operator credential")
	}
	if _, err := service.AuthenticateOperator(ctx, original.Credential, original.TenantID); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run(ctx, bootstrap, &out); !errors.Is(err, auth.ErrConflict) || out.Len() != 0 {
		t.Fatal("duplicate bootstrap should fail without output")
	}
	ids := []string{"--tenant-id", original.TenantID, "--user-id", original.UserID}
	if err := run(ctx, append([]string{"reissue-operator"}, ids...), &out); err != nil {
		t.Fatal(err)
	}
	var replacement auth.IssuedOperator
	if err := json.Unmarshal(out.Bytes(), &replacement); err != nil || replacement.Credential == original.Credential {
		t.Fatal("reissue did not return a new credential")
	}
	if _, err := service.AuthenticateOperator(ctx, original.Credential, original.TenantID); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatal("original credential remained usable after CLI reissue")
	}
	out.Reset()
	if err := run(ctx, append([]string{"revoke-operator"}, ids...), &out); err != nil || out.Len() != 0 {
		t.Fatal("revoke should succeed without credential output")
	}
	if _, err := service.AuthenticateOperator(ctx, replacement.Credential, replacement.TenantID); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatal("replacement credential remained usable after CLI revoke")
	}
}

func TestBillingCLI(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg, err := config.LoadDatabase()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(os.Getenv("AF_TEST_COMPOSE_PROJECT"), "agentflow-af01c-") ||
		os.Getenv("AF_POSTGRES_PORT") == "" ||
		!strings.HasSuffix(strings.SplitN(cfg.URL, "?", 2)[0], "@127.0.0.1:"+os.Getenv("AF_POSTGRES_PORT")+"/agentflow") {
		t.Fatal("use make test-db to provision isolated billing dependencies")
	}
	database, err := db.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(database.SQL)
	var tenant string
	if err := database.SQL.QueryRowContext(ctx, "INSERT INTO tenants(slug) VALUES($1) RETURNING id", strings.ToLower(rand.Text())).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	command := func(name string, args ...string) error {
		out.Reset()
		return run(ctx, append([]string{name, "--tenant-id", tenant}, args...), &out)
	}
	for range 2 {
		if err := command("open-account", "--amount", "128"); err != nil {
			t.Fatal(err)
		}
	}
	store := billing.New(database.GORM)
	if err := store.Reserve(ctx, tenant, "cli-recovery", billing.MockModel, billing.MockPriceVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := database.SQL.ExecContext(ctx, "UPDATE requests SET created_at=statement_timestamp()-interval '181 seconds' WHERE tenant_id=$1", tenant); err != nil {
		t.Fatal(err)
	}
	if err := command("recover-billing", "--request-id", "cli-recovery"); err != nil {
		t.Fatal(err)
	}
	if err := command("pending-billing"); err != nil || !strings.Contains(out.String(), "cli-recovery") {
		t.Fatalf("missing pending record: %s (%v)", out.String(), err)
	}
	if err := command("release-billing", "--request-id", "cli-recovery"); !errors.Is(err, billing.ErrInvalid) {
		t.Fatalf("release without evidence: %v", err)
	}
	for range 2 {
		if err := command("release-billing", "--request-id", "cli-recovery", "--evidence-ref", "trace:verified-no-dispatch"); err != nil {
			t.Fatal(err)
		}
	}
	if err := command("pending-billing"); err != nil || strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("unexpected pending records: %s (%v)", out.String(), err)
	}
}
