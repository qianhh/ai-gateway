package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/qianhh/ai-gateway/internal/authz"
	"github.com/qianhh/ai-gateway/internal/chat"
	"github.com/qianhh/ai-gateway/internal/config"
)

const defaultOIDCHTTPTimeout = 10 * time.Second

var (
	// ErrInvalidAdminToken indicates that an administrator token or its identity claims are invalid.
	ErrInvalidAdminToken = errors.New("invalid administrator token")
	// ErrAdminIdentityUnavailable indicates that OIDC discovery or key verification is unavailable.
	ErrAdminIdentityUnavailable = errors.New("administrator identity verification unavailable")
)

// OIDCAuthenticator verifies administrator identity tokens against an OIDC issuer.
type OIDCAuthenticator struct {
	// issuer is the configured OpenID Connect issuer URL.
	issuer string
	// audience is the client audience required in each verified token.
	audience string
	// redirectURL is the registered authorization callback URL.
	redirectURL string
	// subjectClaim names the verified claim that identifies the administrator.
	subjectClaim string
	// tenantClaim names the verified claim that identifies the administrator's tenant.
	tenantClaim string
	// rolesClaim names the verified claim that contains administrator roles.
	rolesClaim string
	// httpClient bounds OIDC discovery, JWKS, and token exchange requests.
	httpClient *http.Client
	// mu protects provider and outstanding authorization transactions.
	mu sync.Mutex
	// provider is the discovered issuer metadata and remote signing key set.
	provider *oidc.Provider
	// transactions stores short-lived authorization state, nonce, and PKCE verifiers.
	transactions map[string]loginTransaction
	// sessions stores verified administrator principals behind opaque browser session identifiers.
	sessions map[string]adminSession
}

type loginTransaction struct {
	verifier string
	nonce    string
	expires  time.Time
}

type adminSession struct {
	principal authz.AdminPrincipal
	expires   time.Time
}

// NewOIDCAuthenticator creates an OIDC administrator authenticator from gateway configuration.
func NewOIDCAuthenticator(cfg config.Config) (*OIDCAuthenticator, error) {
	if cfg.OIDCIssuer == "" || cfg.OIDCAudience == "" || cfg.OIDCRedirectURL == "" {
		return nil, fmt.Errorf("OIDC issuer, audience, and redirect URL are required")
	}
	if cfg.OIDCSubjectClaim == "" {
		cfg.OIDCSubjectClaim = config.DefaultOIDCSubjectClaim
	}
	if cfg.OIDCTenantClaim == "" {
		cfg.OIDCTenantClaim = config.DefaultOIDCTenantClaim
	}
	if cfg.OIDCRolesClaim == "" {
		cfg.OIDCRolesClaim = config.DefaultOIDCRolesClaim
	}
	customHTTPClient := &http.Client{Timeout: defaultOIDCHTTPTimeout}
	return &OIDCAuthenticator{
		issuer:       cfg.OIDCIssuer,
		audience:     cfg.OIDCAudience,
		redirectURL:  cfg.OIDCRedirectURL,
		subjectClaim: cfg.OIDCSubjectClaim,
		tenantClaim:  cfg.OIDCTenantClaim,
		rolesClaim:   cfg.OIDCRolesClaim,
		httpClient:   customHTTPClient,
		transactions: make(map[string]loginTransaction),
		sessions:     make(map[string]adminSession),
	}, nil
}

// BeginLogin creates an authorization request using state, nonce, and PKCE S256.
func (a *OIDCAuthenticator) BeginLogin(ctx context.Context) (string, string, error) {
	provider, err := a.getProvider(ctx)
	if err != nil {
		return "", "", fmt.Errorf("discover OIDC issuer: %w", ErrAdminIdentityUnavailable)
	}
	state, err := randomURLValue(32)
	if err != nil {
		return "", "", fmt.Errorf("create OIDC state: %w", ErrAdminIdentityUnavailable)
	}
	nonce, err := randomURLValue(32)
	if err != nil {
		return "", "", fmt.Errorf("create OIDC nonce: %w", ErrAdminIdentityUnavailable)
	}
	verifier := oauth2.GenerateVerifier()
	now := time.Now()
	a.mu.Lock()
	a.purgeExpired(now)
	a.transactions[state] = loginTransaction{verifier: verifier, nonce: nonce, expires: now.Add(10 * time.Minute)}
	a.mu.Unlock()
	url := a.oauthConfig(provider).AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier))
	return url, state, nil
}

// CompleteLogin exchanges a one-time authorization code and creates an opaque administrator session.
func (a *OIDCAuthenticator) CompleteLogin(ctx context.Context, state, code string) (string, error) {
	if state == "" || code == "" {
		return "", ErrInvalidAdminToken
	}
	a.mu.Lock()
	transaction, ok := a.transactions[state]
	delete(a.transactions, state)
	a.mu.Unlock()
	if !ok || !transaction.expires.After(time.Now()) {
		return "", ErrInvalidAdminToken
	}
	provider, err := a.getProvider(ctx)
	if err != nil {
		return "", fmt.Errorf("discover OIDC issuer: %w", ErrAdminIdentityUnavailable)
	}
	token, err := a.oauthConfig(provider).Exchange(oidc.ClientContext(ctx, a.httpClient), code, oauth2.VerifierOption(transaction.verifier))
	if err != nil {
		var retrieveErr *oauth2.RetrieveError
		if !errors.As(err, &retrieveErr) || retrieveErr.Response == nil || retrieveErr.Response.StatusCode >= 500 || retrieveErr.Response.StatusCode == 429 {
			return "", fmt.Errorf("exchange OIDC code: %w: %v", ErrAdminIdentityUnavailable, err)
		}
		return "", ErrInvalidAdminToken
	}
	idTokenValue, ok := token.Extra("id_token").(string)
	if !ok || idTokenValue == "" {
		return "", ErrInvalidAdminToken
	}
	idToken, principal, err := a.verifyToken(ctx, provider, idTokenValue)
	if err != nil {
		return "", err
	}
	if idToken.Nonce != transaction.nonce {
		return "", ErrInvalidAdminToken
	}
	sessionID, err := randomURLValue(32)
	if err != nil {
		return "", fmt.Errorf("create administrator session: %w", ErrAdminIdentityUnavailable)
	}
	a.mu.Lock()
	a.purgeExpired(time.Now())
	a.sessions[sessionID] = adminSession{principal: principal, expires: idToken.Expiry}
	a.mu.Unlock()
	return sessionID, nil
}

// LogoutSession revokes a server-side administrator session.
func (a *OIDCAuthenticator) LogoutSession(_ context.Context, sessionID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, sessionID)
	return nil
}

// AuthenticateAdmin resolves an administrator token to a verified principal.
func (a *OIDCAuthenticator) AuthenticateAdmin(ctx context.Context, token string) (authz.AdminPrincipal, error) {
	if strings.TrimSpace(token) == "" {
		return authz.AdminPrincipal{}, ErrInvalidAdminToken
	}
	if strings.HasPrefix(token, "session:") {
		sessionID := strings.TrimPrefix(token, "session:")
		a.mu.Lock()
		a.purgeExpired(time.Now())
		session, ok := a.sessions[sessionID]
		a.mu.Unlock()
		if !ok {
			return authz.AdminPrincipal{}, ErrInvalidAdminToken
		}
		return cloneAdminPrincipal(session.principal), nil
	}
	provider, err := a.getProvider(ctx)
	if err != nil {
		return authz.AdminPrincipal{}, fmt.Errorf("discover OIDC issuer: %w", ErrAdminIdentityUnavailable)
	}
	_, principal, err := a.verifyToken(ctx, provider, token)
	return principal, err
}

func cloneAdminPrincipal(principal authz.AdminPrincipal) authz.AdminPrincipal {
	principal.Roles = append([]chat.Role(nil), principal.Roles...)
	return principal
}

func (a *OIDCAuthenticator) verifyToken(ctx context.Context, provider *oidc.Provider, token string) (*oidc.IDToken, authz.AdminPrincipal, error) {
	idToken, err := provider.Verifier(&oidc.Config{ClientID: a.audience}).Verify(oidc.ClientContext(ctx, a.httpClient), token)
	if err != nil {
		if strings.Contains(err.Error(), "fetching keys") || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return nil, authz.AdminPrincipal{}, fmt.Errorf("verify OIDC signing keys: %w", ErrAdminIdentityUnavailable)
		}
		return nil, authz.AdminPrincipal{}, fmt.Errorf("verify OIDC token: %w", ErrInvalidAdminToken)
	}
	var claims map[string]json.RawMessage
	if err := idToken.Claims(&claims); err != nil {
		return nil, authz.AdminPrincipal{}, ErrInvalidAdminToken
	}
	subject, subjectOK := stringClaim(claims, a.subjectClaim)
	tenantID, tenantOK := stringClaim(claims, a.tenantClaim)
	roles, rolesOK := roleClaims(claims, a.rolesClaim)
	if !subjectOK || !tenantOK || !rolesOK {
		return nil, authz.AdminPrincipal{}, ErrInvalidAdminToken
	}
	return idToken, authz.AdminPrincipal{Subject: subject, TenantID: tenantID, Roles: roles}, nil
}

func (a *OIDCAuthenticator) getProvider(ctx context.Context) (*oidc.Provider, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.provider != nil {
		return a.provider, nil
	}
	ctx = oidc.ClientContext(ctx, a.httpClient)
	provider, err := oidc.NewProvider(ctx, a.issuer)
	if err != nil {
		return nil, err
	}
	a.provider = provider
	return provider, nil
}

func (a *OIDCAuthenticator) oauthConfig(provider *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{ClientID: a.audience, Endpoint: provider.Endpoint(), RedirectURL: a.redirectURL, Scopes: []string{oidc.ScopeOpenID, "profile", "email"}}
}

func (a *OIDCAuthenticator) purgeExpired(now time.Time) {
	for state, transaction := range a.transactions {
		if !transaction.expires.After(now) {
			delete(a.transactions, state)
		}
	}
	for sessionID, session := range a.sessions {
		if !session.expires.After(now) {
			delete(a.sessions, sessionID)
		}
	}
}

func stringClaim(claims map[string]json.RawMessage, name string) (string, bool) {
	value, ok := claims[name]
	if !ok {
		return "", false
	}
	var result string
	if json.Unmarshal(value, &result) != nil || strings.TrimSpace(result) == "" {
		return "", false
	}
	return result, true
}

func roleClaims(claims map[string]json.RawMessage, name string) ([]chat.Role, bool) {
	value, ok := claims[name]
	if !ok {
		return nil, false
	}
	var values []string
	if json.Unmarshal(value, &values) != nil {
		return nil, false
	}
	roles := make([]chat.Role, 0, len(values))
	for _, value := range values {
		role := chat.Role(value)
		switch role {
		case chat.RoleTenantAdmin, chat.RoleKeyManager, chat.RoleModelOperator, chat.RoleUsageReader:
			roles = append(roles, role)
		default:
			return nil, false
		}
	}
	return roles, true
}

func randomURLValue(size int) (string, error) {
	value := make([]byte, size)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}
