package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/qianhh/ai-gateway/internal/chat"
	"github.com/qianhh/ai-gateway/internal/config"
	"github.com/qianhh/ai-gateway/internal/provider"
	"github.com/qianhh/ai-gateway/internal/service"
	"github.com/qianhh/ai-gateway/internal/transport/http/handler"
)

type contractAuthenticator struct{}

func (contractAuthenticator) Authenticate(context.Context, string) (chat.Principal, error) {
	return chat.Principal{
		TenantID:    "tenant-a",
		KeyID:       "key-a",
		Roles:       []chat.Role{chat.RoleModelOperator},
		ModelScopes: []string{"gpt-a"},
	}, nil
}

type contractModelCatalog struct{}

func (contractModelCatalog) List(context.Context) ([]service.ScopedModel, error) {
	return []service.ScopedModel{{TenantID: "tenant-a", Model: chat.Model{ID: "gpt-a"}}}, nil
}

type contractInvalidAuthenticator struct{}

func (contractInvalidAuthenticator) Authenticate(context.Context, string) (chat.Principal, error) {
	return chat.Principal{}, &contractAuthError{}
}

type contractAuthError struct{}

func (*contractAuthError) Error() string { return "invalid credential" }

type contractModelLister struct{}

func (contractModelLister) List(context.Context, chat.Principal) (chat.ModelList, error) {
	return chat.ModelList{
		Object: "list",
		Data: []chat.Model{{
			ID: "gpt-a", Object: "model", Created: 1700000000, OwnedBy: "tenant-a",
		}},
	}, nil
}

func TestOpenAIContractTextToolsJSONAndUsage(t *testing.T) {
	tests := []struct {
		name    string
		fixture string
		setup   func(*provider.FakeAdapter)
		check   func(*testing.T, map[string]any)
	}{
		{
			name:    "text",
			fixture: "chat_completion_text.json",
			check: func(t *testing.T, response map[string]any) {
				t.Helper()
				usage, ok := response["usage"].(map[string]any)
				if !ok {
					t.Fatalf("usage = %#v, want normalized usage", response["usage"])
				}
				if usage["prompt_tokens"] != float64(1) ||
					usage["completion_tokens"] != float64(1) ||
					usage["total_tokens"] != float64(2) {
					t.Errorf("usage = %#v", usage)
				}
			},
		},
		{
			name:    "tool calling",
			fixture: "chat_completion_tools.json",
			setup: func(fake *provider.FakeAdapter) {
				fake.CompleteResponse = provider.Response{
					ID: "chatcmpl-contract-tools", Object: "chat.completion", Model: "gpt-a", Created: 1700000000,
					Choices: []provider.Choice{{
						Index: 0,
						Message: provider.Message{
							Role: "assistant",
							ToolCalls: []provider.ToolCall{{
								ID: "call-contract", Type: "function",
								Function: provider.ToolCallFunction{Name: "get_weather", Arguments: `{"city":"Taipei"}`},
							}},
						},
						FinishReason: stringPointer("tool_calls"),
					}},
					Usage: &provider.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5, Source: chat.UsageSourceProviderReported},
				}
			},
			check: func(t *testing.T, response map[string]any) {
				t.Helper()
				choices, ok := response["choices"].([]any)
				if !ok || len(choices) != 1 {
					t.Fatalf("choices = %#v", response["choices"])
				}
				choice := choices[0].(map[string]any)
				message := choice["message"].(map[string]any)
				toolCalls := message["tool_calls"].([]any)
				if len(toolCalls) != 1 {
					t.Fatalf("tool_calls = %#v", toolCalls)
				}
				call := toolCalls[0].(map[string]any)
				function := call["function"].(map[string]any)
				if call["id"] != "call-contract" ||
					function["name"] != "get_weather" ||
					function["arguments"] != `{"city":"Taipei"}` ||
					choice["finish_reason"] != "tool_calls" {
					t.Errorf("tool call choice = %#v", choice)
				}
			},
		},
		{
			name:    "json schema",
			fixture: "chat_completion_json_schema.json",
			setup: func(fake *provider.FakeAdapter) {
				fake.CompleteResponse = provider.Response{
					ID: "chatcmpl-contract-json", Object: "chat.completion", Model: "gpt-a", Created: 1700000000,
					Choices: []provider.Choice{{
						Index: 0,
						Message: provider.Message{
							Role: "assistant", Content: json.RawMessage(`"{\"answer\":\"ok\"}"`),
						},
						FinishReason: stringPointer("stop"),
					}},
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fixture := loadContractFixture(t, tt.fixture)
			request := fixture["request"].(map[string]any)
			expected := fixture["expected"].(map[string]any)
			fake := provider.NewFakeAdapter(provider.FakeSuccess)
			fake.CompleteResponse.Model = "gpt-a"
			fake.CompleteResponse.Created = 1700000000
			if tt.setup != nil {
				tt.setup(fake)
			}

			s := newContractServer(service.NewChatCompletionServiceWithAuthorizer(fake, service.NewScopedModelAuthorizer(contractModelCatalog{})), contractAuthenticator{}, contractModelLister{})
			recorder := performContractRequest(s, http.MethodPost, "/v1/chat/completions", request)

			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", recorder.Code, recorder.Body.String())
			}
			var response map[string]any
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if response["object"] != expected["object"] {
				t.Errorf("object = %v, want %v", response["object"], expected["object"])
			}
			if response["model"] != "gpt-a" {
				t.Errorf("model = %v, want gpt-a", response["model"])
			}
			if tt.check != nil {
				tt.check(t, response)
			}
		})
	}
}

func TestOpenAIContractStreaming(t *testing.T) {
	fixture := loadContractFixture(t, "chat_completion_stream.json")
	request := fixture["request"].(map[string]any)
	stop := "stop"
	fake := provider.NewFakeAdapter(provider.FakeSuccess)
	fake.StreamEvents = []provider.StreamEvent{
		{
			Type: provider.StreamEventChunk,
			Chunk: &provider.StreamChunk{
				ID: "chatcmpl-contract-stream", Object: "chat.completion.chunk", Created: 1700000000, Model: "gpt-a",
				Choices: []provider.StreamChoice{{
					Index:        0,
					Delta:        provider.Message{Role: "assistant", Content: json.RawMessage(`"hello"`)},
					FinishReason: &stop,
				}},
			},
		},
		{
			Type: provider.StreamEventUsage,
			Usage: &provider.Usage{
				PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5,
				Source: chat.UsageSourceProviderReported,
			},
		},
		{Type: provider.StreamEventDone},
	}

	s := newContractServer(service.NewChatCompletionServiceWithAuthorizer(fake, service.NewScopedModelAuthorizer(contractModelCatalog{})), contractAuthenticator{}, contractModelLister{})
	recorder := performContractRequest(s, http.MethodPost, "/v1/chat/completions", request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", recorder.Code, recorder.Body.String())
	}
	if recorder.Header().Get("Content-Type") != "text/event-stream; charset=utf-8" {
		t.Errorf("Content-Type = %q", recorder.Header().Get("Content-Type"))
	}
	body := recorder.Body.String()
	for _, want := range []string{`"finish_reason":"stop"`, `"usage":`, "data: [DONE]\n\n"} {
		if !strings.Contains(body, want) {
			t.Errorf("stream body missing %q: %s", want, body)
		}
	}
}

func TestOpenAIContractModels(t *testing.T) {
	fixture := loadContractFixture(t, "models.json")
	expected := fixture["expected"].(map[string]any)
	s := newContractServer(service.NewChatCompletionServiceWithAuthorizer(provider.NewFakeAdapter(provider.FakeSuccess), service.NewScopedModelAuthorizer(contractModelCatalog{})), contractAuthenticator{}, contractModelLister{})
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer contract-key")
	recorder := httptest.NewRecorder()
	s.Engine().ServeHTTP(recorder, req)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", recorder.Code, recorder.Body.String())
	}
	var response chat.ModelList
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode model list: %v", err)
	}
	if response.Object != expected["object"] {
		t.Errorf("object = %q, want %q", response.Object, expected["object"])
	}
	if len(response.Data) != 1 || response.Data[0].ID != "gpt-a" ||
		response.Data[0].OwnedBy != "tenant-a" {
		t.Errorf("model list = %#v", response)
	}
}

func TestOpenAIContractUnsupportedFieldsAndErrorEnvelopes(t *testing.T) {
	fixture := loadContractFixture(t, "errors.json")
	s := newContractServer(service.NewChatCompletionServiceWithAuthorizer(provider.NewFakeAdapter(provider.FakeSuccess), service.NewScopedModelAuthorizer(contractModelCatalog{})), contractAuthenticator{}, contractModelLister{})

	for _, name := range []string{"unsupported_multimodal", "unsupported_top_level_field", "missing_model"} {
		t.Run(name, func(t *testing.T) {
			testCase := fixture[name].(map[string]any)
			recorder := performContractRequest(s, http.MethodPost, "/v1/chat/completions", testCase["request"].(map[string]any))
			wantStatus := int(testCase["status"].(float64))
			if recorder.Code != wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", recorder.Code, wantStatus, recorder.Body.String())
			}
			assertContractErrorEnvelope(t, recorder, testCase["type"].(string), testCase["code"].(string))
		})
	}

	t.Run("missing api key", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		recorder := httptest.NewRecorder()
		s.Engine().ServeHTTP(recorder, req)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", recorder.Code)
		}
		assertContractErrorEnvelope(t, recorder, "authentication_error", "missing_api_key")
	})

	t.Run("invalid api key", func(t *testing.T) {
		s := newContractServer(service.NewChatCompletionService(provider.NewFakeAdapter(provider.FakeSuccess)), contractInvalidAuthenticator{}, contractModelLister{})
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.Header.Set("Authorization", "Bearer invalid")
		recorder := httptest.NewRecorder()
		s.Engine().ServeHTTP(recorder, req)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", recorder.Code)
		}
		assertContractErrorEnvelope(t, recorder, "authentication_error", "invalid_api_key")
	})
}

func newContractServer(executor handler.ChatCompletionExecutor, authenticator handler.APIKeyAuthenticator, lister handler.ModelLister) *Server {
	return NewServerWithServices(config.Config{
		Addr:                ":0",
		MaxRequestBodyBytes: config.DefaultMaxRequestBodyBytes,
		ReadTimeout:         config.DefaultReadTimeout,
		WriteTimeout:        config.DefaultWriteTimeout,
		IdleTimeout:         config.DefaultIdleTimeout,
		ReadHeaderTimeout:   config.DefaultReadHeaderTimeout,
		MaxHeaderBytes:      config.DefaultMaxHeaderBytes,
	}, executor, authenticator, lister)
}

func performContractRequest(s *Server, method, path string, request map[string]any) *httptest.ResponseRecorder {
	body, _ := json.Marshal(request)
	req := httptest.NewRequest(method, path, strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer contract-key")
	recorder := httptest.NewRecorder()
	s.Engine().ServeHTTP(recorder, req)
	return recorder
}

func assertContractErrorEnvelope(t *testing.T, recorder *httptest.ResponseRecorder, wantType, wantCode string) {
	t.Helper()
	var response struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Param   any    `json:"param"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
	if response.Error.Type != wantType || response.Error.Code != wantCode {
		t.Errorf("error = %#v, want type=%q code=%q", response.Error, wantType, wantCode)
	}
	if response.Error.Message == "" {
		t.Errorf("error envelope = %#v", response.Error)
	}
}

func loadContractFixture(t *testing.T, name string) map[string]any {
	t.Helper()
	path := "../../../test/fixtures/openai/v1/" + name
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", path, err)
	}
	var fixture map[string]any
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatalf("decode fixture %s: %v", path, err)
	}
	return fixture
}

func stringPointer(value string) *string {
	return &value
}
