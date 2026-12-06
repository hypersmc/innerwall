package store_test

import (
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/readmodel"
	"github.com/innerwall-dev/innerwall/internal/storetest"
)

// TestPromotionEstimateStored covers the promotion estimate (ADR-0024
// decision 12, migration 00024): the count, the revision it judged, its
// instant and whether the scan was incomplete are stored with the
// effective state they arrived in, read back on the stored report and on
// both read-model paths, and a later report that carries none, as when
// the direction leaves simulation, clears them.
func TestPromotionEstimateStored(t *testing.T) {
	s := storetest.Open(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	id := enrollWorkload(t, s)
	at := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	counted := at.Add(-90 * time.Second)

	r := storetest.Committed(4)
	r.Effective.Inbound.Mode = innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION
	r.Effective.Inbound.PromotionEstimate = &innerwallv1.PromotionEstimate{
		Revision: 4, CountedAt: timestamppb.New(counted), Revocations: 17, Incomplete: true,
	}
	stream, err := storetest.Report(ctx, s, id, r, at)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := s.GetEffectiveState(ctx, id, "host")
	if err != nil || stored == nil || !proto.Equal(stored.Effective, r.Effective) {
		t.Fatalf("stored effective state = %+v, %v; want %+v", stored, err, r.Effective)
	}
	want := readmodel.PromotionEstimate{Revision: 4, CountedAt: counted, Revocations: 17, Incomplete: true}
	same := func(got *readmodel.PromotionEstimate) bool {
		return got != nil && got.Revision == want.Revision && got.CountedAt.Equal(want.CountedAt) &&
			got.Revocations == want.Revocations && got.Incomplete == want.Incomplete
	}
	rec, err := s.GetWorkloadRecord(ctx, id)
	if err != nil || !same(rec.Inbound.PromotionEstimate) {
		t.Fatalf("detail estimate = %+v, %v", rec.Inbound.PromotionEstimate, err)
	}
	page, err := s.ListWorkloadPage(ctx, readmodel.WorkloadPageQuery{Limit: 10})
	if err != nil || len(page) != 1 || !same(page[0].Inbound.PromotionEstimate) {
		t.Fatalf("page estimate = %+v, %v", page, err)
	}

	// A complete count of zero is a count, not an absence.
	zero := storetest.Committed(4)
	zero.Effective.Inbound.Mode = innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION
	zero.Effective.Inbound.PromotionEstimate = &innerwallv1.PromotionEstimate{Revision: 4, CountedAt: timestamppb.New(at)}
	if written, err := s.RecordEffective(ctx, id, stream, zero, at.Add(time.Second)); err != nil || !written {
		t.Fatalf("recording a zero count: %v %v", written, err)
	}
	if rec, err = s.GetWorkloadRecord(ctx, id); err != nil || rec.Inbound.PromotionEstimate == nil || rec.Inbound.PromotionEstimate.Revocations != 0 {
		t.Fatalf("zero estimate = %+v, %v", rec.Inbound.PromotionEstimate, err)
	}

	// Leaving simulation: the report carries none, and none is left.
	if written, err := s.RecordEffective(ctx, id, stream, storetest.Committed(5), at.Add(2*time.Second)); err != nil || !written {
		t.Fatalf("recording without an estimate: %v %v", written, err)
	}
	if stored, err = s.GetEffectiveState(ctx, id, "host"); err != nil || stored.Effective.GetInbound().GetPromotionEstimate() != nil {
		t.Fatalf("a report without an estimate left %+v, %v", stored.Effective.GetInbound().GetPromotionEstimate(), err)
	}
	if rec, err = s.GetWorkloadRecord(ctx, id); err != nil || rec.Inbound.PromotionEstimate != nil {
		t.Fatalf("detail estimate after leaving simulation = %+v, %v", rec.Inbound.PromotionEstimate, err)
	}
}
