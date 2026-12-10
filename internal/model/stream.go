package model

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	MaxSSELine  = 64 << 10
	MaxSSEEvent = 256 << 10
)

type StreamingProvider interface {
	OpenStream(context.Context, CompletionRequest) (Stream, error)
}

// Recv calls are sequential. Cancellation ends the stream. Close may run
// concurrently with Recv and must unblock pending reads.
type Stream interface {
	Recv(context.Context) (Chunk, error)
	Close() error
}

type Chunk struct {
	Role         string
	Content      string
	FinishReason string
	Usage        *Usage
	Done         bool
}

type sseStream struct {
	body      io.ReadCloser
	reader    *bufio.Reader
	done      bool
	closeOnce sync.Once
	closed    atomic.Bool
	closeErr  error
}

// NewSSEStream decodes OpenAI-style events. body.Close must be safe to call
// concurrently with Read and must unblock a pending read.
func NewSSEStream(body io.ReadCloser) Stream {
	return &sseStream{body: body, reader: bufio.NewReaderSize(body, MaxSSELine+2)}
}

func (s *sseStream) Close() error {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		s.closeErr = s.body.Close()
	})
	return s.closeErr
}

func (s *sseStream) Recv(ctx context.Context) (chunk Chunk, err error) {
	if err := ctx.Err(); err != nil {
		_ = s.Close()
		return Chunk{}, err
	}
	if s.closed.Load() {
		return Chunk{}, io.ErrClosedPipe
	}
	if s.done {
		return Chunk{}, io.EOF
	}
	cancelClosed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = s.Close()
		close(cancelClosed)
	})
	defer func() {
		if !stop() {
			<-cancelClosed
		}
		if cause := ctx.Err(); cause != nil {
			_ = s.Close()
			chunk, err = Chunk{}, cause
		} else if s.closed.Load() {
			chunk, err = Chunk{}, io.ErrClosedPipe
		}
	}()
	var payload bytes.Buffer
	size := 0
	hasData := false
	for {
		if err := ctx.Err(); err != nil {
			return Chunk{}, err
		}
		raw, err := s.reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			return Chunk{}, errors.New("SSE line exceeds limit")
		}
		if errors.Is(err, io.EOF) {
			return Chunk{}, io.ErrUnexpectedEOF
		}
		if err != nil {
			return Chunk{}, err
		}
		line := bytes.TrimSuffix(raw, []byte("\n"))
		line = bytes.TrimSuffix(line, []byte("\r"))
		if len(line) > MaxSSELine {
			return Chunk{}, errors.New("SSE line exceeds limit")
		}
		if len(line) == 0 {
			if !hasData {
				size = 0
				continue
			}
			if bytes.Equal(payload.Bytes(), []byte("[DONE]")) {
				s.done = true
				return Chunk{Done: true}, nil
			}
			return decodeChunk(payload.Bytes())
		}
		size += len(raw)
		if size > MaxSSEEvent {
			return Chunk{}, errors.New("SSE event exceeds limit")
		}
		field, value, _ := bytes.Cut(line, []byte(":"))
		if !bytes.Equal(field, []byte("data")) {
			continue
		}
		if hasData {
			payload.WriteByte('\n')
		}
		payload.Write(bytes.TrimPrefix(value, []byte(" ")))
		hasData = true
	}
}

func decodeChunk(data []byte) (Chunk, error) {
	var wire struct {
		Error   json.RawMessage
		Usage   *Usage
		Choices []struct {
			Index        int
			FinishReason string `json:"finish_reason"`
			Delta        struct {
				Role         string
				Content      string
				ToolCalls    json.RawMessage `json:"tool_calls"`
				FunctionCall json.RawMessage `json:"function_call"`
			}
		}
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return Chunk{}, err
	}
	if len(wire.Error) != 0 || len(wire.Choices) > 1 || (len(wire.Choices) == 0 && wire.Usage == nil) {
		return Chunk{}, errors.New("unsupported SSE chunk")
	}
	chunk := Chunk{Usage: wire.Usage}
	if len(wire.Choices) == 1 {
		choice := wire.Choices[0]
		if choice.Index != 0 || len(choice.Delta.ToolCalls) != 0 || len(choice.Delta.FunctionCall) != 0 ||
			choice.FinishReason == "tool_calls" || choice.FinishReason == "function_call" {
			return Chunk{}, errors.New("unsupported SSE choice")
		}
		chunk.Role = choice.Delta.Role
		chunk.Content = choice.Delta.Content
		chunk.FinishReason = choice.FinishReason
	}
	return chunk, nil
}

func (Mock) OpenStream(ctx context.Context, _ CompletionRequest) (Stream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return NewSSEStream(io.NopCloser(strings.NewReader(
		"data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n" +
			"data: {\"choices\":[{\"delta\":{\"content\":\"Mock \"}}]}\n\n" +
			"data: {\"choices\":[{\"delta\":{\"content\":\"response\"}}]}\n\n" +
			"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
			"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":2,\"total_tokens\":3}}\n\n" +
			"data: [DONE]\n\n"))), nil
}

// StreamEnd tracks whether a single-choice stream finishes before DONE. Usage, when
// supplied, belongs to the finish event or a separate event before DONE.
type StreamEnd struct {
	finished  bool
	usageSeen bool
}

func (s *StreamEnd) Accept(chunk Chunk) bool {
	if chunk.Done {
		return s.finished && chunk.Role == "" && chunk.Content == "" && chunk.FinishReason == "" && chunk.Usage == nil
	}
	if s.finished && (chunk.Role != "" || chunk.Content != "" || chunk.FinishReason != "") {
		return false
	}
	if chunk.FinishReason != "" {
		switch strings.TrimSpace(chunk.FinishReason) {
		case "", "tool_calls", "function_call":
			return false
		}
		s.finished = true
	}
	if chunk.Usage != nil {
		if !s.finished || s.usageSeen {
			return false
		}
		s.usageSeen = true
	}
	return true
}
