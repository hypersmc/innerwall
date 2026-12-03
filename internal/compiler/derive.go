package compiler

// Derive builds the whole effective-state structure from the whole
// authored model and registry, with no reference to any earlier
// structure: every active workload's segment from every ruleset whose
// scope matches it, every referenced set with its members, and the label
// index. It is the full derivation the incremental render (Advance) is
// tested against, and Join of its result is tested against Render, the
// render of everything that remains the oracle (ADR-0024 decision 10).
// Generations and revisions are 1: a full derivation has no history.
func Derive(in *Inputs) *Effective {
	r := newResolution(in)
	e := NewEffective()
	for _, w := range r.active {
		labels := r.labels[w.ID]
		var rules []SegmentRule
		for i := range in.Rulesets {
			rs := &in.Rulesets[i]
			if rs.Enabled && rs.Scope.Matches(labels) {
				rules = append(rules, r.rulesetRules(rs)...)
			}
		}
		seg := NewSegment(rules)
		e.Segments[seg.ID] = seg
		b := basisOf(w, labels)
		e.Workloads[w.ID] = b
		e.Targets[w.ID] = &Desired{Revision: 1, Segments: []string{seg.ID}, Mode: b.Mode}
	}
	for _, seg := range e.Segments {
		for _, rule := range seg.Rules {
			for _, sid := range rule.Sets {
				if _, ok := e.Sets[sid]; ok {
					continue
				}
				ident := r.identities[sid]
				e.Sets[sid] = &PeerSet{ID: sid, Identity: ident, Members: r.members(&ident), Generation: 1}
				e.GenerationHigh = 1
				if ident.Kind == SetSelector {
					for _, en := range selectorEntries(ident.Selector, IndexRef{Kind: IndexSet, Ref: sid}) {
						e.AddIndex(en)
					}
				}
			}
		}
	}
	for _, d := range e.Targets {
		d.Barrier = barrierOf(e, d.Segments)
	}
	for i := range in.Rulesets {
		rs := &in.Rulesets[i]
		b := rulesetBasis(rs)
		e.Authored[AuthoredKey{Kind: AuthoredRuleset, ID: rs.ID}] = b
		for _, en := range selectorEntries(b.Scope, IndexRef{Kind: IndexScope, Ref: rs.ID.String()}) {
			e.AddIndex(en)
		}
	}
	for i := range in.Services {
		e.Authored[AuthoredKey{Kind: AuthoredService, ID: in.Services[i].ID}] = &AuthoredBasis{Digest: serviceDigest(&in.Services[i])}
	}
	for i := range in.AddressGroups {
		e.Authored[AuthoredKey{Kind: AuthoredAddressGroup, ID: in.AddressGroups[i].ID}] = &AuthoredBasis{Digest: groupDigest(&in.AddressGroups[i])}
	}
	return e
}
