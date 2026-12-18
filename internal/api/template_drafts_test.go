package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/nolateral/nolateral/internal/authn"
	"github.com/nolateral/nolateral/internal/policy"
)

type proposalTestStore struct {
	TemplateStore
	created *policy.Template
}

func (s *proposalTestStore) CreateTemplate(_ context.Context, draft *policy.Template) error {
	rules, err := policy.NormalizeDraftRules(draft.DraftRules)
	if err != nil {
		return err
	}
	draft.DraftRules = rules
	if err := policy.ValidateTemplate(draft); err != nil {
		return err
	}
	draft.Version = 1
	s.created = draft
	return nil
}

func TestCreateTemplateWithFlowProposal(t *testing.T) {
	store := &proposalTestStore{}
	h := New(Deps{Templates: store, Authenticator: roleTestAuthenticator{p: &authn.Principal{
		Issuer: "https://issuer.example", Subject: "operator", Role: authn.RolePolicyOperator,
	}}}).Handler()
	id := uuid.New()
	body := `{"name":"Flow review","draft_rules":[{"workload_id":"` + id.String() + `","direction":"outbound","action":"block","remote_cidr":"192.0.2.9/32","protocol":"udp","port":443}]}`
	r := httptest.NewRequest(http.MethodPost, APIPrefix+"/policy-templates", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(&http.Cookie{Name: SessionCookie, Value: "test-session"})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusCreated || store.created == nil {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var got templateOutput
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.DraftRules) != 1 || got.DraftRules[0].ID == uuid.Nil || got.DraftRules[0].WorkloadID != id || got.DraftRules[0].Action != "block" || got.DraftRules[0].Direction != "outbound" || got.DraftRules[0].Port != 443 || len(got.RulesetIDs) != 0 || len(got.WorkloadIDs) != 0 {
		t.Fatalf("unexpected proposal: %+v", got)
	}
}
