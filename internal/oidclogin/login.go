// Package oidclogin implements the opt-in lab OIDC sign-in path.
// External sessions are separate from legacy local sessions and are
// persisted by the configured store; the in-memory fallback is for isolated tests.
package oidclogin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/innerwall-dev/innerwall/internal/authn"
	"github.com/innerwall-dev/innerwall/internal/oidcsetup"
)

const (
	CallbackPath = "/api/v1/oidc/callback"
	AdminRole = "Innerwall.Admin"
	PolicyOperatorRole = "Innerwall.PolicyOperator"
	ViewerRole = "Innerwall.Viewer"
	sessionPrefix = "oidc_"
	maxEntries = 1024
	transactionTTL = 5 * time.Minute
	sessionTTL = 30 * time.Minute
)

var errDenied = errors.New("OIDC sign-in refused")

// Config contains host-provisioned configuration only. ClientSecret
// must never be serialized into an operator API response or logged.
type Config struct {
	Provider oidcsetup.Config
	Enabled bool
	RedirectURI string
	ClientSecret string
}

func (c Config) Validate() error {
	if !c.Enabled {
		return errors.New("OIDC login is disabled")
	}
	if err := c.Provider.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(c.Provider.ClientID) == "" || strings.TrimSpace(c.ClientSecret) == "" {
		return errors.New("OIDC client ID and secret are required")
	}
	u, err := url.Parse(c.RedirectURI)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != CallbackPath || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(c.RedirectURI, "#") {
		return errors.New("OIDC redirect URI must be an absolute HTTPS URL ending in " + CallbackPath)
	}
	issuer, err := url.Parse(c.Provider.Issuer)
	if err != nil {
		return errDenied
	}
	if strings.EqualFold(issuer.Hostname(), "login.microsoftonline.com") {
		parts := strings.Split(strings.Trim(issuer.Path, "/"), "/")
		if len(parts) != 2 || parts[1] != "v2.0" || !tenantGUID(parts[0]) {
			return errors.New("Microsoft Entra requires a tenant GUID and v2.0 issuer")
		}
	}
	return nil
}

func tenantGUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if r != '-' { return false }
		} else if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return true
}

type transaction struct {
	browserHash [32]byte
	nonce string
	verifier string
	metadata oidcsetup.Metadata
	expires time.Time
}

type externalSession struct {
	principal authn.Principal
	expires time.Time
}

// Manager owns bounded one-use transactions and independent lab sessions.
type Manager struct {
	config Config
	store SessionStore
	client *http.Client
	mu sync.Mutex
	pending map[[32]byte]transaction
	sessions map[[32]byte]externalSession
}

func New(config Config, stores ...SessionStore) *Manager {
	var store SessionStore
	if len(stores) > 0 { store = stores[0] }
	return &Manager{
		config: config,
		store: store,
		client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		pending: make(map[[32]byte]transaction),
		sessions: make(map[[32]byte]externalSession),
	}
}

func (m *Manager) Enabled() bool { return m != nil && m.config.Validate() == nil }

func (m *Manager) RedirectURI() string { return m.config.RedirectURI }

func (m *Manager) MatchesHost(host string) bool {
	u, err := url.Parse(m.config.RedirectURI)
	return err == nil && strings.EqualFold(u.Host, host)
}

func randomSecret() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil { return "", err }
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func digest(s string) [32]byte { return sha256.Sum256([]byte(s)) }

func (m *Manager) oauthConfig(metadata oidcsetup.Metadata) oauth2.Config {
	return oauth2.Config{
		ClientID: m.config.Provider.ClientID,
		ClientSecret: m.config.ClientSecret,
		RedirectURL: m.config.RedirectURI,
		Endpoint: oauth2.Endpoint{
			AuthURL: metadata.AuthorizationEndpoint,
			TokenURL: metadata.TokenEndpoint,
			AuthStyle: oauth2.AuthStyleInParams,
		},
		Scopes: []string{oidc.ScopeOpenID, "profile"},
	}
}

// Start obtains validated metadata and binds a one-use state to a separate
// browser cookie, nonce and PKCE verifier. No credentials enter the URL.
func (m *Manager) Start(ctx context.Context) (location, browser string, err error) {
	if !m.Enabled() { return "", "", errDenied }
	metadata, err := oidcsetup.Discover(ctx, m.config.Provider)
	if err != nil { return "", "", errors.New("OIDC discovery failed") }
	state, err := randomSecret()
	if err != nil { return "", "", err }
	browser, err = randomSecret()
	if err != nil { return "", "", err }
	nonce, err := randomSecret()
	if err != nil { return "", "", err }
	verifier, err := randomSecret()
	if err != nil { return "", "", err }
	now := time.Now()
	m.mu.Lock()
	for key, t := range m.pending {
		if !t.expires.After(now) { delete(m.pending, key) }
	}
	if len(m.pending) >= maxEntries {
		m.mu.Unlock()
		return "", "", errDenied
	}
	m.pending[digest(state)] = transaction{browserHash: digest(browser), nonce: nonce, verifier: verifier, metadata: metadata, expires: now.Add(transactionTTL)}
	m.mu.Unlock()
	cfg := m.oauthConfig(metadata)
	return cfg.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier), oauth2.SetAuthURLParam("response_mode", "query")), browser, nil
}

func (m *Manager) consume(state, browser string) (transaction, error) {
	if len(state) != 43 || len(browser) != 43 { return transaction{}, errDenied }
	m.mu.Lock()
	defer m.mu.Unlock()
	key := digest(state)
	t, ok := m.pending[key]
	got := digest(browser)
	if !ok || subtle.ConstantTimeCompare(t.browserHash[:], got[:]) != 1 {
		return transaction{}, errDenied
	}
	delete(m.pending, key)
	if !t.expires.After(time.Now()) { return transaction{}, errDenied }
	return t, nil
}

type claims struct {
	Name string `json:"name"`
	Roles []string `json:"roles"`
	AuthorizedParty string `json:"azp"`
}

// principal accepts only verified users with explicitly assigned application roles.
// No default role, email matching or automatic admission is permitted.
func principal(id *oidc.IDToken, c claims, nonce, clientID string) (authn.Principal, error) {
	if id.Subject == "" || len(id.Subject) > 1024 || len(id.Issuer) > 2048 {
		return authn.Principal{}, errors.New("OIDC subject or issuer invalid")
	}
	if subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(nonce)) != 1 {
		return authn.Principal{}, errors.New("OIDC nonce mismatch")
	}
	if len(id.Audience) != 1 || id.Audience[0] != clientID {
		return authn.Principal{}, errors.New("OIDC audience mismatch")
	}
	if c.AuthorizedParty != "" && c.AuthorizedParty != clientID {
		return authn.Principal{}, errors.New("OIDC authorized party mismatch")
	}
	if len(c.Roles) == 0 {
		return authn.Principal{}, errors.New("OIDC ID token has no roles claim values")
	}
	var role authn.Role
	switch {
	case slices.Contains(c.Roles, AdminRole): role = authn.RoleAdministrator
	case slices.Contains(c.Roles, PolicyOperatorRole): role = authn.RolePolicyOperator
	case slices.Contains(c.Roles, ViewerRole): role = authn.RoleViewer
	default: return authn.Principal{}, errors.New("OIDC ID token has no recognized Innerwall application role")
	}
	name := strings.TrimSpace(c.Name)
	if name == "" || len(name) > 512 { name = id.Subject }
	return authn.Principal{DisplayName: &name, Issuer: id.Issuer, Subject: id.Subject, Role: role}, nil
}

// Complete consumes the transaction before exchanging the authorization
// code. Only a verified ID token with the explicit app role can mint a session.
func (m *Manager) Complete(ctx context.Context, state, browser, code string) (string, time.Duration, error) {
	if !m.Enabled() { return "", 0, errDenied }
	t, err := m.consume(state, browser)
	if err != nil || code == "" || len(code) > 8192 { return "", 0, errors.New("OIDC state, browser binding or code invalid") }
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ctx = oidc.ClientContext(ctx, m.client)
	cfg := m.oauthConfig(t.metadata)
	token, err := cfg.Exchange(ctx, code, oauth2.VerifierOption(t.verifier))
	if err != nil { return "", 0, errors.New("OIDC authorization code exchange failed") }
	raw, ok := token.Extra("id_token").(string)
	if !ok || len(raw) > 64<<10 { return "", 0, errors.New("OIDC response missing a usable ID token") }
	keys := oidc.NewRemoteKeySet(ctx, t.metadata.JWKSURI)
	verifier := oidc.NewVerifier(m.config.Provider.Issuer, keys, &oidc.Config{
		ClientID: m.config.Provider.ClientID,
		SupportedSigningAlgs: []string{"RS256"},
	})
	id, err := verifier.Verify(ctx, raw)
	if err != nil { return "", 0, errors.New("OIDC ID token verification failed") }
	var c claims
	if err := id.Claims(&c); err != nil { return "", 0, errors.New("OIDC ID token claims invalid") }
	p, err := principal(id, c, t.nonce, cfg.ClientID)
	if err != nil { return "", 0, err }
	ttl := min(sessionTTL, time.Until(id.Expiry))
	if ttl < time.Second { return "", 0, errDenied }
	return m.mintContext(ctx, p, ttl)
}

func (m *Manager) mint(p authn.Principal, ttl time.Duration) (string, time.Duration, error) {
	return m.mintContext(context.Background(), p, ttl)
}

func (m *Manager) mintContext(ctx context.Context, p authn.Principal, ttl time.Duration) (string, time.Duration, error) {
	secret, err := randomSecret()
	if err != nil { return "", 0, err }
	id := sessionPrefix + secret
	now := time.Now()
	if m.store != nil {
		if err := m.store.CreateExternalSession(ctx,p,m.config.Provider.ClientID,digest(id),now,now.Add(ttl)); err != nil {
			if errors.Is(err,ErrExternalDenied) { return "",0,errors.New("OIDC external account disabled or not admitted") }
			return "",0,errors.New("OIDC persistent session creation failed")
		}
		return id,ttl,nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, sess := range m.sessions {
		if !sess.expires.After(now) { delete(m.sessions, key) }
	}
	if len(m.sessions) >= maxEntries { return "", 0, errDenied }
	m.sessions[digest(id)] = externalSession{principal: p, expires: now.Add(ttl)}
	return id, ttl, nil
}

func (m *Manager) verifySession(id string) (*authn.Principal, error) {
	return m.verifyContext(context.Background(),id)
}

func (m *Manager) verifyContext(ctx context.Context,id string) (*authn.Principal,error) {
	if !m.Enabled() || len(id) != len(sessionPrefix)+43 { return nil, errDenied }
	if m.store != nil {
		p, err := m.store.VerifyExternalSession(ctx,m.config.Provider.Issuer,m.config.Provider.ClientID,digest(id),time.Now())
		if err != nil { return nil,errDenied }
		return p,nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := digest(id)
	sess, ok := m.sessions[key]
	if !ok || !sess.expires.After(time.Now()) {
		delete(m.sessions, key)
		return nil, errDenied
	}
	p := sess.principal
	return &p, nil
}

// Authenticator preserves all local credential forms. An external cookie
// never falls back to the local session store, even when SSO is disabled.
type Authenticator struct {
	authn.Authenticator
	Manager *Manager
}

func (a *Authenticator) Verify(ctx context.Context, c authn.Credential) (*authn.Principal, error) {
	if c.Form == authn.Session && strings.HasPrefix(c.Secret, sessionPrefix) {
		if a.Manager == nil { return nil, errDenied }
		return a.Manager.verifyContext(ctx,c.Secret)
	}
	return a.Authenticator.Verify(ctx, c)
}

func (a *Authenticator) End(ctx context.Context, id string) error {
	if strings.HasPrefix(id, sessionPrefix) {
		if a.Manager != nil {
			if a.Manager.store != nil { return a.Manager.store.EndExternalSession(ctx,digest(id)) }
			a.Manager.mu.Lock()
			delete(a.Manager.sessions, digest(id))
			a.Manager.mu.Unlock()
		}
		return nil
	}
	return a.Authenticator.End(ctx, id)
}
