package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/qianhh/ai-gateway/internal/chat"
)

type testChatCompletionExecutor struct {
	calls        int
	response     json.RawMessage
	err          error
	request      ChatCompletionRequest
	streamEvents []chat.StreamEvent
}

func (e *testChatCompletionExecutor) Complete(_ context.Context, request ChatCompletionRequest) (json.RawMessage, error) {
	e.calls++
	e.request = request
	return e.response, e.err
}

func (e *testChatCompletionExecutor) Stream(ctx context.Context, request ChatCompletionRequest) (<-chan chat.StreamEvent, error) {
	e.calls++
	e.request = request
	if e.err != nil {
		return nil, e.err
	}
	events := make(chan chat.StreamEvent, len(e.streamEvents))
	for _, event := range e.streamEvents {
		events <- event
	}
	close(events)
	return events, nil
}

func TestChatCompletionsRejectsInvalidRequestsBeforeExecution(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name       string
		body       string
		maxBytes   int64
		wantStatus int
		wantCode   APIErrorCode
	}{
		{
			name:       "malformed JSON",
			body:       `{"model":`,
			maxBytes:   1024,
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorInvalidJSON,
		},
		{
			name:       "oversized body",
			body:       `{"model":"m","messages":[{"role":"user","content":"long"}]}`,
			maxBytes:   8,
			wantStatus: http.StatusRequestEntityTooLarge,
			wantCode:   ErrorRequestTooLarge,
		},
		{
			name:       "missing model",
			body:       `{"messages":[{"role":"user","content":"hi"}]}`,
			maxBytes:   1024,
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorMissingRequiredParameter,
		},
		{
			name:       "missing messages",
			body:       `{"model":"m"}`,
			maxBytes:   1024,
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorMissingRequiredParameter,
		},
		{
			name:       "unsupported field",
			body:       `{"model":"m","messages":[{"role":"user","content":"hi"}],"modalities":["image"]}`,
			maxBytes:   1024,
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorUnsupportedParameter,
		},
		{
			name:       "unsupported nested field",
			body:       `{"model":"m","messages":[{"role":"user","content":"hi"}],"stream_options":{"include_usage":true,"other":true}}`,
			maxBytes:   1024,
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorUnsupportedParameter,
		},
		{
			name:       "invalid sampling range",
			body:       `{"model":"m","messages":[{"role":"user","content":"hi"}],"temperature":3}`,
			maxBytes:   1024,
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorInvalidParameter,
		},
		{
			name:       "multimodal message content",
			body:       `{"model":"m","messages":[{"role":"user","content":[{"type":"image_url"}]}]}`,
			maxBytes:   1024,
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorUnsupportedParameter,
		},
		{
			name:       "conflicting output limits",
			body:       `{"model":"m","messages":[{"role":"user","content":"hi"}],"max_tokens":8,"max_completion_tokens":8}`,
			maxBytes:   1024,
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorInvalidParameter,
		},
		{
			name:       "unsupported response format",
			body:       `{"model":"m","messages":[{"role":"user","content":"hi"}],"response_format":{"type":"text"}}`,
			maxBytes:   1024,
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorUnsupportedParameter,
		},
		{
			name:       "json schema requires an object schema",
			body:       `{"model":"m","messages":[{"role":"user","content":"hi"}],"response_format":{"type":"json_schema","json_schema":{"name":"answer","schema":[]}}}`,
			maxBytes:   1024,
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorInvalidParameter,
		},
		{
			name:       "json object cannot include a schema",
			body:       `{"model":"m","messages":[{"role":"user","content":"hi"}],"response_format":{"type":"json_object","json_schema":{"name":"answer","schema":{"type":"object"}}}}`,
			maxBytes:   1024,
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorInvalidParameter,
		},
		{
			name:       "trailing JSON value",
			body:       `{"model":"m","messages":[{"role":"user","content":"hi"}]}{}`,
			maxBytes:   1024,
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorInvalidJSON,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			executor := &testChatCompletionExecutor{response: json.RawMessage(`{"id":"chatcmpl-test"}`)}
			recorder := serveChatRequest(executor, tt.maxBytes, tt.body, "application/json")
			if recorder.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", recorder.Code, tt.wantStatus, recorder.Body.String())
			}
			var response errorResponse
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode error response: %v", err)
			}
			if response.Error.Code != string(tt.wantCode) {
				t.Errorf("error code = %q, want %q", response.Error.Code, tt.wantCode)
			}
			if executor.calls != 0 {
				t.Errorf("executor calls = %d, want 0", executor.calls)
			}
		})
	}
}

func TestChatCompletionsAcceptsDocumentedInitialFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	executor := &testChatCompletionExecutor{response: json.RawMessage(`{"id":"chatcmpl-test","object":"chat.completion"}`)}
	body := `{
		"model":"logical-model",
		"messages":[{"role":"user","content":"hello"}],
		"stream":true,
		"temperature":0.7,
		"top_p":0.9,
		"n":1,
		"stop":["END"],
		"max_completion_tokens":32,
		"presence_penalty":0.2,
		"frequency_penalty":-0.2,
		"logit_bias":{"12":1},
		"user":"client",
		"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object","properties":{"q":{"type":"string"}}}}}],
		"tool_choice":{"type":"function","function":{"name":"lookup"}},
		"parallel_tool_calls":true,
		"response_format":{"type":"json_schema","json_schema":{"name":"answer","schema":{"type":"object"},"strict":true}},
		"stream_options":{"include_usage":true}
	}`
	recorder := serveChatRequest(executor, 2048, body, "application/json; charset=utf-8")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body = %s", recorder.Code, http.StatusOK, recorder.Body.String())
	}
	if executor.calls != 1 {
		t.Fatalf("executor calls = %d, want 1", executor.calls)
	}
	if executor.request.Model != "logical-model" || !executor.request.Stream {
		t.Errorf("executor received request = %#v", executor.request)
	}
	if !executor.request.IncludeUsage {
		t.Errorf("executor IncludeUsage = false, want true")
	}
}

func TestChatCompletionsAcceptsJSONObjectResponseFormat(t *testing.T) {
	gin.SetMode(gin.TestMode)
	executor := &testChatCompletionExecutor{response: json.RawMessage(`{"id":"chatcmpl-test","object":"chat.completion"}`)}
	body := `{"model":"m","messages":[{"role":"user","content":"hi"}],"response_format":{"type":"json_object"}}`
	recorder := serveChatRequest(executor, 1024, body, "application/json")

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body = %s", recorder.Code, http.StatusOK, recorder.Body.String())
	}
	if executor.calls != 1 {
		t.Fatalf("executor calls = %d, want 1", executor.calls)
	}
	if executor.request.ResponseFormat == nil || executor.request.ResponseFormat.Type != "json_object" {
		t.Errorf("executor response format = %#v, want json_object", executor.request.ResponseFormat)
	}
}

func TestChatCompletionsStreamsToolCallDeltas(t *testing.T) {
	gin.SetMode(gin.TestMode)
	index := 0
	executor := &testChatCompletionExecutor{
		streamEvents: []chat.StreamEvent{
			{Chunk: &chat.StreamChunk{
				ID: "chatcmpl-tool", Object: "chat.completion.chunk", Model: "m",
				Choices: []chat.StreamChoice{{
					Index: 0,
					Delta: chat.Message{
						Role: "assistant",
						ToolCalls: []chat.ToolCall{{
							Index: &index,
							ID:    "call-1",
							Type:  "function",
							Function: chat.ToolCallFunction{
								Name: "lookup", Arguments: `{"q":"hi"}`,
							},
						}},
					},
					FinishReason: stringPointer("tool_calls"),
				}},
			}},
			{Done: true},
		},
	}
	body := `{
		"model":"m",
		"messages":[{"role":"user","content":"hi"}],
		"stream":true,
		"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}],
		"tool_choice":"auto"
	}`
	recorder := serveChatRequest(executor, 2048, body, "application/json")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body = %s", recorder.Code, http.StatusOK, recorder.Body.String())
	}
	if recorder.Header().Get("Content-Type") != "text/event-stream; charset=utf-8" {
		t.Errorf("Content-Type = %q", recorder.Header().Get("Content-Type"))
	}
	if !strings.Contains(recorder.Body.String(), `"tool_calls"`) ||
		!strings.Contains(recorder.Body.String(), `"arguments":"{\"q\":\"hi\"}"`) ||
		!strings.Contains(recorder.Body.String(), "data: [DONE]\n\n") {
		t.Errorf("stream body = %q", recorder.Body.String())
	}
}

type delayedHeartbeatExecutor struct {
	delay       time.Duration
	deadline    time.Time
	hasDeadline bool
}

func (e *delayedHeartbeatExecutor) Complete(context.Context, ChatCompletionRequest) (json.RawMessage, error) {
	return nil, errors.New("not implemented")
}

func (e *delayedHeartbeatExecutor) Stream(ctx context.Context, _ ChatCompletionRequest) (<-chan chat.StreamEvent, error) {
	e.deadline, e.hasDeadline = ctx.Deadline()
	events := make(chan chat.StreamEvent)
	go func() {
		defer close(events)
		time.Sleep(e.delay)
		events <- chat.StreamEvent{Chunk: &chat.StreamChunk{
			ID: "chatcmpl-heartbeat", Object: "chat.completion.chunk", Model: "m",
			Choices: []chat.StreamChoice{{Index: 0, Delta: chat.Message{Role: "assistant", Content: json.RawMessage(`"hello"`)}}},
		}}
	}()
	return events, nil
}

func TestStreamingChatCompletionWritesHeartbeatBeforeDelayedFrame(t *testing.T) {
	gin.SetMode(gin.TestMode)
	executor := &delayedHeartbeatExecutor{delay: 35 * time.Millisecond}
	requestDeadline := time.Now().Add(time.Minute).Round(0)
	ctx, cancel := context.WithDeadline(context.Background(), requestDeadline)
	defer cancel()
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = request

	writeStreamingChatCompletionWithHeartbeat(c, executor, ChatCompletionRequest{}, 10*time.Millisecond)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if got := recorder.Header().Get("Content-Type"); got != "text/event-stream; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := recorder.Header().Get("Cache-Control"); got != "no-cache, no-transform" {
		t.Errorf("Cache-Control = %q", got)
	}
	if got := recorder.Header().Get("X-Accel-Buffering"); got != "no" {
		t.Errorf("X-Accel-Buffering = %q", got)
	}
	body := recorder.Body.String()
	heartbeatIndex := strings.Index(body, ": keep-alive\n\n")
	frameIndex := strings.Index(body, "data:")
	if heartbeatIndex < 0 {
		t.Fatalf("heartbeat missing from stream: %q", body)
	}
	if frameIndex < 0 {
		t.Fatalf("data frame missing from stream: %q", body)
	}
	if heartbeatIndex > frameIndex {
		t.Errorf("heartbeat = %d, data frame = %d; want heartbeat before data", heartbeatIndex, frameIndex)
	}
	if !executor.hasDeadline || !executor.deadline.Equal(requestDeadline) {
		t.Errorf("upstream deadline = %v, want original %v", executor.deadline, requestDeadline)
	}
}

func TestSSEWriterDataFrameFlushes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)

	writer := newSSEWriter(c.Writer)
	if err := writer.WriteData([]byte(`{"id":"chatcmpl-test"}`)); err != nil {
		t.Fatalf("WriteData() error = %v", err)
	}

	if got := recorder.Body.String(); got != "data: {\"id\":\"chatcmpl-test\"}\n\n" {
		t.Errorf("body = %q", got)
	}
	if !recorder.Flushed {
		t.Error("WriteData() did not flush the response")
	}
}

type noEventStreamExecutor struct{}

func (noEventStreamExecutor) Complete(context.Context, ChatCompletionRequest) (json.RawMessage, error) {
	return nil, errors.New("not implemented")
}

func (noEventStreamExecutor) Stream(context.Context, ChatCompletionRequest) (<-chan chat.StreamEvent, error) {
	events := make(chan chat.StreamEvent)
	return events, nil
}

func TestStreamingChatCompletionFirstByteTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	writeStreamingChatCompletionWithLimits(c, noEventStreamExecutor{}, ChatCompletionRequest{}, StreamLimits{
		UpstreamConnectTimeout: time.Second,
		FirstByteTimeout:       15 * time.Millisecond,
		IdleTimeout:            time.Second,
		TotalTimeout:           time.Second,
		MaxResponseBytes:       1024,
		HeartbeatInterval:      0,
	}, newStreamLimiter(1))

	if !strings.Contains(recorder.Body.String(), `"code":"upstream_timeout"`) {
		t.Errorf("stream body = %q, want upstream timeout error", recorder.Body.String())
	}
	if strings.Contains(recorder.Body.String(), "data: [DONE]") {
		t.Errorf("stream body = %q, want no terminal marker", recorder.Body.String())
	}
}

func TestStreamingChatCompletionResponseSizeLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	executor := &testChatCompletionExecutor{streamEvents: []chat.StreamEvent{{
		Chunk: &chat.StreamChunk{
			ID: "chatcmpl-size", Object: "chat.completion.chunk", Model: "m",
			Choices: []chat.StreamChoice{{Index: 0, Delta: chat.Message{
				Role: "assistant", Content: json.RawMessage(`"oversized"`),
			}}},
		},
	}}}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	writeStreamingChatCompletionWithLimits(c, executor, ChatCompletionRequest{}, StreamLimits{
		UpstreamConnectTimeout: time.Second,
		FirstByteTimeout:       time.Second,
		IdleTimeout:            time.Second,
		TotalTimeout:           time.Second,
		MaxResponseBytes:       1,
		HeartbeatInterval:      0,
	}, newStreamLimiter(1))

	if !strings.Contains(recorder.Body.String(), `"code":"response_too_large"`) {
		t.Errorf("stream body = %q, want response size error", recorder.Body.String())
	}
	if strings.Contains(recorder.Body.String(), "data: [DONE]") {
		t.Errorf("stream body = %q, want no terminal marker", recorder.Body.String())
	}
}

func TestStreamLimiterReleasesSlot(t *testing.T) {
	limiter := newStreamLimiter(1)
	if !limiter.acquire() {
		t.Fatal("first acquire() = false, want true")
	}
	if limiter.acquire() {
		t.Fatal("second acquire() = true, want false")
	}
	limiter.release()
	if !limiter.acquire() {
		t.Fatal("acquire() after release = false, want true")
	}
}

type cancellationStreamExecutor struct {
	upstreamDone chan struct{}
}

func (e *cancellationStreamExecutor) Complete(context.Context, ChatCompletionRequest) (json.RawMessage, error) {
	return nil, errors.New("not implemented")
}

func (e *cancellationStreamExecutor) Stream(ctx context.Context, _ ChatCompletionRequest) (<-chan chat.StreamEvent, error) {
	events := make(chan chat.StreamEvent)
	go func() {
		defer close(events)
		<-ctx.Done()
		close(e.upstreamDone)
	}()
	return events, nil
}

func TestStreamingChatCompletionCancelsUpstreamOnClientCancellation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	requestCtx, cancelRequest := context.WithCancel(context.Background())
	executor := &cancellationStreamExecutor{upstreamDone: make(chan struct{})}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(requestCtx)

	done := make(chan struct{})
	go func() {
		writeStreamingChatCompletionWithLimits(c, executor, ChatCompletionRequest{}, StreamLimits{
			UpstreamConnectTimeout: time.Second,
			FirstByteTimeout:       time.Second,
			IdleTimeout:            time.Second,
			TotalTimeout:           time.Second,
			MaxResponseBytes:       1024,
			HeartbeatInterval:      0,
		}, newStreamLimiter(1))
		close(done)
	}()

	cancelRequest()
	select {
	case <-executor.upstreamDone:
	case <-time.After(time.Second):
		t.Fatal("upstream context was not canceled")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stream handler did not stop after client cancellation")
	}
}

func TestChatCompletionsDoNotExposeExecutorErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	executor := &testChatCompletionExecutor{err: errors.New("provider credential=secret raw body")}
	body := `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
	recorder := serveChatRequest(executor, 1024, body, "application/json")
	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusBadGateway)
	}
	if strings.Contains(recorder.Body.String(), "secret") || strings.Contains(recorder.Body.String(), "raw body") {
		t.Fatalf("response exposed executor error: %s", recorder.Body.String())
	}
}

func TestChatCompletionsRejectsInvalidContentType(t *testing.T) {
	gin.SetMode(gin.TestMode)
	executor := &testChatCompletionExecutor{}
	recorder := serveChatRequest(executor, 1024, `{}`, "text/plain")
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusBadRequest)
	}
	if executor.calls != 0 {
		t.Errorf("executor calls = %d, want 0", executor.calls)
	}
}

func TestChatCompletionsEnforcesBodyLimitWithoutContentLength(t *testing.T) {
	gin.SetMode(gin.TestMode)
	executor := &testChatCompletionExecutor{}
	router := gin.New()
	router.POST("/v1/chat/completions", ChatCompletions(executor, 8))
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m"}`))
	request.ContentLength = -1
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusRequestEntityTooLarge)
	}
	if executor.calls != 0 {
		t.Errorf("executor calls = %d, want 0", executor.calls)
	}
}

func serveChatRequest(executor ChatCompletionExecutor, maxBytes int64, body, contentType string) *httptest.ResponseRecorder {
	router := gin.New()
	router.POST("/v1/chat/completions", ChatCompletions(executor, maxBytes))
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	request.Header.Set("Content-Type", contentType)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}

func stringPointer(value string) *string { return &value }
