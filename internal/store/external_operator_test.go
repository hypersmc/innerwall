package store_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/innerwall-dev/innerwall/internal/authn"
	"github.com/innerwall-dev/innerwall/internal/oidclogin"
	"github.com/innerwall-dev/innerwall/internal/store"
	"github.com/innerwall-dev/innerwall/internal/storetest"
)

func TestExternalIdentityLifecycle(t *testing.T) {
	st:=storetest.Open(t)
	ctx:=context.Background()
	now:=time.Now().UTC().Truncate(time.Microsecond)
	expiry:=now.Add(30*time.Minute)
	p:=authn.Principal{Issuer:"https://issuer.example",Subject:"test",Role:authn.RoleAdministrator}
	local:=authn.Principal{}
	hash:=func(value string)[32]byte{return sha256.Sum256([]byte(value))}
	mint:=func(value string)error{return st.CreateExternalSession(ctx,p,"client",hash(value),now,expiry)}
	verify:=func(value string,want authn.Role){
		t.Helper()
		got,err:=st.VerifyExternalSession(ctx,p.Issuer,"client",hash(value),now)
		if want=="" {
			if !errors.Is(err,oidclogin.ErrExternalDenied){t.Fatalf("expected denial: %v",err)}
			return
		}
		if err!=nil||got.Role!=want{t.Fatalf("session: %+v %v",got,err)}
	}
	if err:=mint("first");err!=nil{t.Fatal(err)}
	verify("first",authn.RoleAdministrator)
	// A separate store/pool sees the same persisted session.
	other,err:=store.Open(ctx,os.Getenv(storetest.EnvDatabaseURL))
	if err!=nil{t.Fatal(err)}
	defer other.Close()
	if got,err:=other.VerifyExternalSession(ctx,p.Issuer,"client",hash("first"),now);err!=nil||got.Role!=p.Role{t.Fatalf("persistent verification: %v %v",got,err)}
	if _,err:=other.VerifyExternalSession(ctx,p.Issuer,"other-client",hash("first"),now);!errors.Is(err,oidclogin.ErrExternalDenied){t.Fatalf("wrong client: %v",err)}
	if _,err:=other.VerifyExternalSession(ctx,p.Issuer,"client",hash("first"),expiry);!errors.Is(err,oidclogin.ErrExternalDenied){t.Fatalf("expired session: %v",err)}
	users,err:=st.ListExternalUsers(ctx,p.Issuer,"client",now,100,0)
	if err!=nil||len(users)!=1||users[0].ActiveSessions!=1{t.Fatalf("users: %v %v",users,err)}
	uid:=users[0].ID
	if err:=st.SetExternalDisabled(ctx,p,uid,true);!errors.Is(err,oidclogin.ErrSelfDisable){t.Fatalf("self-disable: %v",err)}
	// Reauthentication with lower privileges removes previous-role sessions.
	p.Role=authn.RoleViewer
	if err:=mint("second");err!=nil{t.Fatal(err)}
	verify("first","")
	verify("second",authn.RoleViewer)
	if err:=st.SetExternalDisabled(ctx,p,uid,true);!errors.Is(err,oidclogin.ErrExternalDenied){t.Fatalf("viewer disable: %v",err)}
	if err:=st.SetExternalDisabled(ctx,local,uid,true);err!=nil{t.Fatal(err)}
	verify("second","")
	if err:=mint("blocked");!errors.Is(err,oidclogin.ErrExternalDenied){t.Fatalf("disabled sign-in: %v",err)}
	if err:=st.SetExternalDisabled(ctx,local,uid,false);err!=nil{t.Fatal(err)}
	verify("second","")
	if err:=mint("third");err!=nil{t.Fatal(err)}
	if err:=mint("fourth");err!=nil{t.Fatal(err)}
	sessions,err:=st.ListExternalSessions(ctx,p.Issuer,"client",now,100,0)
	if err!=nil||len(sessions)!=2{t.Fatalf("sessions: %v %v",sessions,err)}
	if err:=st.RevokeExternalSession(ctx,p,sessions[0].ID);!errors.Is(err,oidclogin.ErrExternalDenied){t.Fatalf("viewer revoke: %v",err)}
	if err:=st.RevokeExternalSession(ctx,local,sessions[0].ID);err!=nil{t.Fatal(err)}
	sessions,err=st.ListExternalSessions(ctx,p.Issuer,"client",now,100,0)
	if err!=nil||len(sessions)!=1{t.Fatalf("remaining sessions: %v %v",sessions,err)}
	if err:=st.EndExternalSession(ctx,hash("third"));err!=nil{t.Fatal(err)}
	if err:=st.EndExternalSession(ctx,hash("fourth"));err!=nil{t.Fatal(err)}
	verify("third","")
	verify("fourth","")
	audit,err:=st.ListExternalAudit(ctx,100,0)
	if err!=nil||len(audit)!=8{t.Fatalf("audit: %v %v",audit,err)}
}
