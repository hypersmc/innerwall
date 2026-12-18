package compiler

import (
	"fmt"
	"net/netip"
	"sort"

	"github.com/google/uuid"

	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
	"github.com/nolateral/nolateral/internal/identity"
	"github.com/nolateral/nolateral/internal/policy"
	"github.com/nolateral/nolateral/internal/rendered"
	"github.com/nolateral/nolateral/internal/registry"
)

// TemplatePreview is hypothetical inbound policy, never agent effective state.
type TemplatePreview struct {
	StateVersion string
	Current map[identity.WorkloadID]*nolateralv1.WorkloadPolicy
	Templates []policy.Template
	Future map[identity.WorkloadID]*nolateralv1.WorkloadPolicy
	Diffs []WorkloadDiff
	Warnings []string
	Workloads []registry.Workload
	Assigned map[identity.WorkloadID][]TemplateRuleSource
	Overlaps []TemplateOverlap
}

// TemplateRuleSource identifies a draft reference, even if the same rule is
// already in the live scope or is referenced by multiple templates.
type TemplateRuleSource struct {
	RuleID string
	TemplateID uuid.UUID
	RulesetID uuid.UUID
}

// TemplateOverlap describes intersecting inbound allow rules; not a deny
// conflict or a claim that traffic is actually reachable.
type TemplateOverlap struct {
	WorkloadID identity.WorkloadID
	RuleID string
	OtherRuleID string
}

// PreviewTemplates adds explicitly assigned enabled rulesets to the existing
// label-scoped policy. Assignments extend target scope, not peer selectors.
// Repeated references to the same rule do not duplicate it.
// This function does not mutate inputs or persist any policy.
func PreviewTemplates(in *Inputs, previous *Effective, templates []policy.Template) *TemplatePreview {
	r := newResolver(in)
	future := Render(in)
	rulesets := make(map[uuid.UUID]*policy.Ruleset, len(in.Rulesets))
	for i := range in.Rulesets {
		rulesets[in.Rulesets[i].ID] = &in.Rulesets[i]
	}
	result := &TemplatePreview{Current: JoinAll(previous), Templates: templates, Future: future, Warnings: []string{}, Workloads: in.Workloads, Assigned: make(map[identity.WorkloadID][]TemplateRuleSource)}
	for _, t := range templates {
		if len(t.DraftRules) > 0 {
			result.Warnings = append(result.Warnings, fmt.Sprintf("Template %s: %d saved flow proposals are not rendered by the current preview.", t.Name, len(t.DraftRules)))
		}
		for _, wid := range t.WorkloadIDs {
			p, ok := future[identity.FromUUID(wid)]
			if !ok {
				result.Warnings = append(result.Warnings, fmt.Sprintf("template %s: inactive or missing workload %s", t.ID, wid))
				continue
			}
			id := identity.FromUUID(wid)
			if _, ok := result.Assigned[id]; !ok { result.Assigned[id] = []TemplateRuleSource{} }
			seen := indexRules(p)
			for _, rid := range t.RulesetIDs {
				rs, ok := rulesets[rid]
				if !ok || !rs.Enabled {
					result.Warnings = append(result.Warnings, fmt.Sprintf("template %s: missing or disabled ruleset %s", t.ID, rid))
					continue
				}
				for i := range rs.Rules {
					rule := &rs.Rules[i]
					if !rule.Enabled || rule.Direction != nolateralv1.Direction_DIRECTION_INBOUND {
						continue
					}
					for _, resolved := range r.renderRule(rule) {
						result.Assigned[id] = append(result.Assigned[id], TemplateRuleSource{RuleID: resolved.GetRuleId(), TemplateID: t.ID, RulesetID: rid})
						if _, exists := seen[resolved.GetRuleId()]; !exists {
							p.InboundRules = append(p.InboundRules, resolved)
							seen[resolved.GetRuleId()] = resolved
						}
					}
				}
			}
			future[identity.FromUUID(wid)] = rendered.Canonical(p)
		}
	}
	result.Diffs = DryRun(result.Current, future)
	result.addOverlaps()
	sort.Strings(result.Warnings)
	// Include draft membership, authored state and persisted desired revisions
	// in the snapshot fingerprint. It is not a deployment authorization.
	type draftBasis struct {
		ID uuid.UUID
		Version int64
		Rulesets []string
		Workloads []string
	}
	drafts := make([]draftBasis, 0, len(templates))
	for _, t := range templates {
		d := draftBasis{ID: t.ID, Version: t.Version}
		for _, id := range t.RulesetIDs { d.Rulesets = append(d.Rulesets, id.String()) }
		for _, id := range t.WorkloadIDs { d.Workloads = append(d.Workloads, id.String()) }
		sort.Strings(d.Rulesets)
		sort.Strings(d.Workloads)
		drafts = append(drafts, d)
	}
	sort.Slice(drafts, func(i,j int) bool { return drafts[i].ID.String() < drafts[j].ID.String() })
	revisions := make(map[string]uint64, len(previous.Targets))
	for id, target := range previous.Targets { revisions[id.String()] = target.Revision }
	result.StateVersion = digest(struct {
		Inputs string
		Drafts []draftBasis
		Revisions map[string]uint64
		GenerationHigh uint64
	}{StateVersion(in), drafts, revisions, previous.GenerationHigh})
	return result
}

// addOverlaps only reports pairs involving a new or changed rule on a
// changed workload. Existing unrelated overlaps are not new impact.
// Limit the report, not policy rendering; flag truncation explicitly.
func (p *TemplatePreview) addOverlaps() {
	const maxOverlaps = 200
	p.Overlaps = []TemplateOverlap{}
	for _, d := range p.Diffs {
		changed := make(map[string]bool)
		for _, r := range d.Added { changed[r.GetRuleId()] = true }
		for _, c := range d.Changed { changed[c.After.GetRuleId()] = true }
		rules := p.Future[d.ID].GetInboundRules()
		for _, a := range rules {
			if !changed[a.GetRuleId()] { continue }
			for _, b := range rules {
				if a.GetRuleId() == b.GetRuleId() || (changed[b.GetRuleId()] && a.GetRuleId() > b.GetRuleId()) { continue }
				if !templateRulesOverlap(a,b) { continue }
				if len(p.Overlaps) == maxOverlaps {
					p.Warnings = append(p.Warnings, "Overlap report truncated after 200 pairs.")
					return
				}
				p.Overlaps = append(p.Overlaps, TemplateOverlap{WorkloadID:d.ID, RuleID:a.GetRuleId(), OtherRuleID:b.GetRuleId()})
			}
		}
	}
}

func templateRulesOverlap(a,b *nolateralv1.ResolvedRule) bool {
	if a.GetProtocol() != b.GetProtocol() { return false }
	portsOverlap := len(a.GetPorts()) == 0 || len(b.GetPorts()) == 0
	for _, x := range a.GetPorts() {
		for _, y := range b.GetPorts() {
			if x.GetStart() <= y.GetEnd() && y.GetStart() <= x.GetEnd() { portsOverlap = true }
		}
	}
	if !portsOverlap { return false }
	// An empty resolved peer list matches no addresses.
	for _, x := range a.GetPeerCidrs() {
		xp, err := netip.ParsePrefix(x)
		if err != nil { continue }
		for _, y := range b.GetPeerCidrs() {
			yp, err := netip.ParsePrefix(y)
			if err == nil && xp.Overlaps(yp) { return true }
		}
	}
	return false
}
