package compiler

import (
	"fmt"
	"slices"
	"sort"

	"github.com/google/uuid"

	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/policy"
)

// Advance renders the change between the structure prev was built from
// and the inputs now, and returns the structure that results with the
// rows that changed (ADR-0024 decision 10).
//
// What changed is found by comparing the inputs against prev's basis, not
// told by the caller, so a render after any trigger, in any process,
// catches up on every change since the last render that committed, and a
// render on a database with no structure yet builds it whole. The label
// index then narrows each change to what it can affect:
//
//   - a workload gaining, losing or changing an address recomputes only the
//     sets whose selectors it matched before or matches now, found through
//     the index; those sets' generations advance and no segment changes;
//   - a workload entering, changing labels, changing mode or leaving
//     recomputes its own segment from the rulesets the index finds for its
//     labels;
//   - an authored edit of a ruleset, or of a service one references,
//     recomputes the segments of the workloads its scope held or holds;
//   - an edit of an address group recomputes the members of its set.
//
// A target's revision advances only when its segment list or mode
// changes, and its barrier is then the generations its sets have; a
// change of membership alone advances generations and nothing else.
// Retired workloads are in no set and have no target (ADR-0023).
func Advance(prev *Effective, in *Inputs) (*EffectiveChange, error) {
	a := &advancer{r: newResolution(in), prev: prev, next: prev.Clone()}
	a.ch = &EffectiveChange{Next: a.next}
	if err := a.run(); err != nil {
		return nil, err
	}
	a.ch.sort()
	return a.ch, nil
}

type workloadChange struct {
	old, cur *WorkloadBasis // nil when absent
}

type advancer struct {
	r          *resolution
	prev, next *Effective
	ch         *EffectiveChange

	current map[identity.WorkloadID]*WorkloadBasis
	changed map[identity.WorkloadID]workloadChange
	// Authored objects that changed: rulesets touched (edited, created,
	// deleted, or referencing a changed service) and address groups.
	authoredNow map[AuthoredKey]*AuthoredBasis
	touched     map[uuid.UUID]struct{}
	groups      map[uuid.UUID]struct{}
	// affected are the targets whose segment is recomputed, with the
	// segment computed for each.
	affected map[identity.WorkloadID]*Segment
}

func (a *advancer) run() error {
	a.findWorkloadChanges()
	a.findAuthoredChanges()
	a.updateScopeIndex()
	a.findAffectedTargets()
	a.computeSegments()
	used, err := a.updateSegments()
	if err != nil {
		return err
	}
	if err := a.updateSets(used); err != nil {
		return err
	}
	a.updateTargets()
	a.updateWorkloadBasis()
	return nil
}

func (a *advancer) findWorkloadChanges() {
	a.current = make(map[identity.WorkloadID]*WorkloadBasis, len(a.r.active))
	a.changed = map[identity.WorkloadID]workloadChange{}
	for _, w := range a.r.active {
		b := basisOf(w, a.r.labels[w.ID])
		a.current[w.ID] = b
		old := a.prev.Workloads[w.ID]
		if old == nil || old.Mode != b.Mode || !slices.Equal(old.Addresses, b.Addresses) || !labelsEqual(old.Labels, b.Labels) {
			a.changed[w.ID] = workloadChange{old: old, cur: b}
		}
	}
	for id, old := range a.prev.Workloads {
		if _, ok := a.current[id]; !ok {
			a.changed[id] = workloadChange{old: old}
		}
	}
}

func (a *advancer) findAuthoredChanges() {
	in := a.r.in
	a.authoredNow = make(map[AuthoredKey]*AuthoredBasis, len(in.Rulesets)+len(in.Services)+len(in.AddressGroups))
	a.touched = map[uuid.UUID]struct{}{}
	a.groups = map[uuid.UUID]struct{}{}
	services := map[uuid.UUID]struct{}{}
	differs := func(k AuthoredKey, b *AuthoredBasis) bool {
		a.authoredNow[k] = b
		old := a.prev.Authored[k]
		return old == nil || old.Digest != b.Digest
	}
	for i := range in.Services {
		if differs(AuthoredKey{Kind: AuthoredService, ID: in.Services[i].ID}, &AuthoredBasis{Digest: serviceDigest(&in.Services[i])}) {
			services[in.Services[i].ID] = struct{}{}
		}
	}
	for i := range in.AddressGroups {
		if differs(AuthoredKey{Kind: AuthoredAddressGroup, ID: in.AddressGroups[i].ID}, &AuthoredBasis{Digest: groupDigest(&in.AddressGroups[i])}) {
			a.groups[in.AddressGroups[i].ID] = struct{}{}
		}
	}
	for i := range in.Rulesets {
		if differs(AuthoredKey{Kind: AuthoredRuleset, ID: in.Rulesets[i].ID}, rulesetBasis(&in.Rulesets[i])) {
			a.touched[in.Rulesets[i].ID] = struct{}{}
		}
	}
	for k := range a.prev.Authored {
		if _, ok := a.authoredNow[k]; ok {
			continue
		}
		switch k.Kind {
		case AuthoredRuleset:
			a.touched[k.ID] = struct{}{}
		case AuthoredService:
			services[k.ID] = struct{}{}
		case AuthoredAddressGroup:
			a.groups[k.ID] = struct{}{}
		}
	}
	if len(services) > 0 {
		for i := range in.Rulesets {
			rs := &in.Rulesets[i]
			for j := range rs.Rules {
				for _, sid := range rs.Rules[j].ServiceIDs {
					if _, ok := services[sid]; ok {
						a.touched[rs.ID] = struct{}{}
					}
				}
			}
		}
	}
	for k, b := range a.authoredNow {
		if old := a.prev.Authored[k]; old == nil || old.Digest != b.Digest {
			a.next.Authored[k] = b
			a.ch.AuthoredUpserted = append(a.ch.AuthoredUpserted, k)
		}
	}
	for k := range a.prev.Authored {
		if _, ok := a.authoredNow[k]; !ok {
			delete(a.next.Authored, k)
			a.ch.AuthoredDeleted = append(a.ch.AuthoredDeleted, k)
		}
	}
}

// scopes returns a touched ruleset's scope before and now; nil when it
// was or is absent or disabled.
func (a *advancer) scopes(id uuid.UUID) (before, now policy.Selector) {
	k := AuthoredKey{Kind: AuthoredRuleset, ID: id}
	if b := a.prev.Authored[k]; b != nil {
		before = b.Scope
	}
	if b := a.authoredNow[k]; b != nil {
		now = b.Scope
	}
	return before, now
}

func (a *advancer) updateScopeIndex() {
	for id := range a.touched {
		before, now := a.scopes(id)
		ref := IndexRef{Kind: IndexScope, Ref: id.String()}
		a.replaceEntries(selectorEntries(before, ref), selectorEntries(now, ref))
	}
}

// replaceEntries moves the index from one selector's entries to another's,
// recording only the entries that differ.
func (a *advancer) replaceEntries(before, now []IndexEntry) {
	keep := make(map[IndexEntry]struct{}, len(now))
	for _, en := range now {
		keep[en] = struct{}{}
	}
	had := make(map[IndexEntry]struct{}, len(before))
	for _, en := range before {
		had[en] = struct{}{}
		if _, ok := keep[en]; !ok {
			a.next.removeIndex(en)
			a.ch.IndexRemoved = append(a.ch.IndexRemoved, en)
		}
	}
	for _, en := range now {
		if _, ok := had[en]; !ok {
			a.next.AddIndex(en)
			a.ch.IndexAdded = append(a.ch.IndexAdded, en)
		}
	}
}

func (a *advancer) findAffectedTargets() {
	a.affected = map[identity.WorkloadID]*Segment{}
	for id, c := range a.changed {
		if c.cur == nil {
			continue
		}
		if c.old == nil || c.old.Mode != c.cur.Mode || !labelsEqual(c.old.Labels, c.cur.Labels) {
			a.affected[id] = nil
		}
	}
	if len(a.affected) == len(a.r.active) {
		return
	}
	// A workload whose labels did not change matches a scope now exactly
	// when it matched it before, so its current labels stand for both.
	for id := range a.touched {
		before, now := a.scopes(id)
		if before == nil && now == nil {
			continue
		}
		for _, w := range a.r.active {
			if _, ok := a.affected[w.ID]; ok {
				continue
			}
			l := a.r.labels[w.ID]
			if (before != nil && before.Matches(l)) || (now != nil && now.Matches(l)) {
				a.affected[w.ID] = nil
			}
		}
	}
}

// computeSegments recomputes each affected target's segment from the
// rulesets the index finds for its labels: a scope that matches a
// workload names every one of its keys with the workload's value.
func (a *advancer) computeSegments() {
	for id := range a.affected {
		labels := a.r.labels[id]
		candidates := map[string]struct{}{}
		for k, v := range labels {
			for ref := range a.next.Index[Label{Key: k, Value: v}] {
				if ref.Kind == IndexScope {
					candidates[ref.Ref] = struct{}{}
				}
			}
		}
		var rules []SegmentRule
		for ref := range candidates {
			rs := a.r.rulesets[ref]
			if rs == nil || !rs.Enabled || !rs.Scope.Matches(labels) {
				continue
			}
			rules = append(rules, a.r.rulesetRules(rs)...)
		}
		a.affected[id] = NewSegment(rules)
	}
}

// updateSegments works out the segments still in use, inserts the new
// ones and deletes the ones nothing holds. A segment is never edited: a
// target that needs other rules holds another segment.
func (a *advancer) updateSegments() (map[string]*Segment, error) {
	used := map[string]*Segment{}
	for id, c := range a.changed {
		if c.cur == nil {
			if _, ok := a.next.Targets[id]; ok {
				delete(a.next.Targets, id)
				a.ch.TargetsDeleted = append(a.ch.TargetsDeleted, id)
			}
		}
	}
	for id, d := range a.next.Targets {
		if _, ok := a.affected[id]; ok {
			continue
		}
		for _, sid := range d.Segments {
			seg := a.prev.Segments[sid]
			if seg == nil {
				return nil, fmt.Errorf("compiler: target %s holds segment %s, which is not stored", id, sid)
			}
			used[sid] = seg
		}
	}
	for _, seg := range a.affected {
		used[seg.ID] = seg
	}
	for sid, seg := range used {
		if _, ok := a.prev.Segments[sid]; !ok {
			a.next.Segments[sid] = seg
			a.ch.SegmentsInserted = append(a.ch.SegmentsInserted, sid)
		}
	}
	for sid := range a.prev.Segments {
		if _, ok := used[sid]; !ok {
			delete(a.next.Segments, sid)
			a.ch.SegmentsDeleted = append(a.ch.SegmentsDeleted, sid)
		}
	}
	return used, nil
}

// updateSets keeps exactly the sets the segments in use reference,
// resolves the new ones, and recomputes the members of the existing ones
// a change can have moved. Every set whose members moved, and every new
// set, takes the next generation of the estate-wide counter.
func (a *advancer) updateSets(used map[string]*Segment) error {
	referenced := map[string]struct{}{}
	for _, seg := range used {
		for _, rule := range seg.Rules {
			for _, sid := range rule.Sets {
				referenced[sid] = struct{}{}
			}
		}
	}
	gen := a.prev.GenerationHigh + 1
	advanced := false
	for sid, s := range a.prev.Sets {
		if _, ok := referenced[sid]; ok {
			continue
		}
		delete(a.next.Sets, sid)
		a.ch.SetsDeleted = append(a.ch.SetsDeleted, sid)
		if s.Identity.Kind == SetSelector {
			a.replaceEntries(selectorEntries(s.Identity.Selector, IndexRef{Kind: IndexSet, Ref: sid}), nil)
		}
	}
	for sid := range referenced {
		if _, ok := a.prev.Sets[sid]; ok {
			continue
		}
		ident, ok := a.r.identities[sid]
		if !ok {
			return fmt.Errorf("compiler: set %s is referenced and neither stored nor resolved", sid)
		}
		a.next.Sets[sid] = &PeerSet{ID: sid, Identity: ident, Members: a.r.members(&ident), Generation: gen}
		advanced = true
		a.ch.SetsUpserted = append(a.ch.SetsUpserted, sid)
		if ident.Kind == SetSelector {
			a.replaceEntries(nil, selectorEntries(ident.Selector, IndexRef{Kind: IndexSet, Ref: sid}))
		}
	}

	// Existing sets a change can have moved: selector sets the index
	// finds for a changed workload's labels before or after and whose
	// selector it matched or matches, and the sets of changed groups.
	candidates := map[string]struct{}{}
	for _, c := range a.changed {
		if c.old != nil && c.cur != nil && slices.Equal(c.old.Addresses, c.cur.Addresses) && labelsEqual(c.old.Labels, c.cur.Labels) {
			continue // a mode change moves no member
		}
		for _, b := range []*WorkloadBasis{c.old, c.cur} {
			if b == nil {
				continue
			}
			for k, v := range b.Labels {
				for ref := range a.prev.Index[Label{Key: k, Value: v}] {
					if ref.Kind != IndexSet {
						continue
					}
					if s := a.prev.Sets[ref.Ref]; s != nil && (matchesBasis(s, c.old) || matchesBasis(s, c.cur)) {
						candidates[ref.Ref] = struct{}{}
					}
				}
			}
		}
	}
	for gid := range a.groups {
		g := GroupSet(gid)
		candidates[g.ID()] = struct{}{}
	}
	for sid := range candidates {
		old, cur := a.prev.Sets[sid], a.next.Sets[sid]
		if old == nil || cur != old {
			continue // new or removed: handled above
		}
		m := a.r.members(&old.Identity)
		if slices.Equal(m, old.Members) {
			continue
		}
		a.next.Sets[sid] = &PeerSet{ID: sid, Identity: old.Identity, Members: m, Generation: gen}
		advanced = true
		a.ch.SetsUpserted = append(a.ch.SetsUpserted, sid)
	}
	if advanced {
		a.next.GenerationHigh = gen
		a.ch.GenerationAdvanced = true
	}
	return nil
}

func matchesBasis(s *PeerSet, b *WorkloadBasis) bool {
	return b != nil && s.Identity.Kind == SetSelector && s.Identity.Selector.Matches(b.Labels)
}

// updateTargets advances the revision of each affected target whose
// segment list or mode changed, and records its barrier.
func (a *advancer) updateTargets() {
	for id, seg := range a.affected {
		b := a.current[id]
		segs := []string{seg.ID}
		old := a.prev.Targets[id]
		if old != nil && slices.Equal(old.Segments, segs) && old.Mode == b.Mode {
			continue
		}
		rev := uint64(1)
		if old != nil {
			rev = old.Revision + 1
		}
		a.next.Targets[id] = &Desired{Revision: rev, Segments: segs, Mode: b.Mode, Barrier: barrierOf(a.next, segs)}
		a.ch.TargetsUpserted = append(a.ch.TargetsUpserted, id)
	}
}

func (a *advancer) updateWorkloadBasis() {
	for id, c := range a.changed {
		if c.cur == nil {
			delete(a.next.Workloads, id)
			a.ch.WorkloadsDeleted = append(a.ch.WorkloadsDeleted, id)
			continue
		}
		a.next.Workloads[id] = c.cur
		a.ch.WorkloadsUpserted = append(a.ch.WorkloadsUpserted, id)
	}
}

func (c *EffectiveChange) sort() {
	sort.Strings(c.SetsUpserted)
	sort.Strings(c.SetsDeleted)
	sort.Strings(c.SegmentsInserted)
	sort.Strings(c.SegmentsDeleted)
	byID := func(s []identity.WorkloadID) {
		sort.Slice(s, func(i, j int) bool { return s[i].String() < s[j].String() })
	}
	byID(c.TargetsUpserted)
	byID(c.TargetsDeleted)
	byID(c.WorkloadsUpserted)
	byID(c.WorkloadsDeleted)
	sortEntries(c.IndexAdded)
	sortEntries(c.IndexRemoved)
	byKey := func(s []AuthoredKey) {
		sort.Slice(s, func(i, j int) bool {
			if s[i].Kind != s[j].Kind {
				return s[i].Kind < s[j].Kind
			}
			return s[i].ID.String() < s[j].ID.String()
		})
	}
	byKey(c.AuthoredUpserted)
	byKey(c.AuthoredDeleted)
}
