package qwen

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"

	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/dazhongzong/agentflow/internal/routing"
)

// Resident owns one sequential worker for a single model. Never
// reuse a pipe after an interrupted request: unread output could cross tenants.
type Resident struct {
	cmd    *exec.Cmd
	input  io.WriteCloser
	lines  *bufio.Scanner
	busy   atomic.Bool
	closed atomic.Bool
	once   sync.Once
	output *os.File
	exited chan struct{}
}

func (p *Provider) Start(ctx context.Context) (*Resident, error) {
	cmd := p.command(ctx)
	cmd.Args = append(cmd.Args, "resident")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, writer, err := os.Pipe()
	if err != nil {
		in.Close()
		return nil, err
	}

	cmd.Stdout = writer
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		writer.Close()
		return nil, err
	}
	writer.Close()
	w := &Resident{cmd: cmd, input: in, output: out, lines: bufio.NewScanner(out), exited: make(chan struct{})}
	// Reap even an idle worker that dies between two arrivals.
	go func() {
		_ = cmd.Wait()
		w.closed.Store(true)
		close(w.exited)
	}()
	var e event
	if !w.lines.Scan() || json.Unmarshal(w.lines.Bytes(), &e) != nil || !e.Ready {
		w.Close()
		return nil, model.ErrInvalidStream
	}
	return w, nil
}

func (w *Resident) Close() {
	w.once.Do(func() {
		w.closed.Store(true)
		_ = w.cmd.Process.Kill()
		_ = w.output.Close()
		<-w.exited
	})
}
func (w *Resident) Probe(ctx context.Context) error {
	if w.closed.Load() {
		return routing.ErrUnavailable
	}
	return ctx.Err()
}
func (w *Resident) Complete(ctx context.Context, r model.CompletionRequest) (model.CompletionResponse, error) {
	return complete(ctx, w, r)
}
func (w *Resident) OpenStream(ctx context.Context, r model.CompletionRequest) (model.Stream, error) {
	if w.closed.Load() || !w.busy.CompareAndSwap(false, true) {
		return nil, routing.ErrUnavailable
	}
	stop := context.AfterFunc(ctx, w.Close)
	endOpen := sync.OnceFunc(func() {
		if !stop() {
			w.Close()
		}
	})
	defer endOpen()
	if err := json.NewEncoder(w.input).Encode(r.Messages); err != nil {
		w.Close()
		return nil, model.ErrInvalidStream
	}
	return open(w.lines, func(clean bool) {
		endOpen()
		if !clean {
			w.Close()
		}
		w.busy.Store(false)
	})
}
