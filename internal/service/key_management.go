package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/qianhh/ai-gateway/internal/auth"
	"github.com/qianhh/ai-gateway/internal/authz"
	"github.com/qianhh/ai-gateway/internal/chat"
)

// KeyManagementService applies administrator role and tenant checks to API key lifecycle operations.
type KeyManagementService struct {
	// keys performs key creation, rotation, revocation, and authoritative reads.
	keys *auth.Service
}

// NewKeyManagementService creates a tenant-scoped facade over the API key lifecycle service.
func NewKeyManagementService(keys *auth.Service) *KeyManagementService {
	return &KeyManagementService{keys: keys}
}

// Issue creates a key for the administrator's tenant with explicit roles and model scopes.
func (s *KeyManagementService) Issue(ctx context.Context, admin authz.AdminPrincipal, roles []chat.Role, scopes []string, expiresAt time.Time) (string, auth.KeyMetadata, error) {
	if err := authorizeKeyAdmin(admin); err != nil {
		return "", auth.KeyMetadata{}, err
	}
	if s == nil || s.keys == nil {
		return "", auth.KeyMetadata{}, auth.ErrUnavailable
	}
	return s.keys.IssueWithRoles(ctx, admin.TenantID, roles, scopes, expiresAt)
}

// Get returns metadata for a key in the administrator's tenant.
func (s *KeyManagementService) Get(ctx context.Context, admin authz.AdminPrincipal, keyID string) (auth.KeyMetadata, error) {
	if err := authorizeKeyAdmin(admin); err != nil {
		return auth.KeyMetadata{}, err
	}
	if s == nil || s.keys == nil {
		return auth.KeyMetadata{}, auth.ErrUnavailable
	}
	return s.keys.GetForTenant(ctx, admin.TenantID, keyID)
}

// Rotate replaces a key in the administrator's tenant while preserving its roles and scopes.
func (s *KeyManagementService) Rotate(ctx context.Context, admin authz.AdminPrincipal, keyID string, overlap time.Duration) (string, auth.KeyMetadata, error) {
	if err := authorizeKeyAdmin(admin); err != nil {
		return "", auth.KeyMetadata{}, err
	}
	if s == nil || s.keys == nil {
		return "", auth.KeyMetadata{}, auth.ErrUnavailable
	}
	return s.keys.RotateForTenant(ctx, admin.TenantID, keyID, overlap)
}

// Revoke revokes a key in the administrator's tenant.
func (s *KeyManagementService) Revoke(ctx context.Context, admin authz.AdminPrincipal, keyID string) error {
	if err := authorizeKeyAdmin(admin); err != nil {
		return err
	}
	if s == nil || s.keys == nil {
		return auth.ErrUnavailable
	}
	return s.keys.RevokeForTenant(ctx, admin.TenantID, keyID)
}

func authorizeKeyAdmin(admin authz.AdminPrincipal) error {
	if strings.TrimSpace(admin.Subject) == "" || strings.TrimSpace(admin.TenantID) == "" {
		return authz.ErrPermissionDenied
	}
	return authz.Authorize(admin.Roles, authz.ActionManageKeys)
}

// IsKeyNotFound reports whether an operation targeted an unknown or foreign-tenant key.
func IsKeyNotFound(err error) bool {
	return errors.Is(err, auth.ErrInvalidKey)
}
