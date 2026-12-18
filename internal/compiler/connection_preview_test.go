package compiler_test

import (
	"net/netip"
	"testing"

	"github.com/google/uuid"

	"github.com/nolateral/nolateral/internal/compiler"
	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
	"github.com/nolateral/nolateral/internal/policy"
	"github.com/nolateral/nolateral/internal/registry"
)

func TestConnectionPreviewEvaluatesActualRemoteAndDefaults(t *testing.T) {
	a := wl(t, map[string]string{"role":"a"})
	b := wl(t, map[string]string{"role":"b"})
	group := policy.AddressGroup{ID:uuid.New(), CIDRs:[]string{"192.0.2.0/24"}}
	rs := policy.Ruleset{ID:uuid.New(), Enabled:true, Scope:policy.Selector{"role":{"b"}}, Rules:[]policy.Rule{
		{ID:uuid.New(), Enabled:true, Direction:nolateralv1.Direction_DIRECTION_INBOUND, Peers:[]policy.Peer{{Kind:policy.PeerAddressGroup, AddressGroupID:group.ID}}, Entries:[]policy.ServiceEntry{{Protocol:tcp, Ports:[]policy.PortRange{{Start:440,End:445}}}}},
	}}
	in := &compiler.Inputs{Workloads:[]registry.Workload{a,b}, Rulesets:[]policy.Ruleset{rs}, AddressGroups:[]policy.AddressGroup{group}}
	prev := compiler.Derive(in)
	makeRule := func(direction, action, cidr string) policy.DraftFlowRule {
		return policy.DraftFlowRule{ID:uuid.New(), WorkloadID:a.ID.UUID(), Direction:direction, Action:action, RemoteCIDR:cidr, Protocol:"tcp",Port:443}
	}
	tpl := policy.Template{ID:uuid.New(), Version:1, RulesetIDs:[]uuid.UUID{rs.ID}, WorkloadIDs:[]uuid.UUID{a.ID.UUID()}, DraftRules:[]policy.DraftFlowRule{
		makeRule("inbound","block","192.0.2.8/32"),
		makeRule("outbound","allow","198.51.100.0/24"),
		makeRule("outbound","block","198.51.100.20/32"),
	}}
	p := compiler.PreviewTemplates(in,prev,[]policy.Template{tpl})
	s := compiler.NewConnectionPreview(p,a.ID,"block","block")
	for _, tc := range []struct{ direction, address string; port int; current,future,reason string }{
		{"inbound","192.0.2.4",443,"block","allow","inherited allow rule"},
		{"inbound","192.0.2.8",443,"block","block","explicit block proposal"},
		{"inbound","192.0.2.4",446,"block","block","inbound scenario default"},
		{"inbound","203.0.113.4",443,"block","block","inbound scenario default"},
		{"outbound","198.51.100.10",443,"unknown","allow","explicit allow proposal"},
		{"outbound","198.51.100.20",443,"unknown","conflict","opposing explicit proposals"},
		{"outbound","203.0.113.10",443,"unknown","block","outbound scenario default"},
	} {
		got := s.Evaluate(tc.direction,netip.MustParseAddr(tc.address),"tcp",tc.port)
		if got.Current != tc.current || got.Future != tc.future || got.Reason != tc.reason {
			t.Fatalf("%+v: got %+v",tc,got)
		}
	}
	if got:=compiler.NewConnectionPreview(p,a.ID,"block","allow").Evaluate("outbound",netip.MustParseAddr("203.0.113.10"),"tcp",443); got.Future!="allow" { t.Fatalf("alternate default: %+v",got) }
	if got:=compiler.NewConnectionPreview(p,b.ID,"block","block").Evaluate("inbound",netip.MustParseAddr("192.0.2.8"),"tcp",443); got.Current!="allow" || got.Future!="allow" { t.Fatalf("unrelated workload: %+v",got) }
	if len(compiler.JoinAll(prev)[a.ID].GetInboundRules()) != 0 { t.Fatal("preview mutated desired policy") }
}
