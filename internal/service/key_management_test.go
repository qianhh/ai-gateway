package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/qianhh/ai-gateway/internal/auth"
	"github.com/qianhh/ai-gateway/internal/authz"
	"github.com/qianhh/ai-gateway/internal/chat"
)

type keyManagementStore struct {
	records map[string]auth.Record
}

func (s *keyManagementStore) Create(_ context.Context, record auth.Record) error {
	s.records[record.ID] = record
	return nil
}

func (s *keyManagementStore) Rotate(_ context.Context, oldID string, validUntil time.Time, replacement auth.Record) error {
	old, ok := s.records[oldID]
	if !ok {
		return auth.ErrInvalidKey
	}
	old.ValidUntil = validUntil
	s.records[oldID] = old
	s.records[replacement.ID] = replacement
	return nil
}

func (s *keyManagementStore) Revoke(_ context.Context, keyID string, at time.Time) error {
	record, ok := s.records[keyID]
	if !ok {
		return auth.ErrInvalidKey
	}
	record.Status = "revoked"
	record.RevokedAt = at
	s.records[keyID] = record
	return nil
}

func (s *keyManagementStore) Get(_ context.Context, keyID string) (auth.Record, error) {
	record, ok := s.records[keyID]
	if !ok {
		return auth.Record{}, auth.ErrInvalidKey
	}
	return record, nil
}

func TestKeyManagementServiceRoleAndTenantChecks(t *testing.T) {
	store := &keyManagementStore{records: make(map[string]auth.Record)}
	keyService, err := auth.NewService(store, []byte("0123456789abcdef0123456789abcdef"), time.Second)
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}
	manager := NewKeyManagementService(keyService)
	ctx := context.Background()
	for _, role := range []chat.Role{chat.RoleTenantAdmin, chat.RoleKeyManager} {
		admin := authz.AdminPrincipal{Subject: "admin", TenantID: "tenant-a", Roles: []chat.Role{role}}
		key, metadata, err := manager.Issue(ctx, admin, []chat.Role{chat.RoleModelOperator}, []string{"model-a"}, time.Time{})
		if err != nil {
			t.Fatalf("Issue() for %s error = %v", role, err)
		}
		if key == "" || metadata.TenantID != "tenant-a" || len(metadata.Roles) != 1 {
			t.Fatalf("Issue() returned key=%q metadata=%#v", key, metadata)
		}
		if _, err := manager.Get(ctx, admin, metadata.ID); err != nil {
			t.Fatalf("Get() for %s error = %v", role, err)
		}
	}
	for _, role := range []chat.Role{chat.RoleModelOperator, chat.RoleUsageReader} {
		admin := authz.AdminPrincipal{Subject: "admin", TenantID: "tenant-a", Roles: []chat.Role{role}}
		if _, _, err := manager.Issue(ctx, admin, nil, nil, time.Time{}); !errors.Is(err, authz.ErrPermissionDenied) {
			t.Errorf("Issue() for %s error = %v, want permission denied", role, err)
		}
	}

	owner := authz.AdminPrincipal{Subject: "owner", TenantID: "tenant-a", Roles: []chat.Role{chat.RoleKeyManager}}
	_, metadata, err := manager.Issue(ctx, owner, nil, []string{"model-a"}, time.Time{})
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	foreign := authz.AdminPrincipal{Subject: "foreign", TenantID: "tenant-b", Roles: []chat.Role{chat.RoleKeyManager}}
	if _, err := manager.Get(ctx, foreign, metadata.ID); !errors.Is(err, auth.ErrInvalidKey) {
		t.Fatalf("Get() cross-tenant error = %v, want invalid key", err)
	}
	if _, _, err := manager.Rotate(ctx, foreign, metadata.ID, time.Second); !errors.Is(err, auth.ErrInvalidKey) {
		t.Fatalf("Rotate() cross-tenant error = %v, want invalid key", err)
	}
	if err := manager.Revoke(ctx, foreign, metadata.ID); !errors.Is(err, auth.ErrInvalidKey) {
		t.Fatalf("Revoke() cross-tenant error = %v, want invalid key", err)
	}
}
