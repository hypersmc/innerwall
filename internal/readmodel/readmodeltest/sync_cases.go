package readmodeltest

import (
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/innerwall-dev/innerwall/internal/compiler"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/policy"
	"github.com/innerwall-dev/innerwall/internal/readmodel"
	"github.com/innerwall-dev/innerwall/internal/registry"
)

// SyncCase is one workload in one sync state, with the words every
// surface must report it in: the read model, the operator surface and the
// command line each read the same record, and each test holds its output
// to the same names (ADR-0024 decision 16).
type SyncCase struct {
	Name   string
	Record readmodel.WorkloadRecord
	// State is the sync state's name, and Activation the inbound
	// activation's, empty when the agent has reported no effective state.
	State      string
	Activation string
	// WaitsFor are the sets the inbound direction waits for, in report
	// order; Group is the address group one of them stands for.
	WaitsFor []string
	// Reconciliation is the inbound reconciliation pass's state name,
	// empty when the agent has reported none.
	Reconciliation string
}

// The reconciliation passes the cases report, as the agent sends them.
var (
	// PassComplete reviewed every tracked connection: examined is the sum
	// of the others, as the agent counts them.
	PassComplete = &innerwallv1.Reconciliation{
		State: innerwallv1.ReconciliationState_RECONCILIATION_STATE_COMPLETE, Revision: 4,
		Examined: 120, Retained: 101, SkippedAmbiguous: 4, Revoked: 12, RevocationsFailed: 1,
		DeletionsAttempted: 2, DeletionsSucceeded: 2,
	}
	// PassScanIncomplete was cut short at its limit.
	PassScanIncomplete = &innerwallv1.Reconciliation{
		State: innerwallv1.ReconciliationState_RECONCILIATION_STATE_INCOMPLETE, Revision: 4,
		Reason:   "the scan was cut short at its limit: 1000 of 1500 tracked connections judged",
		Examined: 1000, Retained: 990, SkippedSystem: 2, SkippedAmbiguous: 1, Revoked: 7,
	}
	// PassFailed could not read the tracked connections at all: the agent
	// reports it incomplete with its reason, and judged nothing.
	PassFailed = &innerwallv1.Reconciliation{
		State: innerwallv1.ReconciliationState_RECONCILIATION_STATE_INCOMPLETE, Revision: 4,
		Reason: "reading the tracked connections: netlink receive: operation not permitted",
	}
)

// SyncCaseGroup is the address group a set in the waiting case stands
// for.
var SyncCaseGroup = policy.AddressGroup{ID: uuid.MustParse("6f1c2c7e-3a51-4c58-9a57-1d6f0c1e2b40"), Name: "office", CIDRs: []string{"192.0.2.0/24"}}

// SyncCases are one workload in each state the operator surface
// distinguishes: synced; pending while something sent is not yet reported
// effective; pending while the direction waits for two sets, one a
// selector's and one an address group's; degraded, not activated with a
// reason; degraded with the effective state unknown; offline, with the
// last report kept; and degraded by a contract version refusal before
// anything was reported. Five more are synced with a reconciliation pass
// beside the effective state, which never changes the sync state
// (ADR-0024 decision 16): pending, running, complete with its counts, cut
// short at its scan limit, and failed to read the connections; the
// synced case itself is the one with none reported.
func SyncCases(now time.Time) []SyncCase {
	rendered := now.Add(-10 * time.Minute)
	reported := now.Add(-30 * time.Second)
	activated := now.Add(-time.Hour)
	failed := now.Add(-2 * time.Minute)
	seen := now.Add(-20 * time.Second)
	lost := now.Add(-3 * time.Hour)
	enforced := innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED
	simulation := innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION
	desired := func(rev uint64, mode innerwallv1.EnforcementMode) *readmodel.DesiredDirection {
		return &readmodel.DesiredDirection{Revision: rev, Mode: mode, RenderedAt: rendered}
	}
	effective := func(rev uint64, mode innerwallv1.EnforcementMode, a readmodel.Activation, reason string, held uint64) *readmodel.EffectiveDirection {
		return &readmodel.EffectiveDirection{ReportedAt: reported, Revision: rev, Mode: mode, ActivatedAt: &activated, Activation: a, Reason: reason, HeldRevision: held}
	}
	record := func(host string, state innerwallv1.SyncState, mode innerwallv1.EnforcementMode, inbound readmodel.DirectionSync) readmodel.WorkloadRecord {
		id, _ := identity.NewWorkloadID()
		return readmodel.WorkloadRecord{
			Workload: registry.Workload{
				ID: id, Hostname: host, Labels: []registry.Label{{Key: "role", Value: "web"}}, Mode: mode,
				EnrolledAt: now.Add(-48 * time.Hour), LastSeenAt: &seen, SyncState: state, EffectiveRevision: effectiveRevision(inbound),
				LastAckedAt: &reported, CredentialExpiresAt: now.Add(20 * time.Hour),
				OwnedTable: innerwallv1.OwnedTableState_OWNED_TABLE_STATE_PRESENT,
			},
			Inbound: inbound,
		}
	}
	waitingSelector := "a4c9e0f1b2d3a4c9e0f1b2d3a4c9e0f1b2d3a4c9e0f1b2d3a4c9e0f1b2d3a4c9"
	waitingGroup := "0b7d6e5f4a3b0b7d6e5f4a3b0b7d6e5f4a3b0b7d6e5f4a3b0b7d6e5f4a3b0b7d"
	waiting := effective(4, simulation, readmodel.ActivationNotActivated, "waiting for 2 sets below their floor", 5)
	waiting.SetsBehindFloor = []readmodel.SetBehindFloor{
		{SetID: waitingSelector, Floor: 7, HeldGeneration: 6, Peers: &readmodel.SetPeers{Kind: readmodel.SetPeersSelector, Selector: policy.Selector{"role": {"db"}}}},
		{SetID: waitingGroup, Floor: 4, HeldGeneration: 0, Peers: &readmodel.SetPeers{Kind: readmodel.SetPeersAddressGroup, AddressGroup: &readmodel.AddressGroupRef{ID: SyncCaseGroup.ID}}},
	}

	degraded := record("web-degraded", innerwallv1.SyncState_SYNC_STATE_DEGRADED, enforced, readmodel.DirectionSync{
		Desired: desired(5, enforced), Effective: effective(4, simulation, readmodel.ActivationNotActivated, "kernel transaction failed: Operation not permitted", 5),
	})
	degraded.SyncError = "kernel transaction failed: Operation not permitted"
	degraded.LastApplyFailedAt = &failed

	unknown := record("web-unknown", innerwallv1.SyncState_SYNC_STATE_DEGRADED, enforced, readmodel.DirectionSync{
		Desired: desired(5, enforced), Effective: effective(4, enforced, readmodel.ActivationUnknown, "the owned table could not be read back", 5),
	})
	unknown.SyncError = "the owned table could not be read back"

	offline := record("web-offline", innerwallv1.SyncState_SYNC_STATE_OFFLINE, enforced, readmodel.DirectionSync{
		Desired: desired(4, enforced), Effective: effective(4, enforced, readmodel.ActivationCommitted, "", 4),
	})
	offline.LastSeenAt = &lost

	refused := record("web-refused", innerwallv1.SyncState_SYNC_STATE_DEGRADED, enforced, readmodel.DirectionSync{Desired: desired(4, enforced)})
	refused.SyncError = "contract version refused: the agent speaks 0, the control plane 1"
	refused.LastAckedAt = nil
	refused.Refusal = &registry.SyncRefusal{Kind: registry.RefusalContractVersion, At: failed, AgentContract: 0, ControlPlaneContract: 1}

	started := now.Add(-50 * time.Second)
	finished := started.Add(1250 * time.Millisecond)
	pass := func(rc *innerwallv1.Reconciliation, ran bool) *readmodel.Reconciliation {
		rc = proto.Clone(rc).(*innerwallv1.Reconciliation) //nolint:forcetypeassert // Clone returns its argument's type
		if ran {
			rc.StartedAt = timestamppb.New(started)
		}
		if ran && rc.GetState() != innerwallv1.ReconciliationState_RECONCILIATION_STATE_RUNNING {
			rc.FinishedAt = timestamppb.New(finished)
		}
		return readmodel.ReconciliationOf(rc)
	}
	reconciled := func(host string, rc *readmodel.Reconciliation) readmodel.WorkloadRecord {
		return record(host, innerwallv1.SyncState_SYNC_STATE_SYNCED, enforced, readmodel.DirectionSync{
			Desired: desired(4, enforced), Effective: effective(4, enforced, readmodel.ActivationCommitted, "", 4), Reconciliation: rc,
		})
	}
	pending := &innerwallv1.Reconciliation{State: innerwallv1.ReconciliationState_RECONCILIATION_STATE_PENDING, Revision: 4}
	running := &innerwallv1.Reconciliation{State: innerwallv1.ReconciliationState_RECONCILIATION_STATE_RUNNING, Revision: 4}

	return []SyncCase{
		{Name: "synced, pass pending", State: "synced", Activation: "committed", Reconciliation: "pending", Record: reconciled("web-pass-pending", pass(pending, false))},
		{Name: "synced, pass running", State: "synced", Activation: "committed", Reconciliation: "running", Record: reconciled("web-pass-running", pass(running, true))},
		{Name: "synced, pass complete", State: "synced", Activation: "committed", Reconciliation: "complete", Record: reconciled("web-pass-complete", pass(PassComplete, true))},
		{Name: "synced, scan incomplete", State: "synced", Activation: "committed", Reconciliation: "incomplete", Record: reconciled("web-scan-incomplete", pass(PassScanIncomplete, true))},
		{Name: "synced, pass failed", State: "synced", Activation: "committed", Reconciliation: "incomplete", Record: reconciled("web-pass-failed", pass(PassFailed, true))},
		{Name: "synced", State: "synced", Activation: "committed", Record: record("web-synced", innerwallv1.SyncState_SYNC_STATE_SYNCED, enforced, readmodel.DirectionSync{
			Desired: desired(4, enforced), Effective: effective(4, enforced, readmodel.ActivationCommitted, "", 4),
		})},
		{Name: "pending, sent and unreported", State: "pending", Activation: "committed", Record: record("web-sent", innerwallv1.SyncState_SYNC_STATE_PENDING, enforced, readmodel.DirectionSync{
			Desired: desired(5, enforced), Effective: effective(4, simulation, readmodel.ActivationCommitted, "", 4),
		})},
		{Name: "pending, waiting for sets", State: "pending", Activation: "not-activated", WaitsFor: []string{waitingSelector, waitingGroup}, Record: record("web-waiting", innerwallv1.SyncState_SYNC_STATE_PENDING, enforced, readmodel.DirectionSync{
			Desired: desired(5, enforced), Effective: waiting,
		})},
		{Name: "degraded, not activated", State: "degraded", Activation: "not-activated", Record: degraded},
		{Name: "degraded, unknown", State: "degraded", Activation: "unknown", Record: unknown},
		{Name: "offline", State: "offline", Activation: "committed", Record: offline},
		{Name: "contract version refused", State: "degraded", Record: refused},
	}
}

func effectiveRevision(d readmodel.DirectionSync) uint64 {
	if d.Effective == nil {
		return 0
	}
	return d.Effective.Revision
}

// SyncCaseStore is a store holding every sync case and the address group
// one of them names.
func SyncCaseStore(now time.Time) (*MemStore, []SyncCase) {
	cases := SyncCases(now)
	st := &MemStore{AddressGroups: []policy.AddressGroup{SyncCaseGroup}}
	for i := range cases {
		st.Workloads = append(st.Workloads, cases[i].Record)
	}
	return st, cases
}

// SelectorTarget is a desired state of one rule admitting tcp on port
// from the workloads selector matches, held in one set of members at
// generation.
func SelectorTarget(revision uint64, mode innerwallv1.EnforcementMode, ruleID string, port uint32, selector policy.Selector, members []string, generation uint64) *compiler.Target {
	set := compiler.SelectorSet(selector)
	ps := &compiler.PeerSet{ID: set.ID(), Identity: set, Members: members, Generation: generation}
	seg := compiler.NewSegment([]compiler.SegmentRule{{ID: ruleID, Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []compiler.PortRange{{Start: port, End: port}}, Sets: []string{ps.ID}}})
	return &compiler.Target{
		Desired:  &compiler.Desired{Revision: revision, Segments: []string{seg.ID}, Mode: mode, Barrier: map[string]uint64{ps.ID: generation}},
		Segments: map[string]*compiler.Segment{seg.ID: seg},
		Sets:     map[string]*compiler.PeerSet{ps.ID: ps},
	}
}
