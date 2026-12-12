//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/redis/go-redis/v9"
)

type sample struct {
	outcome       string
	elapsed, ttft time.Duration
}

// Measure from before HTTP dispatch through verified JSON or terminal DONE.
// The first role-only SSE event is not a token.
func (f *fixture) call(body string) (s sample) {
	start := time.Now()
	defer func() { s.elapsed = time.Since(start) }()
	s.outcome = "transport"
	res, err := f.request("POST", chat, f.key.Secret, body)
	if err != nil {
		return
	}
	defer res.Body.Close()
	s.outcome = "invalid_response"
	if res.Header.Get("X-Request-ID") == "" || len(res.Header.Get("X-Trace-ID")) != 32 {
		return
	}
	if res.StatusCode != 200 {
		var failure struct{ Error struct{ Code string } }
		if json.NewDecoder(res.Body).Decode(&failure) == nil {
			s.outcome = fmt.Sprintf("%d/%s", res.StatusCode, failure.Error.Code)
		}
		return
	}
	want := model.Usage{PromptTokens: 1, CompletionTokens: 2, TotalTokens: 3}
	if body == ordinary {
		var result struct {
			ID, Model string
			Choices   []struct {
				Message model.Message
				Finish  string `json:"finish_reason"`
			}
			Usage model.Usage
		}
		data, err := io.ReadAll(res.Body)
		if err == nil && json.Unmarshal(data, &result) == nil && result.Model == "mock" && result.ID == "chatcmpl-"+res.Header.Get("X-Request-ID") &&
			len(result.Choices) == 1 && result.Choices[0].Message.Content == "Mock response" && result.Choices[0].Finish == "stop" && result.Usage == want {
			s.outcome = "ok"
		}
		return
	}
	if res.Header.Get("Content-Type") != "text/event-stream" {
		return
	}
	stream := model.NewSSEStream(res.Body)
	var end model.StreamEnd
	var text, finish string
	var usage model.Usage
	for {
		chunk, err := stream.Recv(res.Request.Context())
		if err != nil || !end.Accept(chunk) {
			return
		}
		if chunk.Content != "" && s.ttft == 0 {
			s.ttft = time.Since(start)
		}
		text += chunk.Content
		if chunk.FinishReason != "" {
			finish = chunk.FinishReason
		}
		if chunk.Usage != nil {
			usage = *chunk.Usage
		}
		if chunk.Done {
			if text == "Mock response" && usage == want && finish == "stop" {
				s.outcome = "ok"
			}
			return
		}
	}
}

func percentiles(d []time.Duration) string {
	if len(d) == 0 {
		return "-"
	}
	slices.Sort(d)
	ms := func(q float64) float64 { return float64(d[int(math.Ceil(q*float64(len(d))))-1]) / 1e6 }
	return fmt.Sprintf("%.2f/%.2f/%.2f", ms(.5), ms(.95), ms(.99))
}

func TestLoad(t *testing.T) {
	if os.Getenv("AF_TEST_LOAD") != "1" {
		t.Skip("make load")
	}
	for _, test := range []struct {
		name                    string
		workers, limit, seconds int
	}{
		{"serial", 1, 16, 15}, {"parallel", 8, 16, 15}, {"constrained", 8, 1, 5},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := start(t, test.limit)
			f.open(t)
			before := f.snapshot(t)
			batches := make([][]sample, test.workers)
			var group sync.WaitGroup
			done := make(chan struct{})
			go f.diagnose(t, done, test.seconds)
			start := time.Now()
			stop := start.Add(time.Duration(test.seconds) * time.Second)
			for i := range test.workers {
				group.Go(func() {
					for j := i; time.Now().Before(stop); j++ {
						body := ordinary
						if j%2 == 1 {
							body = streaming
						}
						batches[i] = append(batches[i], f.call(body))
					}
				})
			}
			group.Wait()
			elapsed := time.Since(start).Seconds()
			<-done
			after := f.idle(t)
			counts := map[string]int{}
			var latency, ttft []time.Duration
			total := 0
			for _, batch := range batches {
				for _, s := range batch {
					counts[s.outcome]++
					total++
					if s.outcome == "ok" {
						latency = append(latency, s.elapsed)
						if s.ttft > 0 {
							ttft = append(ttft, s.ttft)
						}
					}
				}
			}
			n, rejected := len(latency), counts["429/quota_exceeded"]
			delta := func(key string) float64 { return after[key] - before[key] }
			t.Logf("workers=%d limit=%d elapsed=%.3fs results=%v sse_ok=%d ok/s=%.2f p50/95/99_ms=%s ttft_ms=%s cpu_s=%.2f end_rss_MiB=%.1f pool_waits=%.0f wait_s=%.3f", test.workers, test.limit, elapsed, counts, len(ttft), float64(n)/elapsed, percentiles(latency), percentiles(ttft), delta("process_cpu_seconds_total"), after["process_resident_memory_bytes"]/(1<<20), delta("go_sql_wait_count_total"), delta("go_sql_wait_duration_seconds_total"))
			for _, stage := range []string{"quota_reserve", "budget_reserve", "budget_finish"} {
				count := delta("agentflow_chat_stage_seconds/" + stage)
				if count == 0 {
					t.Errorf("missing stage %s", stage)
					continue
				}
				t.Logf("%s mean_ms=%.3f calls=%.0f", stage, 1000*delta("agentflow_chat_stage_seconds_sum/"+stage)/count, count)
			}
			if n == 0 || len(ttft) == 0 || total != n+rejected || delta("agentflow_chat_requests_total") != float64(total) ||
				(rejected > 0) != (test.limit == 1) || delta("agentflow_chat_requests_total/quota_exceeded") != float64(rejected) {
				t.Error("unexpected load outcomes")
			}
			f.verify(t, before, n, len(ttft), 0)
		})
	}
}

func (f *fixture) diagnose(t *testing.T, done chan struct{}, seconds int) {
	defer close(done)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	start := time.Now()
	var previous time.Time
	var worst time.Duration
	var peak int64
	for time.Since(start) < time.Duration(seconds)*time.Second {
		tick, err := f.redis.Redis.HGet(ctx, "af:quota:{"+f.admin.TenantID+"}:windows", "clock").Int64()
		if err != nil && !errors.Is(err, redis.Nil) {
			t.Error("cannot sample Redis watermark")
			return
		}
		now, err := f.redis.Redis.Time(ctx).Result()
		if err != nil {
			t.Error("Redis time read failed")
			break
		}
		if !previous.IsZero() && previous.Sub(now) > worst {
			worst = previous.Sub(now)
		}
		if tick-now.UnixMilli() > peak {
			peak = tick - now.UnixMilli()
		}
		previous = now
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("redis clock max rewind %s peak_watermark_gap_ms=%d end_delta=%s", worst, peak, previous.Sub(start))
	if worst > 0 || peak > 0 {
		t.Error("Redis clock regression during measurement")
	}
}
