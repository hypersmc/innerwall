package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/innerwall-dev/innerwall/internal/compiler"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/policy"
	"github.com/innerwall-dev/innerwall/internal/store/db"
)

// The persisted effective-state structure (ADR-0024 decisions 2, 3, 4,
// 10): read whole at the start of a render, written back row by row as the
// render's change names, in the render's transaction.

// inbound is the direction column of every target row in this release.
var inbound = int32(innerwallv1.Direction_DIRECTION_INBOUND)

// LoadEffective implements compiler.Tx.
func (t *renderTx) LoadEffective(ctx context.Context) (*compiler.Effective, error) {
	e := compiler.NewEffective()
	sets, err := t.q.ListPeerSets(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: listing peer sets: %w", err)
	}
	for _, r := range sets {
		s := &compiler.PeerSet{ID: r.ID, Generation: uint64(r.Generation), Identity: compiler.SetIdentity{ //nolint:gosec // non-negative by construction
			Kind: compiler.SetKind(r.Kind), ObserverDomain: r.ObserverDomain,
			Element: compiler.ElementType(r.ElementType), Reach: compiler.Reach(r.Reach), Prefixes: r.Prefixes,
		}}
		if r.AddressGroupID != nil {
			s.Identity.AddressGroupID = *r.AddressGroupID
		}
		if r.Selector != nil {
			if s.Identity.Selector, err = decodeSelector(r.Selector); err != nil {
				return nil, fmt.Errorf("store: selector of set %s: %w", r.ID, err)
			}
		}
		e.Sets[r.ID] = s
	}
	members, err := t.q.ListPeerSetMembers(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: listing peer set members: %w", err)
	}
	for _, m := range members {
		if s, ok := e.Sets[m.SetID]; ok {
			s.Members = append(s.Members, m.Element)
		}
	}
	// The database orders text by its collation; members are compared in
	// byte order.
	for _, s := range e.Sets {
		sort.Strings(s.Members)
	}
	segments, err := t.q.ListSegments(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: listing segments: %w", err)
	}
	for _, r := range segments {
		seg, err := compiler.ParseSegment(r.ID, []byte(r.Content))
		if err != nil {
			return nil, fmt.Errorf("store: segment %s: %w", r.ID, err)
		}
		e.Segments[r.ID] = seg
	}
	targets, err := t.q.ListTargetDesiredStates(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: listing desired states: %w", err)
	}
	for _, r := range targets {
		if r.Direction != inbound {
			continue
		}
		d := &compiler.Desired{Revision: uint64(r.Revision), Segments: r.SegmentIds, Mode: innerwallv1.EnforcementMode(r.Mode)} //nolint:gosec // non-negative by construction
		if err := json.Unmarshal(r.Barrier, &d.Barrier); err != nil {
			return nil, fmt.Errorf("store: barrier of %s: %w", r.WorkloadID, err)
		}
		if d.Barrier == nil {
			d.Barrier = map[string]uint64{}
		}
		e.Targets[identity.FromUUID(r.WorkloadID)] = d
	}
	index, err := t.q.ListLabelSelectorIndex(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: listing label index: %w", err)
	}
	for _, r := range index {
		e.AddIndex(compiler.IndexEntry{Label: compiler.Label{Key: r.Key, Value: r.Value}, IndexRef: compiler.IndexRef{Kind: compiler.IndexKind(r.SelectorKind), Ref: r.SelectorRef}})
	}
	workloads, err := t.q.ListRenderBasisWorkloads(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: listing workload basis: %w", err)
	}
	for _, r := range workloads {
		b := &compiler.WorkloadBasis{Addresses: r.Addresses, Mode: innerwallv1.EnforcementMode(r.Mode)}
		if err := json.Unmarshal(r.Labels, &b.Labels); err != nil {
			return nil, fmt.Errorf("store: basis labels of %s: %w", r.WorkloadID, err)
		}
		if len(b.Addresses) == 0 {
			b.Addresses = nil
		}
		e.Workloads[identity.FromUUID(r.WorkloadID)] = b
	}
	authored, err := t.q.ListRenderBasisAuthored(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: listing authored basis: %w", err)
	}
	for _, r := range authored {
		b := &compiler.AuthoredBasis{Digest: r.Digest}
		if r.Scope != nil {
			if b.Scope, err = decodeSelector(r.Scope); err != nil {
				return nil, fmt.Errorf("store: basis scope of %s: %w", r.ID, err)
			}
		}
		e.Authored[compiler.AuthoredKey{Kind: compiler.AuthoredKind(r.Kind), ID: r.ID}] = b
	}
	counters, err := t.q.ListRenderCounters(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: reading render counters: %w", err)
	}
	for _, g := range counters {
		e.GenerationHigh = uint64(g) //nolint:gosec // non-negative by construction
	}
	return e, nil
}

// SaveEffective implements compiler.Tx. Rows that go are deleted before
// rows that come are written.
func (t *renderTx) SaveEffective(ctx context.Context, ch *compiler.EffectiveChange, now time.Time) error {
	next := ch.Next
	for _, id := range ch.TargetsDeleted {
		if err := t.q.DeleteTargetDesiredState(ctx, db.DeleteTargetDesiredStateParams{WorkloadID: id.UUID(), Direction: inbound}); err != nil {
			return fmt.Errorf("store: deleting desired state: %w", err)
		}
	}
	for _, id := range ch.SegmentsDeleted {
		if err := t.q.DeleteSegment(ctx, id); err != nil {
			return fmt.Errorf("store: deleting segment: %w", err)
		}
	}
	for _, id := range ch.SetsDeleted {
		if err := t.q.DeletePeerSet(ctx, id); err != nil {
			return fmt.Errorf("store: deleting peer set: %w", err)
		}
	}
	for _, en := range ch.IndexRemoved {
		if err := t.q.DeleteLabelSelectorIndexEntry(ctx, db.DeleteLabelSelectorIndexEntryParams{Key: en.Key, Value: en.Value, SelectorKind: int32(en.Kind), SelectorRef: en.Ref}); err != nil {
			return fmt.Errorf("store: deleting label index entry: %w", err)
		}
	}
	for _, id := range ch.SetsUpserted {
		if err := t.saveSet(ctx, next.Sets[id]); err != nil {
			return err
		}
	}
	for _, id := range ch.SegmentsInserted {
		if err := t.q.InsertSegment(ctx, db.InsertSegmentParams{ID: id, Content: string(next.Segments[id].Content())}); err != nil {
			return fmt.Errorf("store: inserting segment: %w", err)
		}
	}
	for _, id := range ch.TargetsUpserted {
		d := next.Targets[id]
		barrier, err := json.Marshal(d.Barrier)
		if err != nil {
			return fmt.Errorf("store: encoding barrier: %w", err)
		}
		if err := t.q.UpsertTargetDesiredState(ctx, db.UpsertTargetDesiredStateParams{
			WorkloadID: id.UUID(), Direction: inbound, Revision: int64(d.Revision), SegmentIds: nonNil(d.Segments), //nolint:gosec // revisions are small
			Mode: int32(d.Mode), Barrier: barrier, RenderedAt: now,
		}); err != nil {
			return fmt.Errorf("store: saving desired state: %w", err)
		}
	}
	for _, en := range ch.IndexAdded {
		if err := t.q.InsertLabelSelectorIndexEntry(ctx, db.InsertLabelSelectorIndexEntryParams{Key: en.Key, Value: en.Value, SelectorKind: int32(en.Kind), SelectorRef: en.Ref}); err != nil {
			return fmt.Errorf("store: inserting label index entry: %w", err)
		}
	}
	for _, id := range ch.WorkloadsDeleted {
		if err := t.q.DeleteRenderBasisWorkload(ctx, id.UUID()); err != nil {
			return fmt.Errorf("store: deleting workload basis: %w", err)
		}
	}
	for _, id := range ch.WorkloadsUpserted {
		b := next.Workloads[id]
		labels, err := json.Marshal(nonNilMap(b.Labels))
		if err != nil {
			return fmt.Errorf("store: encoding basis labels: %w", err)
		}
		if err := t.q.UpsertRenderBasisWorkload(ctx, db.UpsertRenderBasisWorkloadParams{WorkloadID: id.UUID(), Labels: labels, Addresses: nonNil(b.Addresses), Mode: int32(b.Mode)}); err != nil {
			return fmt.Errorf("store: saving workload basis: %w", err)
		}
	}
	for _, k := range ch.AuthoredDeleted {
		if err := t.q.DeleteRenderBasisAuthored(ctx, db.DeleteRenderBasisAuthoredParams{Kind: int32(k.Kind), ID: k.ID}); err != nil {
			return fmt.Errorf("store: deleting authored basis: %w", err)
		}
	}
	for _, k := range ch.AuthoredUpserted {
		b := next.Authored[k]
		var scope []byte
		if b.Scope != nil {
			var err error
			if scope, err = json.Marshal(map[string][]string(b.Scope)); err != nil {
				return fmt.Errorf("store: encoding basis scope: %w", err)
			}
		}
		if err := t.q.UpsertRenderBasisAuthored(ctx, db.UpsertRenderBasisAuthoredParams{Kind: int32(k.Kind), ID: k.ID, Digest: b.Digest, Scope: scope}); err != nil {
			return fmt.Errorf("store: saving authored basis: %w", err)
		}
	}
	if ch.GenerationAdvanced {
		if err := t.q.SaveRenderCounters(ctx, int64(next.GenerationHigh)); err != nil { //nolint:gosec // generations are small
			return fmt.Errorf("store: saving render counters: %w", err)
		}
	}
	// Announced in the transaction, so a listener hears of each change
	// only once it has committed: the sets first, then the targets.
	for _, id := range ch.SetsUpserted {
		if err := t.announce(ctx, setAnnouncement(id, next.Sets[id].Generation)); err != nil {
			return err
		}
	}
	for _, id := range ch.TargetsUpserted {
		if err := t.announce(ctx, targetAnnouncement(id, next.Targets[id].Revision)); err != nil {
			return err
		}
	}
	return nil
}

func (t *renderTx) announce(ctx context.Context, payload string) error {
	if err := t.q.NotifyPolicyChanged(ctx, db.NotifyPolicyChangedParams{Channel: PolicyChannel, Payload: payload}); err != nil {
		return fmt.Errorf("store: announcing change: %w", err)
	}
	return nil
}

func (t *renderTx) saveSet(ctx context.Context, s *compiler.PeerSet) error {
	p := db.UpsertPeerSetParams{
		ID: s.ID, Kind: int32(s.Identity.Kind), ObserverDomain: s.Identity.ObserverDomain,
		ElementType: int32(s.Identity.Element), Reach: int32(s.Identity.Reach), Generation: int64(s.Generation), //nolint:gosec // generations are small
	}
	switch s.Identity.Kind {
	case compiler.SetSelector:
		sel := s.Identity.Selector
		if sel == nil {
			sel = policy.Selector{}
		}
		b, err := json.Marshal(map[string][]string(sel))
		if err != nil {
			return fmt.Errorf("store: encoding set selector: %w", err)
		}
		p.Selector = b
	case compiler.SetAddressGroup:
		id := s.Identity.AddressGroupID
		p.AddressGroupID = &id
	case compiler.SetPrefixes:
		p.Prefixes = nonNil(s.Identity.Prefixes)
	}
	if err := t.q.UpsertPeerSet(ctx, p); err != nil {
		return fmt.Errorf("store: saving peer set: %w", err)
	}
	if err := t.q.DeletePeerSetMembers(ctx, s.ID); err != nil {
		return fmt.Errorf("store: clearing peer set members: %w", err)
	}
	if len(s.Members) > 0 {
		if err := t.q.InsertPeerSetMembers(ctx, db.InsertPeerSetMembersParams{SetID: s.ID, Elements: s.Members}); err != nil {
			return fmt.Errorf("store: saving peer set members: %w", err)
		}
	}
	return nil
}

func decodeSelector(b []byte) (policy.Selector, error) {
	var sel map[string][]string
	if err := json.Unmarshal(b, &sel); err != nil {
		return nil, err
	}
	if sel == nil {
		sel = map[string][]string{}
	}
	for k, v := range sel {
		if v == nil {
			sel[k] = []string{}
		}
	}
	return policy.Selector(sel), nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}
