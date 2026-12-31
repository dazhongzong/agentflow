package model

import (
	"context"
	"errors"
	"slices"
	"sync"
)

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type CompletionRequest struct {
	Model    string
	Messages []Message
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type CompletionResponse struct {
	Content      string
	FinishReason string
	Usage        Usage
}

// ErrNotExecuted certifies the upstream did not execute the request.
var ErrNotExecuted = errors.New("provider did not execute request")

var ErrInvalidStream = errors.New("provider returned an invalid stream")

type Provider interface {
	Complete(context.Context, CompletionRequest) (CompletionResponse, error)
}

type Allowance struct{ RPM, TPM, Inflight int }

type Binding struct {
	Allowance Allowance
	Upstream  string
	Provider  Provider
}

type Registry struct {
	mu      sync.RWMutex
	mock    Binding
	managed bool
	tenants map[string]map[string]Binding
}

func NewRegistry(models map[string]Binding, grants map[string][]string) *Registry {
	tenants := make(map[string]map[string]Binding, len(grants))
	for tenant, ids := range grants {
		allowed := make(map[string]Binding, len(ids))
		for _, id := range ids {
			if binding, ok := models[id]; ok && binding.Provider != nil && binding.Upstream != "" {
				allowed[id] = binding
			}
		}
		tenants[tenant] = allowed
	}
	return &Registry{tenants: tenants, mock: models[MockID]}
}

func (r *Registry) IDs(tenant string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	allowed := r.tenants[tenant]
	ids := make([]string, 0, len(allowed))
	for id := range allowed {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (r *Registry) Lookup(tenant, id string) (Binding, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	binding, ok := r.tenants[tenant][id]
	return binding, ok
}

const (
	MockID     = "mock"
	QwenID     = "qwen3-0.6b"
	QwenInput  = 256
	QwenOutput = 32
)

var ErrInputLimit = errors.New("input exceeds token limit")

type Mock struct{}

func (Mock) Complete(ctx context.Context, _ CompletionRequest) (CompletionResponse, error) {
	if err := ctx.Err(); err != nil {
		return CompletionResponse{}, err
	}
	return CompletionResponse{Content: "Mock response", FinishReason: "stop", Usage: Usage{
		PromptTokens: 1, CompletionTokens: 2, TotalTokens: 3,
	}}, nil
}

const (
	Qwen17ID = "qwen3-1.7b"
	Qwen4ID  = "qwen3-4b"
)

func IsQwen(id string) bool { return id == QwenID || id == Qwen17ID || id == Qwen4ID }

// Publish replaces grants and limits together. Existing calls retain their original lease.
func (r *Registry) Publish(bindings map[string]Binding, grants map[string][]string, limits map[string]Allowance) {
	next := NewRegistry(bindings, grants)
	for tenant, entries := range next.tenants {
		for id, b := range entries {
			b.Allowance = limits[tenant]
			entries[id] = b
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.managed = true
	r.tenants = next.tenants
}

// GrantMock is only called after a demo tenant commits.
func (r *Registry) GrantMock(tenant string) {
	if r.mock.Provider == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.managed {
		return
	}
	if r.tenants[tenant] == nil {
		r.tenants[tenant] = map[string]Binding{}
	}
	r.tenants[tenant][MockID] = r.mock
}
