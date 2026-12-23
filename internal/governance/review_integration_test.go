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
	launcher := mcpLauncher(t, bin, addr, delegate)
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
			cmd.Env = []string{"AF_POOL_ID=" + s.poolID(), "AF_HTTP_ADDR=" + addr, "AF_OPERATOR=" + operator}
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

func mcpLauncher(t *testing.T, bin, addr, delegate string) string {
	t.Helper()
	launcher := filepath.Join(t.TempDir(), "mcp")
	script := fmt.Sprintf("#!/bin/sh\nexport AF_HTTP_ADDR=%s AF_DELEGATION=%s\nexec '%s/agentflow-mcp'\n", addr, delegate, strings.ReplaceAll(bin, "'", "'\\''"))
	if err := os.WriteFile(launcher, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return launcher
}

// reviewWeb runs in the disposable pair only. The local operator explicitly
// selects a Web account. Neither the launcher nor the harness gets its login.
func reviewWeb(t *testing.T, ctx context.Context, bin, addr, delegate string, s *Service, measure func(int64, int) Evidence) {
	t.Helper()
	dir := t.TempDir()
	reviewer := filepath.Join(dir, "reviewer")
	fmt.Printf("Web review: http://%s/\nReviewer UUID file: %s\n", addr, reviewer)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	wait := func() {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-tick.C:
		}
	}
	last := ""
	enrolled := false
	enroll := func() {
		if enrolled {
			return
		}
		data, err := os.ReadFile(reviewer)
		if os.IsNotExist(err) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		id := strings.TrimSpace(string(data))
		if id == last {
			return
		}
		last = id
		var exists bool
		if err = s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM web_accounts WHERE user_id=$1 AND NOT disabled)", id).Scan(&exists); err != nil || !exists {
			fmt.Println("No active Web user with that personnel ID. Replace the reviewer file with the ID from the governance page.")
			return
		}
		if _, _, err = EnrollPool(ctx, s.DB, id, "approve", s.poolID()); err != nil {
			t.Fatal(err)
		}
		enrolled = true
		fmt.Println("Web reviewer enrolled")
	}
	fmt.Println("MCP stdio:", mcpLauncher(t, bin, addr, delegate))
	failures := 0
	for {
		s.mu.Lock()
		s.start = time.Time{}
		s.latest = Evidence{}
		s.mu.Unlock()
		version := s.Pool.Snapshot().Version
		fmt.Printf("Measuring v%d (24s)...\n", version)
		e := measure(version, -1)
		if e.ID == "" {
			failures++
			if failures >= 3 {
				t.Fatal("three invalid measurements")
			}
			fmt.Println("Discarding both windows. No uncertain executions.")
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(10 * time.Second):
			}
			continue
		}
		failures = 0
		fmt.Printf("Ready v%d evidence %s until %s\n", version, e.ID, e.Windows[1].End.Add(5*time.Minute).Format(time.RFC3339))
		for {
			wait()
			enroll()
			if _, err := os.Stat(filepath.Join(dir, "finish")); err == nil {
				var verified bool
				if err := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM route_changes WHERE applied=$1 AND verification IS NOT NULL)", version).Scan(&verified); err != nil || !verified {
					t.Fatal("no verified change")
				}
				return
			}
			if err := s.Sync(ctx); err != nil {
				t.Fatal(err)
			}
			snap := s.Pool.Snapshot()
			if snap.Version != version {
				break
			}
			s.observe(time.Now(), snap, true)
			current := s.read()
			reason := freshnessReason(current, s.observationTime(time.Now()))
			if current.ID != e.ID && reason == "" {
				reason = "stale_evidence"
			}
			if reason != "" {
				fmt.Printf("Discarding both windows: %s. %s\n", reason, nextStep(reason))
				break
			}
		}
	}
}
