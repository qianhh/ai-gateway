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
	indexes := make(map[int]struct{}, len(response.Choices))
	for i, choice := range response.Choices {
		if choice.Index < 0 {
			return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure}
		}
		if _, exists := indexes[choice.Index]; exists {
			return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure}
		}
		indexes[choice.Index] = struct{}{}
		if !validNormalizedChoice(choice) {
			return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure}
		}
		finishReason := normalizedFinishReason(choice.FinishReason)
		normalized.Choices[i] = completionChoice{
			Index:        choice.Index,
			Message:      choice.Message,
			FinishReason: finishReason,
		}
	}
	if response.Usage != nil {
		if !validNormalizedUsage(response.Usage) {
			return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure}
		}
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

func validNormalizedChoice(choice provider.Choice) bool {
	message := choice.Message
	if message.Role != "assistant" {
		return false
	}

	content := strings.TrimSpace(string(message.Content))
	if content == "" {
		if len(message.ToolCalls) == 0 {
			return false
		}
	} else if content == "null" {
		if len(message.ToolCalls) == 0 {
			return false
		}
	} else {
		var text string
		if json.Unmarshal(message.Content, &text) != nil {
			return false
		}
	}

	for _, call := range message.ToolCalls {
		if call.Type != "function" ||
			strings.TrimSpace(call.ID) == "" ||
			!validNormalizedFunctionName(call.Function.Name) ||
			!json.Valid([]byte(call.Function.Arguments)) {
			return false
		}
	}
	return true
}

func validNormalizedFunctionName(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') ||
			r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func validNormalizedUsage(usage *provider.Usage) bool {
	if usage.PromptTokens < 0 || usage.CompletionTokens < 0 || usage.TotalTokens < 0 {
		return false
	}
	maxInt := int(^uint(0) >> 1)
	if usage.PromptTokens > maxInt-usage.CompletionTokens {
		return false
	}
	return usage.TotalTokens == usage.PromptTokens+usage.CompletionTokens
}

func normalizedFinishReason(reason *string) *string {
	if reason == nil {
		return nil
	}
	switch *reason {
	case "stop", "length", "tool_calls", "content_filter":
		return reason
	default:
		return nil
	}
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
