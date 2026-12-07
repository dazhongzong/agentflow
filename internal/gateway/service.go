package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/dazhongzong/agentflow/internal/model"
)

var (
	ErrInvalid       = errors.New("invalid inference request")
	ErrModelNotFound = errors.New("model not found")
	ErrUpstream      = errors.New("provider request failed")
	ErrTimeout       = errors.New("provider timed out")
)

type Service struct {
	registry *model.Registry
	timeout  time.Duration
}

func NewService(registry *model.Registry, timeout time.Duration) *Service {
	return &Service{registry: registry, timeout: timeout}
}

func (s *Service) Models(tenant string) []string { return s.registry.IDs(tenant) }

func (s *Service) Complete(ctx context.Context, tenant string, body io.Reader) (string, model.CompletionResponse, error) {
	req, err := parse(body)
	if err != nil {
		return "", model.CompletionResponse{}, err
	}
	binding, ok := s.registry.Lookup(tenant, req.Model)
	if !ok {
		return "", model.CompletionResponse{}, ErrModelNotFound
	}
	logical := req.Model
	req.Model = binding.Upstream
	call, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return "", model.CompletionResponse{}, err
	}
	response, err := binding.Provider.Complete(call, req)
	switch {
	case ctx.Err() != nil:
		return "", model.CompletionResponse{}, ctx.Err()
	case errors.Is(call.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		return "", model.CompletionResponse{}, ErrTimeout
	case err != nil:
		return "", model.CompletionResponse{}, ErrUpstream
	default:
		return logical, response, nil
	}
}

func parse(body io.Reader) (model.CompletionRequest, error) {
	var wire struct {
		Model    string          `json:"model"`
		Messages []model.Message `json:"messages"`
		Stream   bool            `json:"stream"`
	}
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		return model.CompletionRequest{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		if err == nil {
			return model.CompletionRequest{}, ErrInvalid
		}
		return model.CompletionRequest{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if wire.Stream || strings.TrimSpace(wire.Model) == "" {
		return model.CompletionRequest{}, ErrInvalid
	}
	hasUser := false
	for _, msg := range wire.Messages {
		switch msg.Role {
		case "user":
			hasUser = true
		case "system", "assistant":
		default:
			return model.CompletionRequest{}, ErrInvalid
		}
		if strings.TrimSpace(msg.Content) == "" {
			return model.CompletionRequest{}, ErrInvalid
		}
	}
	if !hasUser {
		return model.CompletionRequest{}, ErrInvalid
	}
	return model.CompletionRequest{Model: wire.Model, Messages: wire.Messages}, nil
}
