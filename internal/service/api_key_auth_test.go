package service

import (
	"context"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/qianhh/ai-gateway/internal/chat"
)

type apiKeyStoreStub struct {
	record APIKeyRecord
	err    error
}

func (s apiKeyStoreStub) GetByID(context.Context, string) (APIKeyRecord, error) {
	return s.record, s.err
}

func TestAPIKeyAuthServiceAuthenticate(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	expires := now.Add(time.Hour)
	revoked := now.Add(-time.Minute)
	base := APIKeyRecord{
		ID: "key-a", TenantID: "tenant-a", Verifier: apiKeyVerifier([]byte("pepper"), "secret-a"),
		Roles: []chat.Role{chat.RoleModelOperator}, ModelScopes: []string{"model-a"}, ExpiresAt: expires,
	}
	tests := []struct {
		name   string
		key    string
		record APIKeyRecord
		err    error
		valid  bool
	}{
		{name: "valid", key: "key-a.secret-a", record: base, valid: true},
		{name: "invalid secret", key: "key-a.wrong", record: base},
		{name: "unknown", key: "key-a.secret-a", err: errors.New("lookup failed")},
		{name: "malformed", key: "key-a", record: base},
		{name: "empty secret", key: "key-a.", record: base},
		{name: "expired", key: "key-a.secret-a", record: func() APIKeyRecord { r := base; r.ExpiresAt = now; return r }()},
		{name: "revoked", key: "key-a.secret-a", record: func() APIKeyRecord { r := base; r.RevokedAt = &revoked; return r }()},
		{name: "wrong record ID", key: "key-a.secret-a", record: func() APIKeyRecord { r := base; r.ID = "other"; return r }()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			auth := NewAPIKeyAuthService(apiKeyStoreStub{record: tt.record, err: tt.err}, []byte("pepper"))
			auth.now = func() time.Time { return now }
			principal, err := auth.Authenticate(context.Background(), tt.key)
			if tt.valid {
				if err != nil {
					t.Fatalf("Authenticate() error = %v", err)
				}
				if principal.TenantID != "tenant-a" || principal.KeyID != "key-a" || len(principal.Roles) != 1 || len(principal.ModelScopes) != 1 {
					t.Fatalf("principal = %#v", principal)
				}
				return
			}
			if !errors.Is(err, ErrInvalidAPIKey) {
				t.Fatalf("Authenticate() error = %v, want ErrInvalidAPIKey", err)
			}
		})
	}
}

func TestParseAPIKeyVerifier(t *testing.T) {
	want := apiKeyVerifier([]byte("pepper"), "secret")
	got, err := ParseAPIKeyVerifier(hex.EncodeToString(want))
	if err != nil {
		t.Fatalf("ParseAPIKeyVerifier() error = %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("verifier = %x, want %x", got, want)
	}
	if _, err := ParseAPIKeyVerifier("invalid"); !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("invalid verifier error = %v", err)
	}
}
