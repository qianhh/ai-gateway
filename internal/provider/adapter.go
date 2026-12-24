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
	CapabilityText        Capability = "text"
	CapabilityStreaming   Capability = "streaming"
	CapabilityToolCalling Capability = "tool_calling"
	CapabilityJSONMode    Capability = "json_mode"
	CapabilityJSONSchema  Capability = "json_schema"
	CapabilityUsage       Capability = "usage"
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
	StreamEventChunk StreamEventType = "chunk"
	StreamEventUsage StreamEventType = "usage"
	StreamEventDone  StreamEventType = "done"
	StreamEventError StreamEventType = "error"
)

// StreamEvent is one normalized provider stream event.
type StreamEvent struct {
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
	ExecutionNotSent  ExecutionStatus = "not_sent"
	ExecutionRejected ExecutionStatus = "rejected"
	ExecutionExecuted ExecutionStatus = "executed"
	ExecutionUnknown  ExecutionStatus = "unknown"
)

// FailureKind identifies the stable provider failure class.
type FailureKind string

const (
	FailureNotSent     FailureKind = "not_sent"
	FailureRejected    FailureKind = "rejected"
	FailureTimeout     FailureKind = "timeout"
	FailureCanceled    FailureKind = "canceled"
	FailureUnavailable FailureKind = "unavailable"
	FailureUnknown     FailureKind = "unknown_execution"
	FailureProvider    FailureKind = "provider_error"
)

// ProviderError carries a safe failure classification without provider secrets or raw bodies.
type ProviderError struct {
	Kind       FailureKind
	Execution  ExecutionStatus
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
	Capabilities() []Capability
	Complete(ctx context.Context, request Request) (Response, error)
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
