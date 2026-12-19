//go:build integration

package billing

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/config"
	"github.com/dazhongzong/agentflow/internal/platform/db"
	"gorm.io/gorm"
)

func billingDB(t *testing.T) (context.Context, *db.Database, *Store) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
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
	t.Cleanup(func() { _ = db.Close(database.SQL) })
	return ctx, database, New(database.GORM)
}

func tenant(t *testing.T, ctx context.Context, database *db.Database) string {
	t.Helper()
	var id string
	if err := database.SQL.QueryRowContext(ctx, "INSERT INTO tenants (slug) VALUES ($1) RETURNING id",
		strings.ToLower(rand.Text())).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func execSQL(t *testing.T, ctx context.Context, database *db.Database, query string, args ...any) {
	t.Helper()
	if _, err := database.SQL.ExecContext(ctx, query, args...); err != nil {
		t.Fatal(err)
	}
}

func assertAccount(t *testing.T, ctx context.Context, database *db.Database, tenant string, want Account) {
	t.Helper()
	var got Account
	if err := database.SQL.QueryRowContext(ctx, "SELECT initial, available, held, spent FROM accounts WHERE tenant_id = $1", tenant).
		Scan(&got.Initial, &got.Available, &got.Held, &got.Spent); err != nil || got != want {
		t.Fatalf("account = %+v, want %+v, err=%v", got, want, err)
	}
	var available, held, spent int64
	if err := database.SQL.QueryRowContext(ctx, "SELECT sum(available_delta), sum(held_delta), sum(spent_delta) FROM ledger_entries WHERE tenant_id = $1", tenant).
		Scan(&available, &held, &spent); err != nil || available != want.Available || held != want.Held || spent != want.Spent {
		t.Fatalf("ledger = (%d,%d,%d), err=%v", available, held, spent, err)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func expect(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("err=%v, want %v", err, want)
	}
}

func TestBillingConcurrentBudgetAndIdempotency(t *testing.T) {
	ctx, database, store := billingDB(t)
	id := tenant(t, ctx, database)
	_, err := store.OpenAccount(ctx, id, 128)
	must(t, err)
	_, err = store.OpenAccount(ctx, id, 128)
	must(t, err)
	_, err = store.OpenAccount(ctx, id, 192)
	expect(t, err, ErrConflict)
	var wg sync.WaitGroup
	admitted := make(chan string, 16)
	for i := range 16 {
		wg.Go(func() {
			request := fmt.Sprintf("req-%d", i)
			switch err := store.Reserve(ctx, id, request, MockModel, MockPriceVersion); {
			case err == nil:
				admitted <- request
			case errors.Is(err, ErrBudget):
			default:
				t.Errorf("reserve: %v", err)
			}
		})
	}
	wg.Wait()
	close(admitted)
	if len(admitted) != 2 {
		t.Fatalf("admitted %d, want 2", len(admitted))
	}
	assertAccount(t, ctx, database, id, Account{Initial: 128, Held: 128})
	first, second := <-admitted, <-admitted
	expect(t, store.Reserve(ctx, id, first, MockModel, MockPriceVersion), ErrReplay)
	expect(t, store.Reserve(ctx, id, first, MockModel, "other"), ErrConflict)
	evidence := Evidence{Kind: Known, Input: 1, Output: 2}
	for range 8 {
		wg.Go(func() {
			if err := store.Finish(ctx, id, first, evidence); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	expect(t, store.Finish(ctx, id, first, Evidence{Kind: NotExecuted}), ErrConflict)
	must(t, store.Finish(ctx, id, second, Evidence{Kind: NotExecuted}))
	// Sufficient balance exercises the unique-key path for closed requests.
	expect(t, store.Reserve(ctx, id, first, MockModel, MockPriceVersion), ErrReplay)
	expect(t, store.Reserve(ctx, id, second, MockModel, "other"), ErrConflict)
	assertAccount(t, ctx, database, id, Account{Initial: 128, Available: 110, Spent: 18})
}

func TestBillingPriceSnapshotIsolationAndRecovery(t *testing.T) {
	ctx, database, store := billingDB(t)
	a, b := tenant(t, ctx, database), tenant(t, ctx, database)
	_, err := store.OpenAccount(ctx, a, math.MaxInt64)
	must(t, err)
	_, err = store.OpenAccount(ctx, b, 64)
	must(t, err)
	must(t, store.Reserve(ctx, a, "snapshot", MockModel, MockPriceVersion))
	execSQL(t, ctx, database, "INSERT INTO price_versions VALUES ($1, 'mock', 'mock-v2', 4, 16)", a)
	if _, err := database.SQL.ExecContext(ctx, "UPDATE price_versions SET input_rate=100 WHERE tenant_id=$1", a); err == nil {
		t.Fatal("price mutation allowed")
	}
	if _, err := database.SQL.ExecContext(ctx, "UPDATE requests SET price_version='mock-v2' WHERE tenant_id=$1 AND request_id='snapshot'", a); err == nil {
		t.Fatal("request price snapshot changed")
	}
	must(t, store.Finish(ctx, a, "snapshot", Evidence{Kind: Known, Input: 1, Output: 2}))
	expect(t, store.Finish(ctx, b, "snapshot", Evidence{Kind: NotExecuted}), ErrNotFound)
	must(t, store.Reserve(ctx, a, "over", MockModel, "mock-v2"))
	must(t, store.Finish(ctx, a, "over", Evidence{Kind: Known, Input: 1, Output: 4}))
	must(t, store.Reserve(ctx, a, "crashed", MockModel, MockPriceVersion))
	expect(t, store.Recover(ctx, a, "crashed"), ErrConflict)
	execSQL(t, ctx, database, "UPDATE requests SET created_at=statement_timestamp()-interval '181 seconds' WHERE tenant_id=$1 AND request_id='crashed'", a)
	must(t, store.Recover(ctx, a, "crashed"))
	must(t, store.Recover(ctx, a, "crashed"))
	list, err := store.ListPending(ctx, a, "", 25)
	must(t, err)
	if len(list) != 2 || list[0].Reason != "recovery" || list[1].Reason != "over_reservation" || list[1].OutputTokens == nil || *list[1].OutputTokens != 4 {
		t.Fatalf("unexpected pending records: %+v", list)
	}
	assertAccount(t, ctx, database, a, Account{Initial: math.MaxInt64, Available: math.MaxInt64 - 18 - 128, Held: 128, Spent: 18})
	bad := Evidence{Kind: Known, Input: 1, Output: 4, Ref: "receipt:too-large"}
	expect(t, store.Reconcile(ctx, a, "over", bad), ErrConflict)
	correction := Evidence{Kind: Known, Input: 1, Output: 1, Ref: "receipt:correction"}
	must(t, store.Reconcile(ctx, a, "over", correction))
	must(t, store.Reconcile(ctx, a, "over", correction))
	must(t, store.Reconcile(ctx, a, "crashed", Evidence{Kind: NotExecuted, Ref: "receipt:not-dispatched"}))
	assertAccount(t, ctx, database, a, Account{Initial: math.MaxInt64, Available: math.MaxInt64 - 38, Spent: 38})
	assertAccount(t, ctx, database, b, Account{Initial: 64, Available: 64})
}

func TestBillingRollbackAndHistoryConstraints(t *testing.T) {
	ctx, database, store := billingDB(t)
	a, b := tenant(t, ctx, database), tenant(t, ctx, database)
	for _, id := range []string{a, b} {
		_, err := store.OpenAccount(ctx, id, 64)
		must(t, err)
	}
	must(t, store.Reserve(ctx, a, "blocked", MockModel, MockPriceVersion))
	// A forged existing terminal entry forces the last write of Finish to fail.
	const ledger = "INSERT INTO ledger_entries (tenant_id,request_id,kind,available_delta,held_delta,spent_delta) VALUES ($1,'blocked','release',64,-64,0)"
	if _, err := database.SQL.ExecContext(ctx, ledger, b); err == nil {
		t.Fatal("cross-tenant ledger association accepted")
	}
	execSQL(t, ctx, database, ledger, a)
	expect(t, store.Finish(ctx, a, "blocked", Evidence{Kind: Known, Input: 1, Output: 2}), ErrUnavailable)
	var state string
	var available, held, spent, records int64
	err := database.SQL.QueryRowContext(ctx, "SELECT v.state,a.available,a.held,a.spent,(SELECT count(*) FROM usage_records u WHERE u.tenant_id=a.tenant_id) FROM reservations v JOIN accounts a USING (tenant_id) WHERE v.tenant_id=$1 AND v.request_id='blocked'", a).
		Scan(&state, &available, &held, &spent, &records)
	if err != nil || state != Reserved || available != 0 || held != 64 || spent != 0 || records != 0 {
		t.Fatalf("partially applied settlement: %s %d %d %d %d (%v)", state, available, held, spent, records, err)
	}
	if _, err := database.SQL.ExecContext(ctx, "DELETE FROM ledger_entries WHERE tenant_id=$1", a); err == nil {
		t.Fatal("ledger deletion allowed")
	}
}

type uncertainPool struct {
	*sql.DB
	drop atomic.Bool
}

func (p *uncertainPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.DB.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &uncertainTx{Tx: tx, drop: p.drop.Swap(false)}, nil
}

type uncertainTx struct {
	*sql.Tx
	drop bool
}

func (t *uncertainTx) Commit() error {
	if err := t.Tx.Commit(); err != nil {
		return err
	}
	if t.drop {
		return errors.New("test lost PostgreSQL COMMIT reply")
	}
	return nil
}

func TestBillingUnknownCommitDoesNotGrantReplay(t *testing.T) {
	ctx, database, normal := billingDB(t)
	id := tenant(t, ctx, database)
	_, err := normal.OpenAccount(ctx, id, 128)
	must(t, err)
	pool := &uncertainPool{DB: database.SQL}
	custom := database.GORM.WithContext(ctx)
	custom.Statement.ConnPool = pool
	store := New(custom)
	pool.drop.Store(true)
	expect(t, store.Reserve(ctx, id, "uncertain", MockModel, MockPriceVersion), ErrUnavailable)
	expect(t, normal.Reserve(ctx, id, "uncertain", MockModel, MockPriceVersion), ErrReplay)
	assertAccount(t, ctx, database, id, Account{Initial: 128, Available: 64, Held: 64})

	evidence := Evidence{Kind: Known, Input: 1, Output: 2}
	pool.drop.Store(true)
	expect(t, store.Finish(ctx, id, "uncertain", evidence), ErrUnavailable)
	must(t, normal.Finish(ctx, id, "uncertain", evidence))
	assertAccount(t, ctx, database, id, Account{Initial: 128, Available: 110, Spent: 18})
}
