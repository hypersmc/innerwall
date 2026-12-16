package compiler_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/nolateral/nolateral/internal/compiler"
	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
	"github.com/nolateral/nolateral/internal/policy"
	"github.com/nolateral/nolateral/internal/registry"
)

func TestTemplatePreviewAddsOnlyAssignedRules(t *testing.T) {
	a := wl(t, map[string]string{"role":"a"})
	b := wl(t, map[string]string{"role":"b"})
	rs := policy.Ruleset{ID:uuid.New(), Enabled:true, Scope:policy.Selector{"role":{"b"}}, Rules:[]policy.Rule{
		{ID:uuid.New(), Enabled:true, Direction:nolateralv1.Direction_DIRECTION_INBOUND, Peers:[]policy.Peer{{Kind:policy.PeerCIDR, CIDR:"10.0.0.0/24"}}, Entries:[]policy.ServiceEntry{{Protocol:tcp}}},
	}}
	in := &compiler.Inputs{Workloads:[]registry.Workload{a,b}, Rulesets:[]policy.Ruleset{rs}}
	prev := compiler.Derive(in)
	draft := policy.Template{ID:uuid.New(), Version:1, RulesetIDs:[]uuid.UUID{rs.ID}, WorkloadIDs:[]uuid.UUID{a.ID.UUID()}}
	second := draft
	second.ID = uuid.New()
	p := compiler.PreviewTemplates(in,prev,[]policy.Template{draft,second})
	if len(p.Diffs)!=1 || p.Diffs[0].ID!=a.ID || len(p.Diffs[0].Added)!=1 {
		t.Fatalf("unexpected preview: %+v",p.Diffs)
	}
	if len(p.Assigned[a.ID]) != 2 || len(p.Assigned[b.ID]) != 0 { t.Fatal("draft provenance missing or assigned to unrelated workload") }
	if len(p.Future[b.ID].GetInboundRules())!=1 || len(compiler.JoinAll(prev)[a.ID].GetInboundRules())!=0 {
		t.Fatal("baseline changed")
	}
	again := compiler.PreviewTemplates(in,prev,[]policy.Template{second,draft})
	if again.StateVersion!=p.StateVersion { t.Fatal("unstable fingerprint") }
	prev.GenerationHigh++
	if compiler.PreviewTemplates(in,prev,[]policy.Template{draft,second}).StateVersion==p.StateVersion { t.Fatal("desired generation not tracked") }
	prev.GenerationHigh--
	draft.Version++
	if compiler.PreviewTemplates(in,prev,[]policy.Template{draft,second}).StateVersion==p.StateVersion { t.Fatal("draft revision not tracked") }
}
