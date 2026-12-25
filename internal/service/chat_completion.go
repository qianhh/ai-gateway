package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/qianhh/ai-gateway/internal/chat"
	"github.com/qianhh/ai-gateway/internal/provider"
)

// CompletionFailure identifies a safe chat completion failure class.
type CompletionFailure string

const (
	CompletionFailureUpstreamFailure     CompletionFailure = "upstream_failure"
	CompletionFailureUpstreamUnavailable CompletionFailure = "upstream_unavailable"
	CompletionFailureUpstreamTimeout     CompletionFailure = "upstream_timeout"
)

// CompletionError contains a safe failure classification for the HTTP transport.
type CompletionError struct {
	Failure    CompletionFailure
	RetryAfter string
	cause      error
}

// Error returns a stable description without exposing provider details.
func (e *CompletionError) Error() string {
	if e == nil {
		return ""
	}
	return "chat completion " + string(e.Failure)
}

// Unwrap preserves provider cancellation and deadline errors for callers.
func (e *CompletionError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// ChatCompletionService executes non-streaming chat completions with a provider adapter.
type ChatCompletionService struct {
	adapter provider.Adapter
}

// NewChatCompletionService creates a service backed by the given provider adapter.
func NewChatCompletionService(adapter provider.Adapter) *ChatCompletionService {
	return &ChatCompletionService{adapter: adapter}
}

type completionResponse struct {
	ID      string             `json:"id"`
	Object  string             `json:"object"`
	Created int64              `json:"created"`
	Model   string             `json:"model"`
	Choices []completionChoice `json:"choices"`
	Usage   *completionUsage   `json:"usage,omitempty"`
}

type completionChoice struct {
	Index        int          `json:"index"`
	Message      chat.Message `json:"message"`
	FinishReason *string      `json:"finish_reason"`
}

type completionUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// Complete executes and normalizes a non-streaming chat completion.
func (s *ChatCompletionService) Complete(ctx context.Context, request chat.CompletionRequest) (json.RawMessage, error) {
	if s.adapter == nil {
		return nil, &CompletionError{Failure: CompletionFailureUpstreamUnavailable}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	response, err := s.adapter.Complete(ctx, request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, classifyCompletionError(err)
	}

	if strings.TrimSpace(response.ID) == "" || len(response.Choices) == 0 {
		return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure}
	}

	model := response.Model
	if strings.TrimSpace(model) == "" {
		model = request.Model
	}
	created := response.Created
	if created == 0 {
		created = time.Now().Unix()
	}

	normalized := completionResponse{
		ID:      response.ID,
		Object:  "chat.completion",
		Created: created,
		Model:   model,
		Choices: make([]completionChoice, len(response.Choices)),
	}
	for i, choice := range response.Choices {
		if choice.Message.Role != "assistant" || (len(choice.Message.Content) > 0 && !json.Valid(choice.Message.Content)) {
			return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure}
		}
		normalized.Choices[i] = completionChoice{
			Index:        choice.Index,
			Message:      choice.Message,
			FinishReason: choice.FinishReason,
		}
	}
	if response.Usage != nil {
		normalized.Usage = &completionUsage{
			PromptTokens:     response.Usage.PromptTokens,
			CompletionTokens: response.Usage.CompletionTokens,
			TotalTokens:      response.Usage.TotalTokens,
		}
	}

	result, err := json.Marshal(normalized)
	if err != nil {
		return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure, cause: err}
	}
	return result, nil
}

func classifyCompletionError(err error) *CompletionError {
	completionErr := &CompletionError{Failure: CompletionFailureUpstreamFailure, cause: err}
	if providerErr, ok := provider.IsProviderError(err); ok {
		completionErr.RetryAfter = providerErr.RetryAfter
		switch providerErr.Kind {
		case provider.FailureNotSent, provider.FailureUnavailable:
			completionErr.Failure = CompletionFailureUpstreamUnavailable
		case provider.FailureTimeout:
			completionErr.Failure = CompletionFailureUpstreamTimeout
		}
		return completionErr
	}
	if errors.Is(err, context.DeadlineExceeded) {
		completionErr.Failure = CompletionFailureUpstreamTimeout
	}
	return completionErr
}
