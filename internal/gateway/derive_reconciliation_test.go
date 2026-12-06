package gateway

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// TestReconciliationNeverChangesTheSyncState: the sync state an effective
// state stands for reads activation, revisions and sets, never the
// reconciliation pass reported beside them (ADR-0024 decision 16). A
// direction that enforces the desired revision sent is synced with no
// pass, and with a pass pending, running, complete or incomplete; one
// that waits for a set is pending, and one whose activation failed is
// degraded, whatever its pass says.
func TestReconciliationNeverChangesTheSyncState(t *testing.T) {
	const set = "a4c9e0f1b2d3a4c9e0f1b2d3a4c9e0f1b2d3a4c9e0f1b2d3a4c9e0f1b2d3a4c9"
	at := timestamppb.New(time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC))
	passes := map[string]*innerwallv1.Reconciliation{
		"none":    nil,
		"pending": {State: innerwallv1.ReconciliationState_RECONCILIATION_STATE_PENDING, Revision: 5},
		"running": {State: innerwallv1.ReconciliationState_RECONCILIATION_STATE_RUNNING, Revision: 5, StartedAt: at},
		"complete": {State: innerwallv1.ReconciliationState_RECONCILIATION_STATE_COMPLETE, Revision: 5, StartedAt: at, FinishedAt: at,
			Examined: 3, Retained: 1, Revoked: 2},
		"incomplete": {State: innerwallv1.ReconciliationState_RECONCILIATION_STATE_INCOMPLETE, Revision: 5, StartedAt: at, FinishedAt: at,
			Reason: "reading the tracked connections: operation not permitted"},
		"unspecified": {Revision: 5},
	}
	inbound := map[string]struct {
		in   *innerwallv1.DirectionEffective
		want innerwallv1.SyncState
	}{
		"committed": {&innerwallv1.DirectionEffective{Revision: 5, DesiredRevision: 5, Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED,
			Activation: innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED}, innerwallv1.SyncState_SYNC_STATE_SYNCED},
		"waiting": {&innerwallv1.DirectionEffective{Revision: 4, DesiredRevision: 5, Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED,
			Activation: innerwallv1.ActivationState_ACTIVATION_STATE_NOT_ACTIVATED, Reason: "waiting for a set",
			SetsBehindFloor: []*innerwallv1.SetBehindFloor{{SetId: set, Floor: 3, HeldGeneration: 2}}}, innerwallv1.SyncState_SYNC_STATE_PENDING},
		"failed": {&innerwallv1.DirectionEffective{Revision: 4, DesiredRevision: 5, Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED,
			Activation: innerwallv1.ActivationState_ACTIVATION_STATE_NOT_ACTIVATED, Reason: "kernel transaction failed"}, innerwallv1.SyncState_SYNC_STATE_DEGRADED},
	}
	for kind, c := range inbound {
		for name, rc := range passes {
			t.Run(kind+"/"+name, func(t *testing.T) {
				sess := &session{sent: newSentState()}
				sess.sent.revision = 5
				sess.sent.sets[set] = 3
				in := proto.Clone(c.in).(*innerwallv1.DirectionEffective) //nolint:forcetypeassert // Clone returns its argument's type
				in.Reconciliation = rc
				es := &innerwallv1.EffectiveState{Target: "host", Inbound: in,
					InstalledSets: []*innerwallv1.InstalledSet{{SetId: set, Generation: 3}}}
				state, _, _, _ := deriveSync(sess, es)
				if state != c.want {
					t.Fatalf("state = %v, want %v", state, c.want)
				}
			})
		}
	}
}
