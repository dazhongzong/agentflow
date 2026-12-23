//go:build integration

package governance

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"github.com/dazhongzong/agentflow/internal/auth"
	"golang.org/x/crypto/bcrypt"
	"os"
	"os/exec"
	"testing"
	"time"
)

// The browser only receives temporary Web passwords over stdin. Neither
// the MCP credential nor the SQL/Redis connection settings are inherited.
func pairBrowser(t *testing.T, ctx context.Context, db *sql.DB, addr string, sender, reviewer auth.IssuedOperator) func(any, any) {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	login := func(user auth.IssuedOperator) map[string]string {
		var name string
		check(db.QueryRowContext(ctx, "SELECT name FROM users WHERE id=$1", user.UserID).Scan(&name))
		password := rand.Text()
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		check(err)
		_, err = db.ExecContext(ctx, "INSERT INTO web_accounts(user_id,tenant_id,password_hash) VALUES($1,$2,$3)", user.UserID, user.TenantID, hash)
		check(err)
		return map[string]string{"name": name, "password": password}
	}
	cmd := exec.CommandContext(ctx, "node", "../../frontend/tests/browser/qwen-pair.mjs")
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"), "AF_TEST_CHROMIUM=" + os.Getenv("AF_TEST_CHROMIUM")}
	cmd.Stderr = os.Stderr
	cmd.WaitDelay = 3 * time.Second
	in, err := cmd.StdinPipe()
	check(err)
	out, err := cmd.StdoutPipe()
	check(err)
	check(cmd.Start())
	t.Cleanup(func() { in.Close(); cmd.Wait() })
	enc, dec := json.NewEncoder(in), json.NewDecoder(out)
	call := func(in, out any) { t.Helper(); check(enc.Encode(in)); check(dec.Decode(out)) }
	call(map[string]any{"action": "start", "base": "http://" + addr, "sender": login(sender), "reviewer": login(reviewer)}, &struct{}{})
	return call
}
