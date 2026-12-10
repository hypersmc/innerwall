package authn

import (
	"context"
	"errors"
)

// Principal is the authenticated operator as the domain layer sees it. Both
// operator credential forms resolve to it, and the command line acts as it;
// it carries no record of which credential, or which transport, produced
// it. DisplayName is the optional name set with the password; a surface
// renders a fallback when it is nil.
type Principal struct {
	DisplayName *string
	// Issuer and Subject identify a verified external operator. Both are
	// empty for the legacy local operator and automation credentials.
	Issuer string
	Subject string
	Role Role
}

// Role is the effective privilege of an authenticated principal.
type Role string

const (
	RoleViewer Role = "viewer"
	RolePolicyOperator Role = "policy_operator"
	RoleAdministrator Role = "administrator"
)

// EffectiveRole preserves the original local operator and API-token privilege.
// A malformed or unrecognized external identity always fails closed.
func (p *Principal) EffectiveRole() Role {
	if p == nil { return "" }
	if p.Issuer == "" && p.Subject == "" && p.Role == "" { return RoleAdministrator }
	if p.Issuer == "" || p.Subject == "" { return "" }
	switch p.Role {
	case RoleViewer, RolePolicyOperator, RoleAdministrator: return p.Role
	default: return ""
	}
}

func roleRank(r Role) int {
	switch r {
	case RoleViewer: return 1
	case RolePolicyOperator: return 2
	case RoleAdministrator: return 3
	default: return 0
	}
}

// Allows checks the explicit minimum privilege; unknown requirements deny.
func (p *Principal) Allows(minimum Role) bool {
	return roleRank(minimum) > 0 && roleRank(p.EffectiveRole()) >= roleRank(minimum)
}

// ErrNoPrincipal is a domain function's refusal of a caller whose context
// carries no principal: it reached the domain layer without having been
// authenticated, which only a wiring fault can do.
var ErrNoPrincipal = errors.New("authn: no authenticated principal")

type principalKey struct{}

// NewContext returns a context carrying p. The surface's authentication
// middleware and the command line's entry path are its callers; nothing
// else places a principal.
func NewContext(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// FromContext returns the principal ctx carries. It reports false when
// there is none, so a caller that reaches the domain layer without having
// been authenticated is told so rather than handed a zero principal.
func FromContext(ctx context.Context) (*Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(*Principal)
	if !ok || p == nil {
		return nil, false
	}
	return p, true
}
