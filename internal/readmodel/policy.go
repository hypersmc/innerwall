package readmodel

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/innerwall-dev/innerwall/internal/compiler"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/policy"
	"github.com/innerwall-dev/innerwall/internal/rendered"
)

// RulesetRef names the authored ruleset a rendered rule came from. It is
// nil on a rendered rule whose authored rule no longer exists, which can
// happen between a delete and the render it triggers. It carries no
// timestamps: the ruleset's instants are not the rule's, which the
// rendered rule carries itself.
type RulesetRef struct {
	ID   uuid.UUID
	Name string
}

// RenderedRule is one resolved inbound permission as the agent holds it
// (ADR-0018): its match criteria (peers, protocol, ports), the verdict a
// match receives, and the authored rule it was rendered from. Every
// rendered rule admits; the mode decides what the rest of the traffic
// receives.
type RenderedRule struct {
	ID             string
	AuthoredRuleID string
	Ruleset        *RulesetRef
	Description    string
	// CreatedAt and UpdatedAt are the authored rule's own instants; nil
	// when the authored rule no longer exists.
	CreatedAt *time.Time
	UpdatedAt *time.Time
	Protocol  innerwallv1.Protocol
	// Ports is empty when the rule permits every port of the protocol.
	Ports     []policy.PortRange
	PeerCIDRs []string
	// Sets are the sets the rule's peers are held in, each with its
	// generation, in the order the rule names them; PeerCIDRs is their
	// members resolved when read (ADR-0024 decision 16).
	Sets    []RuleSet
	Verdict innerwallv1.PolicyDecision
}

// RuleSet is one set a rendered rule references: its id, what it holds,
// and its generation, which is 0 only in a dry run's rule as it would be,
// for a set the change would create.
type RuleSet struct {
	ID         string
	Peers      SetPeers
	Generation uint64
}

// ruleSet is the read model's form of a set reference; groups names the
// address groups by id.
func ruleSet(ref compiler.SetRef, groups map[uuid.UUID]string) RuleSet {
	return RuleSet{ID: ref.ID, Peers: SetPeersOf(ref.Identity, groups), Generation: ref.Generation}
}

// SetPeersOf is what a set identity stands for, with the address group's
// current name from groups (empty when it no longer exists).
func SetPeersOf(id compiler.SetIdentity, groups map[uuid.UUID]string) SetPeers {
	switch id.Kind {
	case compiler.SetAddressGroup:
		return SetPeers{Kind: SetPeersAddressGroup, AddressGroup: &AddressGroupRef{ID: id.AddressGroupID, Name: groups[id.AddressGroupID]}}
	case compiler.SetPrefixes:
		return SetPeers{Kind: SetPeersPrefixes, Prefixes: append([]string{}, id.Prefixes...)}
	case compiler.SetSelector:
		return SetPeers{Kind: SetPeersSelector, Selector: id.Selector}
	default:
		return SetPeers{Kind: SetPeersSelector, Selector: id.Selector}
	}
}

// RuleSets is the read model's form of the sets each resolved rule
// references, by rule id, with address groups named from groups.
func RuleSets(refs map[string][]compiler.SetRef, groups map[uuid.UUID]string) map[string][]RuleSet {
	out := make(map[string][]RuleSet, len(refs))
	for id, rs := range refs {
		sets := make([]RuleSet, 0, len(rs))
		for _, r := range rs {
			sets = append(sets, ruleSet(r, groups))
		}
		out[id] = sets
	}
	return out
}

// GroupNames maps each address group's id to its name.
func GroupNames(groups []policy.AddressGroup) map[uuid.UUID]string {
	out := make(map[uuid.UUID]string, len(groups))
	for i := range groups {
		out[groups[i].ID] = groups[i].Name
	}
	return out
}

// RenderedPolicy is a workload's persisted desired state read as rules:
// its desired revision (Version), the mode, when it was rendered (nil when
// no render has happened yet), the verdict traffic no rule admits receives
// under that mode, and the rules, each with its sets resolved to their
// members when read. A pure configuration read: no counts and no flow
// joins; the console pairs it with a rollup.
type RenderedPolicy struct {
	Workload        WorkloadRef
	Version         uint64
	Mode            innerwallv1.EnforcementMode
	RenderedAt      *time.Time
	TerminalVerdict innerwallv1.PolicyDecision
	Rules           []RenderedRule
}

// TerminalVerdict is what traffic no rendered rule admits receives under
// a mode: observed in visibility, would_block in simulation, blocked when
// enforced (ADR-0020).
func TerminalVerdict(mode innerwallv1.EnforcementMode) innerwallv1.PolicyDecision {
	switch mode {
	case innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION:
		return innerwallv1.PolicyDecision_POLICY_DECISION_WOULD_BLOCK
	case innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED:
		return innerwallv1.PolicyDecision_POLICY_DECISION_BLOCKED
	case innerwallv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY, innerwallv1.EnforcementMode_ENFORCEMENT_MODE_UNSPECIFIED:
		return innerwallv1.PolicyDecision_POLICY_DECISION_OBSERVED
	default:
		return innerwallv1.PolicyDecision_POLICY_DECISION_OBSERVED
	}
}

// RenderedPolicy returns a workload's persisted rendered policy, or
// registry.ErrWorkloadUnknown. A workload with no persisted desired state
// yet is reported at version zero with no rules and no render instant.
func (s *Reader) RenderedPolicy(ctx context.Context, id identity.WorkloadID) (*RenderedPolicy, error) {
	rec, err := s.Store.GetWorkloadRecord(ctx, id)
	if err != nil {
		return nil, err
	}
	out := &RenderedPolicy{Workload: workloadRef(&rec.Workload), Mode: rec.Mode, Rules: []RenderedRule{}}
	t, err := s.Store.GetTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	if t == nil || t.Desired == nil {
		out.TerminalVerdict = TerminalVerdict(out.Mode)
		return out, nil
	}
	if d := rec.Inbound.Desired; d != nil {
		at := d.RenderedAt
		out.RenderedAt = &at
	}
	e := &compiler.Effective{Segments: t.Segments, Sets: t.Sets}
	p := compiler.Join(e, t.Desired)
	out.Version, out.Mode = t.Desired.Revision, p.GetMode()
	out.TerminalVerdict = TerminalVerdict(out.Mode)
	groups, err := s.Store.ListAddressGroups(ctx)
	if err != nil {
		return nil, err
	}
	sets := RuleSets(compiler.RuleSets(e, t.Desired), GroupNames(groups))
	rulesets, err := s.Store.ListRulesets(ctx)
	if err != nil {
		return nil, err
	}
	authored := map[string]*policy.Rule{}
	owner := map[string]*policy.Ruleset{}
	for i := range rulesets {
		rs := &rulesets[i]
		for j := range rs.Rules {
			authored[rs.Rules[j].ID.String()] = &rs.Rules[j]
			owner[rs.Rules[j].ID.String()] = rs
		}
	}
	for _, rr := range p.GetInboundRules() {
		rule := RenderedRule{
			ID: rr.GetRuleId(), Protocol: rr.GetProtocol(), PeerCIDRs: append([]string{}, rr.GetPeerCidrs()...),
			Ports: make([]policy.PortRange, 0, len(rr.GetPorts())), Sets: sets[rr.GetRuleId()], Verdict: innerwallv1.PolicyDecision_POLICY_DECISION_ALLOWED,
		}
		if rule.Sets == nil {
			rule.Sets = []RuleSet{}
		}
		for _, pr := range rr.GetPorts() {
			rule.Ports = append(rule.Ports, policy.PortRange{Start: pr.GetStart(), End: pr.GetEnd()})
		}
		if authoredID, _, err := rendered.Provenance(rr.GetRuleId()); err == nil {
			rule.AuthoredRuleID = authoredID
			if a, ok := authored[authoredID]; ok {
				rule.Description = a.Description
				created, updated := a.CreatedAt, a.UpdatedAt
				rule.CreatedAt, rule.UpdatedAt = &created, &updated
				rs := owner[authoredID]
				rule.Ruleset = &RulesetRef{ID: rs.ID, Name: rs.Name}
			}
		}
		out.Rules = append(out.Rules, rule)
	}
	return out, nil
}

// provenance splits a resolved-rule id into its authored id and protocol.
func provenance(ruleID string) (string, innerwallv1.Protocol, error) {
	return rendered.Provenance(ruleID)
}
