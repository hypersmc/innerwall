package oidclogin

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/innerwall-dev/innerwall/internal/authn"
	"github.com/innerwall-dev/innerwall/internal/oidcsetup"
)

func testManager() *Manager {
	return New(Config{
		Provider: oidcsetup.Config{Issuer: "https://login.microsoftonline.com/12345678-1234-1234-1234-123456789abc/v2.0", ClientID: "client"},
		Enabled: true, ClientSecret: "test-secret",
		RedirectURI: "https://innerwall.example/api/v1/oidc/callback",
	})
}

func TestExplicitAdmission(t *testing.T) {
	id := &oidc.IDToken{Issuer: "https://issuer.example", Subject: "subject", Audience: []string{"client"}, Nonce: "nonce"}
	p, err := principal(id, claims{Name: "Test", Roles: []string{AdminRole}}, "nonce", "client")
	if err != nil || p.Subject != "subject" || p.Issuer != id.Issuer || p.Role != authn.RoleAdministrator { t.Fatalf("principal: %+v %v", p, err) }
	for _, tc := range []struct { roles []string; want authn.Role }{
		{[]string{ViewerRole}, authn.RoleViewer},
		{[]string{PolicyOperatorRole}, authn.RolePolicyOperator},
		{[]string{ViewerRole, PolicyOperatorRole}, authn.RolePolicyOperator},
		{[]string{ViewerRole, AdminRole}, authn.RoleAdministrator},
	} {
		p, err := principal(id, claims{Roles: tc.roles}, "nonce", "client")
		if err != nil || p.Role != tc.want { t.Fatalf("role mapping %v: %+v %v", tc.roles, p, err) }
	}
	for _, c := range []claims{{}, {Roles: []string{"Viewer"}}, {Roles: []string{AdminRole}, AuthorizedParty: "other"}} {
		if _, err := principal(id, c, "nonce", "client"); err == nil { t.Fatal("unauthorized principal accepted") }
	}
	if _, err := principal(id, claims{Roles: []string{AdminRole}}, "wrong", "client"); err == nil { t.Fatal("wrong nonce accepted") }
	id.Audience = []string{"other"}
	if _, err := principal(id, claims{Roles: []string{AdminRole}}, "nonce", "client"); err == nil { t.Fatal("wrong audience accepted") }
}

func TestStateBoundAndSingleUse(t *testing.T) {
	m := testManager()
	state, browser := strings.Repeat("a",43), strings.Repeat("b",43)
	m.pending[digest(state)] = transaction{browserHash: digest(browser), expires: time.Now().Add(time.Minute)}
	if _, err := m.consume(state, strings.Repeat("c",43)); err == nil { t.Fatal("wrong browser accepted") }
	if _, err := m.consume(state, browser); err != nil { t.Fatal(err) }
	if _, err := m.consume(state, browser); err == nil { t.Fatal("replayed state accepted") }
	m.pending[digest(state)] = transaction{browserHash: digest(browser), expires: time.Now().Add(-time.Second)}
	if _, err := m.consume(state, browser); err == nil { t.Fatal("expired state accepted") }
}

func TestSessionIsolationAndRevocation(t *testing.T) {
	m := testManager()
	if !m.Enabled() { t.Fatal("valid test config rejected") }
	id, _, err := m.mint(authn.Principal{Issuer: "issuer", Subject: "subject"}, time.Minute)
	if err != nil { t.Fatal(err) }
	a := &Authenticator{Manager:m}
	p, err := a.Verify(context.Background(), authn.Credential{Form: authn.Session, Secret: id})
	if err != nil || p.Subject != "subject" { t.Fatalf("session: %+v %v", p, err) }
	if err := a.End(context.Background(), id); err != nil { t.Fatal(err) }
	if _, err := a.Verify(context.Background(), authn.Credential{Form: authn.Session, Secret: id}); !errors.Is(err, errDenied) { t.Fatalf("revoked session: %v", err) }
	id, _, err = m.mint(authn.Principal{Subject: "subject"}, -time.Second)
	if err != nil { t.Fatal(err) }
	if _, err := m.verifySession(id); err == nil { t.Fatal("expired session accepted") }
}

func TestTenantAndRedirectValidation(t *testing.T) {
	m := testManager()
	if !m.MatchesHost("innerwall.example") || m.MatchesHost("attacker.example") { t.Fatal("host validation failed") }
	m.config.Provider.Issuer = "https://login.microsoftonline.com/common/v2.0"
	if m.Enabled() { t.Fatal("multi-tenant issuer accepted") }
	m = testManager()
	m.config.RedirectURI = "http://innerwall.example/api/v1/oidc/callback"
	if m.Enabled() { t.Fatal("HTTP redirect accepted") }
}

func TestAdmissionFailureReasons(t *testing.T) {
	for _, tc := range []struct {
		name string
		change func(*oidc.IDToken, *claims)
		want string
	}{
		{"missing subject", func(id *oidc.IDToken, _ *claims) { id.Subject = "" }, "OIDC subject or issuer invalid"},
		{"nonce", func(id *oidc.IDToken, _ *claims) { id.Nonce = "wrong" }, "OIDC nonce mismatch"},
		{"audience", func(id *oidc.IDToken, _ *claims) { id.Audience = []string{"other"} }, "OIDC audience mismatch"},
		{"authorized party", func(_ *oidc.IDToken, c *claims) { c.AuthorizedParty = "other" }, "OIDC authorized party mismatch"},
		{"missing roles", func(_ *oidc.IDToken, c *claims) { c.Roles = nil }, "OIDC ID token has no roles claim values"},
		{"unknown roles", func(_ *oidc.IDToken, c *claims) { c.Roles = []string{"Other"} }, "OIDC ID token has no recognized Innerwall application role"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := &oidc.IDToken{Issuer: "https://issuer.example", Subject: "subject", Audience: []string{"client"}, Nonce: "nonce"}
			c := claims{Roles: []string{AdminRole}}
			tc.change(id, &c)
			_, err := principal(id, c, "nonce", "client")
			if err == nil || err.Error() != tc.want {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}
