package api

import (
	"net/http"

	"github.com/innerwall-dev/innerwall/internal/oidcsetup"
)

// oidcConfig reports host-provisioned settings without exposing credentials.
// Discovery itself never enables a new login method.
func (s *Server) oidcConfig(w http.ResponseWriter, _ *http.Request) {
	result := struct {
		Configured   bool   `json:"configured"`
		Issuer       string `json:"issuer"`
		ClientID     string `json:"client_id"`
		Error        string `json:"configuration_error"`
		LoginEnabled bool   `json:"login_enabled"`
	}{Configured: s.oidc.Issuer != "", LoginEnabled: s.oidcLogin.Enabled()}
	if err := s.oidc.Validate(); err != nil {
		result.Error = err.Error()
	} else {
		result.Issuer = s.oidc.Issuer
		result.ClientID = s.oidc.ClientID
	}
	writeJSON(w, result)
}

// testOIDC fetches only the host-provisioned issuer; request parameters
// cannot change the destination, and no new session can be minted here.
func (s *Server) testOIDC(w http.ResponseWriter, r *http.Request) {
	if err := s.oidc.Validate(); err != nil {
		writeProblem(w, Problem{Type: ProblemInvalidRequest, Title: "OIDC configuration required", Status: http.StatusBadRequest, Detail: err.Error()})
		return
	}
	metadata, err := oidcsetup.Discover(r.Context(), s.oidc)
	if err != nil {
		writeJSON(w, struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}{Error: err.Error()})
		return
	}
	writeJSON(w, struct {
		OK       bool               `json:"ok"`
		Metadata oidcsetup.Metadata `json:"metadata"`
	}{OK: true, Metadata: metadata})
}
