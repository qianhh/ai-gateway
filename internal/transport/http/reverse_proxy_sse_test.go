package http

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/qianhh/ai-gateway/internal/chat"
	"github.com/qianhh/ai-gateway/internal/config"
	"github.com/qianhh/ai-gateway/internal/transport/http/handler"
)

type reverseProxySSEExecutor struct {
	requestCanceled chan struct{}
}

type reverseProxySSEAuthenticator struct{}

func (reverseProxySSEAuthenticator) Authenticate(context.Context, string) (chat.Principal, error) {
	return chat.Principal{TenantID: "tenant-a", KeyID: "key-a"}, nil
}

func (e *reverseProxySSEExecutor) Complete(context.Context, handler.ChatCompletionRequest) (json.RawMessage, error) {
	return nil, nil
}

func (e *reverseProxySSEExecutor) Stream(ctx context.Context, _ handler.ChatCompletionRequest) (<-chan chat.StreamEvent, error) {
	events := make(chan chat.StreamEvent)
	go func() {
		defer close(events)
		select {
		case events <- chat.StreamEvent{Chunk: &chat.StreamChunk{
			ID: "chatcmpl-proxy-test", Object: "chat.completion.chunk", Model: "test-model",
			Choices: []chat.StreamChoice{{Index: 0, Delta: chat.Message{Role: "assistant", Content: json.RawMessage(`"first"`)}}},
		}}:
		case <-ctx.Done():
			return
		}
		<-ctx.Done()
		close(e.requestCanceled)
	}()
	return events, nil
}

func TestReverseProxySSEFlushesChunksAndCancelsUpstreamOnDisconnect(t *testing.T) {
	executor := &reverseProxySSEExecutor{
		requestCanceled: make(chan struct{}),
	}
	gateway := httptest.NewServer(NewServerWithServices(configForProxyTest(), executor, reverseProxySSEAuthenticator{}, nil).Engine())
	defer gateway.Close()
	gatewayURL, err := url.Parse(gateway.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(gatewayURL)
	proxy.FlushInterval = -1
	edge := httptest.NewServer(proxy)
	defer edge.Close()

	requestBody := `{"model":"test-model","messages":[{"role":"user","content":"hello"}],"stream":true}`
	request, err := http.NewRequest(http.MethodPost, edge.URL+"/v1/chat/completions", strings.NewReader(requestBody))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer proxy-test-key")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		t.Fatalf("stream status = %d, body = %s", response.StatusCode, body)
	}

	line := make(chan string, 1)
	readErr := make(chan error, 1)
	go func() {
		value, err := bufio.NewReader(response.Body).ReadString('\n')
		if err != nil {
			readErr <- err
			return
		}
		line <- value
	}()
	select {
	case value := <-line:
		if !strings.HasPrefix(value, "data: ") {
			t.Fatalf("first visible line = %q, want an SSE data frame", value)
		}
	case err := <-readErr:
		t.Fatalf("read first SSE chunk: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("first SSE chunk was buffered before reaching the client")
	}

	if err := response.Body.Close(); err != nil {
		t.Fatalf("close client response: %v", err)
	}
	select {
	case <-executor.requestCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("client disconnect did not cancel the upstream request")
	}
}

func configForProxyTest() config.Config {
	return config.Config{
		Addr:                ":0",
		MaxRequestBodyBytes: config.DefaultMaxRequestBodyBytes,
		ReadTimeout:         config.DefaultReadTimeout,
		WriteTimeout:        config.DefaultWriteTimeout,
		IdleTimeout:         config.DefaultIdleTimeout,
		ReadHeaderTimeout:   config.DefaultReadHeaderTimeout,
		MaxHeaderBytes:      config.DefaultMaxHeaderBytes,
		StreamIdleTimeout:   time.Second,
		StreamTotalTimeout:  5 * time.Second,
	}
}
