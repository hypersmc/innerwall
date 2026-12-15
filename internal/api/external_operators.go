package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/innerwall-dev/innerwall/internal/authn"
	"github.com/innerwall-dev/innerwall/internal/oidclogin"
)

const externalPageSize = 100

func externalOffset(w http.ResponseWriter,r *http.Request)(int,bool){
	raw:=r.URL.Query().Get("offset")
	if raw=="" {return 0,true}
	n,err:=strconv.Atoi(raw)
	if err!=nil || n<0 || n>1000000 {
		writeProblem(w,Problem{Type:ProblemInvalidParameter,Title:"Invalid offset",Status:http.StatusBadRequest})
		return 0,false
	}
	return n,true
}

type externalPage[T any] struct {
	Items []T `json:"items"`
	HasMore bool `json:"has_more"`
}

func externalPageOf[T any](items []T) externalPage[T] {
	more:=len(items)>externalPageSize
	if more {items=items[:externalPageSize]}
	if items==nil {items=[]T{}}
	return externalPage[T]{Items:items,HasMore:more}
}

func (s *Server) externalError(w http.ResponseWriter,err error) {
	switch {
	case errors.Is(err,oidclogin.ErrExternalNotFound):
		writeProblem(w,problemNotFound)
	case errors.Is(err,oidclogin.ErrSelfDisable),errors.Is(err,oidclogin.ErrExternalDenied):
		writeProblem(w,Problem{Type:ProblemForbidden,Title:"Access denied",Status:http.StatusForbidden,Detail:err.Error()})
	default:
		s.log.Error("external operator directory request failed")
		writeProblem(w,problemInternal)
	}
}

func (s *Server) externalReady(w http.ResponseWriter) bool {
	if s.externalDirectory==nil {
		writeProblem(w,problemInternal)
		return false
	}
	return true
}

func (s *Server) externalUsers(w http.ResponseWriter,r *http.Request) {
	if !s.externalReady(w){return}
	offset,ok:=externalOffset(w,r);if !ok{return}
	issuer,client:=s.oidc.Issuer,s.oidc.ClientID
	if !s.oidcLogin.Enabled(){issuer,client="",""}
	items,err:=s.externalDirectory.ListExternalUsers(r.Context(),issuer,client,s.now(),externalPageSize+1,offset)
	if err!=nil{s.externalError(w,err);return}
	writeJSON(w,externalPageOf(items))
}

func (s *Server) externalSessions(w http.ResponseWriter,r *http.Request) {
	if !s.externalReady(w){return}
	offset,ok:=externalOffset(w,r);if !ok{return}
	if !s.oidcLogin.Enabled() {
		writeJSON(w,externalPageOf([]oidclogin.SessionInfo{}))
		return
	}
	items,err:=s.externalDirectory.ListExternalSessions(r.Context(),s.oidc.Issuer,s.oidc.ClientID,s.now(),externalPageSize+1,offset)
	if err!=nil{s.externalError(w,err);return}
	writeJSON(w,externalPageOf(items))
}

func (s *Server) externalAudit(w http.ResponseWriter,r *http.Request) {
	if !s.externalReady(w){return}
	offset,ok:=externalOffset(w,r);if !ok{return}
	items,err:=s.externalDirectory.ListExternalAudit(r.Context(),externalPageSize+1,offset)
	if err!=nil{s.externalError(w,err);return}
	writeJSON(w,externalPageOf(items))
}

func (s *Server) externalUserStatus(w http.ResponseWriter,r *http.Request) {
	if !s.externalReady(w){return}
	id,ok:=pathUUID(w,r,"id");if !ok{return}
	var req struct { Disabled *bool `json:"disabled"` }
	if !decodeJSON(w,r,&req){return}
	if req.Disabled==nil {
		writeProblem(w,Problem{Type:ProblemInvalidRequest,Title:"Disabled must be a boolean",Status:http.StatusBadRequest})
		return
	}
	actor,_:=authn.FromContext(r.Context())
	if err:=s.externalDirectory.SetExternalDisabled(r.Context(),*actor,id,*req.Disabled);err!=nil{
		s.externalError(w,err);return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) externalSessionRevoke(w http.ResponseWriter,r *http.Request) {
	if !s.externalReady(w){return}
	id,ok:=pathUUID(w,r,"id");if !ok{return}
	actor,_:=authn.FromContext(r.Context())
	if err:=s.externalDirectory.RevokeExternalSession(r.Context(),*actor,id);err!=nil{
		s.externalError(w,err);return
	}
	w.WriteHeader(http.StatusNoContent)
}
