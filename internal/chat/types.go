// Package chat defines provider-neutral chat completion domain types.
package chat

import "encoding/json"

// Model is an OpenAI-compatible logical model entry.
type Model struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

// ModelList is the OpenAI-compatible model-list response.
type ModelList struct {
	Object string  `json:"object"`
	Data   []Model `json:"data"`
}

// Principal identifies the tenant and API key resolved by authentication.
type Principal struct {
	// TenantID identifies the tenant that owns the credential.
	TenantID string
	// KeyID identifies the authenticated API key.
	KeyID string
	// Roles lists the authorization roles assigned to this credential.
	Roles []Role
	// ModelScopes lists the logical model IDs this credential may access.
	ModelScopes []string
}

// Role identifies a tenant-scoped authorization role.
type Role string

const (
	// RoleTenantAdmin grants tenant-wide administrative permissions.
	RoleTenantAdmin Role = "tenant_admin"
	// RoleKeyManager grants API key management permissions.
	RoleKeyManager Role = "key_manager"
	// RoleModelOperator grants model configuration and invocation permissions.
	RoleModelOperator Role = "model_operator"
	// RoleUsageReader grants usage-reading permissions.
	RoleUsageReader Role = "usage_reader"
)

// CompletionRequest contains normalized chat completion inputs.
type CompletionRequest struct {
	// RequestID is assigned by the gateway and is not part of the provider request body.
	RequestID string `json:"-"`
	// Principal is assigned by the gateway after bearer authentication.
	Principal Principal `json:"-"`
	// Model is the requested logical model ID.
	Model string `json:"model"`
	// Messages contains the conversation input.
	Messages []Message `json:"messages"`
	// Stream requests a server-sent event response when true.
	Stream bool `json:"stream"`
	// Temperature controls sampling randomness when supported.
	Temperature *float64 `json:"temperature,omitempty"`
	// TopP controls nucleus sampling when supported.
	TopP *float64 `json:"top_p,omitempty"`
	// N sets the number of completion choices.
	N *int `json:"n,omitempty"`
	// Stop contains one stop sequence or a list of stop sequences.
	Stop json.RawMessage `json:"stop,omitempty"`
	// MaxTokens sets the legacy maximum output token count.
	MaxTokens *int `json:"max_tokens,omitempty"`
	// MaxCompletionTokens sets the maximum output token count.
	MaxCompletionTokens *int `json:"max_completion_tokens,omitempty"`
	// PresencePenalty adjusts output based on token presence.
	PresencePenalty *float64 `json:"presence_penalty,omitempty"`
	// FrequencyPenalty adjusts output based on token frequency.
	FrequencyPenalty *float64 `json:"frequency_penalty,omitempty"`
	// LogitBias adjusts the likelihood of selected token IDs.
	LogitBias map[string]float64 `json:"logit_bias,omitempty"`
	// User contains an optional end-user identifier for provider attribution.
	User string `json:"user,omitempty"`
	// Tools contains function tools available to the model.
	Tools []Tool `json:"tools,omitempty"`
	// ToolChoice selects automatic, required, or named tool usage.
	ToolChoice json.RawMessage `json:"tool_choice,omitempty"`
	// ParallelToolCalls enables parallel tool calls when supported.
	ParallelToolCalls *bool `json:"parallel_tool_calls,omitempty"`
	// ResponseFormat selects the requested structured output format.
	ResponseFormat *ResponseFormat `json:"response_format,omitempty"`
	// StreamOptions configures optional stream metadata.
	StreamOptions *StreamOptions `json:"stream_options,omitempty"`
	// IncludeUsage preserves usage inclusion for adapters receiving normalized requests.
	IncludeUsage bool `json:"-"`
}

// Message contains a text message or an assistant tool-call message.
type Message struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	Name       string          `json:"name,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall      `json:"tool_calls,omitempty"`
}

// Tool describes a function tool.
type Tool struct {
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

// ToolFunction contains the public function schema.
type ToolFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Strict      *bool           `json:"strict,omitempty"`
}

// ToolCall contains a function call in a message.
type ToolCall struct {
	Index    *int             `json:"index,omitempty"`
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function ToolCallFunction `json:"function"`
}

// ToolCallFunction contains a function call name and JSON arguments.
type ToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ResponseFormat contains the supported structured output settings.
type ResponseFormat struct {
	Type       string            `json:"type"`
	JSONSchema *JSONSchemaFormat `json:"json_schema,omitempty"`
}

// JSONSchemaFormat describes a constrained JSON schema.
type JSONSchemaFormat struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema"`
	Strict      *bool           `json:"strict,omitempty"`
}

// StreamOptions contains supported streaming options.
type StreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// Response contains a normalized non-streaming completion.
type Response struct {
	ID      string
	Object  string
	Created int64
	Model   string
	Choices []Choice
	Usage   *Usage
}

// Choice contains a normalized non-streaming completion choice.
type Choice struct {
	Index        int
	Message      Message
	FinishReason *string
}

// Usage contains normalized token accounting.
type Usage struct {
	PromptTokens            int                      `json:"prompt_tokens"`
	CompletionTokens        int                      `json:"completion_tokens"`
	TotalTokens             int                      `json:"total_tokens"`
	PromptTokensDetails     *PromptTokensDetails     `json:"prompt_tokens_details,omitempty"`
	CompletionTokensDetails *CompletionTokensDetails `json:"completion_tokens_details,omitempty"`
	// Source identifies whether counts were reported by a provider, estimated, or unavailable.
	Source UsageSource `json:"source,omitempty"`
	// TokenizerIdentity and TokenizerVersion identify the estimator when Source is estimated.
	TokenizerIdentity string `json:"tokenizer_identity,omitempty"`
	TokenizerVersion  string `json:"tokenizer_version,omitempty"`
}

// UsageSource identifies whether token counts came from a provider or estimation.
type UsageSource string

const (
	UsageSourceProviderReported UsageSource = "provider_reported"
	UsageSourceEstimated        UsageSource = "estimated"
	UsageSourceMissing          UsageSource = "missing"
)

// PromptTokensDetails contains optional provider-reported prompt token detail.
type PromptTokensDetails struct {
	CachedTokens int `json:"cached_tokens,omitempty"`
}

// CompletionTokensDetails contains optional provider-reported completion token detail.
type CompletionTokensDetails struct {
	ReasoningTokens int `json:"reasoning_tokens,omitempty"`
}

// StreamChunk contains a normalized streaming completion chunk.
type StreamChunk struct {
	ID      string         `json:"id"`
	Object  string         `json:"object"`
	Created int64          `json:"created"`
	Model   string         `json:"model"`
	Choices []StreamChoice `json:"choices"`
	Usage   *Usage         `json:"usage,omitempty"`
}

// StreamChoice contains the normalized delta for one streaming choice.
type StreamChoice struct {
	Index        int     `json:"index"`
	Delta        Message `json:"delta"`
	FinishReason *string `json:"finish_reason"`
}

// StreamEvent carries one normalized chunk, usage update, completion signal, or terminal error.
type StreamEvent struct {
	// Chunk contains a normalized output chunk when the event carries model output.
	Chunk *StreamChunk
	// Usage contains usage details when the event is usage-only.
	Usage *Usage
	// Done marks normal completion of the stream.
	Done bool
	// Error contains a terminal stream failure.
	Error error
}
