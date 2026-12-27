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
	TenantID string
	KeyID    string
	// ModelScopes lists the logical model IDs this credential may access.
	ModelScopes []string
}

// CompletionRequest contains normalized chat completion inputs.
type CompletionRequest struct {
	// RequestID is assigned by the gateway and is not part of the provider request body.
	RequestID           string             `json:"-"`
	Model               string             `json:"model"`
	Messages            []Message          `json:"messages"`
	Stream              bool               `json:"stream"`
	Temperature         *float64           `json:"temperature,omitempty"`
	TopP                *float64           `json:"top_p,omitempty"`
	N                   *int               `json:"n,omitempty"`
	Stop                json.RawMessage    `json:"stop,omitempty"`
	MaxTokens           *int               `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int               `json:"max_completion_tokens,omitempty"`
	PresencePenalty     *float64           `json:"presence_penalty,omitempty"`
	FrequencyPenalty    *float64           `json:"frequency_penalty,omitempty"`
	LogitBias           map[string]float64 `json:"logit_bias,omitempty"`
	User                string             `json:"user,omitempty"`
	Tools               []Tool             `json:"tools,omitempty"`
	ToolChoice          json.RawMessage    `json:"tool_choice,omitempty"`
	ParallelToolCalls   *bool              `json:"parallel_tool_calls,omitempty"`
	ResponseFormat      *ResponseFormat    `json:"response_format,omitempty"`
	StreamOptions       *StreamOptions     `json:"stream_options,omitempty"`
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
