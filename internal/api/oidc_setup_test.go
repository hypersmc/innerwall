package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/innerwall-dev/innerwall/internal/api"
	"github.com/innerwall-dev/innerwall/internal/oidcsetup"
	"github.com/innerwall-dev/innerwall/internal/operator"
	"github.com/innerwall-dev/innerwall/internal/operator/operatortest"
)

func TestOIDCDiscoveryRequiresAuthentication(t *testing.T) {
	svc := &operator.Service{Store: operatortest.NewMemStore()}
	handler := api.New(api.Deps{
		Authenticator: operator.NewAuthenticator(svc),
		Operators:     svc,
	}).Handler()
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/oidc/config"},
		{http.MethodPost, "/oidc/discovery"},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(route.method, api.APIPrefix+route.path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s: got %d", route.method, route.path, rec.Code)
		}
	}
}

func TestOIDCConfigurationDoesNotEnableLogin(t *testing.T) {
	svc := &operator.Service{Store: operatortest.NewMemStore()}
	token, _, err := svc.MintToken(context.Background(), "test", 0)
	if err != nil {
		t.Fatal(err)
	}
	handler := api.New(api.Deps{
		Authenticator: operator.NewAuthenticator(svc),
		Operators:     svc,
		OIDC:          oidcsetup.Config{Issuer: "https://login.microsoftonline.com/example/v2.0", ClientID: "test-client"},
	}).Handler()
	req := httptest.NewRequest(http.MethodGet, api.APIPrefix+"/oidc/config", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
	}
	var result struct {
		Configured   bool   `json:"configured"`
		ClientID     string `json:"client_id"`
		LoginEnabled bool   `json:"login_enabled"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.Configured || result.ClientID != "test-client" || result.LoginEnabled {
		t.Fatalf("unexpected configuration: %+v", result)
	}
}
