package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/innerwall-dev/innerwall/internal/compiler"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/readmodel"
	"github.com/innerwall-dev/innerwall/internal/registry"
	"github.com/innerwall-dev/innerwall/internal/store/db"
)

// The reported effective state of each target (ADR-0024 decision 6),
// stored as the agent sent it: scalar fields as columns, lists as JSON
// arrays of the plain records below. Field names are fixed here, apart
// from the Go names, so a rename never changes what is stored.

type behindFloorJSON struct {
	SetID string `json:"set_id"`
	Floor uint64 `json:"floor"`
	Held  uint64 `json:"held_generation"`
}

type installedSetJSON struct {
	SetID      string `json:"set_id"`
	Generation uint64 `json:"generation"`
}

type refusedChangeJSON struct {
	SetID string `json:"set_id"`
	From  uint64 `json:"from_generation"`
	To    uint64 `json:"to_generation"`
	Held  uint64 `json:"held_generation"`
}

type refusedJSON struct {
	Revision uint64   `json:"revision"`
	Features []string `json:"unknown_features"`
	Reason   string   `json:"reason"`
}

// reconciliationJSON is a reconciliation pass's report (ADR-0024 decision
// 11). Instants are RFC 3339 with nanoseconds, absent when unset.
type reconciliationJSON struct {
	State              int32      `json:"state"`
	Revision           uint64     `json:"revision"`
	StartedAt          *time.Time `json:"started_at,omitempty"`
	FinishedAt         *time.Time `json:"finished_at,omitempty"`
	Reason             string     `json:"reason"`
	Examined           uint64     `json:"examined"`
	Retained           uint64     `json:"retained"`
	SkippedSystem      uint64     `json:"skipped_system"`
	SkippedAmbiguous   uint64     `json:"skipped_ambiguous"`
	Revoked            uint64     `json:"revoked"`
	DeletionsAttempted uint64     `json:"deletions_attempted"`
	DeletionsSucceeded uint64     `json:"deletions_succeeded"`
	DeletionsFailed    uint64     `json:"deletions_failed"`
	RevocationsFailed  uint64     `json:"revocations_failed"`
}

func reconciliationRecord(rc *innerwallv1.Reconciliation) reconciliationJSON {
	j := reconciliationJSON{
		State: int32(rc.GetState()), Revision: rc.GetRevision(), Reason: rc.GetReason(),
		Examined: rc.GetExamined(), Retained: rc.GetRetained(), SkippedSystem: rc.GetSkippedSystem(),
		SkippedAmbiguous: rc.GetSkippedAmbiguous(), Revoked: rc.GetRevoked(),
		DeletionsAttempted: rc.GetDeletionsAttempted(), DeletionsSucceeded: rc.GetDeletionsSucceeded(), DeletionsFailed: rc.GetDeletionsFailed(),
		RevocationsFailed: rc.GetRevocationsFailed(),
	}
	if rc.GetStartedAt() != nil {
		at := rc.GetStartedAt().AsTime()
		j.StartedAt = &at
	}
	if rc.GetFinishedAt() != nil {
		at := rc.GetFinishedAt().AsTime()
		j.FinishedAt = &at
	}
	return j
}

func (j reconciliationJSON) proto() *innerwallv1.Reconciliation {
	rc := &innerwallv1.Reconciliation{
		State: innerwallv1.ReconciliationState(j.State), Revision: j.Revision, Reason: j.Reason,
		Examined: j.Examined, Retained: j.Retained, SkippedSystem: j.SkippedSystem,
		SkippedAmbiguous: j.SkippedAmbiguous, Revoked: j.Revoked,
		DeletionsAttempted: j.DeletionsAttempted, DeletionsSucceeded: j.DeletionsSucceeded, DeletionsFailed: j.DeletionsFailed,
		RevocationsFailed: j.RevocationsFailed,
	}
	if j.StartedAt != nil {
		rc.StartedAt = timestamppb.New(*j.StartedAt)
	}
	if j.FinishedAt != nil {
		rc.FinishedAt = timestamppb.New(*j.FinishedAt)
	}
	return rc
}

// effectiveParams is the statement's arguments for one report, apart from
// the workload, the stream and the instant.
func effectiveParams(r registry.EffectiveReport) (db.RecordTargetEffectiveStateParams, error) {
	e := r.Effective
	in := e.GetInbound()
	behind := make([]behindFloorJSON, 0, len(in.GetSetsBehindFloor()))
	for _, b := range in.GetSetsBehindFloor() {
		behind = append(behind, behindFloorJSON{SetID: b.GetSetId(), Floor: b.GetFloor(), Held: b.GetHeldGeneration()})
	}
	installed := make([]installedSetJSON, 0, len(e.GetInstalledSets()))
	for _, s := range e.GetInstalledSets() {
		installed = append(installed, installedSetJSON{SetID: s.GetSetId(), Generation: s.GetGeneration()})
	}
	refusedChanges := make([]refusedChangeJSON, 0, len(e.GetRefusedSetChanges()))
	for _, c := range e.GetRefusedSetChanges() {
		refusedChanges = append(refusedChanges, refusedChangeJSON{SetID: c.GetSetId(), From: c.GetFromGeneration(), To: c.GetToGeneration(), Held: c.GetHeldGeneration()})
	}
	p := db.RecordTargetEffectiveStateParams{
		Target:                   e.GetTarget(),
		InboundRevision:          int64(in.GetRevision()), //nolint:gosec // revisions are small
		InboundMode:              int32(in.GetMode()),
		InboundActivation:        int32(in.GetActivation()),
		InboundReason:            in.GetReason(),
		InboundDesiredRevision:   int64(in.GetDesiredRevision()), //nolint:gosec // revisions are small
		InboundMissingSegmentIds: nonNil(in.GetMissingSegmentIds()),
		SyncState:                int32(r.State),
		SyncError:                r.Detail,
		ApplyFailed:              r.ApplyFailed,
		Committed:                r.Committed,
		Incompatible:             r.IncompatibleFeatures != nil,
		RefusedFeatures:          nonNil(r.IncompatibleFeatures),
	}
	if in.GetActivatedAt() != nil {
		at := in.GetActivatedAt().AsTime()
		p.InboundActivatedAt = &at
	}
	var err error
	if p.InboundSetsBehindFloor, err = json.Marshal(behind); err != nil {
		return p, fmt.Errorf("store: encoding sets behind floor: %w", err)
	}
	if p.InstalledSets, err = json.Marshal(installed); err != nil {
		return p, fmt.Errorf("store: encoding installed sets: %w", err)
	}
	if p.RefusedSetChanges, err = json.Marshal(refusedChanges); err != nil {
		return p, fmt.Errorf("store: encoding refused set changes: %w", err)
	}
	if rc := in.GetReconciliation(); rc != nil {
		if p.InboundReconciliation, err = json.Marshal(reconciliationRecord(rc)); err != nil {
			return p, fmt.Errorf("store: encoding reconciliation: %w", err)
		}
	}
	if est := in.GetPromotionEstimate(); est != nil {
		at := est.GetCountedAt().AsTime()
		p.InboundEstimateRevision = pgtype.Int8{Int64: int64(est.GetRevision()), Valid: true}       //nolint:gosec // revisions are small
		p.InboundEstimateRevocations = pgtype.Int8{Int64: int64(est.GetRevocations()), Valid: true} //nolint:gosec // bounded by the scan limit
		p.InboundEstimateCountedAt = &at
		p.InboundEstimateIncomplete = pgtype.Bool{Bool: est.GetIncomplete(), Valid: true}
	}
	if f := e.GetRefused(); f != nil {
		if p.Refused, err = json.Marshal(refusedJSON{Revision: f.GetRevision(), Features: nonNil(f.GetUnknownFeatures()), Reason: f.GetReason()}); err != nil {
			return p, fmt.Errorf("store: encoding refusal: %w", err)
		}
	}
	return p, nil
}

// StoredEffective is the effective state stored for one target: the
// report as the agent sent it, the stream that reported it, and when.
type StoredEffective struct {
	Effective  *innerwallv1.EffectiveState
	Stream     uuid.UUID
	ReportedAt time.Time
}

// GetEffectiveState returns the effective state stored for one target of
// a workload, or nil when none has been reported.
func (s *Store) GetEffectiveState(ctx context.Context, id identity.WorkloadID, target string) (*StoredEffective, error) {
	row, err := s.q.GetTargetEffectiveState(ctx, db.GetTargetEffectiveStateParams{WorkloadID: id.UUID(), Target: target})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: reading effective state: %w", err)
	}
	in := &innerwallv1.DirectionEffective{
		Direction:         innerwallv1.Direction_DIRECTION_INBOUND,
		Revision:          uint64(row.InboundRevision), //nolint:gosec // non-negative
		Mode:              innerwallv1.EnforcementMode(row.InboundMode),
		Activation:        innerwallv1.ActivationState(row.InboundActivation),
		Reason:            row.InboundReason,
		DesiredRevision:   uint64(row.InboundDesiredRevision), //nolint:gosec // non-negative
		MissingSegmentIds: row.InboundMissingSegmentIds,
	}
	if row.InboundActivatedAt != nil {
		in.ActivatedAt = timestamppb.New(*row.InboundActivatedAt)
	}
	var behind []behindFloorJSON
	var installed []installedSetJSON
	var refusedChanges []refusedChangeJSON
	if err := json.Unmarshal(row.InboundSetsBehindFloor, &behind); err != nil {
		return nil, fmt.Errorf("store: decoding sets behind floor: %w", err)
	}
	if err := json.Unmarshal(row.InstalledSets, &installed); err != nil {
		return nil, fmt.Errorf("store: decoding installed sets: %w", err)
	}
	if err := json.Unmarshal(row.RefusedSetChanges, &refusedChanges); err != nil {
		return nil, fmt.Errorf("store: decoding refused set changes: %w", err)
	}
	for _, b := range behind {
		in.SetsBehindFloor = append(in.SetsBehindFloor, &innerwallv1.SetBehindFloor{SetId: b.SetID, Floor: b.Floor, HeldGeneration: b.Held})
	}
	if row.InboundReconciliation != nil {
		var rc reconciliationJSON
		if err := json.Unmarshal(row.InboundReconciliation, &rc); err != nil {
			return nil, fmt.Errorf("store: decoding reconciliation: %w", err)
		}
		in.Reconciliation = rc.proto()
	}
	if row.InboundEstimateRevision.Valid && row.InboundEstimateCountedAt != nil {
		in.PromotionEstimate = &innerwallv1.PromotionEstimate{
			Revision: uint64(row.InboundEstimateRevision.Int64), CountedAt: timestamppb.New(*row.InboundEstimateCountedAt), //nolint:gosec // non-negative
			Revocations: uint64(row.InboundEstimateRevocations.Int64), Incomplete: row.InboundEstimateIncomplete.Bool, //nolint:gosec // non-negative
		}
	}
	e := &innerwallv1.EffectiveState{Target: row.Target, Inbound: in}
	for _, i := range installed {
		e.InstalledSets = append(e.InstalledSets, &innerwallv1.InstalledSet{SetId: i.SetID, Generation: i.Generation})
	}
	for _, c := range refusedChanges {
		e.RefusedSetChanges = append(e.RefusedSetChanges, &innerwallv1.RefusedSetChange{SetId: c.SetID, FromGeneration: c.From, ToGeneration: c.To, HeldGeneration: c.Held})
	}
	if row.Refused != nil {
		var f refusedJSON
		if err := json.Unmarshal(row.Refused, &f); err != nil {
			return nil, fmt.Errorf("store: decoding refusal: %w", err)
		}
		e.Refused = &innerwallv1.RefusedDesired{Revision: f.Revision, UnknownFeatures: f.Features, Reason: f.Reason}
	}
	return &StoredEffective{Effective: e, Stream: row.StreamID, ReportedAt: row.ReportedAt}, nil
}

// hostTarget is the one target a host agent programs in this release
// (ADR-0024 decision 1).
const hostTarget = "host"

// inboundReport is what one workload's agent last reported of its inbound
// direction, as the read model describes it: the effective state, and the
// reconciliation pass reported with it (nil when it carried none).
type inboundReport struct {
	effective      *readmodel.EffectiveDirection
	reconciliation *readmodel.Reconciliation
}

// inbound is the read model's direction for a workload: desired beside
// what its agent reported, nothing reported when r is nil.
func (r *inboundReport) inbound(desired *readmodel.DesiredDirection) readmodel.DirectionSync {
	d := readmodel.DirectionSync{Desired: desired}
	if r != nil {
		d.Effective, d.Reconciliation = r.effective, r.reconciliation
	}
	return d
}

// inboundEffective returns the inbound direction of the effective state
// each of ids last reported for its host target, with its reconciliation
// pass, as the read model describes them, by workload; a workload that
// has reported none is absent. Each set behind its floor carries what the
// set stands for while it is still persisted, read once for the whole
// page.
func (s *Store) inboundEffective(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]*inboundReport, error) {
	out := make(map[uuid.UUID]*inboundReport, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.q.ListTargetEffectiveStatesFor(ctx, db.ListTargetEffectiveStatesForParams{WorkloadIds: ids, Target: hostTarget})
	if err != nil {
		return nil, fmt.Errorf("store: reading effective states: %w", err)
	}
	var setIDs []string
	for i := range rows {
		r := &rows[i]
		var behind []behindFloorJSON
		if err := json.Unmarshal(r.InboundSetsBehindFloor, &behind); err != nil {
			return nil, fmt.Errorf("store: decoding sets behind floor of %s: %w", r.WorkloadID, err)
		}
		e := &readmodel.EffectiveDirection{
			ReportedAt: r.ReportedAt, Revision: uint64(r.InboundRevision), Mode: innerwallv1.EnforcementMode(r.InboundMode), //nolint:gosec // non-negative
			ActivatedAt: r.InboundActivatedAt, Activation: readmodel.ActivationOf(innerwallv1.ActivationState(r.InboundActivation)),
			Reason: r.InboundReason, HeldRevision: uint64(r.InboundDesiredRevision), //nolint:gosec // non-negative
			SetsBehindFloor: make([]readmodel.SetBehindFloor, 0, len(behind)), MissingSegmentIDs: nonNil(r.InboundMissingSegmentIds),
		}
		for _, b := range behind {
			e.SetsBehindFloor = append(e.SetsBehindFloor, readmodel.SetBehindFloor{SetID: b.SetID, Floor: b.Floor, HeldGeneration: b.Held})
			setIDs = append(setIDs, b.SetID)
		}
		rep := &inboundReport{effective: e}
		if r.InboundReconciliation != nil {
			var rc reconciliationJSON
			if err := json.Unmarshal(r.InboundReconciliation, &rc); err != nil {
				return nil, fmt.Errorf("store: decoding reconciliation of %s: %w", r.WorkloadID, err)
			}
			rep.reconciliation = readmodel.ReconciliationOf(rc.proto())
		}
		out[r.WorkloadID] = rep
	}
	if len(setIDs) == 0 {
		return out, nil
	}
	sets, err := s.q.ListPeerSetsByID(ctx, setIDs)
	if err != nil {
		return nil, fmt.Errorf("store: reading peer sets: %w", err)
	}
	peers := make(map[string]*readmodel.SetPeers, len(sets))
	for _, r := range sets {
		ident := compiler.SetIdentity{Kind: compiler.SetKind(r.Kind), Prefixes: r.Prefixes}
		if r.AddressGroupID != nil {
			ident.AddressGroupID = *r.AddressGroupID
		}
		if r.Selector != nil {
			if ident.Selector, err = decodeSelector(r.Selector); err != nil {
				return nil, fmt.Errorf("store: selector of set %s: %w", r.ID, err)
			}
		}
		p := readmodel.SetPeersOf(ident, nil)
		peers[r.ID] = &p
	}
	for _, rep := range out {
		e := rep.effective
		for i := range e.SetsBehindFloor {
			e.SetsBehindFloor[i].Peers = peers[e.SetsBehindFloor[i].SetID]
		}
	}
	return out, nil
}
