//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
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
