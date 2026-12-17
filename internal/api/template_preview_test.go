package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nolateral/nolateral/internal/authn"
	"github.com/nolateral/nolateral/internal/compiler"
)

type previewTestStore struct {
	TemplateStore
	calls int
}
func (s *previewTestStore) PreviewTemplates(context.Context) (*compiler.TemplatePreview,error) {
	s.calls++
	return &compiler.TemplatePreview{StateVersion:"current"},nil
}

func TestTemplatePreviewRoute(t *testing.T) {
	store := &previewTestStore{}
	h := New(Deps{Templates:store,Authenticator:roleTestAuthenticator{p:&authn.Principal{
		Issuer:"https://issuer.example",Subject:"viewer",Role:authn.RoleViewer,
	}}}).Handler()
	for _,tc := range []struct{
		query string
		stale bool
	}{
		{"",false},
		{"?state_version=current",false},
		{"?state_version=old",true},
	}{
		r:=httptest.NewRequest(http.MethodGet,APIPrefix+"/policy-templates/preview"+tc.query,nil)
		r.AddCookie(&http.Cookie{Name:SessionCookie,Value:"test-session"})
		w:=httptest.NewRecorder()
		h.ServeHTTP(w,r)
		if w.Code!=http.StatusOK {t.Fatalf("viewer GET %s: %d %s",tc.query,w.Code,w.Body.String())}
		var got templatePreviewJSON
		if err:=json.Unmarshal(w.Body.Bytes(),&got);err!=nil {t.Fatal(err)}
		if got.Diff.StateVersion!="current" || got.Diff.Stale!=tc.stale || got.Future==nil || got.Overlaps==nil || got.Warnings==nil || got.Diff.Workloads==nil {t.Fatalf("unexpected preview: %+v",got)}
	}
	if store.calls!=3 {t.Fatalf("preview calls = %d",store.calls)}
	r:=httptest.NewRequest(http.MethodGet,APIPrefix+"/policy-templates/preview",nil)
	w:=httptest.NewRecorder()
	h.ServeHTTP(w,r)
	if w.Code!=http.StatusUnauthorized || store.calls!=3 {t.Fatalf("unauthenticated preview: %d",w.Code)}
}
