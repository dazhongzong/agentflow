//go:build integration

package auth_test

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/httpapi"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestManagementBodyDeadlineOnRealHTTP(t *testing.T) {
	f := newFixture(t)
	operator, _ := f.bootstrap(t, "body-deadline")
	gin.SetMode(gin.ReleaseMode)
	router := httpapi.NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), &atomic.Bool{})
	httpapi.RegisterAuthRoutes(router, f.svc)
	server := httptest.NewServer(router)
	defer server.Close()
	path := "/api/v1/keys?tenant_id=" + operator.TenantID
	payload := `{"scopes":["models:read"]}`

	for _, tc := range []struct {
		name string
		wire string
	}{
		{"partial JSON", "Content-Length: 32\r\n\r\n{"},
		{"missing end of chunked body", fmt.Sprintf("Transfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\n", len(payload), payload)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr := strings.TrimPrefix(server.URL, "http://")
			conn, err := net.DialTimeout("tcp", addr, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(7 * time.Second)); err != nil {
				t.Fatal(err)
			}

			if _, err := fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\n%s",
				path, addr, operator.Credential, tc.wire); err != nil {
				t.Fatal(err)
			}
			response, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatalf("server did not return an HTTP timeout: %v", err)
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusRequestTimeout || !response.Close {
				t.Fatalf("response status=%d close=%t, want 408 and connection close", response.StatusCode, response.Close)
			}
			if _, err := io.Copy(io.Discard, response.Body); err != nil {
				t.Fatalf("could not read timeout response: %v", err)
			}
		})
	}

	client := server.Client()
	client.Timeout = 7 * time.Second
	request, err := http.NewRequest(http.MethodPost, server.URL+path, strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+operator.Credential)
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated || response.Close || response.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("normal request status=%d close=%t", response.StatusCode, response.Close)
	}
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresCredentialConstraints(t *testing.T) {
	f := newFixture(t)
	tenant, actor := f.bootstrap(t, "constraints-a")
	other, _ := f.bootstrap(t, "constraints-b")
	predecessor := f.issue(t, actor)

	const insertKey = `INSERT INTO api_keys
		(tenant_id, prefix, digest, scopes, status, created_at, expires_at, rotated_from)
		VALUES ($1, 'af_key_', $2, $3::jsonb, 'active',
			statement_timestamp(), statement_timestamp() + interval '1 hour', $4)`
	const validScope = `["models:read"]`

	f.exec(t, insertKey, tenant.TenantID, bytes.Repeat([]byte{1}, 32), validScope, predecessor.Metadata.ID)
	for _, tc := range []struct {
		name       string
		query      string
		args       []any
		sqlState   string
		constraint string
	}{
		{"cross-tenant predecessor", insertKey, []any{other.TenantID, bytes.Repeat([]byte{2}, 32), validScope, predecessor.Metadata.ID},
			"23503", "api_keys_tenant_id_rotated_from_fkey"},
		{"duplicate successor", insertKey, []any{tenant.TenantID, bytes.Repeat([]byte{3}, 32), validScope, predecessor.Metadata.ID},
			"23505", "api_keys_tenant_id_rotated_from_key"},
		{"short key digest", insertKey, []any{tenant.TenantID, bytes.Repeat([]byte{4}, 31), validScope, nil},
			"23514", "api_keys_digest_check"},
		{"short operator digest", "UPDATE operator_credentials SET digest = $1 WHERE user_id = $2",
			[]any{bytes.Repeat([]byte{5}, 31), tenant.UserID}, "23514", "operator_credentials_digest_check"},
		{"invalid role", "UPDATE memberships SET role = $1 WHERE tenant_id = $2 AND user_id = $3",
			[]any{"owner", tenant.TenantID, tenant.UserID}, "23514", "memberships_role_check"},
		{"invalid scope", insertKey, []any{tenant.TenantID, bytes.Repeat([]byte{6}, 32), `["keys:write"]`, nil},
			"23514", "api_keys_scopes_check"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.db.SQL.ExecContext(f.ctx, tc.query, tc.args...)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) {
				t.Fatalf("expected PostgreSQL constraint error, got %v", err)
			}
			if pgErr.Code != tc.sqlState || pgErr.ConstraintName != tc.constraint {
				t.Fatalf("SQLSTATE=%s constraint=%s, want %s %s", pgErr.Code, pgErr.ConstraintName, tc.sqlState, tc.constraint)
			}
		})
	}

	if _, err := f.svc.AuthenticateKey(f.ctx, predecessor.Secret, auth.ScopeModelsRead); err != nil {
		t.Fatal("constraint rejection affected the original key")
	}
}
