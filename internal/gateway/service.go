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
	"github.com/dazhongzong/agentflow/internal/routing"
)

var (
	ErrInvalid       = errors.New("invalid inference request")
	ErrModelNotFound = errors.New("model not found")
	ErrUnavailable   = routing.ErrUnavailable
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

type Call struct {
	Allowance    model.Allowance
	Model        string
	Stream       bool
	IncludeUsage bool
	request      model.CompletionRequest
	provider     model.Provider
}

func (s *Service) Prepare(tenant string, body io.Reader) (Call, error) {
	req, stream, usage, err := parse(body)
	if err != nil {
		return Call{}, err
	}
	binding, ok := s.registry.Lookup(tenant, req.Model)
	if !ok {
		return Call{}, ErrModelNotFound
	}
	logical := req.Model
	req.Model = binding.Upstream
	return Call{Allowance: binding.Allowance, Model: logical, Stream: stream, IncludeUsage: usage, request: req, provider: binding.Provider}, nil
}

func (c Call) OpenStream(ctx context.Context) (model.Stream, error) {
	if provider, ok := c.provider.(model.StreamingProvider); ok {
		return provider.OpenStream(ctx, c.request)
	}
	return nil, ErrUpstream
}

func (s *Service) Complete(ctx context.Context, prepared Call) (model.CompletionResponse, error) {
	call, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return model.CompletionResponse{}, errors.Join(err, model.ErrNotExecuted)
	}
	response, err := prepared.provider.Complete(call, prepared.request)
	if err != nil {
		response = model.CompletionResponse{}
	}
	safe := error(nil)
	if errors.Is(err, model.ErrNotExecuted) || errors.Is(err, ErrUnavailable) {
		safe = model.ErrNotExecuted
	}
	switch {
	case ctx.Err() != nil:
		return response, errors.Join(ctx.Err(), safe)
	case errors.Is(call.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		return response, errors.Join(ErrTimeout, safe)
	case errors.Is(err, model.ErrInputLimit):
		return model.CompletionResponse{}, err
	case errors.Is(err, ErrUnavailable):
		return model.CompletionResponse{}, ErrUnavailable
	case err != nil:
		return response, errors.Join(ErrUpstream, safe)
	default:
		return response, nil
	}
}

func parse(body io.Reader) (model.CompletionRequest, bool, bool, error) {
	var wire struct {
		Model         string          `json:"model"`
		Messages      []model.Message `json:"messages"`
		Stream        bool            `json:"stream"`
		StreamOptions *struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
	}
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		return model.CompletionRequest{}, false, false, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		if err == nil {
			return model.CompletionRequest{}, false, false, ErrInvalid
		}
		return model.CompletionRequest{}, false, false, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if (!wire.Stream && wire.StreamOptions != nil) || strings.TrimSpace(wire.Model) == "" {
		return model.CompletionRequest{}, false, false, ErrInvalid
	}
	hasUser := false
	for _, msg := range wire.Messages {
		switch msg.Role {
		case "user":
			hasUser = true
		case "system", "assistant":
		default:
			return model.CompletionRequest{}, false, false, ErrInvalid
		}
		if strings.TrimSpace(msg.Content) == "" {
			return model.CompletionRequest{}, false, false, ErrInvalid
		}
	}
	if !hasUser {
		return model.CompletionRequest{}, false, false, ErrInvalid
	}
	return model.CompletionRequest{Model: wire.Model, Messages: wire.Messages}, wire.Stream, wire.StreamOptions != nil && wire.StreamOptions.IncludeUsage, nil
}
