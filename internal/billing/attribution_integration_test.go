//go:build integration

package billing

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
)

// Wrap only the isolated test session. Never log SQL, IDs or bind values.
type timing struct{ pool, begin, account, commit, total time.Duration }
type timedConn struct {
	*sql.Conn
	sample *timing
}
type timedTx struct {
	*sql.Tx
	sample *timing
}

func (c timedConn) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	start := time.Now()
	tx, err := c.Conn.BeginTx(ctx, opts)
	c.sample.begin = time.Since(start)
	if err != nil {
		return nil, err
	}
	return &timedTx{tx, c.sample}, nil
}
func (x timedTx) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	if !strings.Contains(q, "FROM accounts WHERE tenant_id") || !strings.Contains(q, "FOR UPDATE") {
		return x.Tx.QueryContext(ctx, q, args...)
	}
	start := time.Now()
	rows, err := x.Tx.QueryContext(ctx, q, args...)
	x.sample.account = time.Since(start)
	return rows, err
}
func (x timedTx) Commit() error {
	start := time.Now()
	err := x.Tx.Commit()
	x.sample.commit = time.Since(start)
	return err
}

func measure(ctx context.Context, db *gorm.DB, pool *sql.DB, m *timing, op func(*Store) error) error {
	start := time.Now()
	c, err := pool.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	m.pool = time.Since(start)
	session := db.Session(&gorm.Session{NewDB: true, Initialized: true})
	session.Statement.ConnPool = &timedConn{c, m}
	err = op(New(session))
	m.total = time.Since(start)
	if err == nil && (m.account == 0 || m.commit == 0) {
		return fmt.Errorf("missing account or commit sample")
	}
	return err
}

func TestLedgerAttribution(t *testing.T) {
	if os.Getenv("AF_TEST_ATTRIBUTION") != "1" {
		t.Skip("make attribution")
	}
	for round := range 3 {
		for _, rate := range []int{40, 320} {
			for k := range 5 {
				scenario := (k + round) % 5
				tenants := []int{1, 8, 32, 8, 32}[scenario]
				hot := scenario >= 3
				t.Run(fmt.Sprintf("r%d-rate%d-tenants%d-hot%t", round, rate, tenants, hot), func(t *testing.T) {
					ctx, d, store := billingDB(t)
					ids := make([]string, tenants)
					counts := make([]int64, tenants)
					for i := range ids {
						ids[i] = tenant(t, ctx, d)
						_, err := store.OpenAccount(ctx, ids[i], 1000000)
						must(t, err)
					}
					observer, err := d.SQL.Conn(ctx)
					must(t, err)
					defer observer.Close()
					sampleCtx, cancel := context.WithCancel(ctx)
					defer cancel()
					var sampler, workers sync.WaitGroup
					var locks, io, samples int
					sampler.Go(func() {
						tick := time.NewTicker(10 * time.Millisecond)
						defer tick.Stop()
						for {
							select {
							case <-sampleCtx.Done():
								return
							case <-tick.C:
								var l, w int
								err := observer.QueryRowContext(sampleCtx, `SELECT count(*) FILTER (WHERE wait_event_type='Lock'),count(*) FILTER (WHERE wait_event_type='IO') FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND state='active'`).Scan(&l, &w)
								if err != nil {
									if sampleCtx.Err() == nil {
										t.Error(err)
									}
									return
								}
								locks += l
								io += w
								samples++
							}
						}
					})
					n := rate * 2
					results := make([][2]timing, n)
					slots := make(chan struct{}, 16)
					missed := 0
					start := time.Now()
					for i := range n {
						time.Sleep(time.Until(start.Add(time.Second * time.Duration(i) / time.Duration(rate))))
						j := i % tenants
						if hot {
							j = 0
							if i%5 == 4 {
								j = 1 + (i/5)%(tenants-1)
							}
						}
						select {
						case slots <- struct{}{}:
							counts[j]++
							workers.Go(func() {
								defer func() { <-slots }()
								id := rand.Text()
								err := measure(ctx, d.GORM, d.SQL, &results[i][0], func(s *Store) error { return s.Reserve(ctx, ids[j], id, MockModel, MockPriceVersion) })
								if err == nil {
									err = measure(ctx, d.GORM, d.SQL, &results[i][1], func(s *Store) error { return s.Finish(ctx, ids[j], id, Evidence{Kind: Known, Input: 1, Output: 2}) })
								}
								if err != nil {
									t.Error(err)
								}
							})
						default:
							missed++
						}
					}
					workers.Wait()
					elapsed := time.Since(start)
					cancel()
					sampler.Wait()
					t.Logf("arrival=%d dispatched=%d missed=%d elapsed=%v samples=%d lock=%d io=%d", n, n-missed, missed, elapsed, samples, locks, io)
					for i, id := range ids {
						spent := counts[i] * 18
						assertAccount(t, ctx, d, id, Account{Initial: 1000000, Available: 1000000 - spent, Spent: spent})
						var settled int64
						must(t, d.SQL.QueryRowContext(ctx, "SELECT count(*) FROM reservations WHERE tenant_id=$1 AND state='settled'", id).Scan(&settled))
						if settled != counts[i] {
							t.Fatal("settlement count")
						}
					}
					if t.Failed() || samples == 0 || missed == n {
						t.Fatal("incomplete attribution")
					}
					for phase, name := range []string{"reserve", "finish"} {
						var sums [6]float64
						var totals []time.Duration
						for _, pair := range results {
							m := pair[phase]
							if m.total == 0 {
								continue
							}
							totals = append(totals, m.total)
							for i, v := range []time.Duration{m.pool, m.begin, m.account, m.total - m.pool - m.begin - m.account - m.commit, m.commit, m.total} {
								sums[i] += float64(v) / 1e6 / float64(n-missed)
							}
						}
						slices.Sort(totals)
						t.Logf("%s mean_ms pool/begin/account/rest/commit/total=%.3f p95_ms=%.3f", name, sums, float64(totals[(len(totals)*95-1)/100])/1e6)
					}
				})
			}
		}
	}
}
