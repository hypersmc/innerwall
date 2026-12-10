package api

import (
	"net/http"
	"time"

	"github.com/innerwall-dev/innerwall/internal/oidclogin"
)

const oidcBrowserCookie = "__Host-innerwall_oidc"

func oidcCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name: oidcBrowserCookie, Value: value, Path: "/",
		MaxAge: maxAge, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	}
}

func (s *Server) oidcStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, struct {
		Enabled bool `json:"enabled"`
	}{Enabled: s.oidcLogin.Enabled()})
}

func oidcHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

func oidcFailure(w http.ResponseWriter, r *http.Request) {
	oidcHeaders(w)
	http.Redirect(w, r, "/login?oidc_error=1", http.StatusSeeOther)
}

func (s *Server) oidcStart(w http.ResponseWriter, r *http.Request) {
	oidcHeaders(w)
	if !s.oidcLogin.Enabled() || !s.oidcLogin.MatchesHost(r.Host) {
		oidcFailure(w, r)
		return
	}
	// The separate throttle avoids consuming the local password login budget.
	if ok, _ := s.oidcThrottle.Allow(sourceAddress(r)); !ok {
		oidcFailure(w, r)
		return
	}
	location, browser, err := s.oidcLogin.Start(r.Context())
	if err != nil {
		s.log.Warn("OIDC start refused")
		oidcFailure(w, r)
		return
	}
	http.SetCookie(w, oidcCookie(browser, int((5*time.Minute)/time.Second)))
	http.Redirect(w, r, location, http.StatusSeeOther)
}

func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) {
	oidcHeaders(w)
	if !s.oidcLogin.Enabled() || !s.oidcLogin.MatchesHost(r.Host) {
		oidcFailure(w, r)
		return
	}
	if ok, _ := s.oidcThrottle.Allow(sourceAddress(r)); !ok {
		oidcFailure(w, r)
		return
	}
	cookie, err := r.Cookie(oidcBrowserCookie)
	http.SetCookie(w, oidcCookie("", -1))
	q := r.URL.Query()
	if err != nil || len(q["state"]) != 1 || len(q["code"]) != 1 || q.Has("error") {
		oidcFailure(w, r)
		return
	}
	id, ttl, err := s.oidcLogin.Complete(r.Context(), q.Get("state"), cookie.Value, q.Get("code"))
	if err != nil {
		s.log.Warn("OIDC callback refused")
		oidcFailure(w, r)
		return
	}
	// Revoke a previous authenticated browser session before replacing it.
	if previous, err := r.Cookie(SessionCookie); err == nil && previous.Value != "" {
		if err := s.authenticator.End(r.Context(), previous.Value); err != nil {
			_ = s.authenticator.End(r.Context(), id)
			oidcFailure(w, r)
			return
		}
	}
	http.SetCookie(w, sessionCookie(id, ttl))
	s.log.Info("OIDC operator logged in")
	http.Redirect(w, r, "/simulation", http.StatusSeeOther)
}

// Keep the callback path shared with the host-configured redirect validator.
var _ = oidclogin.CallbackPath
