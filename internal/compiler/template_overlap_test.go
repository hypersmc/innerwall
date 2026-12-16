package compiler

import (
	"testing"

	"github.com/google/uuid"
	"github.com/nolateral/nolateral/internal/identity"

	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

func TestTemplateRulesOverlap(t *testing.T) {
	tcp := nolateralv1.Protocol_PROTOCOL_TCP
	udp := nolateralv1.Protocol_PROTOCOL_UDP
	rule := func(proto nolateralv1.Protocol, cidr string, start, end uint32) *nolateralv1.ResolvedRule {
		r := &nolateralv1.ResolvedRule{Protocol:proto}
		if cidr != "" { r.PeerCidrs = []string{cidr} }
		if start != 0 { r.Ports = []*nolateralv1.PortRange{{Start:start,End:end}} }
		return r
	}
	base := rule(tcp,"10.0.0.0/24",80,90)
	for _, tc := range []struct {
		name string
		other *nolateralv1.ResolvedRule
		want bool
	}{
		{"nested prefix and intersecting range",rule(tcp,"10.0.0.128/25",90,100),true},
		{"all ports",rule(tcp,"10.0.0.1/32",0,0),true},
		{"disjoint port",rule(tcp,"10.0.0.0/24",91,100),false},
		{"disjoint prefix",rule(tcp,"10.0.1.0/24",80,90),false},
		{"different protocol",rule(udp,"10.0.0.0/24",80,90),false},
		{"different family",rule(tcp,"::/0",80,90),false},
		{"empty peer list",rule(tcp,"",80,90),false},
	} {
		t.Run(tc.name,func(t *testing.T){
			if got:=templateRulesOverlap(base,tc.other);got!=tc.want {t.Fatalf("overlap = %v, want %v",got,tc.want)}
			if got:=templateRulesOverlap(tc.other,base);got!=tc.want {t.Fatalf("reverse overlap = %v, want %v",got,tc.want)}
		})
	}
}

func TestTemplateOverlapReportOnlyChangedPairs(t *testing.T) {
	id := identity.FromUUID(uuid.New())
	makeRule := func(id string) *nolateralv1.ResolvedRule {
		return &nolateralv1.ResolvedRule{RuleId:id,Protocol:nolateralv1.Protocol_PROTOCOL_TCP,PeerCidrs:[]string{"10.0.0.0/24"}}
	}
	a,b,c := makeRule("a"),makeRule("b"),makeRule("c")
	p := &TemplatePreview{
		Future:map[identity.WorkloadID]*nolateralv1.WorkloadPolicy{id:{InboundRules:[]*nolateralv1.ResolvedRule{a,b,c}}},
		Diffs:[]WorkloadDiff{{ID:id,Added:[]*nolateralv1.ResolvedRule{a,b}}},
	}
	p.addOverlaps()
	if len(p.Overlaps)!=3 { t.Fatalf("duplicate or missing pairs: %+v",p.Overlaps) }
	p.Diffs[0].Added = []*nolateralv1.ResolvedRule{a}
	p.addOverlaps()
	if len(p.Overlaps)!=2 { t.Fatalf("unrelated existing overlap reported: %+v",p.Overlaps) }
}
