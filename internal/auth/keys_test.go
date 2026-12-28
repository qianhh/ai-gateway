package auth

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qianhh/ai-gateway/internal/chat"
)

type memoryStore struct {
	mu          sync.Mutex
	records     map[string]Record
	unavailable bool
}

func newMemoryStore() *memoryStore {
	return &memoryStore{records: make(map[string]Record)}
}

func (s *memoryStore) Create(_ context.Context, record Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unavailable {
		return errors.New("database unavailable")
	}
	s.records[record.ID] = record
	return nil
}

func (s *memoryStore) Rotate(_ context.Context, oldID string, validUntil time.Time, replacement Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unavailable {
		return errors.New("database unavailable")
	}
	old, ok := s.records[oldID]
	if !ok {
		return ErrInvalidKey
	}
	old.ValidUntil = validUntil
	old.RotatedAt = time.Now()
	s.records[oldID] = old
	s.records[replacement.ID] = replacement
	return nil
}

func (s *memoryStore) Revoke(_ context.Context, id string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unavailable {
		return errors.New("database unavailable")
	}
	record, ok := s.records[id]
	if !ok {
		return ErrInvalidKey
	}
	record.Status = "revoked"
	record.RevokedAt = at
	s.records[id] = record
	return nil
}

func (s *memoryStore) Get(_ context.Context, id string) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unavailable {
		return Record{}, errors.New("database unavailable")
	}
	record, ok := s.records[id]
	if !ok {
		return Record{}, ErrInvalidKey
	}
	return record, nil
}

func TestIssueStoresOnlyVerifierAndAuthenticates(t *testing.T) {
	service, store, _ := newTestService(t)
	scopes := []string{"model-a", "model-b"}
	key, metadata, err := service.Issue(context.Background(), "tenant-a", scopes, time.Time{})
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	if !strings.HasPrefix(key, "gw_"+metadata.ID+"_") {
		t.Fatalf("issued key %q does not contain returned key ID %q", key, metadata.ID)
	}
	secret := strings.TrimPrefix(key, "gw_"+metadata.ID+"_")
	record := store.records[metadata.ID]
	if strings.Contains(key, string(record.Verifier[:])) {
		t.Fatal("stored verifier appears in returned key")
	}
	if got := service.verifier(secret); got != record.Verifier {
		t.Fatal("stored verifier does not match the issued secret")
	}
	principal, err := service.Authenticate(context.Background(), key)
	if err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	if principal.TenantID != "tenant-a" || principal.KeyID != metadata.ID || strings.Join(principal.ModelScopes, ",") != "model-a,model-b" {
		t.Fatalf("Authenticate() principal = %#v", principal)
	}
	if _, err := service.Authenticate(context.Background(), key+"x"); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("Authenticate() with incorrect secret error = %v, want ErrInvalidKey", err)
	}
}

func TestIssueWithRolesPersistsAndAuthenticatesRoles(t *testing.T) {
	service, store, _ := newTestService(t)
	roles := []chat.Role{chat.RoleModelOperator}
	key, metadata, err := service.IssueWithRoles(context.Background(), "tenant-a", roles, []string{"model-a"}, time.Time{})
	if err != nil {
		t.Fatalf("IssueWithRoles() error = %v", err)
	}
	roles[0] = chat.RoleUsageReader
	if metadata.Roles[0] != chat.RoleModelOperator || store.records[metadata.ID].Roles[0] != chat.RoleModelOperator {
		t.Fatalf("roles were not copied when issuing key: metadata=%v record=%v", metadata.Roles, store.records[metadata.ID].Roles)
	}
	principal, err := service.Authenticate(context.Background(), key)
	if err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	if len(principal.Roles) != 1 || principal.Roles[0] != chat.RoleModelOperator {
		t.Fatalf("principal roles = %v, want model_operator", principal.Roles)
	}
}

func TestTenantScopedKeyOperationsHideForeignKeys(t *testing.T) {
	service, _, _ := newTestService(t)
	_, metadata, err := service.Issue(context.Background(), "tenant-a", []string{"model-a"}, time.Time{})
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	if _, err := service.GetForTenant(context.Background(), "tenant-b", metadata.ID); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("GetForTenant() error = %v, want ErrInvalidKey", err)
	}
	if _, _, err := service.RotateForTenant(context.Background(), "tenant-b", metadata.ID, time.Second); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("RotateForTenant() error = %v, want ErrInvalidKey", err)
	}
	if err := service.RevokeForTenant(context.Background(), "tenant-b", metadata.ID); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("RevokeForTenant() error = %v, want ErrInvalidKey", err)
	}
}

func TestRotateAllowsOldKeyOnlyDuringOverlap(t *testing.T) {
	service, _, advance := newTestService(t)
	oldKey, oldMetadata, err := service.Issue(context.Background(), "tenant-a", []string{"model-a"}, time.Time{})
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	newKey, newMetadata, err := service.Rotate(context.Background(), oldMetadata.ID, 10*time.Second)
	if err != nil {
		t.Fatalf("Rotate() error = %v", err)
	}
	if oldMetadata.ID == newMetadata.ID {
		t.Fatal("rotation reused the old key ID")
	}
	if _, err := service.Authenticate(context.Background(), oldKey); err != nil {
		t.Fatalf("old key rejected during overlap: %v", err)
	}
	if _, err := service.Authenticate(context.Background(), newKey); err != nil {
		t.Fatalf("new key rejected: %v", err)
	}
	advance(10 * time.Second)
	if _, err := service.Authenticate(context.Background(), oldKey); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("old key after overlap error = %v, want ErrInvalidKey", err)
	}
	if _, err := service.Authenticate(context.Background(), newKey); err != nil {
		t.Fatalf("new key after overlap rejected: %v", err)
	}
}

func TestRevokeInvalidatesCachedKey(t *testing.T) {
	service, _, _ := newTestService(t)
	key, metadata, err := service.Issue(context.Background(), "tenant-a", nil, time.Time{})
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	if _, err := service.Authenticate(context.Background(), key); err != nil {
		t.Fatalf("initial Authenticate() error = %v", err)
	}
	if err := service.Revoke(context.Background(), metadata.ID); err != nil {
		t.Fatalf("Revoke() error = %v", err)
	}
	if _, err := service.Authenticate(context.Background(), key); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("Authenticate() after revoke error = %v, want ErrInvalidKey", err)
	}
}

func TestExpiredCacheFailsClosedWhenStoreUnavailable(t *testing.T) {
	service, store, advance := newTestService(t)
	key, _, err := service.Issue(context.Background(), "tenant-a", nil, time.Time{})
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	if _, err := service.Authenticate(context.Background(), key); err != nil {
		t.Fatalf("initial Authenticate() error = %v", err)
	}
	store.mu.Lock()
	store.unavailable = true
	store.mu.Unlock()
	advance(time.Second)
	principal, err := service.Authenticate(context.Background(), key)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Authenticate() error = %v, want ErrUnavailable", err)
	}
	if principal.TenantID != "" {
		t.Fatalf("Authenticate() returned principal during store failure: %#v", principal)
	}
}

func TestNewServiceRejectsInvalidCacheTTL(t *testing.T) {
	store := newMemoryStore()
	for _, ttl := range []time.Duration{0, -time.Second, maxCacheTTL + time.Nanosecond} {
		if _, err := NewService(store, make([]byte, 32), ttl); err == nil {
			t.Errorf("NewService() with TTL %s succeeded, want error", ttl)
		}
	}
}

func newTestService(t *testing.T) (*Service, *memoryStore, func(time.Duration)) {
	t.Helper()
	store := newMemoryStore()
	service, err := NewService(store, []byte("0123456789abcdef0123456789abcdef"), time.Second)
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}
	now := time.Date(2026, time.December, 27, 0, 0, 0, 0, time.UTC)
	service.now = func() time.Time { return now }
	return service, store, func(d time.Duration) { now = now.Add(d) }
}
