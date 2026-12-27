package provider

import (
	"context"
	"encoding/json"

	"github.com/qianhh/ai-gateway/internal/chat"
)

// FakeScenario selects a deterministic outcome for FakeAdapter.
type FakeScenario string

const (
	// FakeSuccess returns the configured deterministic success result.
	FakeSuccess FakeScenario = "success"
	// FakeRejected returns a provider rejection.
	FakeRejected FakeScenario = "rejected"
	// FakeTimeout returns an ambiguous timeout failure.
	FakeTimeout FakeScenario = "timeout"
	// FakeCanceled returns a canceled request failure.
	FakeCanceled FakeScenario = "canceled"
	// FakeAmbiguous returns a failure with unknown execution status.
	FakeAmbiguous FakeScenario = "ambiguous"
	// FakeNotSent returns a failure before the request reaches the provider.
	FakeNotSent FakeScenario = "not_sent"
)

// FakeAdapter provides deterministic provider behavior for service and handler tests.
type FakeAdapter struct {
	// Scenario selects the result returned by Complete and Stream.
	Scenario FakeScenario
	// CompleteResponse is returned by Complete for the success scenario.
	CompleteResponse Response
	// StreamEvents are emitted by Stream for the success scenario.
	StreamEvents []StreamEvent
}

// NewFakeAdapter creates a fake with a deterministic scenario.
func NewFakeAdapter(scenario FakeScenario) *FakeAdapter {
	adapter := &FakeAdapter{
		Scenario: scenario,
		CompleteResponse: Response{
			ID:      "chatcmpl-fake",
			Object:  "chat.completion",
			Model:   "fake-model",
			Choices: []Choice{{Index: 0, Message: Message{Role: "assistant", Content: json.RawMessage(`"fake response"`)}}},
			Usage: &Usage{
				PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2,
				Source: chat.UsageSourceProviderReported,
			},
		},
	}
	adapter.StreamEvents = []StreamEvent{{
		Type: StreamEventChunk,
		Chunk: &StreamChunk{
			ID: "chatcmpl-fake", Object: "chat.completion.chunk", Model: "fake-model",
			Choices: []StreamChoice{{Index: 0, Delta: Message{Role: "assistant", Content: json.RawMessage(`"fake response"`)}}},
		},
	}, {
		Type: StreamEventUsage,
		Usage: &Usage{
			PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2,
			Source: chat.UsageSourceProviderReported,
		},
	}, {
		Type: StreamEventDone,
	}}
	return adapter
}

// Capabilities reports all capabilities exercised by the deterministic fake.
func (f *FakeAdapter) Capabilities() []Capability {
	return []Capability{
		CapabilityText,
		CapabilityStreaming,
		CapabilityToolCalling,
		CapabilityJSONMode,
		CapabilityJSONSchema,
		CapabilityUsage,
	}
}

// Complete returns the configured fake result or classified provider failure.
func (f *FakeAdapter) Complete(ctx context.Context, _ Request) (Response, error) {
	if err := ctx.Err(); err != nil {
		return Response{}, NewProviderError(FailureCanceled, ExecutionUnknown, err)
	}
	switch f.Scenario {
	case FakeRejected:
		return Response{}, NewProviderError(FailureRejected, ExecutionRejected, nil)
	case FakeTimeout:
		return Response{}, NewProviderError(FailureTimeout, ExecutionUnknown, context.DeadlineExceeded)
	case FakeCanceled:
		return Response{}, NewProviderError(FailureCanceled, ExecutionUnknown, context.Canceled)
	case FakeAmbiguous:
		return Response{}, NewProviderError(FailureUnknown, ExecutionUnknown, nil)
	case FakeNotSent:
		return Response{}, NewProviderError(FailureNotSent, ExecutionNotSent, nil)
	default:
		return f.CompleteResponse, nil
	}
}

// Stream returns configured stream events or a classified stream failure.
func (f *FakeAdapter) Stream(ctx context.Context, _ Request) (<-chan StreamEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, NewProviderError(FailureCanceled, ExecutionUnknown, err)
	}

	switch f.Scenario {
	case FakeRejected:
		return nil, NewProviderError(FailureRejected, ExecutionRejected, nil)
	case FakeTimeout:
		return nil, NewProviderError(FailureTimeout, ExecutionUnknown, context.DeadlineExceeded)
	case FakeCanceled:
		return nil, NewProviderError(FailureCanceled, ExecutionUnknown, context.Canceled)
	case FakeAmbiguous:
		return nil, NewProviderError(FailureUnknown, ExecutionUnknown, nil)
	case FakeNotSent:
		return nil, NewProviderError(FailureNotSent, ExecutionNotSent, nil)
	}

	events := make(chan StreamEvent)
	go func() {
		defer close(events)
		for _, event := range f.StreamEvents {
			select {
			case <-ctx.Done():
				return
			case events <- event:
			}
		}
	}()
	return events, nil
}
