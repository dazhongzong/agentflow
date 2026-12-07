package model

import (
	"context"
	"slices"
)

// Provider implements non-streaming inference for a registered model.
type Provider interface {
	Complete(context.Context, []Message) (string, error)
}

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type Registry struct {
	providers map[string]Provider
}

func NewRegistry(providers map[string]Provider) *Registry {
	copy := make(map[string]Provider, len(providers))
	for id, provider := range providers {
		copy[id] = provider
	}
	return &Registry{providers: copy}
}

func (r *Registry) IDs() []string {
	ids := make([]string, 0, len(r.providers))
	for id := range r.providers {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (r *Registry) Lookup(id string) (Provider, bool) {
	provider, ok := r.providers[id]
	return provider, ok
}

const MockID = "mock"

type Mock struct{}

func (Mock) Complete(ctx context.Context, _ []Message) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "Mock response", nil
}
