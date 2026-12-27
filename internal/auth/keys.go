// Package auth implements API key lifecycle and verification.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/qianhh/ai-gateway/internal/chat"
)

const maxCacheTTL = 30 * time.Second

var (
	// ErrInvalidKey indicates that a key is malformed, expired, revoked, or has an invalid verifier.
	ErrInvalidKey = errors.New("invalid API key")
	// ErrUnavailable indicates that the authoritative API key store could not complete an operation.
	ErrUnavailable = errors.New("API key store unavailable")
)

// Record contains persisted key metadata and a verifier, never the plaintext secret.
type Record struct {
	ID       string
	TenantID string
	// Verifier stores the HMAC-SHA-256 digest; the plaintext key secret is never persisted.
	Verifier [sha256.Size]byte
	// Status records whether the key is active, rotated, or revoked.
	Status      string
	ModelScopes []string
	ExpiresAt   time.Time
	// ValidUntil is the rotation overlap deadline; zero means there is no overlap deadline.
	ValidUntil time.Time
	CreatedAt  time.Time
	RotatedAt  time.Time
	RevokedAt  time.Time
}

// KeyMetadata is the non-secret information returned after key issuance or rotation.
type KeyMetadata struct {
	ID       string
	TenantID string
	// Status records whether the key is active, rotated, or revoked.
	Status      string
	ModelScopes []string
	ExpiresAt   time.Time
	CreatedAt   time.Time
	RotatedAt   time.Time
	RevokedAt   time.Time
}

// Store is the authoritative API key metadata store. Rotate must atomically create
// the replacement and set the old key's overlap deadline.
type Store interface {
	// Create persists a newly issued key record.
	Create(context.Context, Record) error
	// Rotate atomically sets the old key's overlap deadline and creates its replacement.
	Rotate(context.Context, string, time.Time, Record) error
	// Revoke marks the identified key as revoked at the supplied time.
	Revoke(context.Context, string, time.Time) error
	// Get loads the key record for authentication or lifecycle operations.
	Get(context.Context, string) (Record, error)
}

// Service manages API keys using a separately managed HMAC pepper.
type Service struct {
	store  Store
	pepper []byte
	ttl    time.Duration
	now    func() time.Time
	mu     sync.Mutex
	cache  map[string]cachedRecord
}

type cachedRecord struct {
	record Record
	until  time.Time
}

// NewService creates a key service. The pepper must be loaded from a secret manager.
func NewService(store Store, pepper []byte, cacheTTL time.Duration) (*Service, error) {
	if store == nil || len(pepper) < 32 {
		return nil, fmt.Errorf("store and a pepper of at least 32 bytes are required")
	}
	if cacheTTL <= 0 || cacheTTL > maxCacheTTL {
		return nil, fmt.Errorf("cache TTL must be between 0 and %s", maxCacheTTL)
	}
	return &Service{store: store, pepper: append([]byte(nil), pepper...), ttl: cacheTTL, now: time.Now, cache: make(map[string]cachedRecord)}, nil
}

// Issue creates an API key and returns its plaintext value exactly once.
func (s *Service) Issue(ctx context.Context, tenantID string, scopes []string, expiresAt time.Time) (string, KeyMetadata, error) {
	if strings.TrimSpace(tenantID) == "" || (!expiresAt.IsZero() && !expiresAt.After(s.now())) {
		return "", KeyMetadata{}, fmt.Errorf("tenant ID and a future expiration are required")
	}
	record, secret, err := s.newRecord(tenantID, scopes, expiresAt)
	if err != nil {
		return "", KeyMetadata{}, err
	}
	if err := s.store.Create(ctx, record); err != nil {
		return "", KeyMetadata{}, fmt.Errorf("create API key: %w", ErrUnavailable)
	}
	return "gw_" + record.ID + "_" + secret, metadata(record), nil
}

// Rotate creates a replacement key and accepts the old key only until overlap ends.
func (s *Service) Rotate(ctx context.Context, oldID string, overlap time.Duration) (string, KeyMetadata, error) {
	if overlap < 0 {
		return "", KeyMetadata{}, fmt.Errorf("overlap must not be negative")
	}
	old, err := s.store.Get(ctx, oldID)
	if err != nil {
		return "", KeyMetadata{}, fmt.Errorf("load API key: %w", ErrUnavailable)
	}
	now := s.now()
	if old.Status != "active" || (!old.ExpiresAt.IsZero() && !old.ExpiresAt.After(now)) {
		return "", KeyMetadata{}, ErrInvalidKey
	}
	replacement, secret, err := s.newRecord(old.TenantID, old.ModelScopes, old.ExpiresAt)
	if err != nil {
		return "", KeyMetadata{}, err
	}
	validUntil := now.Add(overlap)
	if err := s.store.Rotate(ctx, oldID, validUntil, replacement); err != nil {
		return "", KeyMetadata{}, fmt.Errorf("rotate API key: %w", ErrUnavailable)
	}
	s.invalidate(oldID)
	return "gw_" + replacement.ID + "_" + secret, metadata(replacement), nil
}

func metadata(record Record) KeyMetadata {
	return KeyMetadata{ID: record.ID, TenantID: record.TenantID, Status: record.Status, ModelScopes: append([]string(nil), record.ModelScopes...), ExpiresAt: record.ExpiresAt, CreatedAt: record.CreatedAt, RotatedAt: record.RotatedAt, RevokedAt: record.RevokedAt}
}

// Revoke prevents subsequent authentication. Requests already authenticated may finish.
func (s *Service) Revoke(ctx context.Context, keyID string) error {
	if err := s.store.Revoke(ctx, keyID, s.now()); err != nil {
		return fmt.Errorf("revoke API key: %w", ErrUnavailable)
	}
	s.invalidate(keyID)
	return nil
}

// Authenticate resolves a bearer key to its tenant and model scopes.
func (s *Service) Authenticate(ctx context.Context, key string) (chat.Principal, error) {
	parts := strings.SplitN(key, "_", 3)
	if len(parts) != 3 || parts[0] != "gw" || parts[1] == "" || parts[2] == "" {
		return chat.Principal{}, ErrInvalidKey
	}
	id := parts[1]
	record, ok := s.cached(id)
	if !ok {
		var err error
		record, err = s.store.Get(ctx, id)
		if err != nil {
			return chat.Principal{}, fmt.Errorf("lookup API key: %w", ErrUnavailable)
		}
		s.cacheRecord(id, record)
	}
	now := s.now()
	if record.Status != "active" || (!record.ExpiresAt.IsZero() && !record.ExpiresAt.After(now)) || (!record.ValidUntil.IsZero() && !record.ValidUntil.After(now)) {
		return chat.Principal{}, ErrInvalidKey
	}
	provided := s.verifier(parts[2])
	if subtle.ConstantTimeCompare(provided[:], record.Verifier[:]) != 1 {
		return chat.Principal{}, ErrInvalidKey
	}
	return chat.Principal{TenantID: record.TenantID, KeyID: record.ID, ModelScopes: append([]string(nil), record.ModelScopes...)}, nil
}

func (s *Service) newRecord(tenantID string, scopes []string, expiresAt time.Time) (Record, string, error) {
	var idBytes, secretBytes [32]byte
	if _, err := rand.Read(idBytes[:16]); err != nil {
		return Record{}, "", fmt.Errorf("generate key ID: %w", err)
	}
	if _, err := rand.Read(secretBytes[:]); err != nil {
		return Record{}, "", fmt.Errorf("generate API key: %w", err)
	}
	id := hex.EncodeToString(idBytes[:16])
	secret := base64.RawURLEncoding.EncodeToString(secretBytes[:])
	return Record{ID: id, TenantID: tenantID, Verifier: s.verifier(secret), Status: "active", ModelScopes: append([]string(nil), scopes...), ExpiresAt: expiresAt, CreatedAt: s.now()}, secret, nil
}

func (s *Service) verifier(secret string) [sha256.Size]byte {
	h := hmac.New(sha256.New, s.pepper)
	_, _ = h.Write([]byte(secret))
	var result [sha256.Size]byte
	copy(result[:], h.Sum(nil))
	return result
}

func (s *Service) cached(id string) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.cache[id]
	if !ok || !entry.until.After(s.now()) {
		delete(s.cache, id)
		return Record{}, false
	}
	return entry.record, true
}

func (s *Service) cacheRecord(id string, record Record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cache[id] = cachedRecord{record: record, until: s.now().Add(s.ttl)}
}

func (s *Service) invalidate(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.cache, id)
}
