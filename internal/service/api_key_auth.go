package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/qianhh/ai-gateway/internal/chat"
)

// ErrInvalidAPIKey indicates that a credential is malformed, unknown, expired, revoked, or invalid.
var ErrInvalidAPIKey = errors.New("invalid API key")

// APIKeyRecord contains the non-secret metadata needed to authenticate a key.
type APIKeyRecord struct {
	// ID is the public non-secret key identifier.
	ID string
	// TenantID identifies the owner of the key.
	TenantID string
	// Verifier is the stored HMAC-SHA-256 digest of the credential secret.
	Verifier []byte
	// Roles lists the permissions assigned to this API key.
	Roles []chat.Role
	// ModelScopes lists the logical models this API key may invoke.
	ModelScopes []string
	ExpiresAt   time.Time
	RevokedAt   *time.Time
}

// APIKeyStore looks up an API key record by its public key ID.
type APIKeyStore interface {
	// GetByID returns the persisted verifier and authorization metadata for a public key ID.
	GetByID(context.Context, string) (APIKeyRecord, error)
}

// APIKeyAuthService authenticates keys using a pepper stored outside the key database.
type APIKeyAuthService struct {
	store  APIKeyStore
	pepper []byte
	now    func() time.Time
}

// NewAPIKeyAuthService creates an authenticator with an externally managed pepper.
func NewAPIKeyAuthService(store APIKeyStore, pepper []byte) *APIKeyAuthService {
	return &APIKeyAuthService{store: store, pepper: append([]byte(nil), pepper...), now: time.Now}
}

// Authenticate resolves a key in the form keyID.secret and verifies its HMAC-SHA-256 verifier.
func (s *APIKeyAuthService) Authenticate(ctx context.Context, credential string) (chat.Principal, error) {
	if s == nil || s.store == nil || len(s.pepper) == 0 {
		return chat.Principal{}, ErrInvalidAPIKey
	}
	keyID, secret, ok := strings.Cut(credential, ".")
	if !ok || keyID == "" || secret == "" || strings.Contains(secret, ".") {
		return chat.Principal{}, ErrInvalidAPIKey
	}
	record, err := s.store.GetByID(ctx, keyID)
	if err != nil {
		return chat.Principal{}, ErrInvalidAPIKey
	}
	want := apiKeyVerifier(s.pepper, secret)
	if !hmac.Equal(record.Verifier, want) || record.ID != keyID || strings.TrimSpace(record.TenantID) == "" {
		return chat.Principal{}, ErrInvalidAPIKey
	}
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	if (!record.ExpiresAt.IsZero() && !now.Before(record.ExpiresAt)) || record.RevokedAt != nil {
		return chat.Principal{}, ErrInvalidAPIKey
	}
	return chat.Principal{TenantID: record.TenantID, KeyID: record.ID, Roles: append([]chat.Role(nil), record.Roles...), ModelScopes: append([]string(nil), record.ModelScopes...)}, nil
}

// apiKeyVerifier computes HMAC-SHA-256 over the secret using the external pepper.
func apiKeyVerifier(pepper []byte, secret string) []byte {
	mac := hmac.New(sha256.New, pepper)
	_, _ = mac.Write([]byte(secret))
	return mac.Sum(nil)
}

// ParseAPIKeyVerifier decodes a hex-encoded verifier for API key records.
func ParseAPIKeyVerifier(verifier string) ([]byte, error) {
	decoded, err := hex.DecodeString(verifier)
	if err != nil || len(decoded) != sha256.Size {
		return nil, ErrInvalidAPIKey
	}
	return decoded, nil
}
