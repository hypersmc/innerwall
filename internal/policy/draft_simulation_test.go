package policy

import (
	"net/netip"
	"testing"

	"github.com/google/uuid"
)

func TestDraftSimulation(t *testing.T) {
	workload, other := uuid.New(), uuid.New()
	rule := func(w uuid.UUID, direction, action, cidr, protocol string, port int) DraftFlowRule {
		return DraftFlowRule{ID: uuid.New(), WorkloadID: w, Direction: direction, Action: action, RemoteCIDR: cidr, Protocol: protocol, Port: port}
	}
	templates := []Template{
		{ID: uuid.New(), Name: "Baseline", Version: 1, DraftRules: []DraftFlowRule{
			rule(workload, "inbound", "allow", "192.0.2.1/32", "tcp", 443),
			rule(workload, "outbound", "block", "192.0.2.1/32", "udp", 443),
			rule(workload, "outbound", "allow", "2001:db8::1/128", "tcp", 443),
			rule(workload, "inbound", "allow", "192.0.2.2/32", "icmp", 0),
			rule(other, "inbound", "block", "192.0.2.1/32", "tcp", 443),
		}},
		{ID: uuid.New(), Name: "Additional", Version: 2, DraftRules: []DraftFlowRule{
			rule(workload, "outbound", "allow", "192.0.2.1/32", "udp", 443),
			rule(workload, "inbound", "allow", "192.0.2.1/32", "tcp", 443),
			rule(workload, "outbound", "block", "192.0.2.1/32", "udp", 443),
			rule(workload, "outbound", "block", "192.0.2.2/32", "udp", 53),
		}},
	}
	s := NewDraftSimulation(templates, workload)
	for _, tc := range []struct {
		name, direction, src, dst, protocol string
		port int
		want string
	}{
		{"allow duplicates", "inbound", "192.0.2.1", "198.51.100.1", "tcp", 443, "allow"},
		{"wrong source", "inbound", "198.51.100.1", "192.0.2.1", "tcp", 443, "no_proposal"},
		{"wrong protocol", "inbound", "192.0.2.1", "198.51.100.1", "udp", 443, "no_proposal"},
		{"wrong port", "inbound", "192.0.2.1", "198.51.100.1", "tcp", 80, "no_proposal"},
		{"opposing proposals", "outbound", "198.51.100.1", "192.0.2.1", "udp", 443, "conflict"},
		{"wrong direction", "inbound", "192.0.2.1", "198.51.100.1", "udp", 443, "no_proposal"},
		{"block", "outbound", "198.51.100.1", "192.0.2.2", "udp", 53, "block"},
		{"ipv6", "outbound", "2001:db8::2", "2001:0db8:0:0:0:0:0:1", "tcp", 443, "allow"},
		{"icmp", "inbound", "192.0.2.2", "198.51.100.1", "icmp", 0, "allow"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := s.Evaluate(tc.direction, netip.MustParseAddr(tc.src), netip.MustParseAddr(tc.dst), tc.protocol, tc.port)
			if got != tc.want {
				t.Fatalf("outcome = %q, want %q", got, tc.want)
			}
		})
	}
	groups := s.Groups("outbound")
	if len(groups) != 3 {
		t.Fatalf("outbound groups = %d, want 3", len(groups))
	}
	for _, g := range groups {
		if g.RemoteCIDR == "192.0.2.1/32" && (g.Outcome != "conflict" || len(g.Matches) != 3) {
			t.Fatalf("conflict group lost provenance: %+v", g)
		}
	}
	if got := NewDraftSimulation(nil, workload).Evaluate("inbound", netip.MustParseAddr("192.0.2.1"), netip.Addr{}, "tcp", 443); got != "no_proposal" {
		t.Fatalf("empty proposal outcome = %q", got)
	}
}
