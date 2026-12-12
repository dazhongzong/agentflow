package model

import (
	"context"
	"errors"
	"slices"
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

type Binding struct {
	Upstream string
	Provider Provider
}

type Registry struct {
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
	return &Registry{tenants: tenants}
}

func (r *Registry) IDs(tenant string) []string {
	allowed := r.tenants[tenant]
	ids := make([]string, 0, len(allowed))
	for id := range allowed {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (r *Registry) Lookup(tenant, id string) (Binding, bool) {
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
