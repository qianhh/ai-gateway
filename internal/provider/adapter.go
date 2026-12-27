// Package provider defines provider-neutral adapter contracts.
package provider

import (
	"context"
	"errors"

	"github.com/qianhh/ai-gateway/internal/chat"
)

// Capability identifies a provider capability verified by the gateway.
type Capability string

const (
	// CapabilityText indicates support for ordinary text completions.
	CapabilityText Capability = "text"
	// CapabilityStreaming indicates support for streaming completions.
	CapabilityStreaming Capability = "streaming"
	// CapabilityToolCalling indicates support for function tool calls.
	CapabilityToolCalling Capability = "tool_calling"
	// CapabilityJSONMode indicates support for JSON object response mode.
	CapabilityJSONMode Capability = "json_mode"
	// CapabilityJSONSchema indicates support for constrained JSON schema output.
	CapabilityJSONSchema Capability = "json_schema"
	// CapabilityUsage indicates support for provider-reported token usage.
	CapabilityUsage Capability = "usage"
)

// Request contains gateway-domain inputs for provider execution.
// Provider endpoints and credentials are adapter configuration, never request fields.
type Request = chat.CompletionRequest

// Message contains a normalized chat message.
type Message = chat.Message

// Tool describes a function tool available to the model.
type Tool = chat.Tool

// ToolCall describes a function call requested by the model.
type ToolCall = chat.ToolCall

// ToolCallFunction contains a function name and JSON arguments.
type ToolCallFunction = chat.ToolCallFunction

// ResponseFormat describes a supported structured output format.
type ResponseFormat = chat.ResponseFormat

// JSONSchema describes a constrained JSON schema.
type JSONSchema = chat.JSONSchemaFormat

// Response contains a normalized non-streaming provider result.
type Response = chat.Response

// Choice contains a normalized non-streaming completion choice.
type Choice = chat.Choice

// Usage contains normalized token accounting.
type Usage = chat.Usage

// StreamEventType identifies a normalized provider stream event.
type StreamEventType string

const (
	// StreamEventChunk carries a normalized completion chunk.
	StreamEventChunk StreamEventType = "chunk"
	// StreamEventUsage carries token usage not included in a chunk.
	StreamEventUsage StreamEventType = "usage"
	// StreamEventDone marks successful stream completion.
	StreamEventDone StreamEventType = "done"
	// StreamEventError carries a classified provider failure.
	StreamEventError StreamEventType = "error"
)

// StreamEvent is one normalized provider stream event.
type StreamEvent struct {
	// Type selects which payload field is populated.
	Type  StreamEventType
	Chunk *StreamChunk
	Usage *Usage
	Error *ProviderError
}

// StreamChunk contains a normalized streaming completion chunk.
type StreamChunk = chat.StreamChunk

// StreamChoice contains the normalized delta for one streaming choice.
type StreamChoice = chat.StreamChoice

// ExecutionStatus records whether provider execution is known to have occurred.
type ExecutionStatus string

const (
	// ExecutionNotSent means the request was not sent to the provider.
	ExecutionNotSent ExecutionStatus = "not_sent"
	// ExecutionRejected means the provider rejected the request before execution.
	ExecutionRejected ExecutionStatus = "rejected"
	// ExecutionExecuted means the provider executed the request.
	ExecutionExecuted ExecutionStatus = "executed"
	// ExecutionUnknown means the gateway cannot determine whether execution occurred.
	ExecutionUnknown ExecutionStatus = "unknown"
)

// FailureKind identifies the stable provider failure class.
type FailureKind string

const (
	// FailureNotSent indicates that the request did not reach the provider.
	FailureNotSent FailureKind = "not_sent"
	// FailureRejected indicates that the provider rejected the request.
	FailureRejected FailureKind = "rejected"
	// FailureTimeout indicates that the provider request timed out.
	FailureTimeout FailureKind = "timeout"
	// FailureCanceled indicates that the request was canceled.
	FailureCanceled FailureKind = "canceled"
	// FailureUnavailable indicates that the provider was unavailable before execution.
	FailureUnavailable FailureKind = "unavailable"
	// FailureUnknown indicates that execution status is unknown.
	FailureUnknown FailureKind = "unknown_execution"
	// FailureProvider indicates a provider failure without a more specific classification.
	FailureProvider FailureKind = "provider_error"
)

// ProviderError carries a safe failure classification without provider secrets or raw bodies.
type ProviderError struct {
	Kind      FailureKind
	Execution ExecutionStatus
	// RetryAfter is a provider-supplied retry delay or HTTP date, when available.
	RetryAfter string
	Cause      error
}

// Error returns a stable, safe provider failure description.
func (e *ProviderError) Error() string {
	if e == nil {
		return ""
	}
	return "provider " + string(e.Kind)
}

// Unwrap preserves cancellation and deadline errors for errors.Is and errors.As.
func (e *ProviderError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// NewProviderError creates a classified provider failure.
func NewProviderError(kind FailureKind, execution ExecutionStatus, cause error) *ProviderError {
	return &ProviderError{Kind: kind, Execution: execution, Cause: cause}
}

// Adapter executes normalized requests against a configured provider.
type Adapter interface {
	// Capabilities reports the provider features this adapter has verified.
	Capabilities() []Capability
	// Complete executes a normalized request and returns a normalized response or classified failure.
	Complete(ctx context.Context, request Request) (Response, error)
	// Stream starts a normalized response stream; later failures are sent as stream events.
	Stream(ctx context.Context, request Request) (<-chan StreamEvent, error)
}

// IsProviderError reports whether err contains a classified provider failure.
func IsProviderError(err error) (*ProviderError, bool) {
	var providerErr *ProviderError
	if errors.As(err, &providerErr) {
		return providerErr, true
	}
	return nil, false
}
