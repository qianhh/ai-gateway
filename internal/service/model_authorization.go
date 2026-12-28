package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/qianhh/ai-gateway/internal/authz"
	"github.com/qianhh/ai-gateway/internal/chat"
)

// ModelAuthorizer checks a principal's role, tenant, and key scope for a model.
type ModelAuthorizer interface {
	// AuthorizeModel allows a model invocation only when the model is visible to the principal.
	AuthorizeModel(context.Context, chat.Principal, string) error
}

// ScopedModelAuthorizer authorizes model use against a tenant-associated catalog.
type ScopedModelAuthorizer struct {
	// catalog provides tenant-associated logical models.
	catalog ModelCatalog
}

// NewScopedModelAuthorizer creates an authorizer backed by the model catalog.
func NewScopedModelAuthorizer(catalog ModelCatalog) *ScopedModelAuthorizer {
	return &ScopedModelAuthorizer{catalog: catalog}
}

// AuthorizeModel enforces the model role, key scope, and tenant ownership.
func (a *ScopedModelAuthorizer) AuthorizeModel(ctx context.Context, principal chat.Principal, modelID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := authz.AuthorizeModelCall(principal, modelID); err != nil {
		return err
	}
	if a == nil || a.catalog == nil {
		return authz.ErrModelUnavailable
	}
	models, err := a.catalog.List(ctx)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrModelAuthorizationUnavailable, err)
	}
	for _, model := range models {
		if model.TenantID == principal.TenantID && strings.TrimSpace(model.Model.ID) == modelID {
			return nil
		}
	}
	return authz.ErrModelUnavailable
}
