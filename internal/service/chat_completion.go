package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/qianhh/ai-gateway/internal/chat"
	"github.com/qianhh/ai-gateway/internal/provider"
)

// CompletionFailure identifies a safe chat completion failure class.
type CompletionFailure string

const (
	// CompletionFailureUpstreamFailure indicates an invalid or failed provider response.
	CompletionFailureUpstreamFailure CompletionFailure = "upstream_failure"
	// CompletionFailureUpstreamUnavailable indicates that the provider could not accept work.
	CompletionFailureUpstreamUnavailable CompletionFailure = "upstream_unavailable"
	// CompletionFailureUpstreamTimeout indicates that the provider did not respond in time.
	CompletionFailureUpstreamTimeout CompletionFailure = "upstream_timeout"
	// CompletionFailureUnsupported indicates that the provider lacks a requested capability.
	CompletionFailureUnsupported CompletionFailure = "unsupported_parameter"
)

// CompletionError contains a safe failure classification for the HTTP transport.
type CompletionError struct {
	Failure CompletionFailure
	// RetryAfter is forwarded only when the provider supplies a valid retry hint.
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
	// adapter sends normalized requests to a configured provider.
	adapter provider.Adapter
	// authorizer checks authenticated requests before provider invocation.
	authorizer ModelAuthorizer
}

// NewChatCompletionService creates a service backed by the given provider adapter.
func NewChatCompletionService(adapter provider.Adapter) *ChatCompletionService {
	return &ChatCompletionService{adapter: adapter}
}

// NewChatCompletionServiceWithAuthorizer creates a service that authorizes requests before provider invocation.
func NewChatCompletionServiceWithAuthorizer(adapter provider.Adapter, authorizer ModelAuthorizer) *ChatCompletionService {
	return &ChatCompletionService{adapter: adapter, authorizer: authorizer}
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
	PromptTokens            int                           `json:"prompt_tokens"`
	CompletionTokens        int                           `json:"completion_tokens"`
	TotalTokens             int                           `json:"total_tokens"`
	PromptTokensDetails     *chat.PromptTokensDetails     `json:"prompt_tokens_details,omitempty"`
	CompletionTokensDetails *chat.CompletionTokensDetails `json:"completion_tokens_details,omitempty"`
	Source                  chat.UsageSource              `json:"source,omitempty"`
	TokenizerIdentity       string                        `json:"tokenizer_identity,omitempty"`
	TokenizerVersion        string                        `json:"tokenizer_version,omitempty"`
}

// Complete executes and normalizes a non-streaming chat completion.
func (s *ChatCompletionService) Complete(ctx context.Context, request chat.CompletionRequest) (json.RawMessage, error) {
	if s.adapter == nil {
		return nil, &CompletionError{Failure: CompletionFailureUpstreamUnavailable}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.authorizeRequest(ctx, request); err != nil {
		return nil, err
	}
	if err := s.validateRequestCapabilities(request); err != nil {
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
			PromptTokens:            response.Usage.PromptTokens,
			CompletionTokens:        response.Usage.CompletionTokens,
			TotalTokens:             response.Usage.TotalTokens,
			PromptTokensDetails:     response.Usage.PromptTokensDetails,
			CompletionTokensDetails: response.Usage.CompletionTokensDetails,
			Source:                  normalizedUsageSource(response.Usage.Source),
			TokenizerIdentity:       response.Usage.TokenizerIdentity,
			TokenizerVersion:        response.Usage.TokenizerVersion,
		}
	}

	result, err := json.Marshal(normalized)
	if err != nil {
		return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure, cause: err}
	}
	return result, nil
}

// Stream executes a completion and returns normalized events until completion or cancellation.
func (s *ChatCompletionService) Stream(ctx context.Context, request chat.CompletionRequest) (<-chan chat.StreamEvent, error) {
	if s.adapter == nil {
		return nil, &CompletionError{Failure: CompletionFailureUpstreamUnavailable}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.authorizeRequest(ctx, request); err != nil {
		return nil, err
	}
	if err := s.validateRequestCapabilities(request); err != nil {
		return nil, err
	}

	streamCtx, cancelStream := context.WithCancel(ctx)
	events, err := s.adapter.Stream(streamCtx, request)
	if err != nil {
		cancelStream()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, classifyCompletionError(err)
	}

	normalized := make(chan chat.StreamEvent)
	go func() {
		defer close(normalized)
		defer cancelStream()
		argumentParts := make(map[string]string)
		var lastChunk *chat.StreamChunk
		usageSent := false
		includeUsage := request.IncludeUsage || (request.StreamOptions != nil && request.StreamOptions.IncludeUsage)
		doneSent := false
		for event := range events {
			if streamCtx.Err() != nil {
				return
			}
			switch event.Type {
			case provider.StreamEventChunk:
				if event.Chunk == nil {
					if !sendStreamEvent(streamCtx, normalized, chat.StreamEvent{Error: &CompletionError{Failure: CompletionFailureUpstreamFailure}}) {
						return
					}
					return
				}
				chunk, err := normalizeStreamChunk(event.Chunk, request.Model, argumentParts)
				if err != nil {
					if !sendStreamEvent(streamCtx, normalized, chat.StreamEvent{Error: err}) {
						return
					}
					return
				}
				lastChunk = chunk
				if !sendStreamEvent(streamCtx, normalized, chat.StreamEvent{Chunk: chunk}) {
					return
				}
			case provider.StreamEventUsage:
				if !includeUsage || usageSent {
					continue
				}
				if event.Usage == nil || !validNormalizedUsage(event.Usage) {
					if !sendStreamEvent(streamCtx, normalized, chat.StreamEvent{Error: &CompletionError{Failure: CompletionFailureUpstreamFailure}}) {
						return
					}
					return
				}
				usage := &chat.Usage{
					PromptTokens: event.Usage.PromptTokens, CompletionTokens: event.Usage.CompletionTokens, TotalTokens: event.Usage.TotalTokens,
					PromptTokensDetails:     event.Usage.PromptTokensDetails,
					CompletionTokensDetails: event.Usage.CompletionTokensDetails,
					Source:                  normalizedUsageSource(event.Usage.Source),
					TokenizerIdentity:       event.Usage.TokenizerIdentity,
					TokenizerVersion:        event.Usage.TokenizerVersion,
				}
				if lastChunk != nil {
					usageChunk := *lastChunk
					usageChunk.Choices = []chat.StreamChoice{}
					usageChunk.Usage = usage
					if !sendStreamEvent(streamCtx, normalized, chat.StreamEvent{Chunk: &usageChunk}) {
						return
					}
				} else {
					if !sendStreamEvent(streamCtx, normalized, chat.StreamEvent{Usage: usage}) {
						return
					}
				}
				usageSent = true
			case provider.StreamEventDone:
				if !doneSent {
					if !sendStreamEvent(streamCtx, normalized, chat.StreamEvent{Done: true}) {
						return
					}
					doneSent = true
				}
				return
			case provider.StreamEventError:
				if !sendStreamEvent(streamCtx, normalized, chat.StreamEvent{Error: classifyCompletionError(event.Error)}) {
					return
				}
				return
			default:
				if !sendStreamEvent(streamCtx, normalized, chat.StreamEvent{Error: &CompletionError{Failure: CompletionFailureUpstreamFailure}}) {
					return
				}
				return
			}
		}
		if !doneSent && streamCtx.Err() == nil {
			sendStreamEvent(streamCtx, normalized, chat.StreamEvent{Done: true})
		}
	}()
	return normalized, nil
}

func (s *ChatCompletionService) authorizeRequest(ctx context.Context, request chat.CompletionRequest) error {
	if request.Principal.KeyID == "" {
		return nil
	}
	if s.authorizer == nil {
		return ErrModelAuthorizationUnavailable
	}
	return s.authorizer.AuthorizeModel(ctx, request.Principal, request.Model)
}

// ErrModelAuthorizationUnavailable indicates that model authorization was not configured.
var ErrModelAuthorizationUnavailable = errors.New("model authorization unavailable")

func sendStreamEvent(ctx context.Context, events chan<- chat.StreamEvent, event chat.StreamEvent) bool {
	select {
	case events <- event:
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *ChatCompletionService) validateRequestCapabilities(request chat.CompletionRequest) error {
	toolFeaturesRequested := len(request.Tools) > 0 || len(request.ToolChoice) > 0 || request.ParallelToolCalls != nil
	if toolFeaturesRequested && !s.hasCapability(provider.CapabilityToolCalling) {
		return &CompletionError{Failure: CompletionFailureUnsupported}
	}
	if request.ResponseFormat != nil {
		var capability provider.Capability
		switch request.ResponseFormat.Type {
		case "json_object":
			capability = provider.CapabilityJSONMode
		case "json_schema":
			capability = provider.CapabilityJSONSchema
		default:
			return &CompletionError{Failure: CompletionFailureUnsupported}
		}
		if !s.hasCapability(capability) {
			return &CompletionError{Failure: CompletionFailureUnsupported}
		}
	}
	if request.Stream && !s.hasCapability(provider.CapabilityStreaming) {
		return &CompletionError{Failure: CompletionFailureUnsupported}
	}
	return nil
}

func (s *ChatCompletionService) hasCapability(wanted provider.Capability) bool {
	if s.adapter == nil {
		return false
	}
	for _, capability := range s.adapter.Capabilities() {
		if capability == wanted {
			return true
		}
	}
	return false
}

func normalizeStreamChunk(chunk *provider.StreamChunk, fallbackModel string, argumentParts map[string]string) (*chat.StreamChunk, error) {
	if strings.TrimSpace(chunk.ID) == "" || len(chunk.Choices) == 0 {
		return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure}
	}
	model := chunk.Model
	if strings.TrimSpace(model) == "" {
		model = fallbackModel
	}
	created := chunk.Created
	if created == 0 {
		created = time.Now().Unix()
	}

	indexes := make(map[int]struct{}, len(chunk.Choices))
	choices := make([]chat.StreamChoice, len(chunk.Choices))
	for i, choice := range chunk.Choices {
		if choice.Index < 0 {
			return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure}
		}
		if _, exists := indexes[choice.Index]; exists {
			return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure}
		}
		indexes[choice.Index] = struct{}{}
		if choice.Delta.Role != "" && choice.Delta.Role != "assistant" {
			return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure}
		}
		if choice.Delta.Content != nil {
			content := bytes.TrimSpace(choice.Delta.Content)
			if len(content) > 0 && !bytes.Equal(content, []byte("null")) {
				var text string
				if json.Unmarshal(content, &text) != nil {
					return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure}
				}
			}
		}

		for callIndex, call := range choice.Delta.ToolCalls {
			if call.Type != "" && call.Type != "function" {
				return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure}
			}
			if call.Index == nil {
				if len(choice.Delta.ToolCalls) == 1 {
					index := callIndex
					call.Index = &index
				} else {
					return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure}
				}
			}
			if *call.Index < 0 {
				return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure}
			}
			if call.Function.Name != "" && !validNormalizedFunctionName(call.Function.Name) {
				return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure}
			}
			key := fmt.Sprintf("%d:%d", choice.Index, *call.Index)
			argumentParts[key] += call.Function.Arguments
		}
		finishReason := normalizedFinishReason(choice.FinishReason)
		if finishReason != nil && *finishReason == "tool_calls" {
			prefix := fmt.Sprintf("%d:", choice.Index)
			foundArguments := false
			for key, arguments := range argumentParts {
				if strings.HasPrefix(key, prefix) {
					foundArguments = true
					if strings.TrimSpace(arguments) == "" || !json.Valid([]byte(arguments)) {
						return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure}
					}
				}
			}
			if !foundArguments {
				return nil, &CompletionError{Failure: CompletionFailureUpstreamFailure}
			}
		}
		choices[i] = chat.StreamChoice{
			Index:        choice.Index,
			Delta:        choice.Delta,
			FinishReason: finishReason,
		}
	}
	return &chat.StreamChunk{
		ID: chunk.ID, Object: "chat.completion.chunk", Created: created, Model: model, Choices: choices,
	}, nil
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
	if usage == nil {
		return false
	}
	if usage.PromptTokens < 0 || usage.CompletionTokens < 0 || usage.TotalTokens < 0 {
		return false
	}
	maxInt := int(^uint(0) >> 1)
	if usage.PromptTokens > maxInt-usage.CompletionTokens {
		return false
	}
	if usage.TotalTokens != usage.PromptTokens+usage.CompletionTokens {
		return false
	}
	if usage.PromptTokensDetails != nil {
		if usage.PromptTokensDetails.CachedTokens < 0 ||
			usage.PromptTokensDetails.CachedTokens > usage.PromptTokens {
			return false
		}
	}
	if usage.CompletionTokensDetails != nil {
		if usage.CompletionTokensDetails.ReasoningTokens < 0 ||
			usage.CompletionTokensDetails.ReasoningTokens > usage.CompletionTokens {
			return false
		}
	}

	switch normalizedUsageSource(usage.Source) {
	case chat.UsageSourceProviderReported:
		return usage.TokenizerIdentity == "" && usage.TokenizerVersion == ""
	case chat.UsageSourceEstimated:
		return strings.TrimSpace(usage.TokenizerIdentity) != "" &&
			strings.TrimSpace(usage.TokenizerVersion) != ""
	case chat.UsageSourceMissing:
		return usage.PromptTokens == 0 &&
			usage.CompletionTokens == 0 &&
			usage.TotalTokens == 0 &&
			usage.PromptTokensDetails == nil &&
			usage.CompletionTokensDetails == nil &&
			usage.TokenizerIdentity == "" &&
			usage.TokenizerVersion == ""
	default:
		return false
	}
}

func normalizedUsageSource(source chat.UsageSource) chat.UsageSource {
	if source == "" {
		return chat.UsageSourceProviderReported
	}
	return source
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
