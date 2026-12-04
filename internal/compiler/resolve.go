package compiler

import (
	"net/netip"
	"slices"
	"sort"

	"github.com/google/uuid"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/policy"
	"github.com/innerwall-dev/innerwall/internal/registry"
	"github.com/innerwall-dev/innerwall/internal/rendered"
)

// resolution is the leaf work shared by the full derivation and the
// incremental render: an authored ruleset's resolved rules with their set
// references, a set's members, a workload's basis. It lives for one call
// and remembers nothing beyond it.
type resolution struct {
	in       *Inputs
	active   []*registry.Workload // not retired, in input order
	byID     map[identity.WorkloadID]*registry.Workload
	labels   map[identity.WorkloadID]map[string]string
	services map[uuid.UUID]*policy.Service
	groups   map[uuid.UUID]*policy.AddressGroup
	rulesets map[string]*policy.Ruleset // by id text, as the index names them
	// rules memoizes each ruleset's resolved rules; identities records
	// every set identity a resolved rule referenced, by id.
	rules      map[uuid.UUID][]SegmentRule
	identities map[string]SetIdentity
}

func newResolution(in *Inputs) *resolution {
	r := &resolution{
		in:         in,
		byID:       make(map[identity.WorkloadID]*registry.Workload, len(in.Workloads)),
		labels:     make(map[identity.WorkloadID]map[string]string, len(in.Workloads)),
		services:   make(map[uuid.UUID]*policy.Service, len(in.Services)),
		groups:     make(map[uuid.UUID]*policy.AddressGroup, len(in.AddressGroups)),
		rulesets:   make(map[string]*policy.Ruleset, len(in.Rulesets)),
		rules:      map[uuid.UUID][]SegmentRule{},
		identities: map[string]SetIdentity{},
	}
	for i := range in.Workloads {
		w := &in.Workloads[i]
		if w.Retired() {
			continue
		}
		r.active = append(r.active, w)
		r.byID[w.ID] = w
		r.labels[w.ID] = w.LabelMap()
	}
	for i := range in.Services {
		r.services[in.Services[i].ID] = &in.Services[i]
	}
	for i := range in.AddressGroups {
		r.groups[in.AddressGroups[i].ID] = &in.AddressGroups[i]
	}
	for i := range in.Rulesets {
		r.rulesets[in.Rulesets[i].ID.String()] = &in.Rulesets[i]
	}
	return r
}

// rulesetRules is the resolved rules of one ruleset's enabled inbound
// rules, one per protocol, as the oracle renders them but with set
// references in place of addresses.
func (r *resolution) rulesetRules(rs *policy.Ruleset) []SegmentRule {
	if out, ok := r.rules[rs.ID]; ok {
		return out
	}
	var out []SegmentRule
	for j := range rs.Rules {
		rule := &rs.Rules[j]
		// Inbound only (ADR-0010), as the oracle refuses anything else.
		if !rule.Enabled || rule.Direction != innerwallv1.Direction_DIRECTION_INBOUND {
			continue
		}
		sets := r.ruleSets(rule)
		entries := expandServices(rule, r.services)
		for _, proto := range []innerwallv1.Protocol{innerwallv1.Protocol_PROTOCOL_TCP, innerwallv1.Protocol_PROTOCOL_UDP, innerwallv1.Protocol_PROTOCOL_ICMP} {
			ports, ok := entries[proto]
			if !ok {
				continue
			}
			out = append(out, SegmentRule{ID: rendered.RuleID(rule.ID.String(), proto), Protocol: proto, Ports: canonicalPorts(ports), Sets: sets})
		}
	}
	r.rules[rs.ID] = out
	return out
}

// ruleSets is the sets that hold a rule's peers: one per workload
// selector, one per address group, and one for all its literal prefixes.
func (r *resolution) ruleSets(rule *policy.Rule) []string {
	var ids, prefixes []string
	for i := range rule.Peers {
		peer := &rule.Peers[i]
		switch peer.Kind {
		case policy.PeerWorkloads:
			ids = append(ids, r.register(SelectorSet(peer.Workloads)))
		case policy.PeerAddressGroup:
			ids = append(ids, r.register(GroupSet(peer.AddressGroupID)))
		case policy.PeerCIDR:
			prefixes = append(prefixes, rendered.NormalizeCIDR(peer.CIDR))
		case policy.PeerUnspecified:
		}
	}
	if len(prefixes) > 0 {
		sort.Strings(prefixes)
		ids = append(ids, r.register(SetIdentity{Kind: SetPrefixes, Prefixes: slices.Compact(prefixes), ObserverDomain: ObserverEstate, Element: ElementPrefix, Reach: ReachExact}))
	}
	if len(ids) == 0 {
		return nil
	}
	sort.Strings(ids)
	return slices.Compact(ids)
}

func (r *resolution) register(s SetIdentity) string {
	id := s.ID()
	if _, ok := r.identities[id]; !ok {
		r.identities[id] = s
	}
	return id
}

// SelectorSet is the identity of the set of workloads s matches.
func SelectorSet(s policy.Selector) SetIdentity {
	sel := CanonicalSelector(s)
	if sel == nil {
		sel = policy.Selector{}
	}
	return SetIdentity{Kind: SetSelector, Selector: sel, ObserverDomain: ObserverEstate, Element: ElementAddress, Reach: ReachExact}
}

// GroupSet is the identity of the set of an address group's CIDRs.
func GroupSet(id uuid.UUID) SetIdentity {
	return SetIdentity{Kind: SetAddressGroup, AddressGroupID: id, ObserverDomain: ObserverEstate, Element: ElementPrefix, Reach: ReachExact}
}

// members resolves a set against the inputs: a selector set to the
// current addresses of the active workloads it matches, a group to its
// CIDRs, literal prefixes to themselves.
func (r *resolution) members(s *SetIdentity) []string {
	var out []string
	switch s.Kind {
	case SetSelector:
		for _, w := range r.active {
			if !s.Selector.Matches(r.labels[w.ID]) {
				continue
			}
			for _, a := range w.Addresses {
				out = append(out, a.Unmap().String())
			}
		}
	case SetAddressGroup:
		if g, ok := r.groups[s.AddressGroupID]; ok {
			for _, c := range g.CIDRs {
				out = append(out, rendered.NormalizeCIDR(c))
			}
		}
	case SetPrefixes:
		out = append(out, s.Prefixes...)
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return slices.Compact(out)
}

func canonicalPorts(in []policy.PortRange) []PortRange {
	if len(in) == 0 {
		return nil
	}
	out := make([]PortRange, 0, len(in))
	for _, p := range in {
		out = append(out, PortRange{Start: p.Start, End: p.End})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Start != out[j].Start {
			return out[i].Start < out[j].Start
		}
		return out[i].End < out[j].End
	})
	return slices.Compact(out)
}

func normalMode(m innerwallv1.EnforcementMode) innerwallv1.EnforcementMode {
	if m == innerwallv1.EnforcementMode_ENFORCEMENT_MODE_UNSPECIFIED {
		return innerwallv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY
	}
	return m
}

func basisOf(w *registry.Workload, labels map[string]string) *WorkloadBasis {
	b := &WorkloadBasis{Labels: labels, Mode: normalMode(w.Mode)}
	for _, a := range w.Addresses {
		b.Addresses = append(b.Addresses, a.Unmap().String())
	}
	sort.Strings(b.Addresses)
	b.Addresses = slices.Compact(b.Addresses)
	return b
}

func labelsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// The digests of authored objects cover everything in them that bears on
// a render, and nothing else.

func serviceDigest(s *policy.Service) string { return digest(s.Entries) }

func groupDigest(g *policy.AddressGroup) string { return digest(g.CIDRs) }

type ruleDigest struct {
	ID         uuid.UUID
	Direction  innerwallv1.Direction
	Enabled    bool
	Peers      []policy.Peer
	ServiceIDs []uuid.UUID
	Entries    []policy.ServiceEntry
}

func rulesetDigest(rs *policy.Ruleset) string {
	rules := make([]ruleDigest, 0, len(rs.Rules))
	for i := range rs.Rules {
		r := &rs.Rules[i]
		rules = append(rules, ruleDigest{ID: r.ID, Direction: r.Direction, Enabled: r.Enabled, Peers: r.Peers, ServiceIDs: r.ServiceIDs, Entries: r.Entries})
	}
	return digest(struct {
		Enabled bool
		Scope   policy.Selector
		Rules   []ruleDigest
	}{rs.Enabled, rs.Scope, rules})
}

func rulesetBasis(rs *policy.Ruleset) *AuthoredBasis {
	b := &AuthoredBasis{Digest: rulesetDigest(rs)}
	if rs.Enabled {
		b.Scope = CanonicalSelector(rs.Scope)
		if b.Scope == nil {
			b.Scope = policy.Selector{}
		}
	}
	return b
}

// barrierOf is the barrier of a segment list: each referenced set at its
// current generation.
func barrierOf(e *Effective, segments []string) map[string]uint64 {
	out := map[string]uint64{}
	for _, sid := range segments {
		seg := e.Segments[sid]
		if seg == nil {
			continue
		}
		for _, rule := range seg.Rules {
			for _, set := range rule.Sets {
				if s, ok := e.Sets[set]; ok {
					out[set] = s.Generation
				}
			}
		}
	}
	return out
}

// joiner turns desired state into the WorkloadPolicy the dry run and the
// rendered-policy read describe, resolving each set reference to its
// members. Workloads that hold
// the same segment share its joined rules within one call.
type joiner struct {
	e    *Effective
	memo map[string][]*innerwallv1.ResolvedRule
}

func newJoiner(e *Effective) *joiner {
	return &joiner{e: e, memo: map[string][]*innerwallv1.ResolvedRule{}}
}

// policy is the WorkloadPolicy of one desired state, at version zero and
// not yet in canonical form. Its rules are shared with every workload
// holding the same segment: callers read it, and Canonical and Plan copy
// before they return anything.
func (j *joiner) policy(d *Desired) *innerwallv1.WorkloadPolicy {
	p := &innerwallv1.WorkloadPolicy{Mode: d.Mode}
	for _, sid := range d.Segments {
		p.InboundRules = append(p.InboundRules, j.rules(sid)...)
	}
	return p
}

func (j *joiner) rules(segment string) []*innerwallv1.ResolvedRule {
	if out, ok := j.memo[segment]; ok {
		return out
	}
	var out []*innerwallv1.ResolvedRule
	if seg := j.e.Segments[segment]; seg != nil {
		for _, rule := range seg.Rules {
			rr := &innerwallv1.ResolvedRule{RuleId: rule.ID, Protocol: rule.Protocol}
			for _, p := range rule.Ports {
				rr.Ports = append(rr.Ports, &innerwallv1.PortRange{Start: p.Start, End: p.End})
			}
			for _, sid := range rule.Sets {
				s := j.e.Sets[sid]
				if s == nil {
					continue
				}
				for _, m := range s.Members {
					rr.PeerCidrs = append(rr.PeerCidrs, memberPrefix(s.Identity.Element, m))
				}
			}
			out = append(out, rr)
		}
	}
	j.memo[segment] = out
	return out
}

// memberPrefix writes a member as the prefix a WorkloadPolicy carries: an
// address as its host route.
func memberPrefix(el ElementType, m string) string {
	if el == ElementAddress {
		if a, err := netip.ParseAddr(m); err == nil {
			return rendered.HostRoute(a)
		}
	}
	return m
}

// Join returns the WorkloadPolicy, at version zero, that one target's
// desired state stands for: its segments' rules with each set reference
// resolved to the set's members.
func Join(e *Effective, d *Desired) *innerwallv1.WorkloadPolicy {
	return rendered.Canonical(newJoiner(e).policy(d))
}

// Target is one target's desired state with every segment it names and
// every set those segments reference: what a stream is sent at open, and
// what the rendered-policy read resolves.
type Target struct {
	Desired  *Desired
	Segments map[string]*Segment
	Sets     map[string]*PeerSet
}

// SetsOf returns the ids of the sets the segments reference, sorted and
// deduplicated.
func SetsOf(segments map[string]*Segment) []string {
	seen := map[string]struct{}{}
	for _, seg := range segments {
		for _, rule := range seg.Rules {
			for _, sid := range rule.Sets {
				seen[sid] = struct{}{}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for sid := range seen {
		out = append(out, sid)
	}
	sort.Strings(out)
	return out
}

// JoinAll returns the WorkloadPolicy of every target in e, each at a
// version equal to its desired revision.
func JoinAll(e *Effective) map[identity.WorkloadID]*innerwallv1.WorkloadPolicy {
	j := newJoiner(e)
	out := make(map[identity.WorkloadID]*innerwallv1.WorkloadPolicy, len(e.Targets))
	for id, d := range e.Targets {
		p := rendered.Canonical(j.policy(d))
		p.Version = d.Revision
		out[id] = p
	}
	return out
}

// SetRef is one set a resolved rule references: its id, its identity
// (what its peers are), and its generation. Generation is 0 for a set the
// structure does not hold, which only a dry run reports: a set that the
// hypothetical rules would create. Persisted generations start at 1.
type SetRef struct {
	ID         string
	Identity   SetIdentity
	Generation uint64
}

// RuleSets maps each resolved rule id of one desired state to the sets
// the rule references, in the order its segment names them, each at its
// generation in e. A rule that references no set maps to an empty list.
// The rendered-policy read and the dry run name each rule's sets with it
// (ADR-0024 decision 16).
func RuleSets(e *Effective, d *Desired) map[string][]SetRef {
	out := map[string][]SetRef{}
	if d == nil {
		return out
	}
	for _, sid := range d.Segments {
		seg := e.Segments[sid]
		if seg == nil {
			continue
		}
		for _, rule := range seg.Rules {
			refs := make([]SetRef, 0, len(rule.Sets))
			for _, set := range rule.Sets {
				if s, ok := e.Sets[set]; ok {
					refs = append(refs, SetRef{ID: set, Identity: s.Identity, Generation: s.Generation})
				}
			}
			out[rule.ID] = refs
		}
	}
	return out
}
