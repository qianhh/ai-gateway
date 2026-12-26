package provider

import (
	"context"
	"errors"
	"testing"

	"github.com/qianhh/ai-gateway/internal/chat"
)

func TestFakeAdapterCompleteScenarios(t *testing.T) {
	tests := []struct {
		name      string
		scenario  FakeScenario
		wantKind  FailureKind
		wantExec  ExecutionStatus
		wantError bool
	}{
		{name: "success", scenario: FakeSuccess},
		{name: "provider rejection", scenario: FakeRejected, wantKind: FailureRejected, wantExec: ExecutionRejected, wantError: true},
		{name: "timeout", scenario: FakeTimeout, wantKind: FailureTimeout, wantExec: ExecutionUnknown, wantError: true},
		{name: "cancellation", scenario: FakeCanceled, wantKind: FailureCanceled, wantExec: ExecutionUnknown, wantError: true},
		{name: "ambiguous execution", scenario: FakeAmbiguous, wantKind: FailureUnknown, wantExec: ExecutionUnknown, wantError: true},
		{name: "not sent", scenario: FakeNotSent, wantKind: FailureNotSent, wantExec: ExecutionNotSent, wantError: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			adapter := NewFakeAdapter(tt.scenario)
			response, err := adapter.Complete(context.Background(), Request{RequestID: "req-1", Model: "fake-model"})
			if !tt.wantError {
				if err != nil {
					t.Fatalf("Complete() error = %v", err)
				}
				if response.ID != "chatcmpl-fake" {
					t.Fatalf("Complete() ID = %q, want chatcmpl-fake", response.ID)
				}
				return
			}

			providerErr, ok := IsProviderError(err)
			if !ok {
				t.Fatalf("Complete() error = %T %v, want ProviderError", err, err)
			}
			if providerErr.Kind != tt.wantKind {
				t.Errorf("Kind = %q, want %q", providerErr.Kind, tt.wantKind)
			}
			if providerErr.Execution != tt.wantExec {
				t.Errorf("Execution = %q, want %q", providerErr.Execution, tt.wantExec)
			}
		})
	}
}

func TestFakeAdapterCompleteContextCancellation(t *testing.T) {
	adapter := NewFakeAdapter(FakeSuccess)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := adapter.Complete(ctx, Request{RequestID: "req-canceled"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Complete() error = %v, want context.Canceled", err)
	}
	providerErr, ok := IsProviderError(err)
	if !ok || providerErr.Kind != FailureCanceled {
		t.Fatalf("Complete() error = %T %v, want canceled ProviderError", err, err)
	}
}

func TestFakeAdapterProviderReportedUsage(t *testing.T) {
	adapter := NewFakeAdapter(FakeSuccess)
	response, err := adapter.Complete(context.Background(), Request{RequestID: "req-usage"})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if response.Usage == nil {
		t.Fatal("Complete() usage = nil, want provider usage")
	}
	if response.Usage.Source != chat.UsageSourceProviderReported {
		t.Errorf("usage source = %q, want %q", response.Usage.Source, chat.UsageSourceProviderReported)
	}
}

func TestFakeAdapterStreamSuccessAndCancellation(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		adapter := NewFakeAdapter(FakeSuccess)
		events, err := adapter.Stream(context.Background(), Request{RequestID: "req-stream"})
		if err != nil {
			t.Fatalf("Stream() error = %v", err)
		}

		count := 0
		for event := range events {
			count++
			if event.Type == StreamEventError {
				t.Fatalf("unexpected stream error event: %+v", event.Error)
			}
		}
		if count != 3 {
			t.Fatalf("stream event count = %d, want 3", count)
		}
	})

	t.Run("cancellation", func(t *testing.T) {
		adapter := NewFakeAdapter(FakeSuccess)
		ctx, cancel := context.WithCancel(context.Background())
		events, err := adapter.Stream(ctx, Request{RequestID: "req-stream-canceled"})
		if err != nil {
			t.Fatalf("Stream() error = %v", err)
		}
		cancel()
		for range events {
		}
	})
}
