package readmodel

import (
	"time"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// ReconciliationState is where a direction's reconciliation pass over
// tracked connections stands, as the agent last reported it (ADR-0024
// decision 11). The names are the surface's: the operator surface sends
// them, the command line prints them and the console words them from the
// description's enumeration.
type ReconciliationState string

// Reconciliation states. A report of no state, or of one this release
// does not know, reads unknown.
const (
	// ReconciliationPending: a restrictive change was applied and its pass
	// has not started.
	ReconciliationPending ReconciliationState = "pending"
	// ReconciliationRunning: a pass is reviewing tracked connections.
	ReconciliationRunning ReconciliationState = "running"
	// ReconciliationComplete: the last pass reviewed every tracked
	// connection it was handed.
	ReconciliationComplete ReconciliationState = "complete"
	// ReconciliationIncomplete: the last pass ended before it reviewed
	// every tracked connection; the reason says why (the scan was cut
	// short at its limit, a newer installed state superseded it, or the
	// connections could not be read).
	ReconciliationIncomplete ReconciliationState = "incomplete"
	// ReconciliationUnknown: the report names no state this release knows.
	ReconciliationUnknown ReconciliationState = "unknown"
)

// ReconciliationStates are every reconciliation state the surface sends,
// in the order the description lists them.
var ReconciliationStates = []ReconciliationState{
	ReconciliationPending, ReconciliationRunning, ReconciliationComplete, ReconciliationIncomplete, ReconciliationUnknown,
}

// ReconciliationStateOf is the state a reported one reads as.
func ReconciliationStateOf(s innerwallv1.ReconciliationState) ReconciliationState {
	switch s {
	case innerwallv1.ReconciliationState_RECONCILIATION_STATE_PENDING:
		return ReconciliationPending
	case innerwallv1.ReconciliationState_RECONCILIATION_STATE_RUNNING:
		return ReconciliationRunning
	case innerwallv1.ReconciliationState_RECONCILIATION_STATE_COMPLETE:
		return ReconciliationComplete
	case innerwallv1.ReconciliationState_RECONCILIATION_STATE_INCOMPLETE:
		return ReconciliationIncomplete
	case innerwallv1.ReconciliationState_RECONCILIATION_STATE_UNSPECIFIED:
		return ReconciliationUnknown
	default:
		return ReconciliationUnknown
	}
}

// reconciliationCounts are the counts a pass reports, by the name the
// surface gives each, in the order every surface lists them. Each is the
// agent's number as reported: nothing here renames, drops or sums one.
// A count the agent stops reporting is one line removed here.
var reconciliationCounts = []struct {
	name string
	of   func(*innerwallv1.Reconciliation) uint64
}{
	{"examined", (*innerwallv1.Reconciliation).GetExamined},
	{"retained", (*innerwallv1.Reconciliation).GetRetained},
	{"skipped_system", (*innerwallv1.Reconciliation).GetSkippedSystem},
	{"skipped_ambiguous", (*innerwallv1.Reconciliation).GetSkippedAmbiguous},
	{"revoked", (*innerwallv1.Reconciliation).GetRevoked},
	{"revocations_failed", (*innerwallv1.Reconciliation).GetRevocationsFailed},
	{"deletions_attempted", (*innerwallv1.Reconciliation).GetDeletionsAttempted},
	{"deletions_succeeded", (*innerwallv1.Reconciliation).GetDeletionsSucceeded},
	{"deletions_failed", (*innerwallv1.Reconciliation).GetDeletionsFailed},
}

// ReconciliationCountNames are the names of the counts a pass reports, in
// the order every surface lists them.
func ReconciliationCountNames() []string {
	out := make([]string, 0, len(reconciliationCounts))
	for _, c := range reconciliationCounts {
		out = append(out, c.name)
	}
	return out
}

// ReconciliationCount is one count of a pass, by its surface name.
type ReconciliationCount struct {
	Name  string
	Value uint64
}

// Reconciliation is a direction's reconciliation pass over tracked
// connections as the agent last reported it with its effective state
// (ADR-0024 decision 11). It is reported beside the effective state and
// never changes the sync state: a workload is synced while its pass is
// pending (decision 16). A pass is best effort: it says restrictive rules
// are installed and matching connections were targeted, subject to the
// completeness of its scan, never that every affected session has ended.
type Reconciliation struct {
	State ReconciliationState
	// Revision is the installed revision the pass judged connections
	// against, or, while pending, the one it will judge against.
	Revision uint64
	// StartedAt is nil while the pass is pending; FinishedAt is nil while
	// it is pending or running.
	StartedAt  *time.Time
	FinishedAt *time.Time
	// Reason is why the pass is incomplete; empty otherwise.
	Reason string
	// Counts are the pass's counts in reconciliationCounts' order.
	Counts []ReconciliationCount
}

// Duration is how long the finished pass ran; false until it has
// finished.
func (r *Reconciliation) Duration() (time.Duration, bool) {
	if r.StartedAt == nil || r.FinishedAt == nil {
		return 0, false
	}
	return r.FinishedAt.Sub(*r.StartedAt), true
}

// ReconciliationOf is the pass a reported one reads as; nil for none.
func ReconciliationOf(rc *innerwallv1.Reconciliation) *Reconciliation {
	if rc == nil {
		return nil
	}
	out := &Reconciliation{
		State: ReconciliationStateOf(rc.GetState()), Revision: rc.GetRevision(), Reason: rc.GetReason(),
		Counts: make([]ReconciliationCount, 0, len(reconciliationCounts)),
	}
	if rc.GetStartedAt() != nil {
		at := rc.GetStartedAt().AsTime()
		out.StartedAt = &at
	}
	if rc.GetFinishedAt() != nil {
		at := rc.GetFinishedAt().AsTime()
		out.FinishedAt = &at
	}
	for _, c := range reconciliationCounts {
		out.Counts = append(out.Counts, ReconciliationCount{Name: c.name, Value: c.of(rc)})
	}
	return out
}

// clone copies r deeply.
func (r *Reconciliation) clone() *Reconciliation {
	if r == nil {
		return nil
	}
	out := *r
	if r.StartedAt != nil {
		at := *r.StartedAt
		out.StartedAt = &at
	}
	if r.FinishedAt != nil {
		at := *r.FinishedAt
		out.FinishedAt = &at
	}
	out.Counts = append([]ReconciliationCount{}, r.Counts...)
	return &out
}
