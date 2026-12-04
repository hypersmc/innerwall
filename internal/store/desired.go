package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/innerwall-dev/innerwall/internal/compiler"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/store/db"
)

// What a sync stream sends and what the rendered-policy read resolves,
// read by id rather than whole (ADR-0024 decision 7): one target's
// desired state, and the segments and sets it names.

// GetTarget returns the inbound desired state of one workload with every
// segment it names and every set those segments reference, read from one
// snapshot, so each set is at or above the floor the barrier names; nil
// when no desired state is persisted.
func (s *Store) GetTarget(ctx context.Context, id identity.WorkloadID) (*compiler.Target, error) {
	var out *compiler.Target
	err := s.readTx(ctx, func(q *db.Queries) error {
		d, _, err := targetDesired(ctx, q, id)
		if err != nil || d == nil {
			return err
		}
		segs, err := segmentsByID(ctx, q, d.Segments)
		if err != nil {
			return err
		}
		sets, err := peerSetsByID(ctx, q, compiler.SetsOf(segs))
		if err != nil {
			return err
		}
		out = &compiler.Target{Desired: d, Segments: segs, Sets: sets}
		return nil
	})
	return out, err
}

// GetPeerSets returns the sets of ids that are persisted, each with its
// members and generation, read from one snapshot so they agree.
func (s *Store) GetPeerSets(ctx context.Context, ids []string) (map[string]*compiler.PeerSet, error) {
	var out map[string]*compiler.PeerSet
	err := s.readTx(ctx, func(q *db.Queries) error {
		var err error
		out, err = peerSetsByID(ctx, q, ids)
		return err
	})
	return out, err
}

// GetWorkloadPolicy returns the rendered policy of one workload: its
// inbound desired state's segments joined with the sets they reference,
// at a version equal to the desired revision. It is nil when no desired
// state is persisted.
func (s *Store) GetWorkloadPolicy(ctx context.Context, id identity.WorkloadID) (*innerwallv1.WorkloadPolicy, error) {
	t, err := s.GetTarget(ctx, id)
	if err != nil || t == nil {
		return nil, err
	}
	p := compiler.Join(&compiler.Effective{Segments: t.Segments, Sets: t.Sets}, t.Desired)
	p.Version = t.Desired.Revision
	return p, nil
}

func targetDesired(ctx context.Context, q *db.Queries, id identity.WorkloadID) (*compiler.Desired, time.Time, error) {
	r, err := q.GetTargetDesiredState(ctx, db.GetTargetDesiredStateParams{WorkloadID: id.UUID(), Direction: inbound})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("store: reading desired state: %w", err)
	}
	d := &compiler.Desired{Revision: uint64(r.Revision), Segments: r.SegmentIds, Mode: innerwallv1.EnforcementMode(r.Mode)} //nolint:gosec // non-negative by construction
	if err := json.Unmarshal(r.Barrier, &d.Barrier); err != nil {
		return nil, time.Time{}, fmt.Errorf("store: barrier of %s: %w", id, err)
	}
	if d.Barrier == nil {
		d.Barrier = map[string]uint64{}
	}
	return d, r.RenderedAt, nil
}

func segmentsByID(ctx context.Context, q *db.Queries, ids []string) (map[string]*compiler.Segment, error) {
	out := make(map[string]*compiler.Segment, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.ListSegmentsByID(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("store: reading segments: %w", err)
	}
	for _, r := range rows {
		seg, err := compiler.ParseSegment(r.ID, []byte(r.Content))
		if err != nil {
			return nil, fmt.Errorf("store: segment %s: %w", r.ID, err)
		}
		out[r.ID] = seg
	}
	return out, nil
}

func peerSetsByID(ctx context.Context, q *db.Queries, ids []string) (map[string]*compiler.PeerSet, error) {
	out := make(map[string]*compiler.PeerSet, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.ListPeerSetsByID(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("store: reading peer sets: %w", err)
	}
	for _, r := range rows {
		ps := &compiler.PeerSet{ID: r.ID, Generation: uint64(r.Generation), Identity: compiler.SetIdentity{ //nolint:gosec // non-negative by construction
			Kind: compiler.SetKind(r.Kind), ObserverDomain: r.ObserverDomain,
			Element: compiler.ElementType(r.ElementType), Reach: compiler.Reach(r.Reach), Prefixes: r.Prefixes,
		}}
		if r.AddressGroupID != nil {
			ps.Identity.AddressGroupID = *r.AddressGroupID
		}
		if r.Selector != nil {
			if ps.Identity.Selector, err = decodeSelector(r.Selector); err != nil {
				return nil, fmt.Errorf("store: selector of set %s: %w", r.ID, err)
			}
		}
		out[r.ID] = ps
	}
	members, err := q.ListPeerSetMembersByID(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("store: reading peer set members: %w", err)
	}
	for _, m := range members {
		if ps, ok := out[m.SetID]; ok {
			ps.Members = append(ps.Members, m.Element)
		}
	}
	// The database orders text by its collation; members are compared in
	// byte order.
	for _, ps := range out {
		sort.Strings(ps.Members)
	}
	return out, nil
}
