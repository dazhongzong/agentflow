// Package qwen runs local, single-slot workers for cold or resident inference.
package qwen

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/dazhongzong/agentflow/internal/routing"
)

//go:embed worker.py
var worker string

type Provider struct {
	cuda        bool
	python, dir string
	slot        chan struct{}
}

func New(python, dir string) (*Provider, error) {
	if !filepath.IsAbs(python) || !filepath.IsAbs(dir) {
		return nil, errors.New("absolute Qwen paths required")
	}
	weights := filepath.Join(dir, "model.safetensors")
	if _, err := os.Stat(weights); os.IsNotExist(err) {
		weights = filepath.Join(dir, "model.safetensors.index.json")
	}
	for _, path := range []string{python, weights, filepath.Join(dir, "tokenizer.json"), filepath.Join(dir, "config.json")} {
		if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
			return nil, errors.New("missing Qwen runtime or weights")
		}
	}
	return &Provider{python: python, dir: dir, slot: make(chan struct{}, 1)}, nil
}

type event struct {
	Prompt, Output  int
	Text, Finish    string
	Rejected, Ready bool
}
type stream struct {
	release        func(bool)
	lines          *bufio.Scanner
	once           sync.Once
	prompt         int
	finished, done bool
}

func (p *Provider) command(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, p.python, "-I", "-c", worker, p.dir, strconv.Itoa(model.QwenInput), strconv.Itoa(model.QwenOutput))
	cmd.Env = []string{"HF_HUB_OFFLINE=1", "CUDA_VISIBLE_DEVICES=", "TOKENIZERS_PARALLELISM=false", "PATH=/usr/bin:/bin"}
	if p.cuda {
		cmd.Env[1] = "CUDA_VISIBLE_DEVICES=0"
		cmd.Env = append(cmd.Env, "AF_DEVICE=cuda")
	}
	return cmd
}

func (p *Provider) OpenStream(ctx context.Context, r model.CompletionRequest) (model.Stream, error) {
	select {
	case p.slot <- struct{}{}:
	default:
		return nil, routing.ErrUnavailable
	}
	body, err := json.Marshal(r.Messages)
	if err != nil {
		<-p.slot
		return nil, model.ErrNotExecuted
	}
	cmd := p.command(ctx)
	cmd.Stdin = bytes.NewReader(body)
	out, err := cmd.StdoutPipe()
	if err != nil {
		<-p.slot
		return nil, model.ErrNotExecuted
	}
	if err = cmd.Start(); err != nil {
		<-p.slot
		return nil, model.ErrNotExecuted
	}
	return open(bufio.NewScanner(out), func(bool) {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		<-p.slot
	})
}
func open(lines *bufio.Scanner, release func(bool)) (model.Stream, error) {
	s := &stream{lines: lines, release: release}
	e, err := s.read()
	if err != nil || e.Prompt < 1 || e.Prompt > model.QwenInput {
		if e.Rejected && err == nil {
			release(true)
			return nil, errors.Join(model.ErrInputLimit, model.ErrNotExecuted)
		}
		s.Close()
		return nil, model.ErrInvalidStream
	}
	s.prompt = e.Prompt
	return s, nil
}

func (s *stream) read() (event, error) {
	var e event
	if !s.lines.Scan() || json.Unmarshal(s.lines.Bytes(), &e) != nil {
		return event{}, model.ErrInvalidStream
	}
	return e, nil
}

func (s *stream) Close() error {
	s.once.Do(func() {
		s.release(false)
	})
	return nil
}

func (s *stream) Recv(ctx context.Context) (model.Chunk, error) {
	if err := ctx.Err(); err != nil {
		return model.Chunk{}, err
	}
	if s.done {
		return model.Chunk{}, io.EOF
	}
	if s.finished {
		s.done = true
		return model.Chunk{Done: true}, nil
	}
	stop := context.AfterFunc(ctx, func() { s.Close() })
	defer stop()
	e, err := s.read()
	if err != nil {
		return model.Chunk{}, err
	}
	if e.Text != "" {
		return model.Chunk{Content: e.Text}, nil
	}
	if e.Output < 1 || e.Output > model.QwenOutput || (e.Finish != "length" && e.Finish != "stop") {
		return model.Chunk{}, model.ErrInvalidStream
	}
	// Reap the worker before the gateway can flush DONE. A sequential
	// request must not race a previous worker still holding the CPU slot.
	s.once.Do(func() { s.release(true) })
	s.finished = true
	return model.Chunk{FinishReason: e.Finish, Usage: &model.Usage{PromptTokens: s.prompt, CompletionTokens: e.Output, TotalTokens: s.prompt + e.Output}}, nil
}

func (p *Provider) Complete(ctx context.Context, r model.CompletionRequest) (model.CompletionResponse, error) {
	return complete(ctx, p, r)
}
func complete(ctx context.Context, p model.StreamingProvider, r model.CompletionRequest) (model.CompletionResponse, error) {
	s, err := p.OpenStream(ctx, r)
	if err != nil {
		return model.CompletionResponse{}, err
	}
	defer s.Close()
	var content strings.Builder
	for {
		c, err := s.Recv(ctx)
		if err != nil {
			return model.CompletionResponse{}, err
		}
		content.WriteString(c.Content)
		if c.Usage != nil {
			return model.CompletionResponse{Content: content.String(), FinishReason: c.FinishReason, Usage: *c.Usage}, nil
		}
	}
}
func (p *Provider) UseCUDA() { p.cuda = true }
