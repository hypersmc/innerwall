package store

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/registry"
	"github.com/innerwall-dev/innerwall/internal/store/db"
)

var _ registry.Store = (*Store)(nil)

// ListWorkloads implements registry.Store.
func (s *Store) ListWorkloads(ctx context.Context) ([]registry.Workload, error) {
	return listWorkloads(ctx, s.q)
}

func listWorkloads(ctx context.Context, q *db.Queries) ([]registry.Workload, error) {
	rows, err := q.ListWorkloads(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: listing workloads: %w", err)
	}
	labels, err := q.ListAllWorkloadLabels(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: listing workload labels: %w", err)
	}
	addrs, err := q.ListAllWorkloadAddresses(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: listing workload addresses: %w", err)
	}
	labelIndex := map[uuid.UUID][]registry.Label{}
	for _, l := range labels {
		labelIndex[l.WorkloadID] = append(labelIndex[l.WorkloadID], registry.Label{Key: l.Key, Value: l.Value})
	}
	addrIndex := map[uuid.UUID][]netip.Addr{}
	for _, a := range addrs {
		if addr, err := netip.ParseAddr(a.Address); err == nil {
			addrIndex[a.WorkloadID] = append(addrIndex[a.WorkloadID], addr)
		}
	}
	out := make([]registry.Workload, 0, len(rows))
	for i := range rows {
		w, err := workloadFromRow(&rows[i], labelIndex[rows[i].ID], addrIndex[rows[i].ID])
		if err != nil {
			return nil, err
		}
		out = append(out, *w)
	}
	return out, nil
}

func workloadFromRow(row *db.Workload, labels []registry.Label, addrs []netip.Addr) (*registry.Workload, error) {
	w := &registry.Workload{
		ID:                     identity.FromUUID(row.ID),
		Hostname:               row.Hostname,
		Labels:                 labels,
		Mode:                   innerwallv1.EnforcementMode(row.Mode),
		Addresses:              addrs,
		Agent:                  registry.AgentInfo{Version: row.AgentVersion, Capabilities: row.AgentCapabilities},
		EnrolledAt:             row.EnrolledAt,
		LastSeenAt:             row.LastSeenAt,
		SyncState:              innerwallv1.SyncState(row.SyncState),
		AppliedVersion:         uint64(row.AppliedPolicyVersion), //nolint:gosec // non-negative by construction
		SyncError:              row.SyncError,
		DroppedFlowRecords:     uint64(row.DroppedFlowRecords), //nolint:gosec // non-negative by construction
		SourceOverruns:         uint64(row.SourceOverruns),     //nolint:gosec // non-negative by construction
		CredentialRenewalError: row.CredentialRenewalError,
		CredentialSerial:       row.CredentialSerial,
		CredentialExpiresAt:    row.CredentialExpiresAt,
		LastSnapshotSentAt:     row.LastSnapshotSentAt,
		LastAckedAt:            row.LastAckedAt,
		LastApplyFailedAt:      row.LastApplyFailedAt,
		OwnedTable:             innerwallv1.OwnedTableState(row.OwnedTableState),
		OwnedTableAbsentSince:  row.OwnedTableAbsentSince,
		LastFlowReportAt:       row.LastFlowReportAt,
		RetiredAt:              row.RetiredAt,
	}
	if labels == nil {
		w.Labels = []registry.Label{}
	}
	if row.LateRenewalAt != nil && row.LateRenewalExpiredAt != nil {
		w.LateRenewal = &registry.LateRenewal{RenewedAt: *row.LateRenewalAt, ExpiredAt: *row.LateRenewalExpiredAt}
	}
	if row.PresentedCredentialSerial != nil && row.PresentedCredentialExpiresAt != nil {
		w.PresentedCredential = &registry.PresentedCredential{Serial: *row.PresentedCredentialSerial, ExpiresAt: *row.PresentedCredentialExpiresAt}
	}
	if row.SyncRefusal != 0 && row.SyncRefusedAt != nil {
		w.Refusal = &registry.SyncRefusal{Kind: registry.RefusalKind(row.SyncRefusal), At: *row.SyncRefusedAt, Features: row.SyncRefusedFeatures}
		if w.Refusal.Features == nil {
			w.Refusal.Features = []string{}
		}
		if row.SyncRefusedAgentContract.Valid && row.SyncRefusedControlPlaneContract.Valid {
			w.Refusal.AgentContract = uint32(row.SyncRefusedAgentContract.Int64)               //nolint:gosec // written from a uint32
			w.Refusal.ControlPlaneContract = uint32(row.SyncRefusedControlPlaneContract.Int64) //nolint:gosec // written from a uint32
		}
	}
	if row.ClockSkewOffsetMs.Valid && row.ClockSkewObservedAt != nil {
		w.ClockSkew = &registry.ClockSkew{Offset: time.Duration(row.ClockSkewOffsetMs.Int64) * time.Millisecond, ObservedAt: *row.ClockSkewObservedAt, Current: row.ClockSkewCurrent}
	}
	if len(row.Facts) > 0 {
		w.Facts = &innerwallv1.HostFacts{}
		if err := proto.Unmarshal(row.Facts, w.Facts); err != nil {
			return nil, fmt.Errorf("store: parsing facts of %s: %w", row.ID, err)
		}
	}
	return w, nil
}

// LookupWorkload implements registry.Store.
func (s *Store) LookupWorkload(ctx context.Context, id identity.WorkloadID) (*registry.Workload, error) {
	row, err := s.q.GetWorkload(ctx, id.UUID())
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, registry.ErrWorkloadUnknown
	}
	if err != nil {
		return nil, fmt.Errorf("store: looking up workload: %w", err)
	}
	labelRows, err := s.q.ListWorkloadLabels(ctx, row.ID)
	if err != nil {
		return nil, fmt.Errorf("store: listing workload labels: %w", err)
	}
	labels := make([]registry.Label, 0, len(labelRows))
	for _, l := range labelRows {
		labels = append(labels, registry.Label{Key: l.Key, Value: l.Value})
	}
	addrRows, err := s.q.ListWorkloadAddresses(ctx, row.ID)
	if err != nil {
		return nil, fmt.Errorf("store: listing workload addresses: %w", err)
	}
	addrs := make([]netip.Addr, 0, len(addrRows))
	for _, a := range addrRows {
		if addr, err := netip.ParseAddr(a); err == nil {
			addrs = append(addrs, addr)
		}
	}
	return workloadFromRow(&row, labels, addrs)
}

// ListListeningServices implements registry.Store.
func (s *Store) ListListeningServices(ctx context.Context, id identity.WorkloadID) ([]registry.ListeningService, error) {
	rows, err := s.q.ListWorkloadListeningServices(ctx, id.UUID())
	if err != nil {
		return nil, fmt.Errorf("store: listing listening services: %w", err)
	}
	out := make([]registry.ListeningService, 0, len(rows))
	for _, r := range rows {
		out = append(out, registry.ListeningService{Protocol: innerwallv1.Protocol(r.Protocol), Port: uint32(r.Port), ProcessName: r.ProcessName, ProcessPath: r.ProcessPath}) //nolint:gosec // ports are non-negative
	}
	return out, nil
}

// SetWorkloadLabels implements registry.Store.
func (s *Store) SetWorkloadLabels(ctx context.Context, id identity.WorkloadID, labels []registry.Label) error {
	return s.ReplaceWorkloadLabels(ctx, id, labels, "")
}

// ReplaceWorkloadLabels implements fleet.Store: the labels are replaced
// only when they still hold the version the caller read (empty for an
// unconditional write), judged inside the transaction on the rows as they
// stand.
func (s *Store) ReplaceWorkloadLabels(ctx context.Context, id identity.WorkloadID, labels []registry.Label, expect string) error {
	return s.tx(ctx, func(q *db.Queries) error {
		// The row lock serializes the write with a retirement: one
		// committed first is seen here, and a retired workload's labels
		// stay as they stood (ADR-0023).
		row, err := q.LockWorkload(ctx, id.UUID())
		if errors.Is(err, pgx.ErrNoRows) {
			return registry.ErrWorkloadUnknown
		} else if err != nil {
			return fmt.Errorf("store: looking up workload: %w", err)
		}
		if row.RetiredAt != nil {
			return &registry.RetiredError{ID: id, RetiredAt: *row.RetiredAt}
		}
		if expect != "" {
			rows, err := q.ListWorkloadLabels(ctx, id.UUID())
			if err != nil {
				return fmt.Errorf("store: listing workload labels: %w", err)
			}
			current := make([]registry.Label, 0, len(rows))
			for _, l := range rows {
				current = append(current, registry.Label{Key: l.Key, Value: l.Value})
			}
			if v := registry.LabelsVersion(current); v != expect {
				return &registry.LabelsVersionError{Current: v}
			}
		}
		if err := q.DeleteWorkloadLabels(ctx, id.UUID()); err != nil {
			return fmt.Errorf("store: replacing labels: %w", err)
		}
		for _, l := range labels {
			if err := q.AddWorkloadLabel(ctx, db.AddWorkloadLabelParams{WorkloadID: id.UUID(), Key: l.Key, Value: l.Value}); err != nil {
				return fmt.Errorf("store: adding label: %w", err)
			}
		}
		return nil
	})
}

// SetWorkloadMode implements registry.Store.
func (s *Store) SetWorkloadMode(ctx context.Context, id identity.WorkloadID, mode innerwallv1.EnforcementMode) error {
	n, err := s.q.SetWorkloadMode(ctx, db.SetWorkloadModeParams{ID: id.UUID(), Mode: int32(mode)})
	if err != nil {
		return fmt.Errorf("store: setting mode: %w", err)
	}
	if n == 0 {
		return registry.ErrWorkloadUnknown
	}
	return nil
}

// RecordFacts implements registry.Store.
func (s *Store) RecordFacts(ctx context.Context, id identity.WorkloadID, facts *innerwallv1.HostFacts, now time.Time) (bool, error) {
	changed := false
	err := s.tx(ctx, func(q *db.Queries) error {
		var factBytes []byte
		if facts != nil {
			b, err := proto.MarshalOptions{Deterministic: true}.Marshal(facts)
			if err != nil {
				return fmt.Errorf("store: encoding facts: %w", err)
			}
			factBytes = b
		}
		n, err := q.RecordWorkloadInventory(ctx, db.RecordWorkloadInventoryParams{ID: id.UUID(), Facts: factBytes, Hostname: facts.GetHostname(), LastSeenAt: &now})
		if err != nil {
			return fmt.Errorf("store: recording facts: %w", err)
		}
		if n == 0 {
			return absent(ctx, q, id)
		}
		old, err := q.ListWorkloadAddresses(ctx, id.UUID())
		if err != nil {
			return fmt.Errorf("store: listing addresses: %w", err)
		}
		current := registry.AddressesFromFacts(facts)
		if sameAddresses(old, current) {
			return nil
		}
		changed = true
		if err := q.DeleteWorkloadAddresses(ctx, id.UUID()); err != nil {
			return fmt.Errorf("store: replacing addresses: %w", err)
		}
		for _, a := range current {
			if err := q.AddWorkloadAddress(ctx, db.AddWorkloadAddressParams{WorkloadID: id.UUID(), Address: a.String()}); err != nil {
				return fmt.Errorf("store: adding address: %w", err)
			}
		}
		return nil
	})
	return changed, err
}

// RecordListeningServices implements registry.Store.
func (s *Store) RecordListeningServices(ctx context.Context, id identity.WorkloadID, services []registry.ListeningService, now time.Time) error {
	return s.tx(ctx, func(q *db.Queries) error {
		n, err := q.RecordWorkloadHeartbeatSeen(ctx, db.RecordWorkloadHeartbeatSeenParams{ID: id.UUID(), LastSeenAt: &now})
		if err != nil {
			return fmt.Errorf("store: refreshing last seen: %w", err)
		}
		if n == 0 {
			return absent(ctx, q, id)
		}
		if err := q.DeleteWorkloadListeningServices(ctx, id.UUID()); err != nil {
			return fmt.Errorf("store: replacing listening services: %w", err)
		}
		for _, svc := range services {
			if err := q.AddWorkloadListeningService(ctx, db.AddWorkloadListeningServiceParams{
				WorkloadID: id.UUID(), Protocol: int32(svc.Protocol), Port: int32(svc.Port), ProcessName: svc.ProcessName, ProcessPath: svc.ProcessPath, //nolint:gosec // ports fit
			}); err != nil {
				return fmt.Errorf("store: adding listening service: %w", err)
			}
		}
		return nil
	})
}

// sameAddresses compares the persisted textual addresses (sorted by the
// query) with the derived set (sorted by AddressesFromFacts).
func sameAddresses(old []string, current []netip.Addr) bool {
	if len(old) != len(current) {
		return false
	}
	seen := make(map[string]struct{}, len(old))
	for _, a := range old {
		seen[a] = struct{}{}
	}
	for _, a := range current {
		if _, ok := seen[a.String()]; !ok {
			return false
		}
	}
	return true
}

// RecordAgent implements registry.Store.
func (s *Store) RecordAgent(ctx context.Context, id identity.WorkloadID, agent registry.AgentInfo, appliedVersion uint64, presented *registry.PresentedCredential, now time.Time) error {
	caps := agent.Capabilities
	if caps == nil {
		caps = []string{}
	}
	params := db.RecordWorkloadAgentParams{
		ID: id.UUID(), AgentVersion: agent.Version, AgentCapabilities: caps,
		AppliedPolicyVersion: int64(appliedVersion), LastSeenAt: &now, //nolint:gosec // versions are small
	}
	if presented != nil {
		params.PresentedSerial, params.PresentedExpiresAt = &presented.Serial, &presented.ExpiresAt
	}
	n, err := s.q.RecordWorkloadAgent(ctx, params)
	if err != nil {
		return fmt.Errorf("store: recording agent: %w", err)
	}
	if n == 0 {
		return absent(ctx, s.q, id)
	}
	return nil
}

// RecordClockReading implements ingest.ClockRecorder: a skewed reading's
// offset and instant, or the end of a current skew.
func (s *Store) RecordClockReading(ctx context.Context, id identity.WorkloadID, offset time.Duration, skewed bool, receivedAt time.Time) error {
	if err := s.q.RecordWorkloadClockReading(ctx, db.RecordWorkloadClockReadingParams{
		ID: id.UUID(), Skewed: skewed, OffsetMs: offset.Milliseconds(), ObservedAt: receivedAt,
	}); err != nil {
		return fmt.Errorf("store: recording clock reading: %w", err)
	}
	return nil
}

// RecordFlowReport implements ingest.ReportRecorder: the receipt of one
// flow report, never moved backwards. It returns the receipt it replaced,
// nil for the first ever, with the agent process the latest heartbeat
// proved running (nil before any heartbeat recorded one), and advanced
// false when this one was stale and replaced nothing. The statement locks
// the workload's row, so of two concurrent reports one sees the other's
// receipt as prev, never the one before: a silence between consecutive
// receipts is derived exactly once, against the heartbeat pair as it
// stood when the lock was taken.
func (s *Store) RecordFlowReport(ctx context.Context, id identity.WorkloadID, receivedAt time.Time) (prev *time.Time, proc *registry.AgentProcess, advanced bool, err error) {
	rows, err := s.q.RecordWorkloadFlowReport(ctx, db.RecordWorkloadFlowReportParams{ID: id.UUID(), ReceivedAt: &receivedAt})
	if err != nil {
		return nil, nil, false, fmt.Errorf("store: recording flow report: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil, false, nil
	}
	row := rows[0]
	if row.StartedAt != nil && row.HeartbeatAt != nil {
		proc = &registry.AgentProcess{StartedAt: *row.StartedAt, HeartbeatAt: *row.HeartbeatAt}
	}
	return row.Prev, proc, true, nil
}

// RecordHeartbeat implements registry.Store.
func (s *Store) RecordHeartbeat(ctx context.Context, id identity.WorkloadID, hb registry.Heartbeat, now time.Time) error {
	started := now.Add(-hb.Uptime)
	n, err := s.q.RecordWorkloadHeartbeat(ctx, db.RecordWorkloadHeartbeatParams{
		ID: id.UUID(), LastSeenAt: &now, DroppedFlowRecords: int64(hb.DroppedFlowRecords), CredentialRenewalError: hb.RenewalError, //nolint:gosec // counters
		SourceOverruns: int64(hb.SourceOverruns), OwnedTableState: ownedTableState(hb.OwnedTable), //nolint:gosec // counters
		AgentStartedAt: &started,
	})
	if err != nil {
		return fmt.Errorf("store: recording heartbeat: %w", err)
	}
	if n == 0 {
		return absent(ctx, s.q, id)
	}
	return nil
}

// ownedTableState is the stored number of a reported state; a value the
// schema does not know is stored as unknown, which leaves the recorded
// state as it was.
func ownedTableState(st innerwallv1.OwnedTableState) int16 {
	switch st {
	case innerwallv1.OwnedTableState_OWNED_TABLE_STATE_PRESENT:
		return 1
	case innerwallv1.OwnedTableState_OWNED_TABLE_STATE_ABSENT:
		return 2
	case innerwallv1.OwnedTableState_OWNED_TABLE_STATE_UNSPECIFIED:
		return 0
	default:
		return 0
	}
}

// SetSyncState implements registry.Store.
func (s *Store) SetSyncState(ctx context.Context, id identity.WorkloadID, state innerwallv1.SyncState, detail string, now time.Time) error {
	n, err := s.q.SetWorkloadSyncState(ctx, db.SetWorkloadSyncStateParams{ID: id.UUID(), SyncState: int32(state), SyncError: detail, LastSeenAt: &now})
	if err != nil {
		return fmt.Errorf("store: setting sync state: %w", err)
	}
	if n == 0 {
		return registry.ErrWorkloadUnknown
	}
	return nil
}

// RecordStreamOpen implements registry.Store.
func (s *Store) RecordStreamOpen(ctx context.Context, id identity.WorkloadID, stream uuid.UUID, now time.Time) error {
	n, err := s.q.RecordWorkloadStreamOpen(ctx, db.RecordWorkloadStreamOpenParams{
		ID: id.UUID(), SyncState: int32(innerwallv1.SyncState_SYNC_STATE_PENDING), SyncStreamID: stream, LastSeenAt: &now,
	})
	if err != nil {
		return fmt.Errorf("store: recording stream open: %w", err)
	}
	if n == 0 {
		return registry.ErrWorkloadUnknown
	}
	return nil
}

// MarkStreamOffline implements registry.Store. A mark that wrote no row
// found the workload unknown, or found the record naming a newer stream,
// and the two are told apart by whether the workload exists.
func (s *Store) MarkStreamOffline(ctx context.Context, id identity.WorkloadID, stream uuid.UUID, now time.Time) (bool, error) {
	n, err := s.q.MarkWorkloadStreamOffline(ctx, db.MarkWorkloadStreamOfflineParams{
		ID: id.UUID(), SyncState: int32(innerwallv1.SyncState_SYNC_STATE_OFFLINE), SyncStreamID: stream, LastSeenAt: &now,
	})
	if err != nil {
		return false, fmt.Errorf("store: marking stream offline: %w", err)
	}
	if n > 0 {
		return true, nil
	}
	if _, err := s.q.GetWorkloadRetiredAt(ctx, id.UUID()); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, registry.ErrWorkloadUnknown
		}
		return false, fmt.Errorf("store: looking up workload: %w", err)
	}
	return false, nil
}

// RecordApplied implements registry.Store.
func (s *Store) RecordApplied(ctx context.Context, id identity.WorkloadID, version uint64, state innerwallv1.SyncState, now time.Time) error {
	n, err := s.q.RecordWorkloadApplied(ctx, db.RecordWorkloadAppliedParams{ID: id.UUID(), AppliedPolicyVersion: int64(version), SyncState: int32(state), LastSeenAt: &now}) //nolint:gosec // versions are small
	if err != nil {
		return fmt.Errorf("store: recording applied version: %w", err)
	}
	if n == 0 {
		return absent(ctx, s.q, id)
	}
	return nil
}

// RecordApplyFailed implements registry.Store.
func (s *Store) RecordApplyFailed(ctx context.Context, id identity.WorkloadID, detail string, now time.Time) error {
	n, err := s.q.RecordWorkloadApplyFailed(ctx, db.RecordWorkloadApplyFailedParams{ID: id.UUID(), SyncState: int32(innerwallv1.SyncState_SYNC_STATE_DEGRADED), SyncError: detail, LastSeenAt: &now})
	if err != nil {
		return fmt.Errorf("store: recording failed apply: %w", err)
	}
	if n == 0 {
		return absent(ctx, s.q, id)
	}
	return nil
}

// RecordContractRefused implements registry.Store.
func (s *Store) RecordContractRefused(ctx context.Context, id identity.WorkloadID, agentContract, controlPlaneContract uint32, detail string, now time.Time) error {
	n, err := s.q.RecordWorkloadContractRefused(ctx, db.RecordWorkloadContractRefusedParams{
		ID: id.UUID(), SyncState: int32(innerwallv1.SyncState_SYNC_STATE_DEGRADED), SyncError: detail, RefusedAt: &now,
		AgentContract: int64(agentContract), ControlPlaneContract: int64(controlPlaneContract),
	})
	if err != nil {
		return fmt.Errorf("store: recording contract version refusal: %w", err)
	}
	if n == 0 {
		return absent(ctx, s.q, id)
	}
	return nil
}

// RecordPolicyIncompatible implements registry.Store.
func (s *Store) RecordPolicyIncompatible(ctx context.Context, id identity.WorkloadID, features []string, detail string, now time.Time) error {
	if features == nil {
		features = []string{}
	}
	n, err := s.q.RecordWorkloadPolicyIncompatible(ctx, db.RecordWorkloadPolicyIncompatibleParams{
		ID: id.UUID(), SyncState: int32(innerwallv1.SyncState_SYNC_STATE_DEGRADED), SyncError: detail, RefusedAt: &now, Features: features,
	})
	if err != nil {
		return fmt.Errorf("store: recording incompatible policy: %w", err)
	}
	if n == 0 {
		return absent(ctx, s.q, id)
	}
	return nil
}

// RecordSnapshotSent implements registry.Store.
func (s *Store) RecordSnapshotSent(ctx context.Context, id identity.WorkloadID, at time.Time) error {
	n, err := s.q.RecordWorkloadSnapshotSent(ctx, db.RecordWorkloadSnapshotSentParams{ID: id.UUID(), LastSnapshotSentAt: &at})
	if err != nil {
		return fmt.Errorf("store: recording snapshot sent: %w", err)
	}
	if n == 0 {
		return registry.ErrWorkloadUnknown
	}
	return nil
}

// absent says why a write to id that is conditioned on the workload being
// active found no row: it is not registered, or it was retired, and when.
func absent(ctx context.Context, q *db.Queries, id identity.WorkloadID) error {
	at, err := q.GetWorkloadRetiredAt(ctx, id.UUID())
	if errors.Is(err, pgx.ErrNoRows) {
		return registry.ErrWorkloadUnknown
	}
	if err != nil {
		return fmt.Errorf("store: looking up workload: %w", err)
	}
	if at != nil {
		return &registry.RetiredError{ID: id, RetiredAt: *at}
	}
	return registry.ErrWorkloadUnknown
}
