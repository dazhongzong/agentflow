//go:build integration

package integration

import (
	"context"
	"database/sql"
	"errors"
	"github.com/redis/go-redis/v9"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/governance"
)

// This comparison runs only on a disposable database. A stalled control
// query must not block the data plane or its readiness checks.
func TestIsolation(t *testing.T) {
	if os.Getenv("AF_TEST_ISOLATION") != "1" {
		t.Skip("make isolation")
	}
	for range 3 {
		for _, scenario := range []string{"off", "normal", "blocked", "overload"} {
			t.Run(scenario, func(t *testing.T) {
				f := startWith(t, 8, scenario)
				f.open(t)
				f.peer.open(t)
				addr := strings.TrimPrefix(f.url, "http://")
				_, token, err := governance.Enroll(t.Context(), f.db.SQL, f.admin.UserID, "read")
				check(t, err)
				if scenario != "off" {
					_, err = governance.Call(t.Context(), addr, token, "get_route", governance.Input{})
					check(t, err)
				}
				var tx *sql.Tx
				if scenario == "blocked" {
					tx, err = f.db.SQL.BeginTx(t.Context(), nil)
					check(t, err)
					defer tx.Rollback()
					_, err = tx.ExecContext(t.Context(), "LOCK TABLE route_versions IN ACCESS EXCLUSIVE MODE")
					check(t, err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var readers sync.WaitGroup
				var rejected atomic.Int64
				if scenario == "overload" || scenario == "blocked" {
					readers.Go(func() {
						for ctx.Err() == nil {
							if _, err := governance.Call(ctx, addr, token, "compare_instances", governance.Input{}); err != nil {
								rejected.Add(1)
							}
							time.Sleep(12 * time.Millisecond)
						}
					})
				}
				before := f.snapshot(t)
				readings := make(chan [2]int64, 1)
				go func() {
					var last, rewind, gap int64
					for ctx.Err() == nil {
						var high int64
						for _, tenant := range []*fixture{f, f.peer} {
							v, e := f.redis.Redis.HGet(ctx, "af:quota:{"+tenant.admin.TenantID+"}:windows", "clock").Int64()
							if e != nil && !errors.Is(e, redis.Nil) && ctx.Err() == nil {
								t.Error("watermark sampling failed")
							}
							high = max(high, v)
						}
						now, e := f.redis.Redis.Time(ctx).Result()
						if e == nil {
							rewind = max(rewind, last-now.UnixMilli())
							gap = max(gap, high-now.UnixMilli())
							last = now.UnixMilli()
						} else if ctx.Err() == nil {
							t.Error("clock sampling failed")
						}
						time.Sleep(20 * time.Millisecond)
					}
					readings <- [2]int64{rewind, gap}
				}()
				start := time.Now()
				var group sync.WaitGroup
				slots := make(chan struct{}, 8)
				var results [320]sample
				missed := 0
				for i := range results {
					time.Sleep(time.Until(start.Add(time.Duration(i) * 25 * time.Millisecond)))
					select {
					case slots <- struct{}{}:
						group.Go(func() {
							defer func() { <-slots }()
							client := f
							if i%2 == 1 {
								client = f.peer
							}
							body := ordinary
							if i%4 < 2 {
								body = streaming
							}
							results[i] = client.call(body)
						})
					default:
						missed++
					}
				}
				group.Wait()
				elapsed := time.Since(start)
				f.expect(t, "GET", "/readyz", "", "", 200)
				cancel()
				readers.Wait()
				if scenario != "off" {
					if scenario == "blocked" {
						check(t, tx.Rollback())
					}
					var r governance.Reply
					for range 40 {
						r, err = governance.Call(t.Context(), addr, token, "get_route", governance.Input{})
						if err == nil {
							break
						}
						time.Sleep(100 * time.Millisecond)
					}
					check(t, err)
					t.Logf("polls=%d failed=%d", r.Polls, r.FailedPolls)
					if r.Polls < 3 || (scenario == "blocked" && r.FailedPolls < 2) || (scenario == "normal" && r.FailedPolls != 0) {
						t.Error("unexpected polling")
					}
				}
				drift := <-readings
				t.Logf("Redis max rewind=%d ms watermark lead=%d ms", drift[0], drift[1])
				if drift[0] > 0 || drift[1] > 0 {
					t.Error("Redis clock unstable")
				}
				after := f.idle(t)
				var total, ttft []time.Duration
				var counts [2]int
				failures := map[string]int{}
				for i, r := range results {
					if r.outcome != "ok" {
						failures[r.outcome]++
						continue
					}
					counts[i%2]++
					total = append(total, r.elapsed)
					if r.ttft > 0 {
						ttft = append(ttft, r.ttft)
					}
				}
				t.Logf("%s ok=%v missed=%d errors=%v ok/s=%.2f ms=%s ttft=%s cpu=%.2f rss=%.1f waits=%.0f logs_lost=%.0f control_denials=%d", scenario, counts, missed, failures, float64(len(total))/elapsed.Seconds(), percentiles(total), percentiles(ttft), after["process_cpu_seconds_total"]-before["process_cpu_seconds_total"], after["process_resident_memory_bytes"]/(1<<20), after["go_sql_wait_count_total"]-before["go_sql_wait_count_total"], after["agentflow_log_dropped_total"]-before["agentflow_log_dropped_total"], rejected.Load())
				if len(failures) > 0 || missed > 0 || counts[0] != 160 || counts[1] != 160 {
					t.Error("incomplete load")
				}
				f.verifyTenant(t, counts[0], 0)
				f.peer.verifyTenant(t, counts[1], 0)
			})
		}
	}
}
