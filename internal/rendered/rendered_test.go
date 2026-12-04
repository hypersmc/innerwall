package rendered_test

import (
	"testing"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/rendered"
)

const (
	enf = innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED
	tcp = innerwallv1.Protocol_PROTOCOL_TCP
	udp = innerwallv1.Protocol_PROTOCOL_UDP
)

// TestCanonicalIsOrderAndDuplicateFree: two policies that permit the same
// traffic, written in another order, with duplicate and unmasked peers
// and duplicate ports, have one canonical form, and Equal ignores the
// version.
func TestCanonicalIsOrderAndDuplicateFree(t *testing.T) {
	a := &innerwallv1.WorkloadPolicy{Version: 3, Mode: enf, InboundRules: []*innerwallv1.ResolvedRule{
		{RuleId: "b/udp", Protocol: udp, PeerCidrs: []string{"10.0.0.0/24"}, Ports: []*innerwallv1.PortRange{{Start: 53, End: 53}}},
		{RuleId: "a/tcp", Protocol: tcp, PeerCidrs: []string{"10.0.0.2/32", "10.0.0.1", "10.0.0.2/32"}, Ports: []*innerwallv1.PortRange{{Start: 443, End: 443}, {Start: 80, End: 80}, {Start: 443, End: 443}}},
	}}
	b := &innerwallv1.WorkloadPolicy{Version: 9, Mode: enf, InboundRules: []*innerwallv1.ResolvedRule{
		{RuleId: "a/tcp", Protocol: tcp, PeerCidrs: []string{"10.0.0.1/32", "10.0.0.2/32"}, Ports: []*innerwallv1.PortRange{{Start: 80, End: 80}, {Start: 443, End: 443}}},
		{RuleId: "b/udp", Protocol: udp, PeerCidrs: []string{"10.0.0.7/24"}, Ports: []*innerwallv1.PortRange{{Start: 53, End: 53}}},
	}}
	if !rendered.Equal(a, b) {
		t.Fatalf("canonical forms differ:\n%v\n%v", rendered.Canonical(a), rendered.Canonical(b))
	}
	c := rendered.Canonical(a)
	if c.GetInboundRules()[0].GetRuleId() != "a/tcp" || len(c.GetInboundRules()[0].GetPeerCidrs()) != 2 || len(c.GetInboundRules()[0].GetPorts()) != 2 || c.GetVersion() != 3 {
		t.Fatalf("canonical = %v", c)
	}
	b.Mode = innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION
	if rendered.Equal(a, b) {
		t.Fatal("a change of mode compared equal")
	}
}

func TestRuleIDProvenance(t *testing.T) {
	id := rendered.RuleID("0192f3a0-0000-7000-8000-000000000001", udp)
	if id != "0192f3a0-0000-7000-8000-000000000001/udp" {
		t.Fatalf("id = %q", id)
	}
	authored, p, err := rendered.Provenance(id)
	if err != nil || authored != "0192f3a0-0000-7000-8000-000000000001" || p != udp {
		t.Fatalf("provenance = %q %v %v", authored, p, err)
	}
	for _, bad := range []string{"", "x", "x/", "/tcp", "x/gopher"} {
		if _, _, err := rendered.Provenance(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestNormalizeCIDR(t *testing.T) {
	cases := []struct{ in, want string }{
		{"10.0.4.17/24", "10.0.4.0/24"},
		{"10.0.4.17", "10.0.4.17/32"},
		{" fd00::1 ", "fd00::1/128"}, // surrounding whitespace is trimmed
		{"::ffff:10.0.0.1", "10.0.0.1/32"},
		{"garbage", "garbage"},
	}
	for _, tc := range cases {
		if got := rendered.NormalizeCIDR(tc.in); got != tc.want {
			t.Errorf("NormalizeCIDR(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
