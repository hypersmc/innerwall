package oidcsetup

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDiscover(t *testing.T) {
	for _, tc := range []struct {
		name   string
		alter  func(map[string]any)
		status int
		want   string
	}{
		{name: "valid"},
		{name: "issuer mismatch", alter: func(d map[string]any) { d["issuer"] = "https://other.example" }, want: "exactly match"},
		{name: "insecure endpoint", alter: func(d map[string]any) { d["jwks_uri"] = "http://other.example/keys" }, want: "HTTPS endpoint"},
		{name: "missing code flow", alter: func(d map[string]any) { d["response_types_supported"] = []string{"id_token"} }, want: "code flow"},
		{name: "missing signing algorithm", alter: func(d map[string]any) { delete(d, "id_token_signing_alg_values_supported") }, want: "RS256"},
		{name: "redirect refused", status: http.StatusFound, want: "HTTP 302"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var issuer string
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/tenant/v2.0/.well-known/openid-configuration" {
					t.Errorf("unexpected path: %s", r.URL.Path)
				}
				if r.Header.Get("Authorization") != "" {
					t.Error("unexpected credential")
				}
				if tc.status != 0 {
					w.Header().Set("Location", "https://other.example")
					w.WriteHeader(tc.status)
					return
				}
				doc := map[string]any{"issuer": issuer, "authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/token", "jwks_uri": issuer + "/keys", "response_types_supported": []string{"code"}, "id_token_signing_alg_values_supported": []string{"RS256"}, "code_challenge_methods_supported": []string{"S256"}}
				if tc.alter != nil {
					tc.alter(doc)
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(doc)
			}))
			defer srv.Close()
			issuer = srv.URL + "/tenant/v2.0"
			got, err := discover(context.Background(), Config{Issuer: issuer}, srv.Client().Transport)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("want %q, got %v", tc.want, err)
				}
				return
			}
			if err != nil || got.Issuer != issuer || !got.PKCES256 {
				t.Fatalf("metadata=%+v err=%v", got, err)
			}
		})
	}
}

func TestValidateIssuer(t *testing.T) {
	for _, issuer := range []string{"", "http://example.org", "https://user:pass@example.org", "https://example.org?x=1", "https://example.org#fragment", "https://example.org?", "https://example.org#", "https:///invalid"} {
		if err := (Config{Issuer: issuer}).Validate(); err == nil {
			t.Errorf("accepted %q", issuer)
		}
	}
	if err := (Config{Issuer: "https://login.microsoftonline.com/tenant/v2.0"}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestResponseSize(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(strings.Repeat("x", maxMetadataBytes+1)))
	}))
	defer srv.Close()
	_, err := discover(context.Background(), Config{Issuer: srv.URL}, srv.Client().Transport)
	if err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("unexpected result %v", err)
	}
}
