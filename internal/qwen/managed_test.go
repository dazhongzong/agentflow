package qwen

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/dazhongzong/agentflow/internal/routing"
)

func TestManagedWorkerDoesNotReplay(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell worker fixture")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "worker")
	script := `#!/bin/sh
cd "$4" || exit 1
echo '{"ready":true}'
while read -r line; do
 echo hit >> calls
 echo '{"prompt":3}'
 echo '{"text":"hello"}'
 echo '{"finish":"stop","output":1}'
done
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := Provider{python: path, dir: dir}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	m, err := p.Manage(ctx, "test", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	waitForReplacement := func(old *Resident) {
		t.Helper()
		for m.current.Load() == old || m.PingContext(ctx) != nil {
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	old := m.current.Load()
	stream, err := m.OpenStream(ctx, model.CompletionRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if state, busy := m.Status(); state != "ready" || busy != 1 {
		t.Fatal(state, busy)
	}
	if _, err = m.OpenStream(ctx, model.CompletionRequest{}); !errors.Is(err, routing.ErrUnavailable) {
		t.Fatal("concurrent admission")
	}
	if err = stream.Close(); err != nil {
		t.Fatal(err)
	}
	waitForReplacement(old)
	old = m.current.Load()
	if err = old.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	waitForReplacement(old)
	r, err := m.Complete(ctx, model.CompletionRequest{})
	if err != nil || r.Content != "hello" || r.Usage.TotalTokens != 4 {
		t.Fatal(r, err)
	}
	if state, busy := m.Status(); state != "ready" || busy != 0 {
		t.Fatal(state, busy)
	}
	calls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil || string(calls) != "hit\nhit\n" {
		t.Fatalf("unexpected dispatches: %q %v", calls, err)
	}
}
