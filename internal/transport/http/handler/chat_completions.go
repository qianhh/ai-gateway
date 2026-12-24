package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// ChatCompletionExecutor executes a validated chat completion request.
type ChatCompletionExecutor interface {
	Complete(context.Context, ChatCompletionRequest) (json.RawMessage, error)
}

// ChatCompletionRequest contains the supported initial chat completion fields.
type ChatCompletionRequest struct {
	Model               string                  `json:"model"`
	Messages            []ChatCompletionMessage `json:"messages"`
	Stream              bool                    `json:"stream"`
	Temperature         *float64                `json:"temperature,omitempty"`
	TopP                *float64                `json:"top_p,omitempty"`
	N                   *int                    `json:"n,omitempty"`
	Stop                json.RawMessage         `json:"stop,omitempty"`
	MaxTokens           *int                    `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int                    `json:"max_completion_tokens,omitempty"`
	PresencePenalty     *float64                `json:"presence_penalty,omitempty"`
	FrequencyPenalty    *float64                `json:"frequency_penalty,omitempty"`
	LogitBias           map[string]float64      `json:"logit_bias,omitempty"`
	User                string                  `json:"user,omitempty"`
	Tools               []ChatCompletionTool    `json:"tools,omitempty"`
	ToolChoice          json.RawMessage         `json:"tool_choice,omitempty"`
	ParallelToolCalls   *bool                   `json:"parallel_tool_calls,omitempty"`
	ResponseFormat      *ResponseFormat         `json:"response_format,omitempty"`
	StreamOptions       *StreamOptions          `json:"stream_options,omitempty"`
}

// ChatCompletionMessage contains a text message or an assistant tool-call message.
type ChatCompletionMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	Name       string          `json:"name,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall      `json:"tool_calls,omitempty"`
}

// ChatCompletionTool describes a supported function tool.
type ChatCompletionTool struct {
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

// ToolFunction contains the public function schema sent with a tool call.
type ToolFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Strict      *bool           `json:"strict,omitempty"`
}

// ToolCall contains a function call in an assistant message.
type ToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function ToolCallFunction `json:"function"`
}

// ToolCallFunction contains the name and JSON arguments for a tool call.
type ToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ResponseFormat contains the supported JSON response format settings.
type ResponseFormat struct {
	Type       string            `json:"type"`
	JSONSchema *JSONSchemaFormat `json:"json_schema,omitempty"`
}

// JSONSchemaFormat describes a constrained JSON schema response format.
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

// ChatCompletions returns a handler that validates requests before dispatch.
func ChatCompletions(executor ChatCompletionExecutor, maxBodyBytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if maxBodyBytes <= 0 {
			writeAPIError(c, NewAPIError(ErrorInternal, "", ""))
			return
		}
		if c.Request.ContentLength > maxBodyBytes {
			writeAPIError(c, NewAPIError(ErrorRequestTooLarge, "", ""))
			return
		}

		mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
		if err != nil || mediaType != "application/json" {
			writeAPIError(c, NewAPIError(ErrorInvalidContentType, "", ""))
			return
		}

		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes))
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				writeAPIError(c, NewAPIError(ErrorRequestTooLarge, "", ""))
				return
			}
			writeAPIError(c, NewAPIError(ErrorInvalidJSON, "", ""))
			return
		}
		request, err := decodeChatCompletionRequest(bytes.NewReader(body))
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				writeAPIError(c, apiErr)
				return
			}
			writeAPIError(c, NewAPIError(ErrorInvalidJSON, "", ""))
			return
		}

		if err := validateChatCompletionRequest(request); err != nil {
			writeAPIError(c, err)
			return
		}
		if executor == nil {
			writeAPIError(c, NewAPIError(ErrorUpstreamUnavailable, "", ""))
			return
		}

		response, err := executor.Complete(c.Request.Context(), request)
		if err != nil {
			if c.Request.Context().Err() != nil {
				return
			}
			writeAPIError(c, err)
			return
		}
		response = bytes.TrimSpace(response)
		if len(response) == 0 || response[0] != '{' || !json.Valid(response) {
			writeAPIError(c, NewAPIError(ErrorUpstreamFailure, "", ""))
			return
		}
		c.Data(http.StatusOK, "application/json; charset=utf-8", response)
	}
}

func decodeChatCompletionRequest(body io.Reader) (ChatCompletionRequest, error) {
	var request ChatCompletionRequest
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			return request, NewAPIError(ErrorInvalidParameter, typeErr.Field, "")
		}
		if strings.Contains(err.Error(), "unknown field") {
			return request, NewAPIError(ErrorUnsupportedParameter, "", "")
		}
		return request, NewAPIError(ErrorInvalidJSON, "", "")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return request, NewAPIError(ErrorInvalidJSON, "", "")
	}
	return request, nil
}

func validateChatCompletionRequest(request ChatCompletionRequest) error {
	if strings.TrimSpace(request.Model) == "" {
		return NewAPIError(ErrorMissingRequiredParameter, "model", "")
	}
	if len(request.Messages) == 0 {
		return NewAPIError(ErrorMissingRequiredParameter, "messages", "")
	}
	for i, message := range request.Messages {
		if err := validateMessage(message, i); err != nil {
			return err
		}
	}

	if request.Temperature != nil && !inRange(*request.Temperature, 0, 2) {
		return NewAPIError(ErrorInvalidParameter, "temperature", "")
	}
	if request.TopP != nil && !inRange(*request.TopP, 0, 1) {
		return NewAPIError(ErrorInvalidParameter, "top_p", "")
	}
	if request.N != nil && *request.N < 1 {
		return NewAPIError(ErrorInvalidParameter, "n", "")
	}
	if request.MaxTokens != nil && *request.MaxTokens < 1 {
		return NewAPIError(ErrorInvalidParameter, "max_tokens", "")
	}
	if request.MaxCompletionTokens != nil && *request.MaxCompletionTokens < 1 {
		return NewAPIError(ErrorInvalidParameter, "max_completion_tokens", "")
	}
	if request.MaxTokens != nil && request.MaxCompletionTokens != nil {
		return NewAPIError(ErrorInvalidParameter, "max_tokens", "")
	}
	if request.PresencePenalty != nil && !inRange(*request.PresencePenalty, -2, 2) {
		return NewAPIError(ErrorInvalidParameter, "presence_penalty", "")
	}
	if request.FrequencyPenalty != nil && !inRange(*request.FrequencyPenalty, -2, 2) {
		return NewAPIError(ErrorInvalidParameter, "frequency_penalty", "")
	}
	if err := validateStop(request.Stop); err != nil {
		return err
	}
	for token, bias := range request.LogitBias {
		tokenID, err := strconv.ParseInt(token, 10, 64)
		if err != nil || tokenID < 0 || !inRange(bias, -100, 100) {
			return NewAPIError(ErrorInvalidParameter, "logit_bias", "")
		}
	}

	toolNames := make(map[string]struct{}, len(request.Tools))
	for i, tool := range request.Tools {
		if tool.Type != "function" || !validFunctionName(tool.Function.Name) {
			return NewAPIError(ErrorInvalidParameter, fmt.Sprintf("tools.%d", i), "")
		}
		if _, exists := toolNames[tool.Function.Name]; exists {
			return NewAPIError(ErrorInvalidParameter, fmt.Sprintf("tools.%d.function.name", i), "")
		}
		toolNames[tool.Function.Name] = struct{}{}
		if len(tool.Function.Parameters) > 0 && !isJSONObject(tool.Function.Parameters) {
			return NewAPIError(ErrorInvalidParameter, fmt.Sprintf("tools.%d.function.parameters", i), "")
		}
	}
	if err := validateToolChoice(request.ToolChoice, toolNames); err != nil {
		return err
	}
	if request.ParallelToolCalls != nil && len(request.Tools) == 0 {
		return NewAPIError(ErrorInvalidParameter, "parallel_tool_calls", "")
	}
	if err := validateResponseFormat(request.ResponseFormat); err != nil {
		return err
	}
	if request.StreamOptions != nil && request.StreamOptions.IncludeUsage && !request.Stream {
		return NewAPIError(ErrorInvalidParameter, "stream_options", "")
	}
	return nil
}

func validateMessage(message ChatCompletionMessage, index int) error {
	param := fmt.Sprintf("messages.%d", index)
	switch message.Role {
	case "system", "developer", "user", "assistant", "tool":
	default:
		if message.Role == "" {
			return NewAPIError(ErrorMissingRequiredParameter, param+".role", "")
		}
		return NewAPIError(ErrorInvalidParameter, param+".role", "")
	}

	hasContent := len(message.Content) > 0
	contentIsNull := bytes.Equal(bytes.TrimSpace(message.Content), []byte("null"))
	assistantToolCall := message.Role == "assistant" && len(message.ToolCalls) > 0
	if !hasContent && !assistantToolCall {
		return NewAPIError(ErrorMissingRequiredParameter, param+".content", "")
	}
	if hasContent && !contentIsNull {
		var content string
		if err := json.Unmarshal(message.Content, &content); err != nil {
			return NewAPIError(ErrorUnsupportedParameter, param+".content", "")
		}
	}
	if contentIsNull && !(message.Role == "assistant" && len(message.ToolCalls) > 0) {
		return NewAPIError(ErrorInvalidParameter, param+".content", "")
	}
	if len(message.ToolCalls) > 0 && message.Role != "assistant" {
		return NewAPIError(ErrorInvalidParameter, param+".tool_calls", "")
	}
	if message.Role == "tool" && strings.TrimSpace(message.ToolCallID) == "" {
		return NewAPIError(ErrorMissingRequiredParameter, param+".tool_call_id", "")
	}
	if message.Role != "tool" && message.ToolCallID != "" {
		return NewAPIError(ErrorInvalidParameter, param+".tool_call_id", "")
	}
	for callIndex, call := range message.ToolCalls {
		callParam := fmt.Sprintf("%s.tool_calls.%d", param, callIndex)
		if call.Type != "function" || strings.TrimSpace(call.ID) == "" || !validFunctionName(call.Function.Name) {
			return NewAPIError(ErrorInvalidParameter, callParam, "")
		}
		if !json.Valid([]byte(call.Function.Arguments)) {
			return NewAPIError(ErrorInvalidParameter, callParam+".function.arguments", "")
		}
	}
	return nil
}

func validateStop(stop json.RawMessage) error {
	if len(stop) == 0 {
		return nil
	}
	stop = bytes.TrimSpace(stop)
	if len(stop) == 0 || bytes.Equal(stop, []byte("null")) {
		return NewAPIError(ErrorInvalidParameter, "stop", "")
	}
	var single string
	if stop[0] == '"' && json.Unmarshal(stop, &single) == nil {
		return nil
	}
	var values []string
	if json.Unmarshal(stop, &values) != nil || len(values) == 0 || len(values) > 4 {
		return NewAPIError(ErrorInvalidParameter, "stop", "")
	}
	return nil
}

func validateToolChoice(choice json.RawMessage, tools map[string]struct{}) error {
	if len(choice) == 0 {
		return nil
	}
	var value string
	if json.Unmarshal(choice, &value) == nil {
		if value == "auto" || value == "none" || value == "required" {
			if value != "none" && len(tools) == 0 {
				return NewAPIError(ErrorInvalidParameter, "tool_choice", "")
			}
			return nil
		}
		return NewAPIError(ErrorInvalidParameter, "tool_choice", "")
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(choice, &object) != nil || len(object) != 2 {
		return NewAPIError(ErrorInvalidParameter, "tool_choice", "")
	}
	var kind string
	var function map[string]json.RawMessage
	if json.Unmarshal(object["type"], &kind) != nil || kind != "function" ||
		json.Unmarshal(object["function"], &function) != nil || len(function) != 1 {
		return NewAPIError(ErrorInvalidParameter, "tool_choice", "")
	}
	var name string
	if json.Unmarshal(function["name"], &name) != nil || !validFunctionName(name) {
		return NewAPIError(ErrorInvalidParameter, "tool_choice", "")
	}
	if _, exists := tools[name]; !exists {
		return NewAPIError(ErrorInvalidParameter, "tool_choice", "")
	}
	return nil
}

func validateResponseFormat(responseFormat *ResponseFormat) error {
	if responseFormat == nil {
		return nil
	}
	switch responseFormat.Type {
	case "json_object":
		if responseFormat.JSONSchema != nil {
			return NewAPIError(ErrorInvalidParameter, "response_format", "")
		}
	case "json_schema":
		if responseFormat.JSONSchema == nil || !validFunctionName(responseFormat.JSONSchema.Name) ||
			!isJSONObject(responseFormat.JSONSchema.Schema) {
			return NewAPIError(ErrorInvalidParameter, "response_format.json_schema", "")
		}
	default:
		return NewAPIError(ErrorUnsupportedParameter, "response_format.type", "")
	}
	return nil
}

func inRange(value, min, max float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= min && value <= max
}

func validFunctionName(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func isJSONObject(raw json.RawMessage) bool {
	var object map[string]json.RawMessage
	return len(raw) > 0 && json.Unmarshal(raw, &object) == nil && object != nil
}
