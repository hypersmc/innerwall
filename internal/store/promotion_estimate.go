package store

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/innerwall-dev/innerwall/internal/readmodel"
	"github.com/innerwall-dev/innerwall/internal/store/db"
)

// promotionEstimates returns the promotion estimate each of ids last
// reported for its host target (ADR-0024 decision 12), by workload; a
// workload whose last report carried none is absent.
func (s *Store) promotionEstimates(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]*readmodel.PromotionEstimate, error) {
	out := make(map[uuid.UUID]*readmodel.PromotionEstimate, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.q.ListPromotionEstimatesFor(ctx, db.ListPromotionEstimatesForParams{WorkloadIds: ids, Target: hostTarget})
	if err != nil {
		return nil, fmt.Errorf("store: reading promotion estimates: %w", err)
	}
	for _, r := range rows {
		out[r.WorkloadID] = &readmodel.PromotionEstimate{
			Revision: uint64(r.Revision), CountedAt: r.CountedAt, //nolint:gosec // non-negative
			Revocations: uint64(r.Revocations), Incomplete: r.Incomplete, //nolint:gosec // non-negative
		}
	}
	return out, nil
}

// withEstimate is d with the promotion estimate its workload's agent last
// reported, nil when it reported none.
func withEstimate(d readmodel.DirectionSync, e *readmodel.PromotionEstimate) readmodel.DirectionSync {
	d.PromotionEstimate = e
	return d
}
