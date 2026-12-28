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
	"time"

	"github.com/gin-gonic/gin"

	"github.com/qianhh/ai-gateway/internal/chat"
)

// ChatCompletionExecutor executes a validated chat completion request.
type ChatCompletionExecutor interface {
	// Complete executes a validated request and returns its serialized completion response.
	Complete(context.Context, ChatCompletionRequest) (json.RawMessage, error)
}

// ChatCompletionStreamer executes a normalized streaming chat completion.
type ChatCompletionStreamer interface {
	// Stream starts a completion and returns normalized events until completion or cancellation.
	Stream(context.Context, ChatCompletionRequest) (<-chan chat.StreamEvent, error)
}

// ChatCompletionRequest contains the supported initial chat completion fields.
type ChatCompletionRequest = chat.CompletionRequest

// StreamLimits bounds the lifecycle and concurrency of streaming chat completions.
type StreamLimits struct {
	// UpstreamConnectTimeout bounds setup of the upstream stream.
	UpstreamConnectTimeout time.Duration
	// FirstByteTimeout bounds the wait for the first upstream event.
	FirstByteTimeout time.Duration
	// IdleTimeout bounds the gap between upstream events.
	IdleTimeout time.Duration
	// TotalTimeout bounds the full streaming response lifetime.
	TotalTimeout time.Duration
	// MaxResponseBytes bounds the downstream SSE response size.
	MaxResponseBytes int64
	// MaxConcurrentStreams bounds active streams; non-positive values disable this limit.
	MaxConcurrentStreams int
	// HeartbeatInterval controls keep-alive comments written while awaiting upstream events.
	HeartbeatInterval time.Duration
}

type streamLimiter struct {
	semaphore chan struct{}
}

func newStreamLimiter(maxConcurrentStreams int) *streamLimiter {
	limiter := &streamLimiter{}
	if maxConcurrentStreams > 0 {
		limiter.semaphore = make(chan struct{}, maxConcurrentStreams)
	}
	return limiter
}

func (l *streamLimiter) acquire() bool {
	if l == nil || l.semaphore == nil {
		return true
	}
	select {
	case l.semaphore <- struct{}{}:
		return true
	default:
		return false
	}
}

func (l *streamLimiter) release() {
	if l == nil || l.semaphore == nil {
		return
	}
	select {
	case <-l.semaphore:
	default:
	}
}

// ChatCompletionMessage contains a text message or an assistant tool-call message.
type ChatCompletionMessage = chat.Message

// ChatCompletionTool describes a supported function tool.
type ChatCompletionTool = chat.Tool

// ToolFunction contains the public function schema sent with a tool call.
type ToolFunction = chat.ToolFunction

// ToolCall contains a function call in an assistant message.
type ToolCall = chat.ToolCall

// ToolCallFunction contains the name and JSON arguments for a tool call.
type ToolCallFunction = chat.ToolCallFunction

// ResponseFormat contains the supported JSON response format settings.
type ResponseFormat = chat.ResponseFormat

// JSONSchemaFormat describes a constrained JSON schema response format.
type JSONSchemaFormat = chat.JSONSchemaFormat

// StreamOptions contains supported streaming options.
type StreamOptions = chat.StreamOptions

// ChatCompletions returns a handler that validates requests before dispatch.
func ChatCompletions(executor ChatCompletionExecutor, maxBodyBytes int64) gin.HandlerFunc {
	return ChatCompletionsWithStreamLimits(executor, maxBodyBytes, StreamLimits{
		UpstreamConnectTimeout: 10 * time.Second,
		FirstByteTimeout:       30 * time.Second,
		IdleTimeout:            30 * time.Second,
		TotalTimeout:           5 * time.Minute,
		MaxResponseBytes:       16 << 20,
		MaxConcurrentStreams:   128,
		HeartbeatInterval:      15 * time.Second,
	})
}

// ChatCompletionsWithStreamLimits returns a handler with bounded streaming resources.
func ChatCompletionsWithStreamLimits(executor ChatCompletionExecutor, maxBodyBytes int64, limits StreamLimits) gin.HandlerFunc {
	return chatCompletions(executor, maxBodyBytes, limits, nil, false)
}

// ChatCompletionsWithAuthAndStreamLimits requires a valid Bearer key before dispatch.
func ChatCompletionsWithAuthAndStreamLimits(executor ChatCompletionExecutor, maxBodyBytes int64, authenticator APIKeyAuthenticator, limits StreamLimits) gin.HandlerFunc {
	return chatCompletions(executor, maxBodyBytes, limits, authenticator, true)
}

func chatCompletions(executor ChatCompletionExecutor, maxBodyBytes int64, limits StreamLimits, authenticator APIKeyAuthenticator, requireAuth bool) gin.HandlerFunc {
	limiter := newStreamLimiter(limits.MaxConcurrentStreams)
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
		if requireAuth {
			if authenticator == nil {
				writeAPIError(c, NewAPIError(ErrorDependencyUnavailable, "", ""))
				return
			}
			principal, err := AuthenticateBearer(c, authenticator)
			if err != nil {
				writeAPIError(c, err)
				return
			}
			request.Principal = principal
		}
		if executor == nil {
			writeAPIError(c, NewAPIError(ErrorUpstreamUnavailable, "", ""))
			return
		}
		if request.Stream {
			if streamer, ok := executor.(ChatCompletionStreamer); ok {
				writeStreamingChatCompletionWithLimits(c, streamer, request, limits, limiter)
				return
			}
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

func writeStreamingChatCompletion(c *gin.Context, streamer ChatCompletionStreamer, request ChatCompletionRequest) {
	writeStreamingChatCompletionWithLimits(c, streamer, request, StreamLimits{
		UpstreamConnectTimeout: 10 * time.Second,
		FirstByteTimeout:       30 * time.Second,
		IdleTimeout:            30 * time.Second,
		TotalTimeout:           5 * time.Minute,
		MaxResponseBytes:       16 << 20,
		MaxConcurrentStreams:   128,
		HeartbeatInterval:      15 * time.Second,
	}, newStreamLimiter(128))
}

func writeStreamingChatCompletionWithHeartbeat(c *gin.Context, streamer ChatCompletionStreamer, request ChatCompletionRequest, heartbeatInterval time.Duration) {
	writeStreamingChatCompletionWithLimits(c, streamer, request, StreamLimits{
		UpstreamConnectTimeout: 10 * time.Second,
		FirstByteTimeout:       30 * time.Second,
		IdleTimeout:            30 * time.Second,
		TotalTimeout:           5 * time.Minute,
		MaxResponseBytes:       16 << 20,
		MaxConcurrentStreams:   128,
		HeartbeatInterval:      heartbeatInterval,
	}, newStreamLimiter(128))
}

type streamSetupResult struct {
	events <-chan chat.StreamEvent
	err    error
}

func writeStreamingChatCompletionWithLimits(c *gin.Context, streamer ChatCompletionStreamer, request ChatCompletionRequest, limits StreamLimits, limiter *streamLimiter) {
	if !limiter.acquire() {
		writeAPIError(c, NewAPIError(ErrorUpstreamUnavailable, "", ""))
		return
	}
	defer limiter.release()

	var streamCtx context.Context
	var cancelStream context.CancelFunc
	if limits.TotalTimeout > 0 {
		streamCtx, cancelStream = context.WithTimeout(c.Request.Context(), limits.TotalTimeout)
	} else {
		streamCtx, cancelStream = context.WithCancel(c.Request.Context())
	}
	defer cancelStream()

	setup := make(chan streamSetupResult, 1)
	go func() {
		events, err := streamer.Stream(streamCtx, request)
		setup <- streamSetupResult{events: events, err: err}
	}()

	var setupTimer *time.Timer
	var setupTimeout <-chan time.Time
	if limits.UpstreamConnectTimeout > 0 {
		setupTimer = time.NewTimer(limits.UpstreamConnectTimeout)
		setupTimeout = setupTimer.C
		defer setupTimer.Stop()
	}

	var setupResult streamSetupResult
	select {
	case setupResult = <-setup:
	case <-setupTimeout:
		cancelStream()
		if c.Request.Context().Err() == nil {
			writeAPIError(c, NewAPIError(ErrorUpstreamTimeout, "", ""))
		}
		return
	case <-streamCtx.Done():
		return
	}
	if setupResult.err != nil {
		if streamCtx.Err() == nil {
			writeAPIError(c, setupResult.err)
		}
		return
	}
	if setupResult.events == nil {
		writeAPIError(c, NewAPIError(ErrorUpstreamUnavailable, "", ""))
		return
	}
	events := setupResult.events

	c.Header("Content-Type", "text/event-stream; charset=utf-8")
	c.Header("Cache-Control", "no-cache, no-transform")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	writer := newSSEWriter(c.Writer)
	if writer.Flush() != nil {
		cancelStream()
		return
	}

	var heartbeatTicker *time.Ticker
	var heartbeat <-chan time.Time
	if limits.HeartbeatInterval > 0 {
		heartbeatTicker = time.NewTicker(limits.HeartbeatInterval)
		heartbeat = heartbeatTicker.C
		defer heartbeatTicker.Stop()
	}

	var firstByteTimer *time.Timer
	var firstByteTimeout <-chan time.Time
	if limits.FirstByteTimeout > 0 {
		firstByteTimer = time.NewTimer(limits.FirstByteTimeout)
		firstByteTimeout = firstByteTimer.C
		defer firstByteTimer.Stop()
	}

	var idleTimer *time.Timer
	var idleTimeout <-chan time.Time
	var idleStarted bool

	responseBytes := int64(0)
	firstByteReceived := false

	for {
		select {
		case <-streamCtx.Done():
			if c.Request.Context().Err() == nil {
				writeSSEStreamError(writer)
			}
			return
		case <-firstByteTimeout:
			cancelStream()
			if c.Request.Context().Err() == nil {
				writeSSEStreamError(writer)
			}
			return
		case <-idleTimeout:
			cancelStream()
			if c.Request.Context().Err() == nil {
				writeSSEStreamError(writer)
			}
			return
		case <-heartbeat:
			if writer.WriteComment("keep-alive") != nil {
				cancelStream()
				return
			}
		case event, ok := <-events:
			if !ok {
				if streamCtx.Err() != nil {
					if c.Request.Context().Err() == nil {
						writeSSEStreamError(writer)
					}
				} else {
					if err := writer.WriteString("data: [DONE]\n\n"); err != nil {
						cancelStream()
					}
				}
				return
			}
			if streamCtx.Err() != nil {
				return
			}
			if !firstByteReceived {
				firstByteReceived = true
				if firstByteTimer != nil {
					if !firstByteTimer.Stop() {
						select {
						case <-firstByteTimer.C:
						default:
						}
					}
					firstByteTimeout = nil
				}
				if !idleStarted && limits.IdleTimeout > 0 {
					idleTimer = time.NewTimer(limits.IdleTimeout)
					idleTimeout = idleTimer.C
					idleStarted = true
					defer idleTimer.Stop()
				}
			}
			if idleStarted {
				if !idleTimer.Stop() {
					select {
					case <-idleTimer.C:
					default:
					}
				}
				idleTimer.Reset(limits.IdleTimeout)
				idleTimeout = idleTimer.C
			}
			if event.Error != nil {
				writeSSEStreamErrorCode(writer, "upstream_error")
				cancelStream()
				return
			}
			if event.Done {
				if err := writer.WriteString("data: [DONE]\n\n"); err != nil {
					cancelStream()
				}
				return
			}
			if event.Chunk != nil {
				payload, marshalErr := json.Marshal(event.Chunk)
				if marshalErr != nil {
					return
				}
				frameBytes := int64(len("data: ")) + int64(len(payload)) + int64(len("\n\n"))
				if limits.MaxResponseBytes > 0 && responseBytes+frameBytes > limits.MaxResponseBytes {
					writeSSEStreamErrorCode(writer, "response_too_large")
					cancelStream()
					return
				}
				responseBytes += frameBytes
				if err := writer.WriteData(payload); err != nil {
					cancelStream()
					return
				}
			} else if event.Usage != nil {
				payload, marshalErr := json.Marshal(map[string]any{
					"id":      "",
					"object":  "chat.completion.chunk",
					"choices": []chat.StreamChoice{},
					"usage":   event.Usage,
				})
				if marshalErr != nil {
					return
				}
				frameBytes := int64(len("data: ")) + int64(len(payload)) + int64(len("\n\n"))
				if limits.MaxResponseBytes > 0 && responseBytes+frameBytes > limits.MaxResponseBytes {
					writeSSEStreamErrorCode(writer, "response_too_large")
					cancelStream()
					return
				}
				responseBytes += frameBytes
				if err := writer.WriteData(payload); err != nil {
					cancelStream()
					return
				}
			}
		}
	}
}

type sseWriter struct {
	writer gin.ResponseWriter
}

func writeSSEStreamError(writer *sseWriter) {
	writeSSEStreamErrorCode(writer, "upstream_timeout")
}

func writeSSEStreamErrorCode(writer *sseWriter, code string) {
	payload, err := json.Marshal(map[string]any{
		"error": map[string]string{
			"message": "The upstream stream failed.",
			"type":    "server_error",
			"code":    code,
		},
	})
	if err == nil {
		_ = writer.WriteData(payload)
	}
}

func newSSEWriter(writer gin.ResponseWriter) *sseWriter {
	return &sseWriter{writer: writer}
}

func (w *sseWriter) WriteString(frame string) error {
	if _, err := io.WriteString(w.writer, frame); err != nil {
		return err
	}
	return http.NewResponseController(w.writer).Flush()
}

func (w *sseWriter) WriteData(payload []byte) error {
	if _, err := io.WriteString(w.writer, "data: "+string(payload)+"\n\n"); err != nil {
		return err
	}
	return w.Flush()
}

func (w *sseWriter) WriteComment(comment string) error {
	return w.WriteString(": " + comment + "\n\n")
}

func (w *sseWriter) Flush() error {
	return http.NewResponseController(w.writer).Flush()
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
	request.IncludeUsage = request.StreamOptions != nil && request.StreamOptions.IncludeUsage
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
