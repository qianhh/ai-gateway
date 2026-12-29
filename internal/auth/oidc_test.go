package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/qianhh/ai-gateway/internal/authz"
	"github.com/qianhh/ai-gateway/internal/chat"
	"github.com/qianhh/ai-gateway/internal/config"
)

func TestOIDCAuthorizationCodePKCEFlow(t *testing.T) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var issuedToken string
	var wantChallenge string
	server := newOIDCTestServer(t, func(w http.ResponseWriter, r *http.Request, issuer string) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			writeOIDCDiscovery(w, issuer)
		case "/keys":
			writeOIDCJWKS(w, privateKey, "key-a")
		case "/token":
			if err := r.ParseForm(); err != nil {
				t.Errorf("ParseForm() error = %v", err)
			}
			verifier := r.Form.Get("code_verifier")
			challenge := sha256.Sum256([]byte(verifier))
			if got := base64.RawURLEncoding.EncodeToString(challenge[:]); got != wantChallenge {
				t.Errorf("PKCE verifier challenge = %q, want %q", got, wantChallenge)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "provider-access-token", "token_type": "Bearer", "expires_in": 300, "id_token": issuedToken})
		default:
			http.NotFound(w, r)
		}
	})
	defer server.Close()
	config := oidcTestConfig(server.URL)
	store := newTestOIDCStateStore()
	authenticator, err := newOIDCAuthenticator(config, store)
	if err != nil {
		t.Fatal(err)
	}
	if authenticator.httpClient == nil {
		t.Fatal("OIDC HTTP client is nil")
	}
	if authenticator.httpClient.Timeout != defaultOIDCHTTPTimeout {
		t.Fatalf("OIDC HTTP client timeout = %v, want %v", authenticator.httpClient.Timeout, defaultOIDCHTTPTimeout)
	}
	loginURL, state, err := authenticator.BeginLogin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(loginURL)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Query().Get("response_type") != "code" || parsed.Query().Get("code_challenge_method") != "S256" || parsed.Query().Get("state") != state {
		t.Fatalf("authorization URL query = %v", parsed.Query())
	}
	wantChallenge = parsed.Query().Get("code_challenge")
	nonce := parsed.Query().Get("nonce")
	issuedToken = signOIDCTestToken(t, privateKey, "key-a", map[string]any{
		"iss": server.URL, "aud": config.OIDCAudience, "sub": "operator-a", "tenant_id": "tenant-a",
		"roles": []string{string(chat.RoleKeyManager)}, "nonce": nonce, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(),
	})
	callbackAuthenticator, err := newOIDCAuthenticator(config, store)
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := callbackAuthenticator.CompleteLogin(context.Background(), state, "authorization-code")
	if err != nil {
		t.Fatal(err)
	}
	if sessionID == "" || sessionID == issuedToken {
		t.Fatalf("callback session ID = %q, want opaque session ID", sessionID)
	}
	principal, err := authenticator.AuthenticateAdmin(context.Background(), "session:"+sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if principal.Subject != "operator-a" || principal.TenantID != "tenant-a" || len(principal.Roles) != 1 || principal.Roles[0] != chat.RoleKeyManager {
		t.Fatalf("principal = %+v", principal)
	}
	bearerPrincipal, err := authenticator.AuthenticateAdmin(context.Background(), issuedToken)
	if err != nil || bearerPrincipal.Subject != principal.Subject {
		t.Fatalf("AuthenticateAdmin(bearer) = %+v, %v", bearerPrincipal, err)
	}
	if err := authenticator.LogoutSession(context.Background(), sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := authenticator.AuthenticateAdmin(context.Background(), "session:"+sessionID); !errors.Is(err, ErrInvalidAdminToken) {
		t.Fatalf("AuthenticateAdmin(revoked session) error = %v, want invalid token", err)
	}
	if _, err := authenticator.CompleteLogin(context.Background(), state, "authorization-code"); err == nil {
		t.Fatal("authorization state was accepted more than once")
	}
	store.err = errors.New("Redis unavailable")
	if _, _, err := authenticator.BeginLogin(context.Background()); !errors.Is(err, ErrAdminIdentityUnavailable) {
		t.Fatalf("BeginLogin() error = %v, want identity unavailable", err)
	}
	if _, err := callbackAuthenticator.CompleteLogin(context.Background(), "state", "code"); !errors.Is(err, ErrAdminIdentityUnavailable) {
		t.Fatalf("CompleteLogin() error = %v, want identity unavailable", err)
	}
	if _, err := authenticator.AuthenticateAdmin(context.Background(), "session:"+sessionID); !errors.Is(err, ErrAdminIdentityUnavailable) {
		t.Fatalf("AuthenticateAdmin(session) error = %v, want identity unavailable", err)
	}
	if err := authenticator.LogoutSession(context.Background(), sessionID); !errors.Is(err, ErrAdminIdentityUnavailable) {
		t.Fatalf("LogoutSession() error = %v, want identity unavailable", err)
	}
}

func TestOIDCStateStoreRejectsExpiredValues(t *testing.T) {
	store := newTestOIDCStateStore()
	if err := store.SaveTransaction(context.Background(), "expired", loginTransaction{Nonce: "n"}, -time.Second); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ConsumeTransaction(context.Background(), "expired"); err != nil || ok {
		t.Fatalf("ConsumeTransaction(expired) = %v, %v", ok, err)
	}
	if err := store.SaveSession(context.Background(), "expired", adminSession{}, -time.Second); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.GetSession(context.Background(), "expired"); err != nil || ok {
		t.Fatalf("GetSession(expired) = %v, %v", ok, err)
	}
}

func TestOIDCStateValuesSerialize(t *testing.T) {
	transaction := loginTransaction{Verifier: "pkce-verifier", Nonce: "nonce-value"}
	encoded, err := json.Marshal(transaction)
	if err != nil {
		t.Fatal(err)
	}
	var decodedTransaction loginTransaction
	if err := json.Unmarshal(encoded, &decodedTransaction); err != nil {
		t.Fatal(err)
	}
	if decodedTransaction != transaction {
		t.Fatalf("transaction after JSON round trip = %+v, want %+v", decodedTransaction, transaction)
	}

	session := adminSession{Principal: authz.AdminPrincipal{Subject: "operator-a", TenantID: "tenant-a", Roles: []chat.Role{chat.RoleKeyManager}}}
	encoded, err = json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	var decodedSession adminSession
	if err := json.Unmarshal(encoded, &decodedSession); err != nil {
		t.Fatal(err)
	}
	if decodedSession.Principal.Subject != session.Principal.Subject || decodedSession.Principal.TenantID != session.Principal.TenantID || len(decodedSession.Principal.Roles) != 1 {
		t.Fatalf("session after JSON round trip = %+v, want %+v", decodedSession, session)
	}
}

func TestOIDCRejectsInvalidTokensAndClaims(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		claims map[string]any
		key    *rsa.PrivateKey
		token  string
	}{
		{name: "expired", claims: map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}},
		{name: "wrong issuer", claims: map[string]any{"iss": "https://wrong.example.test"}},
		{name: "wrong audience", claims: map[string]any{"aud": "other-client"}},
		{name: "missing tenant", claims: map[string]any{"tenant_id": nil}},
		{name: "missing roles", claims: map[string]any{"roles": nil}},
		{name: "unsupported role", claims: map[string]any{"roles": []string{"root"}}},
		{name: "invalid signature", key: otherKey},
		{name: "data-plane API key", token: "gw_publicid_secret"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newOIDCTestServer(t, func(w http.ResponseWriter, r *http.Request, issuer string) {
				switch r.URL.Path {
				case "/.well-known/openid-configuration":
					writeOIDCDiscovery(w, issuer)
				case "/keys":
					writeOIDCJWKS(w, key, "key-a")
				default:
					http.NotFound(w, r)
				}
			})
			defer server.Close()
			cfg := oidcTestConfig(server.URL)
			claims := map[string]any{
				"iss": server.URL, "aud": cfg.OIDCAudience, "sub": "operator-a", "tenant_id": "tenant-a",
				"roles": []string{string(chat.RoleTenantAdmin)}, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(),
			}
			for name, value := range tt.claims {
				if value == nil {
					delete(claims, name)
				} else {
					claims[name] = value
				}
			}
			token := tt.token
			if token == "" {
				signer := key
				if tt.key != nil {
					signer = tt.key
				}
				token = signOIDCTestToken(t, signer, "key-a", claims)
			}
			authenticator, err := newOIDCAuthenticator(cfg, newTestOIDCStateStore())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := authenticator.AuthenticateAdmin(context.Background(), token); err == nil || !errors.Is(err, ErrInvalidAdminToken) {
				t.Fatalf("AuthenticateAdmin() error = %v, want invalid token", err)
			}
		})
	}
}

func TestOIDCMapsIdentityProviderFailuresToUnavailable(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	server := newOIDCTestServer(t, func(w http.ResponseWriter, r *http.Request, issuer string) {
		if r.URL.Path == "/.well-known/openid-configuration" {
			writeOIDCDiscovery(w, issuer)
			return
		}
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	})
	defer server.Close()
	cfg := oidcTestConfig(server.URL)
	authenticator, err := newOIDCAuthenticator(cfg, newTestOIDCStateStore())
	if err != nil {
		t.Fatal(err)
	}
	token := signOIDCTestToken(t, key, "unpublished-key", map[string]any{
		"iss": server.URL, "aud": cfg.OIDCAudience, "sub": "operator-a", "tenant_id": "tenant-a",
		"roles": []string{string(chat.RoleTenantAdmin)}, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(),
	})
	if _, err := authenticator.AuthenticateAdmin(context.Background(), token); !errors.Is(err, ErrAdminIdentityUnavailable) {
		t.Fatalf("AuthenticateAdmin() error = %v, want identity unavailable", err)
	}
}

func oidcTestConfig(issuer string) config.Config {
	return config.Config{OIDCIssuer: issuer, OIDCAudience: "gateway-admin", OIDCRedirectURL: "https://gateway.example.test/admin/v1/auth/callback", RedisURL: "redis://localhost:6379"}
}

type testOIDCStateStore struct {
	mu           sync.Mutex
	transactions map[string]testOIDCValue[loginTransaction]
	sessions     map[string]testOIDCValue[adminSession]
	err          error
}

type testOIDCValue[T any] struct {
	value   T
	expires time.Time
}

func newTestOIDCStateStore() *testOIDCStateStore {
	return &testOIDCStateStore{transactions: make(map[string]testOIDCValue[loginTransaction]), sessions: make(map[string]testOIDCValue[adminSession])}
}

func (s *testOIDCStateStore) SaveTransaction(_ context.Context, state string, transaction loginTransaction, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.transactions[state] = testOIDCValue[loginTransaction]{value: transaction, expires: time.Now().Add(ttl)}
	return nil
}

func (s *testOIDCStateStore) ConsumeTransaction(_ context.Context, state string) (loginTransaction, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return loginTransaction{}, false, s.err
	}
	entry, ok := s.transactions[state]
	delete(s.transactions, state)
	if !ok || !entry.expires.After(time.Now()) {
		return loginTransaction{}, false, nil
	}
	return entry.value, true, nil
}

func (s *testOIDCStateStore) SaveSession(_ context.Context, sessionID string, session adminSession, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.sessions[sessionID] = testOIDCValue[adminSession]{value: session, expires: time.Now().Add(ttl)}
	return nil
}

func (s *testOIDCStateStore) GetSession(_ context.Context, sessionID string) (adminSession, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return adminSession{}, false, s.err
	}
	entry, ok := s.sessions[sessionID]
	if !ok || !entry.expires.After(time.Now()) {
		return adminSession{}, false, nil
	}
	return entry.value, true, nil
}

func (s *testOIDCStateStore) DeleteSession(_ context.Context, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	delete(s.sessions, sessionID)
	return nil
}

func newOIDCTestServer(t *testing.T, handler func(http.ResponseWriter, *http.Request, string)) *httptest.Server {
	t.Helper()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler(w, r, server.URL)
	}))
	return server
}

func writeOIDCDiscovery(w http.ResponseWriter, issuer string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"issuer": issuer, "authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/token", "jwks_uri": issuer + "/keys",
		"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"}, "id_token_signing_alg_values_supported": []string{"RS256"},
	})
}

func writeOIDCJWKS(w http.ResponseWriter, key *rsa.PrivateKey, keyID string) {
	modulus := base64.RawURLEncoding.EncodeToString(key.PublicKey.N.Bytes())
	exponent := big.NewInt(int64(key.PublicKey.E)).Bytes()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "use": "sig", "kid": keyID, "alg": "RS256", "n": modulus, "e": base64.RawURLEncoding.EncodeToString(exponent),
	}}})
}

func signOIDCTestToken(t *testing.T, key *rsa.PrivateKey, keyID string, claims map[string]any) string {
	t.Helper()
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": keyID})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	message := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(body)
	digest := sha256.Sum256([]byte(message))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return message + "." + base64.RawURLEncoding.EncodeToString(signature)
}
