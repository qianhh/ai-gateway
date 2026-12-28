package service

import (
	"context"
	"errors"
	"testing"

	"github.com/qianhh/ai-gateway/internal/authz"
	"github.com/qianhh/ai-gateway/internal/chat"
	"github.com/qianhh/ai-gateway/internal/provider"
)

func TestScopedModelAuthorizerChecksTenantAndScope(t *testing.T) {
	authorizer := NewScopedModelAuthorizer(&testModelCatalog{models: []ScopedModel{
		{TenantID: "tenant-a", Model: chat.Model{ID: "model-a"}},
		{TenantID: "tenant-b", Model: chat.Model{ID: "model-b"}},
	}})
	base := chat.Principal{TenantID: "tenant-a", KeyID: "key-a", Roles: []chat.Role{chat.RoleModelOperator}, ModelScopes: []string{"model-a"}}
	tests := []struct {
		name      string
		principal chat.Principal
		model     string
		wantErr   error
	}{
		{name: "allowed", principal: base, model: "model-a"},
		{name: "empty scope", principal: chat.Principal{TenantID: base.TenantID, KeyID: base.KeyID, Roles: base.Roles}, model: "model-a", wantErr: authz.ErrModelUnavailable},
		{name: "scope mismatch", principal: base, model: "model-b", wantErr: authz.ErrModelUnavailable},
		{name: "cross tenant model", principal: chat.Principal{TenantID: "tenant-a", KeyID: "key-a", Roles: base.Roles, ModelScopes: []string{"model-b"}}, model: "model-b", wantErr: authz.ErrModelUnavailable},
		{name: "missing model", principal: base, model: "missing", wantErr: authz.ErrModelUnavailable},
		{name: "role denied", principal: chat.Principal{TenantID: base.TenantID, KeyID: base.KeyID, Roles: []chat.Role{chat.RoleUsageReader}, ModelScopes: base.ModelScopes}, model: "model-a", wantErr: authz.ErrPermissionDenied},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := authorizer.AuthorizeModel(context.Background(), tt.principal, tt.model)
			if tt.wantErr == nil && err != nil {
				t.Fatalf("AuthorizeModel() error = %v", err)
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("AuthorizeModel() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestChatCompletionAuthorizationRunsBeforeProvider(t *testing.T) {
	fake := &recordingAdapter{Adapter: provider.NewFakeAdapter(provider.FakeSuccess)}
	service := NewChatCompletionServiceWithAuthorizer(fake, NewScopedModelAuthorizer(&testModelCatalog{models: []ScopedModel{
		{TenantID: "tenant-a", Model: chat.Model{ID: "model-a"}},
	}}))
	request := chat.CompletionRequest{
		Model: "model-a", Principal: chat.Principal{
			TenantID: "tenant-a", KeyID: "key-a", Roles: []chat.Role{chat.RoleModelOperator},
		},
	}
	if _, err := service.Complete(context.Background(), request); !errors.Is(err, authz.ErrModelUnavailable) {
		t.Fatalf("Complete() error = %v, want model unavailable", err)
	}
	if _, err := service.Stream(context.Background(), request); !errors.Is(err, authz.ErrModelUnavailable) {
		t.Fatalf("Stream() error = %v, want model unavailable", err)
	}
	if fake.calls != 0 {
		t.Fatalf("provider calls = %d, want 0", fake.calls)
	}
}
