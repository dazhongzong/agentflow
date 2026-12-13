//go:build integration

package governance

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Only the operator's controlling terminal can run the human CLI. The stdio
// launcher receives the proposer delegation, never the operator credential.
func reviewPair(t *testing.T, ctx context.Context, bin, addr, delegate, operator string, s *Service, measure func(int64, int) Evidence) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer tty.Close()
	launcher := filepath.Join(t.TempDir(), "mcp")
	script := fmt.Sprintf("#!/bin/sh\nexport AF_HTTP_ADDR=%s AF_DELEGATION=%s\nexec '%s/agentflow-mcp'\n", addr, delegate, strings.ReplaceAll(bin, "'", "'\\''"))
	if err := os.WriteFile(launcher, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(tty, "MCP stdio:", launcher)
	input := bufio.NewScanner(tty)
	for {
		if err := ctx.Err(); err != nil {
			t.Fatal(err)
		}
		// Require two new complete windows, even on a same-version refresh.
		s.mu.Lock()
		s.start = time.Time{}
		s.latest = Evidence{}
		s.mu.Unlock()
		version := s.Pool.Snapshot().Version
		fmt.Fprintf(tty, "Measuring v%d (24s)...\n", version)
		e := measure(version, -1)
		fmt.Fprintf(tty, "Ready v%d evidence %s valid until %s\n", version, e.ID, e.Windows[1].End.Add(5*time.Minute).Local().Format(time.RFC3339))
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			for {
				select {
				case <-stop:
					return
				case <-ctx.Done():
					return
				case <-tick.C:
					s.observe(time.Now(), s.Pool.Snapshot(), true)
				}
			}
		}()
		again := false
		for !again {
			fmt.Fprint(tty, "get_change|approve|reject|apply|verify ID, measure, quit > ")
			if !input.Scan() {
				break
			}
			args := strings.Fields(input.Text())
			if len(args) == 1 && args[0] == "quit" {
				break
			}
			if len(args) == 1 && args[0] == "measure" {
				again = true
				break
			}
			if len(args) != 2 {
				continue
			}
			switch args[0] {
			case "get_change", "approve", "reject", "apply", "verify":
			default:
				continue
			}
			cmd := exec.CommandContext(ctx, filepath.Join(bin, "agentflow-govern"), args...)
			cmd.Env = []string{"AF_HTTP_ADDR=" + addr, "AF_OPERATOR=" + operator}
			cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
			if err := cmd.Run(); err != nil {
				fmt.Fprintln(tty, "Check get_change before continuing. For stale evidence measure again and request a new proposal.")
				continue
			}
			again = args[0] == "apply"
		}
		close(stop)
		<-done
		if !again {
			if input.Err() != nil {
				t.Fatal(input.Err())
			}
			return
		}
		if err := s.Sync(ctx); err != nil {
			t.Fatal(err)
		}
	}
}
