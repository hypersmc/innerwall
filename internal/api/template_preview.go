package api

import (
	"net/http"
	"sort"

	"github.com/nolateral/nolateral/internal/fleet"
	"github.com/nolateral/nolateral/internal/identity"
	"github.com/nolateral/nolateral/internal/policy"
)

type templateSourceJSON struct {
	RuleID string `json:"rule_id"`
	TemplateID string `json:"template_id"`
	RulesetID string `json:"ruleset_id"`
}

type futurePolicyJSON struct {
	Workload workloadRefJSON `json:"workload"`
	Mode string `json:"mode"`
	Rules []renderedRuleDeltaJSON `json:"rules"`
	Sources []templateSourceJSON `json:"sources"`
}

type templateOverlapJSON struct {
	WorkloadID string `json:"workload_id"`
	RuleID string `json:"rule_id"`
	OtherRuleID string `json:"other_rule_id"`
}

type templatePreviewJSON struct {
	Diff dryRunResponse `json:"diff"`
	Future []futurePolicyJSON `json:"future"`
	Overlaps []templateOverlapJSON `json:"overlaps"`
	Warnings []string `json:"warnings"`
}

// previewTemplates is a read of persisted draft intent and desired state.
// A supplied revision is compared to the same snapshot used for the diff.
func (s *Server) previewTemplates(w http.ResponseWriter, r *http.Request) {
	if s.templates == nil {
		writeProblem(w, problemInternal)
		return
	}
	p, err := s.templates.PreviewTemplates(r.Context())
	if err != nil {
		s.templateError(w, err)
		return
	}
	expected := queryOf(r).text("state_version")
	out := templatePreviewJSON{
		Diff: dryRunJSON(&fleet.DryRunResult{StateVersion:p.StateVersion, Stale:expected!="" && expected!=p.StateVersion, Workloads:p.Diffs},p.Workloads),
		Future: []futurePolicyJSON{},
		Overlaps: []templateOverlapJSON{},
		Warnings: append([]string{},p.Warnings...),
	}
	refs := make(map[identity.WorkloadID]workloadRefJSON,len(p.Workloads))
	for i := range p.Workloads {
		w := &p.Workloads[i]
		refs[w.ID] = workloadRefJSON{ID:w.ID.String(),Hostname:w.Hostname,Labels:w.LabelMap()}
	}
	ids := make([]identity.WorkloadID,0,len(p.Assigned))
	for id := range p.Assigned { ids = append(ids,id) }
	sort.Slice(ids,func(i,j int)bool{return ids[i].String()<ids[j].String()})
	for _, id := range ids {
		f := p.Future[id]
		ref := refs[id]
		if ref.Labels == nil { ref.Labels = map[string]string{} }
		row := futurePolicyJSON{Workload:ref,Mode:policy.ModeName(f.GetMode()),Rules:[]renderedRuleDeltaJSON{},Sources:[]templateSourceJSON{}}
		for _, rule := range f.GetInboundRules() { row.Rules = append(row.Rules,renderedRuleDeltaJSONOf(rule,nil)) }
		for _, src := range p.Assigned[id] {
			row.Sources = append(row.Sources,templateSourceJSON{RuleID:src.RuleID,TemplateID:src.TemplateID.String(),RulesetID:src.RulesetID.String()})
		}
		sort.Slice(row.Sources,func(i,j int)bool{
			a,b:=row.Sources[i],row.Sources[j]
			if a.RuleID!=b.RuleID{return a.RuleID<b.RuleID}
			if a.TemplateID!=b.TemplateID{return a.TemplateID<b.TemplateID}
			return a.RulesetID<b.RulesetID
		})
		out.Future = append(out.Future,row)
	}
	for _, overlap := range p.Overlaps {
		out.Overlaps = append(out.Overlaps,templateOverlapJSON{WorkloadID:overlap.WorkloadID.String(),RuleID:overlap.RuleID,OtherRuleID:overlap.OtherRuleID})
	}
	writeJSON(w,out)
}
