package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/readmodel"
	"github.com/innerwall-dev/innerwall/internal/registry"
	"github.com/innerwall-dev/innerwall/internal/storetest"
)

// TestAckAndApplyFailureInstants covers the two instants the sync path
// stamps when it records an acknowledgement: an applied version stamps
// the last ack, a failed apply stamps the last failure with the degraded
// state and the detail, and neither is written by anything else. Both
// read back through the registry and both read-model paths.
func TestAckAndApplyFailureInstants(t *testing.T) {
	s := storetest.Open(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	id := enrollWorkload(t, s)
	at := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)

	lookup := func() *registry.Workload {
		t.Helper()
		w, err := s.LookupWorkload(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	if w := lookup(); w.LastAckedAt != nil || w.LastApplyFailedAt != nil {
		t.Fatalf("fresh workload instants = %v / %v", w.LastAckedAt, w.LastApplyFailedAt)
	}

	// Neither a Hello nor a plain state change is an acknowledgement.
	if err := s.RecordAgent(ctx, id, registry.AgentInfo{Version: "0.3.0"}, nil, at); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSyncState(ctx, id, innerwallv1.SyncState_SYNC_STATE_PENDING, "", at); err != nil {
		t.Fatal(err)
	}
	if w := lookup(); w.LastAckedAt != nil || w.LastApplyFailedAt != nil {
		t.Fatalf("instants after Hello and state = %v / %v", w.LastAckedAt, w.LastApplyFailedAt)
	}

	// A reported effective state stamps the ack.
	stream := uuid.New()
	if err := s.RecordStreamOpen(ctx, id, stream, at); err != nil {
		t.Fatal(err)
	}
	record := func(r registry.EffectiveReport, now time.Time) {
		t.Helper()
		if written, err := s.RecordEffective(ctx, id, stream, r, now); err != nil || !written {
			t.Fatalf("recording effective state: written %v, %v", written, err)
		}
	}
	acked := at.Add(time.Minute)
	record(storetest.Committed(2), acked)
	if w := lookup(); w.LastAckedAt == nil || !w.LastAckedAt.Equal(acked) || w.LastApplyFailedAt != nil {
		t.Fatalf("after ack = %v / %v", w.LastAckedAt, w.LastApplyFailedAt)
	}

	// A failed apply stamps the failure with the degraded state and the
	// reason; the kernel still enforces revision 2.
	failed := at.Add(2 * time.Minute)
	record(storetest.ApplyFailed(2, 3, "apply refused"), failed)
	w := lookup()
	if w.LastApplyFailedAt == nil || !w.LastApplyFailedAt.Equal(failed) || !w.LastAckedAt.Equal(failed) {
		t.Fatalf("after failure = %v / %v", w.LastAckedAt, w.LastApplyFailedAt)
	}
	if w.SyncState != innerwallv1.SyncState_SYNC_STATE_DEGRADED || w.SyncError != "apply refused" || w.EffectiveRevision != 2 || !w.LastSeenAt.Equal(failed) {
		t.Fatalf("failure record = %v %q v%d seen %v", w.SyncState, w.SyncError, w.EffectiveRevision, w.LastSeenAt)
	}

	// Recovery clears the detail, advances the ack, and keeps the
	// failure instant: the state says the failure no longer stands.
	recovered := at.Add(3 * time.Minute)
	record(storetest.Committed(3), recovered)
	w = lookup()
	if !w.LastAckedAt.Equal(recovered) || !w.LastApplyFailedAt.Equal(failed) || w.SyncError != "" || w.SyncState != innerwallv1.SyncState_SYNC_STATE_SYNCED || w.EffectiveRevision != 3 {
		t.Fatalf("after recovery = %v / %v %q %v", w.LastAckedAt, w.LastApplyFailedAt, w.SyncError, w.SyncState)
	}
	stored, err := s.GetEffectiveState(ctx, id, "host")
	if err != nil || stored == nil || stored.Stream != stream || !proto.Equal(stored.Effective, storetest.Committed(3).Effective) {
		t.Fatalf("stored effective state = %+v, %v", stored, err)
	}

	rec, err := s.GetWorkloadRecord(ctx, id)
	if err != nil || rec.LastAckedAt == nil || !rec.LastAckedAt.Equal(recovered) || rec.LastApplyFailedAt == nil || !rec.LastApplyFailedAt.Equal(failed) {
		t.Fatalf("detail instants = %+v err = %v", rec, err)
	}
	page, err := s.ListWorkloadPage(ctx, readmodel.WorkloadPageQuery{Limit: 10})
	if err != nil || len(page) != 1 || page[0].LastAckedAt == nil || !page[0].LastAckedAt.Equal(recovered) || page[0].LastApplyFailedAt == nil || !page[0].LastApplyFailedAt.Equal(failed) {
		t.Fatalf("page instants = %+v err = %v", page, err)
	}

	unknown, _ := identity.NewWorkloadID()
	if _, err := s.RecordEffective(ctx, unknown, stream, storetest.Committed(1), at); !errors.Is(err, registry.ErrWorkloadUnknown) {
		t.Fatalf("unknown err = %v", err)
	}
}

// TestReconciliationStored covers the reconciliation pass's report
// (ADR-0024 decision 11, migration 00023): it is stored with the
// effective state it arrived in and reads back field for field, and a
// later report that carries none clears it, since each report replaces
// the one before.
func TestReconciliationStored(t *testing.T) {
	s := storetest.Open(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	id := enrollWorkload(t, s)
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	r := storetest.Committed(4)
	r.Effective.Inbound.Mode = innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED
	r.Effective.Inbound.Reconciliation = &innerwallv1.Reconciliation{
		State: innerwallv1.ReconciliationState_RECONCILIATION_STATE_INCOMPLETE, Revision: 4,
		StartedAt: timestamppb.New(at.Add(-1500 * time.Millisecond)), FinishedAt: timestamppb.New(at.Add(-250 * time.Millisecond)),
		Reason: "the scan was cut short", Examined: 120, Retained: 100, SkippedSystem: 2, SkippedAmbiguous: 3, Revoked: 11,
		DeletionsAttempted: 4, DeletionsSucceeded: 3, DeletionsFailed: 1, RevocationsFailed: 2,
	}
	stream, err := storetest.Report(ctx, s, id, r, at)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := s.GetEffectiveState(ctx, id, "host")
	if err != nil || stored == nil || !proto.Equal(stored.Effective, r.Effective) {
		t.Fatalf("stored effective state = %+v, %v; want %+v", stored, err, r.Effective)
	}

	pending := storetest.Committed(5)
	pending.Effective.Inbound.Reconciliation = &innerwallv1.Reconciliation{State: innerwallv1.ReconciliationState_RECONCILIATION_STATE_PENDING, Revision: 5}
	if written, err := s.RecordEffective(ctx, id, stream, pending, at.Add(time.Second)); err != nil || !written {
		t.Fatalf("recording pending: %v %v", written, err)
	}
	if stored, err = s.GetEffectiveState(ctx, id, "host"); err != nil || !proto.Equal(stored.Effective, pending.Effective) {
		t.Fatalf("stored pending = %+v, %v", stored, err)
	}

	if written, err := s.RecordEffective(ctx, id, stream, storetest.Committed(5), at.Add(2*time.Second)); err != nil || !written {
		t.Fatalf("recording without reconciliation: %v %v", written, err)
	}
	if stored, err = s.GetEffectiveState(ctx, id, "host"); err != nil || stored.Effective.GetInbound().GetReconciliation() != nil {
		t.Fatalf("a report without a pass left %+v, %v", stored.Effective.GetInbound().GetReconciliation(), err)
	}
}
