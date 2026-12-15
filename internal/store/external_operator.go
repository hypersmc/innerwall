package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/innerwall-dev/innerwall/internal/authn"
	"github.com/innerwall-dev/innerwall/internal/oidclogin"
)

// These fork-specific queries are parameterized pgx statements; the legacy
// generated sqlc queries are untouched.
var _ oidclogin.SessionStore = (*Store)(nil)
var _ oidclogin.Directory = (*Store)(nil)

func externalAudit(ctx context.Context, tx pgx.Tx, actor authn.Principal, action string, target uuid.UUID) error {
	_, err := tx.Exec(ctx, `INSERT INTO external_operator_audit
		(actor_issuer,actor_subject,actor_role,action,target_id)
		VALUES ($1,$2,$3,$4,$5)`, actor.Issuer, actor.Subject, string(actor.EffectiveRole()), action, target)
	return err
}

func (s *Store) CreateExternalSession(ctx context.Context, p authn.Principal, client string, hash [32]byte, now, expires time.Time) error {
	if p.Issuer == "" || p.Subject == "" || !p.Allows(authn.RoleViewer) || client == "" || !expires.After(now) {
		return oidclogin.ErrExternalDenied
	}
	name := p.Subject
	if p.DisplayName != nil { name = *p.DisplayName }
	tx, err := s.pool.Begin(ctx)
	if err != nil { return err }
	defer func() { _ = tx.Rollback(ctx) }()
	var uid uuid.UUID
	// The conflicting row is locked until commit. A simultaneous disable
	// therefore either prevents admission or revokes the newly minted session.
	err = tx.QueryRow(ctx, `INSERT INTO external_operators
		(id,issuer,subject,display_name,role,created_at,last_login_at)
		VALUES ($1,$2,$3,$4,$5,$6,$6)
		ON CONFLICT (issuer,subject) DO UPDATE SET
		display_name=EXCLUDED.display_name, role=EXCLUDED.role, last_login_at=EXCLUDED.last_login_at
		WHERE NOT external_operators.disabled RETURNING id`,
		uuid.New(), p.Issuer, p.Subject, name, string(p.Role), now).Scan(&uid)
	if errors.Is(err, pgx.ErrNoRows) { return oidclogin.ErrExternalDenied }
	if err != nil { return err }
	if _, err := tx.Exec(ctx, `DELETE FROM external_operator_sessions
		WHERE operator_id=$1 AND (role<>$2 OR client_id<>$3 OR expires_at<=$4)`,
		uid, string(p.Role), client, now); err != nil { return err }
	sid := uuid.New()
	if _, err := tx.Exec(ctx, `INSERT INTO external_operator_sessions
		(id,operator_id,id_hash,client_id,role,created_at,expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`, sid, uid, hash[:], client, string(p.Role), now, expires); err != nil { return err }
	if err := externalAudit(ctx, tx, p, "sso_login", uid); err != nil { return err }
	return tx.Commit(ctx)
}

func (s *Store) VerifyExternalSession(ctx context.Context, issuer, client string, hash [32]byte, now time.Time) (*authn.Principal, error) {
	var p authn.Principal
	var name, role string
	err := s.pool.QueryRow(ctx, `SELECT u.issuer,u.subject,u.display_name,u.role
		FROM external_operator_sessions sess JOIN external_operators u ON u.id=sess.operator_id
		WHERE sess.id_hash=$1 AND u.issuer=$2 AND sess.client_id=$3
		AND sess.expires_at>$4 AND NOT u.disabled AND sess.role=u.role`,
		hash[:], issuer, client, now).Scan(&p.Issuer,&p.Subject,&name,&role)
	if errors.Is(err, pgx.ErrNoRows) { return nil, oidclogin.ErrExternalDenied }
	if err != nil { return nil, err }
	p.DisplayName = &name
	p.Role = authn.Role(role)
	if !p.Allows(authn.RoleViewer) { return nil, oidclogin.ErrExternalDenied }
	return &p,nil
}

func (s *Store) EndExternalSession(ctx context.Context, hash [32]byte) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil { return err }
	defer func() { _ = tx.Rollback(ctx) }()
	var actor authn.Principal
	var uid uuid.UUID
	var role string
	err = tx.QueryRow(ctx, `DELETE FROM external_operator_sessions sess USING external_operators u
		WHERE sess.id_hash=$1 AND sess.operator_id=u.id
		RETURNING u.issuer,u.subject,sess.role,u.id`, hash[:]).Scan(&actor.Issuer,&actor.Subject,&role,&uid)
	if errors.Is(err, pgx.ErrNoRows) { return nil }
	if err != nil { return err }
	actor.Role=authn.Role(role)
	if err := externalAudit(ctx,tx,actor,"sso_logout",uid); err != nil { return err }
	return tx.Commit(ctx)
}

func (s *Store) PruneExternalSessions(ctx context.Context, now time.Time) (int64,error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM external_operator_sessions WHERE expires_at<=$1`, now)
	return tag.RowsAffected(),err
}

func (s *Store) ListExternalUsers(ctx context.Context, issuer, client string, now time.Time, limit, offset int) ([]oidclogin.User,error) {
	rows,err:=s.pool.Query(ctx,`SELECT u.id,u.issuer,u.subject,u.display_name,u.role,u.disabled,u.created_at,u.last_login_at,
		(SELECT count(*) FROM external_operator_sessions sess WHERE sess.operator_id=u.id AND sess.expires_at>$1 AND sess.role=u.role AND NOT u.disabled AND u.issuer=$4 AND sess.client_id=$5)
		FROM external_operators u ORDER BY u.last_login_at DESC,u.id LIMIT $2 OFFSET $3`,now,limit,offset,issuer,client)
	if err!=nil{return nil,err}
	defer rows.Close()
	out:=[]oidclogin.User{}
	for rows.Next(){var u oidclogin.User;var role string
		if err:=rows.Scan(&u.ID,&u.Issuer,&u.Subject,&u.DisplayName,&role,&u.Disabled,&u.CreatedAt,&u.LastLoginAt,&u.ActiveSessions);err!=nil{return nil,err}
		u.Role=authn.Role(role);out=append(out,u)
	}
	return out,rows.Err()
}

func (s *Store) ListExternalSessions(ctx context.Context, issuer, client string, now time.Time, limit, offset int) ([]oidclogin.SessionInfo,error) {
	rows,err:=s.pool.Query(ctx,`SELECT sess.id,u.id,u.display_name,sess.role,sess.created_at,sess.expires_at
		FROM external_operator_sessions sess JOIN external_operators u ON u.id=sess.operator_id
		WHERE sess.expires_at>$1 AND NOT u.disabled AND sess.role=u.role AND u.issuer=$2 AND sess.client_id=$3
		ORDER BY sess.created_at DESC,sess.id LIMIT $4 OFFSET $5`,now,issuer,client,limit,offset)
	if err!=nil{return nil,err};defer rows.Close()
	out:=[]oidclogin.SessionInfo{}
	for rows.Next(){var v oidclogin.SessionInfo;var role string
		if err:=rows.Scan(&v.ID,&v.UserID,&v.DisplayName,&role,&v.CreatedAt,&v.ExpiresAt);err!=nil{return nil,err}
		v.Role=authn.Role(role);out=append(out,v)
	}
	return out,rows.Err()
}

func (s *Store) SetExternalDisabled(ctx context.Context, actor authn.Principal, id uuid.UUID, disabled bool) error {
	if !actor.Allows(authn.RoleAdministrator) { return oidclogin.ErrExternalDenied }
	tx,err:=s.pool.Begin(ctx);if err!=nil{return err};defer func(){_=tx.Rollback(ctx)}()
	var issuer,subject string
	var prior bool
	err=tx.QueryRow(ctx,`SELECT issuer,subject,disabled FROM external_operators WHERE id=$1 FOR UPDATE`,id).Scan(&issuer,&subject,&prior)
	if errors.Is(err,pgx.ErrNoRows){return oidclogin.ErrExternalNotFound};if err!=nil{return err}
	if disabled && issuer==actor.Issuer && subject==actor.Subject {return oidclogin.ErrSelfDisable}
	if prior==disabled{return nil}
	if _,err=tx.Exec(ctx,`UPDATE external_operators SET disabled=$2 WHERE id=$1`,id,disabled);err!=nil{return err}
	action:="user_enabled"
	if disabled {
		action="user_disabled"
		if _,err=tx.Exec(ctx,`DELETE FROM external_operator_sessions WHERE operator_id=$1`,id);err!=nil{return err}
	}
	if err=externalAudit(ctx,tx,actor,action,id);err!=nil{return err}
	return tx.Commit(ctx)
}

func (s *Store) RevokeExternalSession(ctx context.Context, actor authn.Principal, id uuid.UUID) error {
	if !actor.Allows(authn.RoleAdministrator) {return oidclogin.ErrExternalDenied}
	tx,err:=s.pool.Begin(ctx);if err!=nil{return err};defer func(){_=tx.Rollback(ctx)}()
	tag,err:=tx.Exec(ctx,`DELETE FROM external_operator_sessions WHERE id=$1`,id)
	if err!=nil{return err};if tag.RowsAffected()==0{return oidclogin.ErrExternalNotFound}
	if err=externalAudit(ctx,tx,actor,"session_revoked",id);err!=nil{return err}
	return tx.Commit(ctx)
}

func (s *Store) ListExternalAudit(ctx context.Context, limit, offset int) ([]oidclogin.AuditEvent,error) {
	rows,err:=s.pool.Query(ctx,`SELECT id,occurred_at,actor_issuer,actor_subject,actor_role,action,target_id FROM external_operator_audit ORDER BY id DESC LIMIT $1 OFFSET $2`,limit,offset)
	if err!=nil{return nil,err};defer rows.Close()
	out:=[]oidclogin.AuditEvent{}
	for rows.Next(){var v oidclogin.AuditEvent;var role string
		if err:=rows.Scan(&v.ID,&v.OccurredAt,&v.ActorIssuer,&v.ActorSubject,&role,&v.Action,&v.TargetID);err!=nil{return nil,err}
		v.ActorRole=authn.Role(role);out=append(out,v)
	}
	return out,rows.Err()
}
