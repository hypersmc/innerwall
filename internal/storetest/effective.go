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

// Committed is the report of an agent whose kernel enforces revision,
// the desired revision it holds, committed: the workload reads synced.
func Committed(revision uint64) registry.EffectiveReport {
	return registry.EffectiveReport{
		State: innerwallv1.SyncState_SYNC_STATE_SYNCED, Committed: true,
		Effective: &innerwallv1.EffectiveState{Target: "host", Inbound: &innerwallv1.DirectionEffective{
			Direction: innerwallv1.Direction_DIRECTION_INBOUND, Revision: revision, DesiredRevision: revision,
			Mode:       innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION,
			Activation: innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED,
		}},
	}
}

// ApplyFailed is the report of an agent whose activation of desired
// failed on the kernel with reason, the kernel still enforcing revision:
// the workload reads degraded with the reason.
func ApplyFailed(revision, desired uint64, reason string) registry.EffectiveReport {
	return registry.EffectiveReport{
		State: innerwallv1.SyncState_SYNC_STATE_DEGRADED, Detail: reason, ApplyFailed: true,
		Effective: &innerwallv1.EffectiveState{Target: "host", Inbound: &innerwallv1.DirectionEffective{
			Direction: innerwallv1.Direction_DIRECTION_INBOUND, Revision: revision, DesiredRevision: desired,
			Activation: innerwallv1.ActivationState_ACTIVATION_STATE_NOT_ACTIVATED, Reason: reason,
		}},
	}
}

// Report records, as the gateway would, a stream opening for id at at
// and its agent reporting r on it, and returns the stream.
func Report(ctx context.Context, s *store.Store, id identity.WorkloadID, r registry.EffectiveReport, at time.Time) (uuid.UUID, error) {
	stream := uuid.New()
	if err := s.RecordStreamOpen(ctx, id, stream, at); err != nil {
		return stream, err
	}
	_, err := s.RecordEffective(ctx, id, stream, r, at)
	return stream, err
}

func reportCommitted(ctx context.Context, s *store.Store, id identity.WorkloadID, revision uint64, at time.Time) error {
	_, err := Report(ctx, s, id, Committed(revision), at)
	return err
}

func reportApplyFailed(ctx context.Context, s *store.Store, id identity.WorkloadID, revision, desired uint64, reason string, at time.Time) error {
	_, err := Report(ctx, s, id, ApplyFailed(revision, desired, reason), at)
	return err
}
