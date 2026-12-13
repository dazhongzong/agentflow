//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/model"
)

func TestLocalQwen(t *testing.T) {
	if os.Getenv("AF_TEST_QWEN") != "1" {
		t.Skip("make qwen")
	}
	f := startWith(t, 4, "off")
	f.open(t)
	f.peer.expect(t, "POST", chat, f.peer.key.Secret, `{"model":"qwen3-0.6b","messages":[{"role":"user","content":"hello"}]}`, 404)
	ctx := t.Context()
	var spent, tokens int
	for _, streaming := range []bool{false, true} {
		options := ""
		if streaming {
			options = `,"stream":true,"stream_options":{"include_usage":true}`
		}
		body := `{"model":"qwen3-0.6b","messages":[{"role":"user","content":"List the numbers from one to one hundred in English."}]` + options + "}"
		start := time.Now()
		res, err := f.request("POST", chat, f.key.Secret, body)
		check(t, err)
		defer res.Body.Close()
		id := res.Header.Get("X-Request-ID")
		if res.StatusCode != 200 || id == "" {
			t.Fatalf("status=%d id=%s", res.StatusCode, id)
		}
		var got model.Usage
		var content, finish string
		if streaming {
			s := model.NewSSEStream(res.Body)
			var end model.StreamEnd
			for {
				c, err := s.Recv(ctx)
				check(t, err)
				if !end.Accept(c) {
					t.Fatal("bad SSE sequence")
				}
				content += c.Content
				if c.FinishReason != "" {
					finish = c.FinishReason
				}
				if c.Usage != nil {
					got = *c.Usage
				}
				if c.Done {
					break
				}
			}
		} else {
			var out struct {
				Usage   model.Usage
				Choices []struct {
					Message model.Message
					Finish  string `json:"finish_reason"`
				}
			}
			check(t, json.NewDecoder(res.Body).Decode(&out))
			if len(out.Choices) != 1 {
				t.Fatal("choices")
			}
			content, finish, got = out.Choices[0].Message.Content, out.Choices[0].Finish, out.Usage
		}
		if strings.TrimSpace(content) == "" || got.PromptTokens < 1 || got.PromptTokens > 256 || got.CompletionTokens < 1 || got.CompletionTokens > 32 || got.TotalTokens != got.PromptTokens+got.CompletionTokens || !(finish == "stop" || finish == "length" && got.CompletionTokens == 32) {
			t.Fatalf("invalid completion %s %+v", finish, got)
		}
		var input, output, charge, hold, delta int
		check(t, f.db.SQL.QueryRowContext(ctx, `SELECT u.input_tokens,u.output_tokens,r.charge,r.amount,l.spent_delta
 FROM requests q JOIN reservations r USING(tenant_id,request_id) JOIN usage_records u USING(tenant_id,request_id) JOIN ledger_entries l USING(tenant_id,request_id)
 WHERE q.tenant_id=$1 AND q.request_id=$2 AND q.model='qwen3-0.6b' AND q.price_version='qwen3-local-v1'
 AND u.source='provider' AND r.state='settled' AND l.kind='settle'`, f.admin.TenantID, id).Scan(&input, &output, &charge, &hold, &delta))
		if hold != 768 || input != got.PromptTokens || output != got.CompletionTokens || charge != input*2+output*8 || delta != charge {
			t.Fatal("ledger mismatch")
		}
		t.Logf("sample=%q", string([]rune(content)[:min(32, len([]rune(content)))]))
		t.Logf("sse=%t id=%s tokens=%d+%d hold=%d charge=%d spent_delta=%d finish=%s elapsed=%v", streaming, id, input, output, hold, charge, delta, finish, time.Since(start))
		spent += charge
		tokens += got.TotalTokens
	}
	over, err := f.request("POST", chat, f.key.Secret, `{"model":"qwen3-0.6b","messages":[{"role":"user","content":"`+strings.Repeat(" hello", 300)+`"}]}`)
	check(t, err)
	defer over.Body.Close()
	var failure struct{ Error struct{ Code string } }
	check(t, json.NewDecoder(over.Body).Decode(&failure))
	if over.StatusCode != 400 || failure.Error.Code != "invalid_request" {
		t.Fatalf("over limit: %d %s", over.StatusCode, failure.Error.Code)
	}
	f.idle(t)
	var ok bool
	check(t, f.db.SQL.QueryRowContext(ctx, `SELECT held=0 AND spent=$2 AND available=initial-spent AND (SELECT count(*) FROM reservations WHERE tenant_id=$1 AND state='released' AND reason='not_executed')=1 FROM accounts WHERE tenant_id=$1`, f.admin.TenantID, spent).Scan(&ok))
	if !ok {
		t.Fatal("settled account or rejected prompt mismatch")
	}
	// Cancel only after actual generation has begun. Never infer zero usage.
	res, err := f.request("POST", chat, f.key.Secret, `{"model":"qwen3-0.6b","messages":[{"role":"user","content":"List numbers from 1 to 100 in words."}],"stream":true}`)
	check(t, err)
	defer res.Body.Close()
	first, err := model.NewSSEStream(res.Body).Recv(ctx)
	check(t, err)
	if first.Content == "" {
		t.Fatal("no generated content before disconnect")
	}
	id := res.Header.Get("X-Request-ID")
	res.Body.Close()
	f.idle(t)
	check(t, f.db.SQL.QueryRowContext(ctx, `SELECT a.held=768 AND a.spent=$3 AND r.amount=768 AND r.state='pending' AND u.kind='unknown'
 FROM accounts a JOIN reservations r USING(tenant_id) JOIN usage_records u USING(tenant_id,request_id)
 WHERE a.tenant_id=$1 AND r.request_id=$2`, f.admin.TenantID, id, spent).Scan(&ok))
	tokens += 288
	prefix := "af:quota:{" + f.admin.TenantID + "}:"
	counts, err := f.redis.Redis.HGetAll(ctx, prefix+"windows").Result()
	check(t, err)
	var total int
	for k, v := range counts {
		if k != "clock" {
			var n, p int
			_, err := fmt.Sscanf(v, "%d:%d", &n, &p)
			check(t, err)
			total += p
		}
	}
	n, err := f.redis.Redis.ZCard(ctx, prefix+"inflight").Result()
	check(t, err)
	if !ok || total != tokens || n != 0 {
		t.Fatalf("account=%t TPM=%d want=%d inflight=%d", ok, total, tokens, n)
	}
	t.Logf("disconnect id=%s pending=768 spent=%d held=768 TPM=%d inflight=0", id, spent, total)
}
