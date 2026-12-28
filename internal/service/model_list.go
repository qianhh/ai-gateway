package service

import (
	"context"
	"strings"

	"github.com/qianhh/ai-gateway/internal/authz"
	"github.com/qianhh/ai-gateway/internal/chat"
)

// ScopedModel associates a logical model catalog entry with its tenant.
type ScopedModel struct {
	TenantID string
	Model    chat.Model
}

// ModelCatalog provides tenant-associated logical models.
type ModelCatalog interface {
	// List returns the catalog entries available to tenant scoping.
	List(context.Context) ([]ScopedModel, error)
}

// ModelListLister returns a model list for an authenticated principal.
type ModelListLister interface {
	// List returns the logical models visible to the authenticated principal.
	List(context.Context, chat.Principal) (chat.ModelList, error)
}

// ModelListService filters the model catalog by tenant and API-key model scopes.
type ModelListService struct {
	catalog ModelCatalog
}

// NewModelListService creates a model-list service backed by the given catalog.
func NewModelListService(catalog ModelCatalog) *ModelListService {
	return &ModelListService{catalog: catalog}
}

// List returns only models visible to the authenticated tenant and key.
func (s *ModelListService) List(ctx context.Context, principal chat.Principal) (chat.ModelList, error) {
	result := chat.ModelList{Object: "list", Data: []chat.Model{}}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if s == nil || s.catalog == nil ||
		strings.TrimSpace(principal.TenantID) == "" ||
		strings.TrimSpace(principal.KeyID) == "" {
		return result, nil
	}
	if err := authz.Authorize(principal.Roles, authz.ActionInvokeModel); err != nil {
		return result, err
	}

	scoped, err := s.catalog.List(ctx)
	if err != nil {
		return result, err
	}
	visible := make(map[string]struct{}, len(principal.ModelScopes))
	for _, modelID := range principal.ModelScopes {
		modelID = strings.TrimSpace(modelID)
		if modelID != "" {
			visible[modelID] = struct{}{}
		}
	}

	seen := make(map[string]struct{}, len(scoped))
	for _, entry := range scoped {
		if entry.TenantID != principal.TenantID {
			continue
		}
		modelID := strings.TrimSpace(entry.Model.ID)
		if modelID == "" {
			continue
		}
		if _, allowed := visible[modelID]; !allowed {
			continue
		}
		if _, exists := seen[modelID]; exists {
			continue
		}
		seen[modelID] = struct{}{}

		entry.Model.ID = modelID
		entry.Model.Object = "model"
		result.Data = append(result.Data, entry.Model)
	}
	return result, nil
}
