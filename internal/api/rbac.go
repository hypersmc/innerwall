package api

import (
	"net/http"

	"github.com/innerwall-dev/innerwall/internal/authn"
)

// requireRole is applied to matched operator routes, before any domain
// handler runs. The route declaration specifies its minimum role; a
// missing or unrecognized role never grants access to external identities.
func requireRole(minimum authn.Role, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := authn.FromContext(r.Context())
		if !ok {
			writeProblem(w, problemUnauthenticated)
			return
		}
		if !p.Allows(minimum) {
			writeProblem(w, Problem{
				Type: ProblemForbidden, Title: "Access denied",
				Status: http.StatusForbidden,
				Detail: "Your assigned role does not permit this operation.",
			})
			return
		}
		next(w, r)
	}
}

// handleProtected makes the required role explicit at registration.
func (sf *Surface) handleProtected(method, pattern string, minimum authn.Role, h http.HandlerFunc) {
	sf.Handle(method, pattern, requireRole(minimum, h))
}
