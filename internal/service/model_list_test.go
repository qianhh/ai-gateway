package service

import (
	"context"
	"errors"
	"testing"

	"github.com/qianhh/ai-gateway/internal/authz"
	"github.com/qianhh/ai-gateway/internal/chat"
)

type testModelCatalog struct {
	models []ScopedModel
	err    error
}

func (c *testModelCatalog) List(context.Context) ([]ScopedModel, error) {
	return c.models, c.err
}

func TestModelListServiceFiltersTenantAndKeyScopes(t *testing.T) {
	catalog := &testModelCatalog{models: []ScopedModel{
		{TenantID: "tenant-a", Model: chat.Model{ID: "gpt-a", OwnedBy: "provider-a"}},
		{TenantID: "tenant-a", Model: chat.Model{ID: "gpt-secret", OwnedBy: "provider-secret"}},
		{TenantID: "tenant-b", Model: chat.Model{ID: "gpt-b", OwnedBy: "provider-b"}},
	}}
	service := NewModelListService(catalog)

	result, err := service.List(context.Background(), chat.Principal{
		TenantID:    "tenant-a",
		KeyID:       "key-a",
		Roles:       []chat.Role{chat.RoleModelOperator},
		ModelScopes: []string{"gpt-a"},
	})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if result.Object != "list" {
		t.Fatalf("Object = %q, want list", result.Object)
	}
	if len(result.Data) != 1 {
		t.Fatalf("len(Data) = %d, want 1", len(result.Data))
	}
	if result.Data[0].ID != "gpt-a" || result.Data[0].Object != "model" {
		t.Fatalf("model = %#v, want public gpt-a model", result.Data[0])
	}
}

func TestModelListServiceReturnsEmptyListWithoutGrantedScopes(t *testing.T) {
	service := NewModelListService(&testModelCatalog{models: []ScopedModel{
		{TenantID: "tenant-a", Model: chat.Model{ID: "gpt-a"}},
	}})

	result, err := service.List(context.Background(), chat.Principal{TenantID: "tenant-a", KeyID: "key-a", Roles: []chat.Role{chat.RoleModelOperator}})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(result.Data) != 0 {
		t.Fatalf("len(Data) = %d, want 0", len(result.Data))
	}
}

func TestModelListServicePropagatesCatalogError(t *testing.T) {
	catalogErr := errors.New("catalog unavailable")
	service := NewModelListService(&testModelCatalog{err: catalogErr})

	_, err := service.List(context.Background(), chat.Principal{
		TenantID:    "tenant-a",
		KeyID:       "key-a",
		Roles:       []chat.Role{chat.RoleModelOperator},
		ModelScopes: []string{"gpt-a"},
	})
	if !errors.Is(err, catalogErr) {
		t.Fatalf("List() error = %v, want %v", err, catalogErr)
	}
}

func TestModelListServiceDeniesRolesWithoutModelAccess(t *testing.T) {
	service := NewModelListService(&testModelCatalog{models: []ScopedModel{
		{TenantID: "tenant-a", Model: chat.Model{ID: "gpt-a"}},
	}})
	_, err := service.List(context.Background(), chat.Principal{
		TenantID: "tenant-a", KeyID: "key-a", Roles: []chat.Role{chat.RoleUsageReader}, ModelScopes: []string{"gpt-a"},
	})
	if !errors.Is(err, authz.ErrPermissionDenied) {
		t.Fatalf("List() error = %v, want permission denied", err)
	}
}
