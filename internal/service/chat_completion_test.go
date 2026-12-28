package service

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/qianhh/ai-gateway/internal/chat"
	"github.com/qianhh/ai-gateway/internal/provider"
)

type recordingAdapter struct {
	provider.Adapter
	request chat.CompletionRequest
	calls   int
}

type failingAdapter struct {
	provider.Adapter
	err error
}

func (a *recordingAdapter) Complete(ctx context.Context, request provider.Request) (provider.Response, error) {
	a.calls++
	a.request = request
	return a.Adapter.Complete(ctx, request)
}

func (a *recordingAdapter) Stream(ctx context.Context, request provider.Request) (<-chan provider.StreamEvent, error) {
	a.calls++
	a.request = request
	return a.Adapter.Stream(ctx, request)
}

func (a *failingAdapter) Complete(context.Context, provider.Request) (provider.Response, error) {
	return provider.Response{}, a.err
}

type capabilityAdapter struct {
	provider.Adapter
	capabilities []provider.Capability
}

func (a *capabilityAdapter) Capabilities() []provider.Capability {
	return a.capabilities
}

func TestChatCompletionServiceCompleteNormalizesResponse(t *testing.T) {
	fake := provider.NewFakeAdapter(provider.FakeSuccess)
	fake.CompleteResponse = provider.Response{
		ID:    "chatcmpl-provider",
		Model: "",
		Choices: []provider.Choice{{
			Index:        0,
			Message:      provider.Message{Role: "assistant", Content: json.RawMessage(`"hello"`)},
			FinishReason: stringPointer("stop"),
		}},
	}
	adapter := &recordingAdapter{Adapter: fake}
	service := NewChatCompletionService(adapter)
	request := chat.CompletionRequest{
		RequestID:           "req-1",
		Model:               "logical-model",
		Messages:            []chat.Message{{Role: "user", Content: json.RawMessage(`"hello"`)}},
		Temperature:         floatPointer(0.5),
		MaxCompletionTokens: intPointer(64),
	}

	start := time.Now().Unix()
	result, err := service.Complete(context.Background(), request)
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if !reflect.DeepEqual(adapter.request, request) {
		t.Fatalf("adapter request = %#v, want %#v", adapter.request, request)
	}

	var response struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		Created int64  `json:"created"`
		Model   string `json:"model"`
		Choices []struct {
			Index        int          `json:"index"`
			Message      chat.Message `json:"message"`
			FinishReason *string      `json:"finish_reason"`
		} `json:"choices"`
		Usage map[string]int `json:"usage"`
	}
	if err := json.Unmarshal(result, &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.ID != "chatcmpl-provider" || response.Object != "chat.completion" ||
		response.Model != "logical-model" || response.Created < start || response.Created > time.Now().Unix() {
		t.Errorf("normalized response header = %#v", response)
	}
	if len(response.Choices) != 1 || response.Choices[0].Index != 0 ||
		response.Choices[0].Message.Role != "assistant" || response.Choices[0].FinishReason == nil ||
		*response.Choices[0].FinishReason != "stop" {
		t.Errorf("normalized choices = %#v", response.Choices)
	}
	if response.Usage != nil {
		t.Errorf("usage = %#v, want omitted when unavailable", response.Usage)
	}
}

func TestChatCompletionServiceCompletePreservesUsageAndProviderModel(t *testing.T) {
	fake := provider.NewFakeAdapter(provider.FakeSuccess)
	fake.CompleteResponse.Model = "normalized-model"
	fake.CompleteResponse.Created = 123
	fake.CompleteResponse.Usage = &provider.Usage{
		PromptTokens:            3,
		CompletionTokens:        2,
		TotalTokens:             5,
		PromptTokensDetails:     &chat.PromptTokensDetails{CachedTokens: 1},
		CompletionTokensDetails: &chat.CompletionTokensDetails{ReasoningTokens: 1},
		Source:                  chat.UsageSourceProviderReported,
	}
	result, err := NewChatCompletionService(fake).Complete(context.Background(), chat.CompletionRequest{Model: "logical-model"})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}

	var response struct {
		Created int64  `json:"created"`
		Model   string `json:"model"`
		Usage   struct {
			PromptTokens            int                           `json:"prompt_tokens"`
			CompletionTokens        int                           `json:"completion_tokens"`
			TotalTokens             int                           `json:"total_tokens"`
			PromptTokensDetails     *chat.PromptTokensDetails     `json:"prompt_tokens_details"`
			CompletionTokensDetails *chat.CompletionTokensDetails `json:"completion_tokens_details"`
			Source                  chat.UsageSource              `json:"source"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(result, &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.Created != 123 || response.Model != "normalized-model" {
		t.Errorf("normalized response = %#v", response)
	}
	if response.Usage.PromptTokens != 3 || response.Usage.CompletionTokens != 2 || response.Usage.TotalTokens != 5 {
		t.Errorf("usage = %#v", response.Usage)
	}
	if response.Usage.Source != chat.UsageSourceProviderReported ||
		response.Usage.PromptTokensDetails == nil ||
		response.Usage.PromptTokensDetails.CachedTokens != 1 ||
		response.Usage.CompletionTokensDetails == nil ||
		response.Usage.CompletionTokensDetails.ReasoningTokens != 1 {
		t.Errorf("usage metadata = %#v", response.Usage)
	}
}

func TestChatCompletionServiceUsageSourceSemantics(t *testing.T) {
	tests := []struct {
		name       string
		usage      *provider.Usage
		wantError  bool
		wantSource chat.UsageSource
	}{
		{
			name: "estimated usage",
			usage: &provider.Usage{
				PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5,
				Source:            chat.UsageSourceEstimated,
				TokenizerIdentity: "cl100k_base", TokenizerVersion: "2024-01",
			},
			wantSource: chat.UsageSourceEstimated,
		},
		{
			name:       "missing usage",
			usage:      &provider.Usage{Source: chat.UsageSourceMissing},
			wantSource: chat.UsageSourceMissing,
		},
		{
			name: "estimated usage missing tokenizer",
			usage: &provider.Usage{
				PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5,
				Source: chat.UsageSourceEstimated,
			},
			wantError: true,
		},
		{
			name: "missing usage with counts",
			usage: &provider.Usage{
				PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2,
				Source: chat.UsageSourceMissing,
			},
			wantError: true,
		},
		{
			name: "provider usage with tokenizer attribution",
			usage: &provider.Usage{
				PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5,
				Source:            chat.UsageSourceProviderReported,
				TokenizerIdentity: "cl100k_base", TokenizerVersion: "2024-01",
			},
			wantError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := provider.NewFakeAdapter(provider.FakeSuccess)
			fake.CompleteResponse.Usage = tt.usage
			result, err := NewChatCompletionService(fake).Complete(context.Background(), chat.CompletionRequest{Model: "m"})
			if tt.wantError {
				var completionErr *CompletionError
				if !errors.As(err, &completionErr) || completionErr.Failure != CompletionFailureUpstreamFailure {
					t.Fatalf("Complete() error = %T %v, want upstream failure", err, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Complete() error = %v", err)
			}
			var response struct {
				Usage struct {
					Source            chat.UsageSource `json:"source"`
					TokenizerIdentity string           `json:"tokenizer_identity"`
					TokenizerVersion  string           `json:"tokenizer_version"`
				} `json:"usage"`
			}
			if err := json.Unmarshal(result, &response); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if response.Usage.Source != tt.wantSource {
				t.Errorf("usage source = %q, want %q", response.Usage.Source, tt.wantSource)
			}
			if tt.name == "estimated usage" &&
				(response.Usage.TokenizerIdentity != "cl100k_base" || response.Usage.TokenizerVersion != "2024-01") {
				t.Errorf("estimated tokenizer = %q/%q", response.Usage.TokenizerIdentity, response.Usage.TokenizerVersion)
			}
		})
	}
}

func TestChatCompletionServiceRejectsMalformedProviderResponses(t *testing.T) {
	tests := []struct {
		name     string
		response provider.Response
	}{
		{
			name:     "missing ID",
			response: provider.Response{Choices: []provider.Choice{{Message: provider.Message{Role: "assistant"}}}},
		},
		{
			name:     "missing choices",
			response: provider.Response{ID: "chatcmpl-provider"},
		},
		{
			name: "invalid content",
			response: provider.Response{
				ID: "chatcmpl-provider",
				Choices: []provider.Choice{{Message: provider.Message{
					Role: "assistant", Content: json.RawMessage(`not-json`),
				}}},
			},
		},
		{
			name: "invalid message role",
			response: provider.Response{
				ID:      "chatcmpl-provider",
				Choices: []provider.Choice{{Message: provider.Message{Role: "user"}}},
			},
		},
		{
			name: "negative choice index",
			response: provider.Response{
				ID: "chatcmpl-provider",
				Choices: []provider.Choice{{
					Index: -1,
					Message: provider.Message{
						Role: "assistant", Content: json.RawMessage(`"hello"`),
					},
				}},
			},
		},
		{
			name: "duplicate choice index",
			response: provider.Response{
				ID: "chatcmpl-provider",
				Choices: []provider.Choice{
					{Index: 0, Message: provider.Message{Role: "assistant", Content: json.RawMessage(`"one"`)}},
					{Index: 0, Message: provider.Message{Role: "assistant", Content: json.RawMessage(`"two"`)}},
				},
			},
		},
		{
			name: "negative prompt usage",
			response: provider.Response{
				ID:      "chatcmpl-provider",
				Choices: []provider.Choice{{Message: provider.Message{Role: "assistant", Content: json.RawMessage(`"hello"`)}}},
				Usage:   &provider.Usage{PromptTokens: -1, CompletionTokens: 2, TotalTokens: 1},
			},
		},
		{
			name: "negative completion usage",
			response: provider.Response{
				ID:      "chatcmpl-provider",
				Choices: []provider.Choice{{Message: provider.Message{Role: "assistant", Content: json.RawMessage(`"hello"`)}}},
				Usage:   &provider.Usage{PromptTokens: 3, CompletionTokens: -1, TotalTokens: 2},
			},
		},
		{
			name: "negative total usage",
			response: provider.Response{
				ID:      "chatcmpl-provider",
				Choices: []provider.Choice{{Message: provider.Message{Role: "assistant", Content: json.RawMessage(`"hello"`)}}},
				Usage:   &provider.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: -5},
			},
		},
		{
			name: "inconsistent usage total",
			response: provider.Response{
				ID:      "chatcmpl-provider",
				Choices: []provider.Choice{{Message: provider.Message{Role: "assistant", Content: json.RawMessage(`"hello"`)}}},
				Usage:   &provider.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 6},
			},
		},
		{
			name: "invalid tool call type",
			response: provider.Response{
				ID: "chatcmpl-provider",
				Choices: []provider.Choice{{
					Message: provider.Message{
						Role: "assistant",
						ToolCalls: []provider.ToolCall{{
							ID: "call-1", Type: "other",
							Function: provider.ToolCallFunction{Name: "lookup", Arguments: `{"q":"hi"}`},
						}},
					},
				}},
			},
		},
		{
			name: "invalid tool call id",
			response: provider.Response{
				ID: "chatcmpl-provider",
				Choices: []provider.Choice{{
					Message: provider.Message{
						Role: "assistant",
						ToolCalls: []provider.ToolCall{{
							ID: " ", Type: "function",
							Function: provider.ToolCallFunction{Name: "lookup", Arguments: `{"q":"hi"}`},
						}},
					},
				}},
			},
		},
		{
			name: "invalid tool call name",
			response: provider.Response{
				ID: "chatcmpl-provider",
				Choices: []provider.Choice{{
					Message: provider.Message{
						Role: "assistant",
						ToolCalls: []provider.ToolCall{{
							ID: "call-1", Type: "function",
							Function: provider.ToolCallFunction{Name: "lookup q", Arguments: `{"q":"hi"}`},
						}},
					},
				}},
			},
		},
		{
			name: "invalid tool call arguments",
			response: provider.Response{
				ID: "chatcmpl-provider",
				Choices: []provider.Choice{{
					Message: provider.Message{
						Role: "assistant",
						ToolCalls: []provider.ToolCall{{
							ID: "call-1", Type: "function",
							Function: provider.ToolCallFunction{Name: "lookup", Arguments: `not-json`},
						}},
					},
				}},
			},
		},
		{
			name: "missing assistant content",
			response: provider.Response{
				ID: "chatcmpl-provider",
				Choices: []provider.Choice{{
					Message: provider.Message{Role: "assistant"},
				}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := provider.NewFakeAdapter(provider.FakeSuccess)
			fake.CompleteResponse = tt.response
			_, err := NewChatCompletionService(fake).Complete(context.Background(), chat.CompletionRequest{Model: "m"})
			var completionErr *CompletionError
			if !errors.As(err, &completionErr) || completionErr.Failure != CompletionFailureUpstreamFailure {
				t.Fatalf("Complete() error = %T %v, want upstream failure", err, err)
			}
		})
	}
}

func TestChatCompletionServicePreservesEstimatedStreamUsage(t *testing.T) {
	fake := provider.NewFakeAdapter(provider.FakeSuccess)
	fake.StreamEvents = []provider.StreamEvent{
		{
			Type: provider.StreamEventChunk,
			Chunk: &provider.StreamChunk{
				ID: "chatcmpl-stream", Object: "chat.completion.chunk", Model: "m",
				Choices: []provider.StreamChoice{{
					Index: 0,
					Delta: provider.Message{Role: "assistant", Content: json.RawMessage(`"hello"`)},
				}},
			},
		},
		{
			Type: provider.StreamEventUsage,
			Usage: &provider.Usage{
				PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5,
				PromptTokensDetails: &chat.PromptTokensDetails{CachedTokens: 1},
				Source:              chat.UsageSourceEstimated,
				TokenizerIdentity:   "cl100k_base", TokenizerVersion: "2024-01",
			},
		},
		{Type: provider.StreamEventDone},
	}

	events, err := NewChatCompletionService(fake).Stream(context.Background(), chat.CompletionRequest{
		Model:        "m",
		Stream:       true,
		IncludeUsage: true,
	})
	if err != nil {
		t.Fatalf("Stream() error = %v", err)
	}
	for event := range events {
		if event.Error != nil {
			t.Fatalf("stream event error = %v", event.Error)
		}
		if event.Chunk != nil && event.Chunk.Usage != nil {
			usage := event.Chunk.Usage
			if usage.Source != chat.UsageSourceEstimated ||
				usage.TokenizerIdentity != "cl100k_base" ||
				usage.TokenizerVersion != "2024-01" ||
				usage.PromptTokensDetails == nil ||
				usage.PromptTokensDetails.CachedTokens != 1 {
				t.Errorf("stream usage = %#v", usage)
			}
			return
		}
	}
	t.Fatal("stream did not emit usage")
}

func TestChatCompletionServiceNormalizesStreamTerminalEvents(t *testing.T) {
	validUsage := &provider.Usage{
		PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5,
		Source: chat.UsageSourceProviderReported,
	}
	validChunk := &provider.StreamChunk{
		ID: "chatcmpl-stream", Object: "chat.completion.chunk", Model: "m",
		Choices: []provider.StreamChoice{{
			Index: 0,
			Delta: provider.Message{Role: "assistant", Content: json.RawMessage(`"hello"`)},
		}},
	}

	tests := []struct {
		name      string
		events    []provider.StreamEvent
		include   bool
		wantUsage int
		wantDone  int
		wantError bool
	}{
		{
			name: "completion and usage",
			events: []provider.StreamEvent{
				{Type: provider.StreamEventChunk, Chunk: validChunk},
				{Type: provider.StreamEventUsage, Usage: validUsage},
				{Type: provider.StreamEventDone},
			},
			include:   true,
			wantUsage: 1,
			wantDone:  1,
		},
		{
			name: "usage omitted when not requested",
			events: []provider.StreamEvent{
				{Type: provider.StreamEventChunk, Chunk: validChunk},
				{Type: provider.StreamEventUsage, Usage: validUsage},
				{Type: provider.StreamEventDone},
			},
			wantDone: 1,
		},
		{
			name: "duplicate usage and terminal markers",
			events: []provider.StreamEvent{
				{Type: provider.StreamEventChunk, Chunk: validChunk},
				{Type: provider.StreamEventUsage, Usage: validUsage},
				{Type: provider.StreamEventUsage, Usage: validUsage},
				{Type: provider.StreamEventDone},
				{Type: provider.StreamEventDone},
			},
			include:   true,
			wantUsage: 1,
			wantDone:  1,
		},
		{
			name: "clean close synthesizes done",
			events: []provider.StreamEvent{
				{Type: provider.StreamEventChunk, Chunk: validChunk},
			},
			wantDone: 1,
		},
		{
			name: "provider error has no done",
			events: []provider.StreamEvent{
				{Type: provider.StreamEventChunk, Chunk: validChunk},
				{Type: provider.StreamEventError, Error: provider.NewProviderError(provider.FailureUnavailable, provider.ExecutionExecuted, nil)},
			},
			wantError: true,
		},
		{
			name: "malformed chunk has no done",
			events: []provider.StreamEvent{
				{Type: provider.StreamEventChunk},
			},
			wantError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := provider.NewFakeAdapter(provider.FakeSuccess)
			fake.StreamEvents = tt.events
			events, err := NewChatCompletionService(fake).Stream(context.Background(), chat.CompletionRequest{
				Model: "m", Stream: true, IncludeUsage: tt.include,
			})
			if err != nil {
				t.Fatalf("Stream() error = %v", err)
			}

			usageCount := 0
			doneCount := 0
			errorCount := 0
			for event := range events {
				if event.Error != nil {
					errorCount++
				}
				if event.Done {
					doneCount++
				}
				if event.Chunk != nil && event.Chunk.Usage != nil {
					usageCount++
				}
				if event.Usage != nil {
					usageCount++
				}
			}
			if usageCount != tt.wantUsage {
				t.Errorf("usage count = %d, want %d", usageCount, tt.wantUsage)
			}
			if doneCount != tt.wantDone {
				t.Errorf("done count = %d, want %d", doneCount, tt.wantDone)
			}
			if (errorCount > 0) != tt.wantError {
				t.Errorf("error count = %d, wantError = %v", errorCount, tt.wantError)
			}
		})
	}
}

func TestChatCompletionServiceNormalizesToolCallsAndFinishReasons(t *testing.T) {
	tests := []struct {
		name         string
		finishReason *string
		wantFinish   *string
	}{
		{name: "stop", finishReason: stringPointer("stop"), wantFinish: stringPointer("stop")},
		{name: "length", finishReason: stringPointer("length"), wantFinish: stringPointer("length")},
		{name: "tool calls", finishReason: stringPointer("tool_calls"), wantFinish: stringPointer("tool_calls")},
		{name: "content filter", finishReason: stringPointer("content_filter"), wantFinish: stringPointer("content_filter")},
		{name: "unsupported", finishReason: stringPointer("provider_specific"), wantFinish: nil},
		{name: "missing", finishReason: nil, wantFinish: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := provider.NewFakeAdapter(provider.FakeSuccess)
			fake.CompleteResponse = provider.Response{
				ID: "chatcmpl-provider",
				Choices: []provider.Choice{{
					Index: 0,
					Message: provider.Message{
						Role: "assistant",
						ToolCalls: []provider.ToolCall{{
							ID:   "call-1",
							Type: "function",
							Function: provider.ToolCallFunction{
								Name: "lookup", Arguments: `{"q":"hi"}`,
							},
						}},
					},
					FinishReason: tt.finishReason,
				}},
			}

			result, err := NewChatCompletionService(fake).Complete(context.Background(), chat.CompletionRequest{Model: "m"})
			if err != nil {
				t.Fatalf("Complete() error = %v", err)
			}
			var response struct {
				Choices []struct {
					FinishReason *string `json:"finish_reason"`
				} `json:"choices"`
			}
			if err := json.Unmarshal(result, &response); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if len(response.Choices) != 1 {
				t.Fatalf("choice count = %d, want 1", len(response.Choices))
			}
			got := response.Choices[0].FinishReason
			if tt.wantFinish == nil {
				if got != nil {
					t.Errorf("finish_reason = %q, want omitted", *got)
				}
			} else if got == nil || *got != *tt.wantFinish {
				t.Errorf("finish_reason = %v, want %q", got, *tt.wantFinish)
			}
		})
	}
}

func TestChatCompletionServiceClassifiesProviderErrors(t *testing.T) {
	tests := []struct {
		name     string
		scenario provider.FakeScenario
		failure  CompletionFailure
	}{
		{name: "rejected", scenario: provider.FakeRejected, failure: CompletionFailureUpstreamFailure},
		{name: "timeout", scenario: provider.FakeTimeout, failure: CompletionFailureUpstreamTimeout},
		{name: "unavailable before send", scenario: provider.FakeNotSent, failure: CompletionFailureUpstreamUnavailable},
		{name: "ambiguous", scenario: provider.FakeAmbiguous, failure: CompletionFailureUpstreamFailure},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewChatCompletionService(provider.NewFakeAdapter(tt.scenario)).Complete(
				context.Background(), chat.CompletionRequest{Model: "m"},
			)
			var completionErr *CompletionError
			if !errors.As(err, &completionErr) || completionErr.Failure != tt.failure {
				t.Fatalf("Complete() error = %T %v, want failure %q", err, err, tt.failure)
			}
		})
	}
}

func TestChatCompletionServicePreservesRetryAfterWithoutExposingProviderError(t *testing.T) {
	providerErr := provider.NewProviderError(
		provider.FailureUnavailable,
		provider.ExecutionNotSent,
		errors.New("credential=secret provider body"),
	)
	providerErr.RetryAfter = "45"
	adapter := &failingAdapter{
		Adapter: provider.NewFakeAdapter(provider.FakeSuccess),
		err:     providerErr,
	}

	_, err := NewChatCompletionService(adapter).Complete(
		context.Background(), chat.CompletionRequest{Model: "m"},
	)
	var completionErr *CompletionError
	if !errors.As(err, &completionErr) {
		t.Fatalf("Complete() error = %T %v, want CompletionError", err, err)
	}
	if completionErr.Failure != CompletionFailureUpstreamUnavailable || completionErr.RetryAfter != "45" {
		t.Errorf("completion error = %#v", completionErr)
	}
	if got := completionErr.Error(); got == "" || strings.Contains(got, "secret") || strings.Contains(got, "provider body") {
		t.Errorf("completion error text = %q, want safe gateway description", got)
	}
}

func TestChatCompletionServicePreservesRequestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := NewChatCompletionService(provider.NewFakeAdapter(provider.FakeSuccess)).Complete(
		ctx, chat.CompletionRequest{Model: "m"},
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Complete() error = %v, want context.Canceled", err)
	}
}

type blockingStreamAdapter struct {
	provider.Adapter
	started   chan struct{}
	delivered chan struct{}
}

func (a *blockingStreamAdapter) Stream(ctx context.Context, _ provider.Request) (<-chan provider.StreamEvent, error) {
	events := make(chan provider.StreamEvent)
	go func() {
		defer close(events)
		close(a.started)
		select {
		case <-ctx.Done():
		case events <- provider.StreamEvent{Type: provider.StreamEventChunk, Chunk: &provider.StreamChunk{
			ID: "chatcmpl-cancel", Choices: []provider.StreamChoice{{Index: 0, Delta: provider.Message{Role: "assistant"}}},
		}}:
			close(a.delivered)
			<-ctx.Done()
		}
	}()
	return events, nil
}

func TestChatCompletionServiceStopsNormalizationOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	adapter := &blockingStreamAdapter{
		Adapter: provider.NewFakeAdapter(provider.FakeSuccess),
		started: make(chan struct{}), delivered: make(chan struct{}),
	}
	events, err := NewChatCompletionService(adapter).Stream(ctx, chat.CompletionRequest{Model: "m", Stream: true})
	if err != nil {
		t.Fatalf("Stream() error = %v", err)
	}
	<-adapter.started
	<-adapter.delivered
	cancel()

	select {
	case _, ok := <-events:
		if ok {
			t.Fatal("stream emitted an event after cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("normalized stream did not stop after cancellation")
	}
}

func TestChatCompletionServiceRejectsUnsupportedToolCapability(t *testing.T) {
	fake := provider.NewFakeAdapter(provider.FakeSuccess)
	adapter := &capabilityAdapter{
		Adapter: fake,
		capabilities: []provider.Capability{
			provider.CapabilityText,
			provider.CapabilityStreaming,
		},
	}
	request := chat.CompletionRequest{
		Model: "m",
		Tools: []chat.Tool{{
			Type: "function",
			Function: chat.ToolFunction{
				Name: "lookup",
			},
		}},
	}

	_, err := NewChatCompletionService(adapter).Complete(context.Background(), request)
	var completionErr *CompletionError
	if !errors.As(err, &completionErr) || completionErr.Failure != CompletionFailureUnsupported {
		t.Fatalf("Complete() error = %T %v, want unsupported capability", err, err)
	}
}

func TestChatCompletionServiceChecksResponseFormatCapabilities(t *testing.T) {
	tests := []struct {
		name       string
		format     chat.ResponseFormat
		capability provider.Capability
		supported  bool
	}{
		{
			name:       "json object supported",
			format:     chat.ResponseFormat{Type: "json_object"},
			capability: provider.CapabilityJSONMode,
			supported:  true,
		},
		{
			name:       "json object unsupported",
			format:     chat.ResponseFormat{Type: "json_object"},
			capability: provider.CapabilityJSONSchema,
		},
		{
			name: "json schema supported",
			format: chat.ResponseFormat{
				Type: "json_schema",
				JSONSchema: &chat.JSONSchemaFormat{
					Name:   "answer",
					Schema: json.RawMessage(`{"type":"object"}`),
				},
			},
			capability: provider.CapabilityJSONSchema,
			supported:  true,
		},
		{
			name: "json schema unsupported",
			format: chat.ResponseFormat{
				Type: "json_schema",
				JSONSchema: &chat.JSONSchemaFormat{
					Name:   "answer",
					Schema: json.RawMessage(`{"type":"object"}`),
				},
			},
			capability: provider.CapabilityJSONMode,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := provider.NewFakeAdapter(provider.FakeSuccess)
			deployment := &capabilityAdapter{
				Adapter:      fake,
				capabilities: []provider.Capability{provider.CapabilityText, tt.capability},
			}
			adapter := &recordingAdapter{Adapter: deployment}
			request := chat.CompletionRequest{
				Model:          "m",
				ResponseFormat: &tt.format,
			}

			_, err := NewChatCompletionService(adapter).Complete(context.Background(), request)
			if tt.supported {
				if err != nil {
					t.Fatalf("Complete() error = %v", err)
				}
				if !reflect.DeepEqual(adapter.request.ResponseFormat, request.ResponseFormat) {
					t.Errorf("adapter response format = %#v, want %#v", adapter.request.ResponseFormat, request.ResponseFormat)
				}
				return
			}

			var completionErr *CompletionError
			if !errors.As(err, &completionErr) || completionErr.Failure != CompletionFailureUnsupported {
				t.Fatalf("Complete() error = %T %v, want unsupported capability", err, err)
			}
			if !reflect.DeepEqual(adapter.request, chat.CompletionRequest{}) {
				t.Errorf("adapter was invoked with request %#v", adapter.request)
			}
		})
	}
}

func TestChatCompletionServiceRejectsUnsupportedResponseFormatCapabilityForStreaming(t *testing.T) {
	adapter := &capabilityAdapter{
		Adapter: provider.NewFakeAdapter(provider.FakeSuccess),
		capabilities: []provider.Capability{
			provider.CapabilityStreaming,
			provider.CapabilityJSONSchema,
		},
	}
	request := chat.CompletionRequest{
		Model:          "m",
		Stream:         true,
		ResponseFormat: &chat.ResponseFormat{Type: "json_object"},
	}

	_, err := NewChatCompletionService(adapter).Stream(context.Background(), request)
	var completionErr *CompletionError
	if !errors.As(err, &completionErr) || completionErr.Failure != CompletionFailureUnsupported {
		t.Fatalf("Stream() error = %T %v, want unsupported capability", err, err)
	}
}

func TestChatCompletionServiceNormalizesFragmentedStreamingToolCalls(t *testing.T) {
	firstIndex := 0
	fake := provider.NewFakeAdapter(provider.FakeSuccess)
	fake.StreamEvents = []provider.StreamEvent{
		{
			Type: provider.StreamEventChunk,
			Chunk: &provider.StreamChunk{
				ID: "chatcmpl-tool", Object: "chat.completion.chunk", Model: "m",
				Choices: []provider.StreamChoice{{
					Index: 0,
					Delta: provider.Message{
						Role: "assistant",
						ToolCalls: []provider.ToolCall{{
							Index: &firstIndex,
							ID:    "call-1",
							Type:  "function",
							Function: provider.ToolCallFunction{
								Name: "lookup", Arguments: `{"q":`,
							},
						}},
					},
				}},
			},
		},
		{
			Type: provider.StreamEventChunk,
			Chunk: &provider.StreamChunk{
				ID: "chatcmpl-tool", Object: "chat.completion.chunk", Model: "m",
				Choices: []provider.StreamChoice{{
					Index: 0,
					Delta: provider.Message{
						ToolCalls: []provider.ToolCall{{
							Index: &firstIndex,
							Function: provider.ToolCallFunction{
								Arguments: `"hi"}`,
							},
						}},
					},
				}},
			},
		},
		{
			Type: provider.StreamEventChunk,
			Chunk: &provider.StreamChunk{
				ID: "chatcmpl-tool", Object: "chat.completion.chunk", Model: "m",
				Choices: []provider.StreamChoice{{
					Index:        0,
					Delta:        provider.Message{Role: "assistant"},
					FinishReason: stringPointer("tool_calls"),
				}},
			},
		},
		{Type: provider.StreamEventDone},
	}

	events, err := NewChatCompletionService(fake).Stream(context.Background(), chat.CompletionRequest{
		Model:  "m",
		Stream: true,
		Tools: []chat.Tool{{
			Type:     "function",
			Function: chat.ToolFunction{Name: "lookup"},
		}},
	})
	if err != nil {
		t.Fatalf("Stream() error = %v", err)
	}

	chunkCount := 0
	done := false
	for event := range events {
		if event.Error != nil {
			t.Fatalf("stream event error = %v", event.Error)
		}
		if event.Chunk != nil {
			chunkCount++
			if len(event.Chunk.Choices) > 0 && event.Chunk.Choices[0].FinishReason != nil {
				if *event.Chunk.Choices[0].FinishReason != "tool_calls" {
					t.Errorf("finish_reason = %q, want tool_calls", *event.Chunk.Choices[0].FinishReason)
				}
			}
		}
		done = done || event.Done
	}
	if chunkCount != 3 {
		t.Errorf("chunk count = %d, want 3", chunkCount)
	}
	if !done {
		t.Error("stream did not emit done")
	}
}

func stringPointer(value string) *string  { return &value }
func floatPointer(value float64) *float64 { return &value }
func intPointer(value int) *int           { return &value }
