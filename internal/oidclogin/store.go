package oidclogin

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/innerwall-dev/innerwall/internal/authn"
)

var (
	ErrExternalDenied = errors.New("external operator or session not admitted")
	ErrExternalNotFound = errors.New("external operator or session not found")
	ErrSelfDisable = errors.New("cannot disable your own external account")
)

// SessionStore persists only verified identities and opaque session digests.
// The provider remains authoritative for roles. A disabled account cannot
// mint or use sessions, and a changed role invalidates older sessions.
type SessionStore interface {
	CreateExternalSession(context.Context, authn.Principal, string, [32]byte, time.Time, time.Time) error
	VerifyExternalSession(context.Context, string, string, [32]byte, time.Time) (*authn.Principal, error)
	EndExternalSession(context.Context, [32]byte) error
}

type User struct {
	ID uuid.UUID `json:"id"`
	Issuer string `json:"issuer"`
	Subject string `json:"subject"`
	DisplayName string `json:"display_name"`
	Role authn.Role `json:"role"`
	Disabled bool `json:"disabled"`
	CreatedAt time.Time `json:"created_at"`
	LastLoginAt time.Time `json:"last_login_at"`
	ActiveSessions int64 `json:"active_sessions"`
}

type SessionInfo struct {
	ID uuid.UUID `json:"id"`
	UserID uuid.UUID `json:"user_id"`
	DisplayName string `json:"display_name"`
	Role authn.Role `json:"role"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

type AuditEvent struct {
	ID int64 `json:"id"`
	OccurredAt time.Time `json:"occurred_at"`
	ActorIssuer string `json:"actor_issuer"`
	ActorSubject string `json:"actor_subject"`
	ActorRole authn.Role `json:"actor_role"`
	Action string `json:"action"`
	TargetID uuid.UUID `json:"target_id"`
}

// Directory is the administrator-only management surface. It never returns
// session digests, raw cookies, ID tokens or client secrets.
type Directory interface {
	ListExternalUsers(context.Context, string, string, time.Time, int, int) ([]User, error)
	ListExternalSessions(context.Context, string, string, time.Time, int, int) ([]SessionInfo, error)
	SetExternalDisabled(context.Context, authn.Principal, uuid.UUID, bool) error
	RevokeExternalSession(context.Context, authn.Principal, uuid.UUID) error
	ListExternalAudit(context.Context, int, int) ([]AuditEvent, error)
}
