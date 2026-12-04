package storetest

import (
	"context"
	"time"

	"github.com/google/uuid"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/registry"
	"github.com/innerwall-dev/innerwall/internal/store"
)

// reportCommitted records, as the gateway would, a stream opening for id
// and its agent reporting the inbound revision committed: the workload
// reads synced at that revision.
func reportCommitted(ctx context.Context, s *store.Store, id identity.WorkloadID, revision uint64, at time.Time) error {
	return report(ctx, s, id, registry.EffectiveReport{
		State: innerwallv1.SyncState_SYNC_STATE_SYNCED, Committed: true,
		Effective: &innerwallv1.EffectiveState{Target: "host", Inbound: &innerwallv1.DirectionEffective{
			Direction: innerwallv1.Direction_DIRECTION_INBOUND, Revision: revision, DesiredRevision: revision,
			Activation: innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED,
		}},
	}, at)
}

// reportApplyFailed records a stream opening for id and its agent
// reporting that activating desired revision failed on the kernel with
// reason, the kernel still enforcing revision: the workload reads
// degraded with the reason.
func reportApplyFailed(ctx context.Context, s *store.Store, id identity.WorkloadID, revision, desired uint64, reason string, at time.Time) error {
	return report(ctx, s, id, registry.EffectiveReport{
		State: innerwallv1.SyncState_SYNC_STATE_DEGRADED, Detail: reason, ApplyFailed: true,
		Effective: &innerwallv1.EffectiveState{Target: "host", Inbound: &innerwallv1.DirectionEffective{
			Direction: innerwallv1.Direction_DIRECTION_INBOUND, Revision: revision, DesiredRevision: desired,
			Activation: innerwallv1.ActivationState_ACTIVATION_STATE_NOT_ACTIVATED, Reason: reason,
		}},
	}, at)
}

func report(ctx context.Context, s *store.Store, id identity.WorkloadID, r registry.EffectiveReport, at time.Time) error {
	stream := uuid.New()
	if err := s.RecordStreamOpen(ctx, id, stream, at); err != nil {
		return err
	}
	_, err := s.RecordEffective(ctx, id, stream, r, at)
	return err
}
