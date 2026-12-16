package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nolateral/nolateral/internal/authn"
)

type roleTestAuthenticator struct {
	authn.Authenticator
	p *authn.Principal
}

func (a roleTestAuthenticator) Verify(context.Context, authn.Credential) (*authn.Principal, error) {
	return a.p, nil
}

func TestRoleGuard(t *testing.T) {
	roles := []authn.Role{authn.RoleViewer, authn.RolePolicyOperator, authn.RoleAdministrator}
	for i, role := range roles {
		for j, required := range roles {
			p := &authn.Principal{Issuer: "https://issuer.example", Subject: "subject", Role: role}
			called := false
			h := requireRole(required, func(w http.ResponseWriter, _ *http.Request) {
				called = true
				w.WriteHeader(http.StatusNoContent)
			})
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r = r.WithContext(authn.NewContext(r.Context(), p))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if i >= j {
				if !called || w.Code != http.StatusNoContent {
					t.Fatalf("%s denied %s: %d", role, required, w.Code)
				}
			} else if called || w.Code != http.StatusForbidden {
				t.Fatalf("%s allowed %s: %d", role, required, w.Code)
			}
		}
	}
}

func TestMountedRoleRestrictions(t *testing.T) {
	// No domain dependencies: reaching any forbidden handler would fail
	// the test. Exercise real routing and authentication middleware.
	id := "11111111-1111-1111-1111-111111111111"
	for _, tc := range []struct {
		role authn.Role
		method, path string
	}{
		{authn.RoleViewer, "POST", "/policy-templates"},
		{authn.RoleViewer, "PUT", "/policy-templates/"+id},
		{authn.RoleViewer, "DELETE", "/policy-templates/"+id},
		{authn.RoleViewer, "POST", "/rulesets"},
		{authn.RoleViewer, "DELETE", "/rulesets/"+id+"/rules/"+id},
		{authn.RoleViewer, "PUT", "/workloads/"+id+"/labels"},
		{authn.RoleViewer, "POST", "/workloads/"+id+"/retire"},
		{authn.RoleViewer, "POST", "/mode-changes"},
		{authn.RoleViewer, "GET", "/operator-tokens"},
		{authn.RolePolicyOperator, "POST", "/operator-tokens"},
		{authn.RolePolicyOperator, "DELETE", "/operator-tokens/"+id},
		{authn.RolePolicyOperator, "GET", "/provisioning-tokens"},
		{authn.RolePolicyOperator, "POST", "/provisioning-tokens"},
		{authn.RolePolicyOperator, "DELETE", "/provisioning-tokens/"+id},
		{authn.RolePolicyOperator, "GET", "/oidc/config"},
		{authn.RolePolicyOperator, "POST", "/oidc/discovery"},
		{authn.RoleViewer, "GET", "/external-users"},
		{authn.RolePolicyOperator, "GET", "/external-users"},
		{authn.RolePolicyOperator, "PUT", "/external-users/"+id},
		{authn.RoleViewer, "GET", "/external-sessions"},
		{authn.RolePolicyOperator, "DELETE", "/external-sessions/"+id},
		{authn.RolePolicyOperator, "GET", "/external-audit"},
		{"", "GET", "/me"},
		{"unknown", "GET", "/me"},
		{"unknown", "GET", "/policy-templates/preview"},
	} {
		h := New(Deps{Authenticator: roleTestAuthenticator{p: &authn.Principal{
			Issuer: "https://issuer.example", Subject: "subject", Role: tc.role,
		}}}).Handler()
		r := httptest.NewRequest(tc.method, APIPrefix+tc.path, nil)
		r.AddCookie(&http.Cookie{Name: SessionCookie, Value: "test-session"})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s %s %s: %d", tc.role, tc.method, tc.path, w.Code)
		}
	}
}

func TestLegacyPrincipalAndExternalIdentity(t *testing.T) {
	if !(&authn.Principal{}).Allows(authn.RoleAdministrator) {
		t.Fatal("legacy operator lost administrator access")
	}
	for _, p := range []*authn.Principal{
		nil, {Issuer: "issuer"}, {Subject: "subject"},
		{Issuer: "issuer", Subject: "subject"}, {Role: authn.RoleAdministrator},
	} {
		if p.Allows(authn.RoleViewer) {
			t.Fatalf("malformed external identity admitted: %+v", p)
		}
	}
}
