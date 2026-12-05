package compiler

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"sort"
	"strings"

	"google.golang.org/protobuf/proto"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/rendered"
)

// A dry run renders a hypothetical authored model against the persisted
// registry and reports, per workload, how the rendered policy would
// differ from the one persisted now. It is a pure function of its inputs:
// nothing is persisted, no version advances, and calling it twice with
// the same inputs says the same thing.

// RuleChange is one rendered rule the dry run would change: what the
// workload holds now and what it would hold.
type RuleChange struct {
	Before *innerwallv1.ResolvedRule
	After  *innerwallv1.ResolvedRule
}

// ModeChange is a mode the dry run would change.
type ModeChange struct {
	From innerwallv1.EnforcementMode
	To   innerwallv1.EnforcementMode
}

// WorkloadDiff is what a dry run would change on one workload. Only
// workloads whose rendered policy would differ are reported; a workload
// with no persisted policy is diffed against the empty one, as a first
// render would.
type WorkloadDiff struct {
	ID identity.WorkloadID
	// Version is the persisted version the diff is against; zero when no
	// policy has been rendered yet.
	Version uint64
	Mode    *ModeChange
	Added   []*innerwallv1.ResolvedRule
	Removed []*innerwallv1.ResolvedRule
	Changed []RuleChange
	// BeforeSets and AfterSets name the sets of each reported rule, by
	// resolved rule id, as it is now and as it would be; filled by
	// DryRunEffective and nil from DryRun.
	BeforeSets map[string][]SetRef
	AfterSets  map[string][]SetRef
}

// DryRun diffs the freshly rendered policies (current) against the
// persisted ones (previous), each the target's segments joined with its
// sets, and classifies the difference of each workload into added,
// removed and changed rules and a mode change. A rule present on both
// sides counts as changed when its protocol, ports or peers differ.
// Workloads are reported in id order.
func DryRun(previous, current map[identity.WorkloadID]*innerwallv1.WorkloadPolicy) []WorkloadDiff {
	out := make([]WorkloadDiff, 0)
	for id, cur := range current {
		prev, ok := previous[id]
		if !ok {
			prev = rendered.Empty()
		}
		prev, cur = rendered.Canonical(prev), rendered.Canonical(cur)
		before, after := indexRules(prev), indexRules(cur)
		d := WorkloadDiff{ID: id, Version: prev.GetVersion(), Added: []*innerwallv1.ResolvedRule{}, Removed: []*innerwallv1.ResolvedRule{}, Changed: []RuleChange{}}
		if prev.GetMode() != cur.GetMode() {
			d.Mode = &ModeChange{From: prev.GetMode(), To: cur.GetMode()}
		}
		for _, r := range cur.GetInboundRules() {
			old, existed := before[r.GetRuleId()]
			switch {
			case !existed:
				d.Added = append(d.Added, r)
			case !proto.Equal(old, r):
				d.Changed = append(d.Changed, RuleChange{Before: old, After: r})
			}
		}
		for _, r := range prev.GetInboundRules() {
			if _, kept := after[r.GetRuleId()]; !kept {
				d.Removed = append(d.Removed, r)
			}
		}
		if d.Mode == nil && len(d.Added)+len(d.Removed)+len(d.Changed) == 0 {
			continue
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID.String() < out[j].ID.String() })
	return out
}

func indexRules(p *innerwallv1.WorkloadPolicy) map[string]*innerwallv1.ResolvedRule {
	out := make(map[string]*innerwallv1.ResolvedRule, len(p.GetInboundRules()))
	for _, r := range p.GetInboundRules() {
		out[r.GetRuleId()] = r
	}
	return out
}

// StateVersion is the version of the state a render reads: a digest over
// everything in the inputs that can change a rendered policy (each
// active workload's labels, addresses, and mode, and which workloads are
// retired; each authored object's id and version). A caller that authored against one state version can tell
// from another that the persisted state has moved since, and a dry run
// reports the version it computed against so that staleness is
// detectable rather than silent. It is derived, never stored.
func StateVersion(in *Inputs) string {
	h := sha256.New()
	ws := make([]string, 0, len(in.Workloads))
	for i := range in.Workloads {
		w := &in.Workloads[i]
		if w.Retired() {
			// A retired workload renders nothing and resolves as no
			// peer, so its labels and addresses no longer bear on any
			// render; its retirement does.
			ws = append(ws, fmt.Sprintf("x %s", w.ID))
			continue
		}
		labels := make([]string, 0, len(w.Labels))
		for _, l := range w.Labels {
			labels = append(labels, l.Key+"="+l.Value)
		}
		sort.Strings(labels)
		addrs := make([]string, 0, len(w.Addresses))
		for _, a := range w.Addresses {
			addrs = append(addrs, a.String())
		}
		sort.Strings(addrs)
		ws = append(ws, fmt.Sprintf("w %s %d %s %s", w.ID, w.Mode, strings.Join(labels, ","), strings.Join(addrs, ",")))
	}
	lines := ws
	for i := range in.Rulesets {
		lines = append(lines, fmt.Sprintf("r %s %d", in.Rulesets[i].ID, in.Rulesets[i].Version))
	}
	for i := range in.Services {
		lines = append(lines, fmt.Sprintf("s %s %d", in.Services[i].ID, in.Services[i].Version))
	}
	for i := range in.AddressGroups {
		lines = append(lines, fmt.Sprintf("g %s %d", in.AddressGroups[i].ID, in.AddressGroups[i].Version))
	}
	sort.Strings(lines)
	for _, l := range lines {
		_, _ = io.WriteString(h, l)
		_, _ = h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// DryRunEffective diffs the hypothetical structure (current, a full
// derivation of the hypothetical model) against the persisted one
// (previous), as DryRun does their joined policies, and names each
// reported rule's sets: a rule as it is now with the persisted sets at
// their generations, a rule as it would be with the same sets where the
// structure holds them, at their persisted generations, and generation 0
// for a set the change would create. The hypothetical model changes only
// authored rules, so a set it shares with the persisted structure has the
// same members, and its persisted generation is the one it would keep.
func DryRunEffective(previous, current *Effective) []WorkloadDiff {
	diffs := DryRun(JoinAll(previous), JoinAll(current))
	for i := range diffs {
		d := &diffs[i]
		d.BeforeSets = RuleSets(previous, previous.Targets[d.ID])
		after := RuleSets(current, current.Targets[d.ID])
		for id, refs := range after {
			for j := range refs {
				refs[j].Generation = 0
				if s, ok := previous.Sets[refs[j].ID]; ok {
					refs[j].Generation = s.Generation
				}
			}
			after[id] = refs
		}
		d.AfterSets = after
	}
	return diffs
}
