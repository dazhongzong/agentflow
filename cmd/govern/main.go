package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/dazhongzong/agentflow/internal/config"
	"github.com/dazhongzong/agentflow/internal/governance"
	"github.com/dazhongzong/agentflow/internal/platform/db"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "governance command denied or unavailable")
		os.Exit(1)
	}
}
func run(args []string) error {
	if len(args) == 0 {
		return governance.Denied
	}
	action := args[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	switch action {
	case "init", "grant", "revoke":
		cfg, err := config.LoadDatabase()
		if err != nil {
			return err
		}
		pool, err := db.OpenPool(cfg)
		if err != nil {
			return err
		}
		defer pool.Close()
		switch {
		case action == "init" && len(args) == 1:
			_, err = pool.ExecContext(ctx, "INSERT INTO route_versions(version,a,b) VALUES(1,2,1) ON CONFLICT DO NOTHING")
		case action == "grant" && len(args) == 3:
			var id, token string
			id, token, err = governance.Enroll(ctx, pool, args[1], args[2])
			if err == nil {
				fmt.Println(id, token)
			}
		case action == "revoke" && len(args) == 2:
			_, err = pool.ExecContext(ctx, "UPDATE route_grants SET revoked=true WHERE id=$1", args[1])
		default:
			return governance.Denied
		}
		return err
	case "get_route", "compare_instances", "evaluate_weights", "submit_proposal":
		if len(args) != 1 {
			return governance.Denied
		}
		var in governance.Input
		if action == "evaluate_weights" || action == "submit_proposal" {
			d := json.NewDecoder(os.Stdin)
			d.DisallowUnknownFields()
			if d.Decode(&in) != nil {
				return governance.Denied
			}
		}
		r, err := governance.Call(ctx, os.Getenv("AF_HTTP_ADDR"), os.Getenv("AF_DELEGATION"), action, in)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(r)
	case "get_change", "approve", "reject", "apply", "verify":
		if len(args) != 2 {
			return governance.Denied
		}
		in := governance.Input{ID: args[1]}
		call := func(name string) (governance.Reply, error) {
			return governance.Call(ctx, os.Getenv("AF_HTTP_ADDR"), os.Getenv("AF_OPERATOR"), name, in)
		}
		r, err := call("get_change")
		if err != nil || r.Change == nil {
			return governance.Denied
		}
		c := r.Change
		fmt.Printf("shared route pool, all tenants. current %+v, change %s base %d -> a=%d b=%d rollback=%t recovery=%t expiry=%s\n", r.Route, c.ID, c.Base, c.A, c.B, c.Rollback, c.Recovery, c.Expires)
		if action != "get_change" {
			fmt.Printf("proposer grant %s, target v%d, evidence %s (latest %s)\n", c.ProposerGrant, r.Target, c.Evidence.ID, r.Evidence.ID)
			for _, w := range c.Evidence.Windows {
				fmt.Printf("end %s, successful SSE %d/%d, first upstream P95 %d/%d ms, peak slots %d/%d, errors %d, invalid %t\n", w.End, w.A.Success, w.B.Success, w.A.FirstP95MS, w.B.FirstP95MS, w.A.Peak, w.B.Peak, w.Errors, w.Invalid)
			}
			if c.Evidence.QwenDemo {
				fmt.Println("Qwen A injected +750ms")
				if action == "verify" {
					fmt.Printf("post-change evidence deadline %s\n", r.Evidence.Windows[1].End.Add(5*time.Minute).Local())
				} else if !c.Rollback && !c.Recovery && action != "reject" {
					fmt.Printf("baseline evidence deadline %s (proposal expiry also applies)\n", c.Evidence.Windows[1].End.Add(5*time.Minute).Local())
				}
			}
			fmt.Printf("Type %s %s to confirm: ", action, c.ID)
			line, err := bufio.NewReader(os.Stdin).ReadString('\n')
			if err != nil || line != action+" "+c.ID+"\n" {
				return governance.Denied
			}
			r, err = call(action)
			if err != nil {
				return err
			}
		}
		if c.Evidence.QwenDemo {
			fmt.Printf("change=%s approved=%t rejected=%t applied=v%d verified=%t\n", c.ID, r.Change.Approved, r.Change.Rejected, r.Change.Applied, len(r.Change.Verification) > 0)
			return nil
		}
		return json.NewEncoder(os.Stdout).Encode(r.Change)
	}
	return governance.Denied
}
