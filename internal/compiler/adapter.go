package compiler

import (
	"context"
	"sort"
	"time"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
)

// The adapter serves agents the per-workload WorkloadPolicy they receive
// today from the structure the incremental render maintains. After each
// render it joins segments and sets back into a WorkloadPolicy for exactly
// the workloads whose joined output can have changed, diffs each against
// the persisted one with Plan, and saves and announces only real changes,
// so a version still advances only when the rendered output changes
// (ADR-0018 decision 2). It is temporary: it goes, with workload_policies,
// when agents receive segments and sets themselves.

// adapt persists the WorkloadPolicy changes a render's structural change
// implies and returns the workloads whose version advanced.
func adapt(ctx context.Context, tx Tx, ch *EffectiveChange, now time.Time) ([]Change, error) {
	versions, err := tx.PolicyVersions(ctx)
	if err != nil {
		return nil, err
	}
	ids := joinedAffected(ch, versions)
	if len(ids) == 0 {
		return nil, nil
	}
	previous, err := tx.LoadPoliciesOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	j := newJoiner(ch.Next)
	current := make(map[identity.WorkloadID]*innerwallv1.WorkloadPolicy, len(ids))
	for _, id := range ids {
		current[id] = j.policy(ch.Next.Targets[id])
	}
	var changed []Change
	for _, o := range Plan(previous, current) {
		if !o.Changed {
			continue
		}
		if err := tx.SavePolicy(ctx, o.ID, o.Policy, now); err != nil {
			return nil, err
		}
		changed = append(changed, Change{ID: o.ID, Version: o.Policy.GetVersion(), Changes: len(o.Changes)})
	}
	return changed, nil
}

// joinedAffected is the workloads whose joined policy can differ from the
// persisted one: targets whose desired state changed, targets holding a
// segment that references a set that changed, and active workloads with
// no persisted policy at all. Sorted by id.
func joinedAffected(ch *EffectiveChange, versions map[identity.WorkloadID]uint64) []identity.WorkloadID {
	next := ch.Next
	out := map[identity.WorkloadID]struct{}{}
	for _, id := range ch.TargetsUpserted {
		out[id] = struct{}{}
	}
	if len(ch.SetsUpserted) > 0 {
		sets := make(map[string]struct{}, len(ch.SetsUpserted))
		for _, sid := range ch.SetsUpserted {
			sets[sid] = struct{}{}
		}
		hit := map[string]bool{}
		for id, d := range next.Targets {
			for _, seg := range d.Segments {
				h, ok := hit[seg]
				if !ok {
					h = references(next.Segments[seg], sets)
					hit[seg] = h
				}
				if h {
					out[id] = struct{}{}
					break
				}
			}
		}
	}
	for id := range next.Targets {
		if _, ok := versions[id]; !ok {
			out[id] = struct{}{}
		}
	}
	ids := make([]identity.WorkloadID, 0, len(out))
	for id := range out {
		if _, ok := next.Targets[id]; ok {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	return ids
}

func references(seg *Segment, sets map[string]struct{}) bool {
	if seg == nil {
		return false
	}
	for _, rule := range seg.Rules {
		for _, sid := range rule.Sets {
			if _, ok := sets[sid]; ok {
				return true
			}
		}
	}
	return false
}
