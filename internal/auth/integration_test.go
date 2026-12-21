//go:build integration

package auth_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/config"
	"github.com/dazhongzong/agentflow/internal/gateway"
	"github.com/dazhongzong/agentflow/internal/httpapi"
	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/dazhongzong/agentflow/internal/platform/db"
	"github.com/gin-gonic/gin"
)

type fixture struct {
	ctx context.Context
	db  *db.Database
	svc *auth.Service
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	project, file := os.Getenv("AF_TEST_COMPOSE_PROJECT"), os.Getenv("AF_TEST_COMPOSE_FILE")
	if !strings.HasPrefix(project, "agentflow-af01c-") || file == "" {
		t.Fatal("use make test-db to provision an isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	port, err := exec.CommandContext(ctx, "docker", "compose", "--env-file", "/dev/null", "-f", file, "-p", project, "port", "postgres", "5432").Output()
	addr := strings.TrimSpace(string(port))
	if err != nil || !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatal("cannot resolve isolated PostgreSQL")
	}
	cfg, err := config.LoadDatabase()
	if err != nil || !strings.HasSuffix(strings.SplitN(cfg.URL, "?", 2)[0], "@"+addr+"/agentflow") {
		t.Fatal("database configuration does not target the isolated PostgreSQL")
	}
	database, err := db.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(database.SQL) })
	return fixture{ctx: ctx, db: database, svc: auth.NewService(auth.NewPostgresStore(database.GORM))}
}

func (f fixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.db.SQL.ExecContext(f.ctx, query, args...); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) bootstrap(t *testing.T, name string) (auth.IssuedOperator, auth.Operator) {
	t.Helper()
	issued, err := f.svc.Bootstrap(f.ctx, name, name, auth.DefaultOperatorTTL)
	if err != nil {
		t.Fatal(err)
	}
	if !auth.ValidID(issued.UserID) || !auth.ValidID(issued.TenantID) || !strings.HasPrefix(issued.Credential, "af_op_") {
		t.Fatal("invalid bootstrap result")
	}
	actor, err := f.svc.AuthenticateOperator(f.ctx, issued.Credential, issued.TenantID)
	if err != nil {
		t.Fatal(err)
	}
	return issued, actor
}

func (f fixture) issue(t *testing.T, actor auth.Operator) auth.IssuedKey {
	t.Helper()
	issued, err := f.svc.Issue(f.ctx, actor, []string{auth.ScopeModelsRead}, auth.DefaultKeyTTL, "test-issue")
	if err != nil {
		t.Fatal(err)
	}
	return issued
}

func requireError(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("error=%v, want %v", got, want)
	}
}

type deadlineRecorder struct{ *httptest.ResponseRecorder }

func (deadlineRecorder) SetReadDeadline(time.Time) error { return nil }

func request(t *testing.T, router http.Handler, method, path, token, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(deadlineRecorder{w}, r)
	if w.Code != want {
		t.Fatalf("%s response status=%d, want %d", method, w.Code, want)
	}
	return w
}

func TestManagementHTTPAndCredentialIsolation(t *testing.T) {
	f := newFixture(t)
	a, actorA := f.bootstrap(t, "http-a")
	b, actorB := f.bootstrap(t, "http-b")
	otherKey := f.issue(t, actorB)
	var logs bytes.Buffer
	gin.SetMode(gin.ReleaseMode)
	router := httpapi.NewRouter(slog.New(slog.NewJSONHandler(&logs, nil)), &atomic.Bool{})
	httpapi.RegisterAuthRoutes(router, f.svc)
	httpapi.RegisterInferenceRoutes(router, httpapi.GatewayLimit(64, nil), f.svc, gateway.NewService(model.NewRegistry(map[string]model.Binding{model.MockID: {Upstream: "mock-local", Provider: model.Mock{}}}, map[string][]string{a.TenantID: {model.MockID}}), 30*time.Second), nil, nil)
	keyPath := "/api/v1/keys"
	tenant := "?tenant_id=" + a.TenantID

	request(t, router, "GET", keyPath+tenant, "", "", 401)
	request(t, router, "GET", keyPath+tenant, b.Credential, "", 404)
	request(t, router, "POST", keyPath+"/"+otherKey.Metadata.ID+"/revoke"+tenant, a.Credential, "", 404)
	request(t, router, "POST", keyPath+tenant, a.Credential, `{"scopes":["models:read","models:read"]}`, 400)
	request(t, router, "POST", keyPath+tenant, a.Credential, `{"scopes":["models:read"],"ttl_seconds":9223372036854775807}`, 400)

	created := request(t, router, "POST", keyPath+tenant, a.Credential, `{"scopes":["models:read"]}`, 201)
	if created.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("issuance may be cached")
	}
	var issued auth.IssuedKey
	if err := json.Unmarshal(created.Body.Bytes(), &issued); err != nil {
		t.Fatal("invalid issued response")
	}
	if !strings.HasPrefix(issued.Secret, "af_key_") || issued.Metadata.ExpiresAt.Sub(issued.Metadata.CreatedAt) != auth.DefaultKeyTTL {
		t.Fatal("invalid business credential format or default TTL")
	}
	list := request(t, router, "GET", keyPath+tenant+"&limit=1", a.Credential, "", 200)
	if strings.Contains(list.Body.String(), issued.Secret) || strings.Contains(list.Body.String(), otherKey.Metadata.ID) ||
		strings.Contains(list.Body.String(), "digest") || !strings.Contains(list.Body.String(), issued.Metadata.ID) {
		t.Fatal("metadata list leaked credentials or another tenant")
	}
	request(t, router, "GET", keyPath+tenant, issued.Secret, "", 401)
	request(t, router, "GET", "/v1/models", a.Credential, "", 401)
	request(t, router, "GET", "/v1/models", issued.Secret, "", 200)
	denied := request(t, router, "GET", "/v1/models", otherKey.Secret, "", 200)
	if !strings.Contains(denied.Body.String(), `"data":[]`) {
		t.Fatal("unauthorized tenant saw models")
	}
	foreignChat, err := f.svc.Issue(f.ctx, actorB, []string{auth.ScopeChat}, auth.DefaultKeyTTL, "foreign-chat")
	if err != nil {
		t.Fatal(err)
	}
	request(t, router, "POST", "/v1/chat/completions", foreignChat.Secret, `{"model":"mock","messages":[{"role":"user","content":"hello"}]}`, 404)

	request(t, router, "POST", "/v1/chat/completions", issued.Secret, "", 403)
	chat, err := f.svc.Issue(f.ctx, actorA, []string{auth.ScopeChat}, auth.DefaultKeyTTL, "chat-scope")
	if err != nil {
		t.Fatal(err)
	}
	request(t, router, "GET", "/v1/models", chat.Secret, "", 403)
	request(t, router, "POST", "/v1/chat/completions", chat.Secret, `{"model":"mock","messages":[{"role":"user","content":"hello"}]}`, 200)
	streamRequest := `{"model":"mock","messages":[{"role":"user","content":"hello"}],"stream":true,"stream_options":{"include_usage":true}}`
	request(t, router, "POST", "/v1/chat/completions", foreignChat.Secret, streamRequest, 404)
	server := httptest.NewServer(router)
	defer server.Close()
	req, err := http.NewRequestWithContext(f.ctx, http.MethodPost, server.URL+"/v1/chat/completions", strings.NewReader(streamRequest))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+chat.Secret)
	response, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	streamBody, readErr := io.ReadAll(response.Body)
	response.Body.Close()
	if readErr != nil || response.StatusCode != 200 || !bytes.Contains(streamBody, []byte(`"total_tokens":3`)) ||
		!bytes.HasSuffix(streamBody, []byte("data: [DONE]\n\n")) {
		t.Fatalf("authorized stream status=%d error=%v", response.StatusCode, readErr)
	}

	route := keyPath + "/" + issued.Metadata.ID
	next := request(t, router, "POST", route+"/rotate"+tenant, a.Credential, `{"grace_seconds":0}`, 201)
	if next.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("rotation response may be cached")
	}
	request(t, router, "POST", route+"/rotate"+tenant, a.Credential, "", 409)
	request(t, router, "GET", "/v1/models", issued.Secret, "", 401)
	request(t, router, "POST", route+"/revoke"+tenant, a.Credential, "", 204)
	f.exec(t, "UPDATE memberships SET role = 'member' WHERE tenant_id = $1 AND user_id = $2", actorA.TenantID, actorA.UserID)
	request(t, router, "GET", keyPath+tenant, a.Credential, "", 403)

	if err := db.Close(f.db.SQL); err != nil {
		t.Fatal(err)
	}
	request(t, router, "GET", "/v1/models", otherKey.Secret, "", 503)
	for _, secret := range []string{a.Credential, b.Credential, issued.Secret, otherKey.Secret} {
		if strings.Contains(logs.String(), secret) {
			t.Fatal("credential appeared in access logs")
		}
	}
}

func TestCredentialExpiryAndLocalRotation(t *testing.T) {
	f := newFixture(t)
	first, actor := f.bootstrap(t, "expiry")
	_, err := f.svc.Bootstrap(f.ctx, "expiry", "duplicate", auth.DefaultOperatorTTL)
	requireError(t, err, auth.ErrConflict)
	_, err = f.svc.ReissueOperator(f.ctx, first.TenantID, first.UserID, auth.MaxOperatorTTL+time.Second)
	requireError(t, err, auth.ErrInvalid)
	second, err := f.svc.ReissueOperator(f.ctx, first.TenantID, first.UserID, auth.MaxOperatorTTL)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.AuthenticateOperator(f.ctx, first.Credential, first.TenantID)
	requireError(t, err, auth.ErrUnauthenticated)
	_, err = f.svc.Issue(f.ctx, actor, []string{auth.ScopeModelsRead}, auth.DefaultKeyTTL, "old-actor")
	requireError(t, err, auth.ErrUnauthenticated)

	actor, err = f.svc.AuthenticateOperator(f.ctx, second.Credential, first.TenantID)
	if err != nil {
		t.Fatal(err)
	}
	key := f.issue(t, actor)
	f.exec(t, "UPDATE api_keys SET created_at = statement_timestamp()-interval '1 hour', expires_at = statement_timestamp() WHERE id = $1", key.Metadata.ID)
	_, err = f.svc.AuthenticateKey(f.ctx, key.Secret, auth.ScopeModelsRead)
	requireError(t, err, auth.ErrUnauthenticated)

	key = f.issue(t, actor)
	next, err := f.svc.Rotate(f.ctx, actor, key.Metadata.ID, auth.MaxGrace, "rotate")
	if err != nil {
		t.Fatal(err)
	}
	if !next.Metadata.ExpiresAt.Equal(key.Metadata.ExpiresAt) || len(next.Metadata.Scopes) != 1 ||
		next.Metadata.Scopes[0] != auth.ScopeModelsRead || next.Metadata.RotatedFrom == nil || *next.Metadata.RotatedFrom != key.Metadata.ID {
		t.Fatal("rotated key changed scope or expiration")
	}
	_, err = f.svc.AuthenticateKey(f.ctx, "af_key_"+strings.Repeat("A", 43), auth.ScopeModelsRead)
	requireError(t, err, auth.ErrUnauthenticated)
	_, err = f.svc.Rotate(f.ctx, actor, next.Metadata.ID, auth.MaxGrace, "third")
	requireError(t, err, auth.ErrConflict)
	if _, err := f.svc.AuthenticateKey(f.ctx, key.Secret, auth.ScopeModelsRead); err != nil {
		t.Fatal(err)
	}
	f.exec(t, "UPDATE api_keys SET grace_until = statement_timestamp() WHERE id = $1", key.Metadata.ID)
	_, err = f.svc.AuthenticateKey(f.ctx, key.Secret, auth.ScopeModelsRead)
	requireError(t, err, auth.ErrUnauthenticated)
	if _, err := f.svc.AuthenticateKey(f.ctx, next.Secret, auth.ScopeModelsRead); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE operator_credentials SET created_at = statement_timestamp()-interval '1 hour',
		expires_at = statement_timestamp() WHERE user_id = $1 AND revoked_at IS NULL`, first.UserID)
	_, err = f.svc.AuthenticateOperator(f.ctx, second.Credential, first.TenantID)
	requireError(t, err, auth.ErrUnauthenticated)

	third, err := f.svc.ReissueOperator(f.ctx, first.TenantID, first.UserID, auth.DefaultOperatorTTL)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RevokeOperator(f.ctx, first.TenantID, first.UserID); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.AuthenticateOperator(f.ctx, third.Credential, first.TenantID)
	requireError(t, err, auth.ErrUnauthenticated)
}

func TestConcurrentRotationAndRevocation(t *testing.T) {
	f := newFixture(t)
	_, actor := f.bootstrap(t, "racing")
	key := f.issue(t, actor)
	results := make(chan error, 8)
	start := make(chan struct{})
	for i := 0; i < cap(results); i++ {
		go func(i int) {
			<-start
			_, err := f.svc.Rotate(f.ctx, actor, key.Metadata.ID, auth.MaxGrace, "rotate-"+strconv.Itoa(i))
			results <- err
		}(i)
	}
	close(start)
	success := 0
	for i := 0; i < cap(results); i++ {
		err := <-results
		if err == nil {
			success++
		} else {
			requireError(t, err, auth.ErrConflict)
		}
	}
	if success != 1 {
		t.Fatalf("successful concurrent rotations=%d, want 1", success)
	}
	var count int
	if err := f.db.SQL.QueryRowContext(f.ctx, "SELECT count(*) FROM api_keys WHERE rotated_from = $1", key.Metadata.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("successor count=%d, error=%v", count, err)
	}

	target := f.issue(t, actor)
	rotateDone := make(chan error, 1)
	revokeDone := make(chan error, 1)
	startBoth := make(chan struct{})
	go func() {
		<-startBoth
		_, err := f.svc.Rotate(f.ctx, actor, target.Metadata.ID, auth.MaxGrace, "rotate-race")
		rotateDone <- err
	}()
	go func() {
		<-startBoth
		revokeDone <- f.svc.Revoke(f.ctx, actor, target.Metadata.ID, "revoke-race")
	}()
	close(startBoth)
	if err := <-rotateDone; err != nil {
		requireError(t, err, auth.ErrConflict)
	}
	if err := <-revokeDone; err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.AuthenticateKey(f.ctx, target.Secret, auth.ScopeModelsRead)
	requireError(t, err, auth.ErrUnauthenticated)
}

func TestPermissionChangeWhileManagementTransactionWaits(t *testing.T) {
	f := newFixture(t)
	_, actor := f.bootstrap(t, "permission-wait")
	change, err := f.db.SQL.BeginTx(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer change.Rollback()
	if _, err := change.ExecContext(f.ctx, "UPDATE memberships SET role = 'member' WHERE tenant_id = $1 AND user_id = $2", actor.TenantID, actor.UserID); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := f.svc.Issue(f.ctx, actor, []string{auth.ScopeModelsRead}, auth.DefaultKeyTTL, "permission-race")
		result <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var blocked bool
		err := f.db.SQL.QueryRowContext(f.ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE pid <> pg_backend_pid() AND datname = current_database() AND wait_event_type = 'Lock'
			AND query LIKE '%FROM "memberships"%' AND query LIKE '%FOR SHARE%')`).Scan(&blocked)
		if err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("management transaction did not block on membership")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := change.Commit(); err != nil {
		t.Fatal(err)
	}
	requireError(t, <-result, auth.ErrForbidden)
	var count int
	if err := f.db.SQL.QueryRowContext(f.ctx, "SELECT count(*) FROM api_keys WHERE tenant_id = $1", actor.TenantID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unauthorized transaction affected %d rows, error=%v", count, err)
	}
}

func TestAuditFailureRollsBackCredentialWrites(t *testing.T) {
	f := newFixture(t)
	_, actor := f.bootstrap(t, "audit-failure")
	key := f.issue(t, actor)
	f.exec(t, `CREATE FUNCTION af02_reject_audit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'forced audit rejection'; END; $$`)
	t.Cleanup(func() {
		f.exec(t, "DROP TRIGGER IF EXISTS af02_fail_audit ON audit_events")
		f.exec(t, "DROP FUNCTION IF EXISTS af02_reject_audit()")
	})
	f.exec(t, "CREATE TRIGGER af02_fail_audit BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION af02_reject_audit()")
	issued, err := f.svc.Issue(f.ctx, actor, []string{auth.ScopeModelsRead}, auth.DefaultKeyTTL, "audit-issue")
	requireError(t, err, auth.ErrUnavailable)
	if issued.Secret != "" {
		t.Fatal("failed issuance exposed a credential")
	}
	next, err := f.svc.Rotate(f.ctx, actor, key.Metadata.ID, 0, "audit-rotate")
	requireError(t, err, auth.ErrUnavailable)
	if next.Secret != "" {
		t.Fatal("failed rotation exposed a credential")
	}
	requireError(t, f.svc.Revoke(f.ctx, actor, key.Metadata.ID, "audit-revoke"), auth.ErrUnavailable)

	keys, err := f.svc.ListKeys(f.ctx, actor, "", 50)
	if err != nil || len(keys) != 1 || keys[0].Status != "active" || keys[0].ID != key.Metadata.ID {
		t.Fatalf("audit failure changed key state, rows=%d, error=%v", len(keys), err)
	}
	if _, err := f.svc.AuthenticateKey(f.ctx, key.Secret, auth.ScopeModelsRead); err != nil {
		t.Fatal(err)
	}
}
