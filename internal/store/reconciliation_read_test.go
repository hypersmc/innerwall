package store_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/readmodel"
	"github.com/innerwall-dev/innerwall/internal/readmodel/readmodeltest"
	"github.com/innerwall-dev/innerwall/internal/storetest"
)

// TestReconciliationReadBesideEffective covers the workload read's
// reconciliation pass (ADR-0024 decisions 11, 16): the pass the agent
// reported with its effective state reads back on the record and the
// page as the read model describes it, every count under its name; it is
// a field of its own, so a workload whose effective state equals its
// desired state stays synced, under the synced filter and in the synced
// count, while its pass is pending, complete, incomplete or failed; and a
// report that carries none reads as none.
func TestReconciliationReadBesideEffective(t *testing.T) {
	s := storetest.Open(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	id := enrollWorkload(t, s)
	at := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	report := func(rc *innerwallv1.Reconciliation) *innerwallv1.Reconciliation {
		r := storetest.Committed(4)
		r.Effective.Inbound.Mode = innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED
		if rc != nil {
			rc = proto.Clone(rc).(*innerwallv1.Reconciliation) //nolint:forcetypeassert // Clone returns its argument's type
			if rc.GetState() != innerwallv1.ReconciliationState_RECONCILIATION_STATE_PENDING {
				rc.StartedAt, rc.FinishedAt = timestamppb.New(at.Add(-2*time.Second)), timestamppb.New(at.Add(-750*time.Millisecond))
			}
		}
		r.Effective.Inbound.Reconciliation = rc
		at = at.Add(time.Second)
		if _, err := storetest.Report(ctx, s, id, r, at); err != nil {
			t.Fatal(err)
		}
		return rc
	}
	pending := &innerwallv1.Reconciliation{State: innerwallv1.ReconciliationState_RECONCILIATION_STATE_PENDING, Revision: 4}
	for _, c := range []struct {
		name string
		rc   *innerwallv1.Reconciliation
	}{
		{"pending", pending}, {"complete", readmodeltest.PassComplete}, {"scan incomplete", readmodeltest.PassScanIncomplete},
		{"failed", readmodeltest.PassFailed}, {"none reported", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			sent := report(c.rc)
			want := readmodel.ReconciliationOf(sent)
			rec, err := s.GetWorkloadRecord(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			page, err := s.ListWorkloadPage(ctx, readmodel.WorkloadPageQuery{SyncState: innerwallv1.SyncState_SYNC_STATE_SYNCED, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if len(page) != 1 || page[0].ID != id {
				t.Fatalf("synced filter = %v, want the workload", ids(page))
			}
			for where, got := range map[string]*readmodel.Reconciliation{"record": rec.Inbound.Reconciliation, "page": page[0].Inbound.Reconciliation} {
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("%s reconciliation = %+v, want %+v", where, got, want)
				}
			}
			if rec.SyncState != innerwallv1.SyncState_SYNC_STATE_SYNCED || rec.Inbound.Effective == nil || rec.Inbound.Effective.Activation != readmodel.ActivationCommitted {
				t.Fatalf("record = %v, effective %+v", rec.SyncState, rec.Inbound.Effective)
			}
			if want != nil {
				if len(want.Counts) != len(readmodel.ReconciliationCountNames()) {
					t.Fatalf("counts = %+v", want.Counts)
				}
				if d, ok := want.Duration(); want.State != readmodel.ReconciliationPending && (!ok || d != 1250*time.Millisecond) {
					t.Fatalf("duration = %v, %v", d, ok)
				}
			}
			counts, err := s.CountWorkloadsByStatus(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(counts) != fmt.Sprint([]readmodel.StatusCount{{SyncState: innerwallv1.SyncState_SYNC_STATE_SYNCED, Workloads: 1}}) {
				t.Fatalf("counts = %v", counts)
			}
		})
	}
}
