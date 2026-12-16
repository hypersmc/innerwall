package compiler

import (
	"fmt"
	"sort"

	"github.com/google/uuid"

	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
	"github.com/nolateral/nolateral/internal/identity"
	"github.com/nolateral/nolateral/internal/policy"
	"github.com/nolateral/nolateral/internal/rendered"
)

// TemplatePreview is hypothetical inbound policy, never agent effective state.
type TemplatePreview struct {
	StateVersion string
	Future map[identity.WorkloadID]*nolateralv1.WorkloadPolicy
	Diffs []WorkloadDiff
	Warnings []string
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
	result := &TemplatePreview{Future: future, Warnings: []string{}}
	for _, t := range templates {
		for _, wid := range t.WorkloadIDs {
			p, ok := future[identity.FromUUID(wid)]
			if !ok {
				result.Warnings = append(result.Warnings, fmt.Sprintf("template %s: inactive or missing workload %s", t.ID, wid))
				continue
			}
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
	sort.Strings(result.Warnings)
	result.Diffs = DryRun(JoinAll(previous), future)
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
	}{StateVersion(in), drafts, revisions})
	return result
}
