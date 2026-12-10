package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/innerwall-dev/innerwall/internal/api"
	"github.com/innerwall-dev/innerwall/internal/oidclogin"
	"github.com/innerwall-dev/innerwall/internal/oidcsetup"
)

func TestOIDCDisabledByDefault(t *testing.T) {
	h := api.New(api.Deps{}).Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/oidc/status", nil))
	var status struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil || rec.Code != http.StatusOK || status.Enabled {
		t.Fatalf("unexpected status: %d %s %v", rec.Code, rec.Body.String(), err)
	}
	for _, path := range []string{"/api/v1/oidc/start", "/api/v1/oidc/callback?state=x&code=y"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login?oidc_error=1" || len(rec.Result().Cookies()) != 0 {
			t.Fatalf("disabled route: %s %d", path, rec.Code)
		}
	}
}

func TestOIDCRejectsCallbackWithoutBrowserBinding(t *testing.T) {
	m := oidclogin.New(oidclogin.Config{
		Provider: oidcsetup.Config{Issuer: "https://issuer.example", ClientID: "test-client"},
		Enabled: true, ClientSecret: "test-secret",
		RedirectURI: "https://innerwall.example/api/v1/oidc/callback",
	})
	h := api.New(api.Deps{OIDCLogin: m}).Handler()
	req := httptest.NewRequest(http.MethodGet, "https://innerwall.example/api/v1/oidc/callback?state=x&code=y", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login?oidc_error=1" {
		t.Fatalf("callback accepted without binding: %d", rec.Code)
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == api.SessionCookie {
			t.Fatal("invalid callback issued a session")
		}
	}
}
