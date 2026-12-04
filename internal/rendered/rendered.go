// Package rendered is the canonical form of the rendered per-workload
// policy (WorkloadPolicy): rules sorted by id, peers and ports
// deduplicated and sorted, so two policies that permit the same traffic
// compare equal. The control plane's whole-estate render, the oracle of
// the incremental render, the dry run and the rendered-policy read use
// it, with the spelling of a resolved rule's id and its provenance
// (RuleID, Provenance), which segments keep (ADR-0024 decision 2). Nothing
// on the wire carries a WorkloadPolicy, and the agent does not link this
// package.
package rendered

import (
	"net/netip"
	"slices"
	"sort"
	"strings"

	"google.golang.org/protobuf/proto"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// Empty returns the policy of a workload that has none: version 0,
// visibility mode, no rules.
func Empty() *innerwallv1.WorkloadPolicy {
	return &innerwallv1.WorkloadPolicy{Version: 0, Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY}
}

// Canonical returns a copy of p in canonical form: rules sorted by id, each
// rule's peers deduplicated and sorted, each rule's ports deduplicated and
// sorted. Two policies that permit the same traffic have identical canonical
// forms, so Equal on canonical forms is exact, and a persisted policy and a
// freshly rendered one can be compared byte for byte.
func Canonical(p *innerwallv1.WorkloadPolicy) *innerwallv1.WorkloadPolicy {
	if p == nil {
		return Empty()
	}
	out := &innerwallv1.WorkloadPolicy{Version: p.GetVersion(), Mode: p.GetMode()}
	byID := make(map[string]*innerwallv1.ResolvedRule, len(p.GetInboundRules()))
	for _, r := range p.GetInboundRules() {
		// A later rule with the same id replaces an earlier one, matching
		// the semantics of upsert_rule on the wire.
		byID[r.GetRuleId()] = canonicalRule(r)
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		out.InboundRules = append(out.InboundRules, byID[id])
	}
	return out
}

func canonicalRule(r *innerwallv1.ResolvedRule) *innerwallv1.ResolvedRule {
	out := &innerwallv1.ResolvedRule{RuleId: r.GetRuleId(), Protocol: r.GetProtocol()}
	out.PeerCidrs = canonicalCIDRs(r.GetPeerCidrs())
	out.Ports = canonicalPorts(r.GetPorts())
	return out
}

// canonicalCIDRs normalizes each prefix to its masked textual form,
// deduplicates, and sorts. A prefix that does not parse is kept verbatim so
// that a malformed value is visible rather than silently dropped; admission
// validation upstream prevents malformed values from being rendered.
func canonicalCIDRs(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, NormalizeCIDR(s))
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// NormalizeCIDR returns the canonical textual form of a prefix: the masked
// network address with its prefix length. A bare address becomes a host
// route (/32 or /128). Input that does not parse is returned unchanged.
func NormalizeCIDR(s string) string {
	s = strings.TrimSpace(s)
	if pfx, err := netip.ParsePrefix(s); err == nil {
		return pfx.Masked().String()
	}
	if addr, err := netip.ParseAddr(s); err == nil {
		return HostRoute(addr)
	}
	return s
}

// HostRoute returns the /32 or /128 prefix covering exactly addr.
func HostRoute(addr netip.Addr) string {
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()).String()
}

func canonicalPorts(in []*innerwallv1.PortRange) []*innerwallv1.PortRange {
	if len(in) == 0 {
		return nil
	}
	out := make([]*innerwallv1.PortRange, 0, len(in))
	for _, p := range in {
		out = append(out, &innerwallv1.PortRange{Start: p.GetStart(), End: p.GetEnd()})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].GetStart() != out[j].GetStart() {
			return out[i].GetStart() < out[j].GetStart()
		}
		return out[i].GetEnd() < out[j].GetEnd()
	})
	return slices.CompactFunc(out, func(a, b *innerwallv1.PortRange) bool {
		return a.GetStart() == b.GetStart() && a.GetEnd() == b.GetEnd()
	})
}

// Equal reports whether a and b permit the same traffic in the same mode.
// Versions are not compared: equality is about content, and the version is
// a consequence of content changing.
func Equal(a, b *innerwallv1.WorkloadPolicy) bool {
	ca, cb := Canonical(a), Canonical(b)
	ca.Version, cb.Version = 0, 0
	return proto.Equal(ca, cb)
}
