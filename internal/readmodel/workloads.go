package readmodel

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/innerwall-dev/innerwall/internal/enroll"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/policy"
	"github.com/innerwall-dev/innerwall/internal/registry"
)

// Page limits for the fleet list.
const (
	DefaultWorkloadPageLimit = 100
	MaxWorkloadPageLimit     = 500
)

// WorkloadRecord is a workload as the store returns it for the read
// model: the registry's record, the inbound direction's desired and
// effective state as persisted (ADR-0024 decision 16), the listening
// services the agent reported, and the position keys the fleet order
// sorts by.
type WorkloadRecord struct {
	registry.Workload
	// LastRenewedAt is when the credential was last reissued; nil when
	// the enrollment credential is still the current one.
	LastRenewedAt *time.Time
	// Inbound is the inbound direction's desired state and the effective
	// state the agent last reported for it. The store fills each set
	// behind its floor with what the set holds, when the set is still
	// persisted; the address group's name is the read model's to add.
	Inbound           DirectionSync
	ListeningServices []registry.ListeningService
	// SyncRank and SeenKey are the store's sort keys for the fleet order:
	// the attention rank and the last-seen instant with never-seen as the
	// epoch. A cursor carries them.
	SyncRank int32
	SeenKey  time.Time
}

// WorkloadCursor is the position after which a fleet page continues.
type WorkloadCursor struct {
	SyncRank int32
	SeenKey  time.Time
	ID       identity.WorkloadID
}

// WorkloadPageQuery selects one page of the fleet. An empty IDs means
// every workload; a zero Mode or SyncState means any; Retired selects the
// retired workloads instead of the active ones, never both; a nil After
// is the first page.
type WorkloadPageQuery struct {
	IDs       []identity.WorkloadID
	Mode      innerwallv1.EnforcementMode
	SyncState innerwallv1.SyncState
	Retired   bool
	After     *WorkloadCursor
	Limit     int
}

// Lifecycle is where a workload stands in its life (ADR-0023): active, or
// retired by the operator. It is a state of its own, distinct from every
// sync state: offline is something to fix, and retired is something the
// operator decided.
type Lifecycle string

// Lifecycle states.
const (
	LifecycleActive  Lifecycle = "active"
	LifecycleRetired Lifecycle = "retired"
)

// RetiredRank is the fleet order's rank of a retired workload: below every
// rank of the attention ordering, which a retired workload is outside.
// The retired list sorts by retirement instant within it.
const RetiredRank int32 = 5

// CredentialState is the state of a workload's credential as the stored
// expiry, the stored renewal error, and the clock give it (ADR-0016).
type CredentialState string

// Credential states.
const (
	// CredentialRenews: the credential is valid and the last automatic
	// renewal, if any was due, succeeded.
	CredentialRenews CredentialState = "renews"
	// CredentialRenewalFailed: the credential is still valid but the
	// agent's last renewal attempt failed; it is heading for expiry.
	CredentialRenewalFailed CredentialState = "renewal-failed"
	// CredentialExpired: the credential has lapsed. The agent keeps
	// retrying renewal, which the control plane accepts within its
	// renewal grace; beyond it the workload must re-enroll (ADR-0016 as
	// amended).
	CredentialExpired CredentialState = "expired"
)

// CredentialLifecycle is what the control plane will still accept from a
// workload's credential, judged on its stored expiry by the rule that
// admits a presented one (enroll.StandingAt) and the renewal grace this
// control plane is configured with, which no client can know.
type CredentialLifecycle string

// Credential lifecycle states.
const (
	// CredentialValid: not yet expired.
	CredentialValid CredentialLifecycle = "valid"
	// CredentialInGrace: expired within the renewal grace. The agent
	// keeps retrying renewal, and the workload recovers by itself, with
	// the same identity, once one succeeds.
	CredentialInGrace CredentialLifecycle = "in-grace"
	// CredentialPastGrace: expired beyond the renewal grace. Nothing
	// accepts it; the workload returns only by enrolling again with a new
	// provisioning token, as a new identity.
	CredentialPastGrace CredentialLifecycle = "past-grace"
)

// CredentialStatus is a workload's credential as the console shows it.
type CredentialStatus struct {
	State CredentialState
	// Lifecycle is what the control plane will still accept from the
	// credential, and RenewableUntil the instant the renewal grace after
	// its expiry ends.
	Lifecycle      CredentialLifecycle
	RenewableUntil time.Time
	// Serial and ExpiresAt are the credential last issued, which State
	// and Lifecycle judge.
	Serial        string
	ExpiresAt     time.Time
	LastRenewedAt *time.Time
	LastError     string
	// LastLateRenewal is the workload's latest late renewal; nil when it
	// has never renewed late. A later on-time renewal leaves it.
	LastLateRenewal *registry.LateRenewal
	// LastPresented is the credential the workload's most recent sync
	// stream opened on; nil when none has been recorded. It is the one in
	// use only while the sync state says a stream is open, and differs
	// from the issued one while a stream outlives a renewal.
	LastPresented *registry.PresentedCredential
}

// SyncStatus is a workload's convergence with its desired state
// (ADR-0024 decision 16): the sync state the control plane derived from
// what its agent reports, and, per direction, the desired state against
// the effective state the agent read back from its kernel. Only the
// inbound direction has rules in this release (ADR-0010), so it is the
// one direction reported.
type SyncStatus struct {
	State innerwallv1.SyncState
	// Error is why the inbound direction is not activated, or why desired
	// state was refused; empty when nothing stands.
	Error   string
	Inbound DirectionSync
	// LastSnapshotSentAt is nil when no snapshot has been recorded. A
	// directed reconnect is observed as this instant advancing.
	LastSnapshotSentAt *time.Time
	// LastAckedAt is when the agent last reported effective state, and
	// LastApplyFailedAt when it last reported an activation that failed;
	// each nil when none has been recorded. A failure instant outlives
	// the failure: State says whether it still stands.
	LastAckedAt       *time.Time
	LastApplyFailedAt *time.Time
	// Refusal is the refusal that stands between the workload and its
	// policy, with its instant; nil when none does. A contract version
	// refusal names both versions; an incompatible policy names the
	// required features its agent does not know (ADR-0024 decision 14).
	Refusal *registry.SyncRefusal
}

// DirectionSync is one direction of a workload's sync status: what the
// control plane wants the direction to enforce, and what the agent last
// reported its kernel holding. The two are reported side by side and
// never folded into one number. The reconciliation of tracked
// connections after a restrictive change, which the agent reports with
// its effective state, is a field of its own beside these two, and never
// changes what State means (ADR-0024 decision 16).
type DirectionSync struct {
	// Desired is nil when no desired state has been rendered for the
	// direction.
	Desired *DesiredDirection
	// PromotionEstimate is the count the agent last reported, with its
	// effective state, of the live connections enforcement would revoke
	// while the direction is simulated (ADR-0024 decision 12); nil when
	// its last report carried none.
	PromotionEstimate *PromotionEstimate
	// Effective is nil when the agent has reported no effective state.
	// It is the latest report and outlives the stream that sent it: an
	// offline workload's is what its kernel held when last heard from.
	Effective *EffectiveDirection
	// Reconciliation is the direction's reconciliation pass as the agent
	// last reported it with its effective state; nil when the report
	// carried none (the agent has run no pass and has none pending since
	// it started).
	Reconciliation *Reconciliation
}

// clone copies d deeply, so a read that names what a set holds never
// writes into the record it was built from.
func (d DirectionSync) clone() DirectionSync {
	out := DirectionSync{}
	if d.Desired != nil {
		v := *d.Desired
		out.Desired = &v
	}
	if d.PromotionEstimate != nil {
		v := *d.PromotionEstimate
		out.PromotionEstimate = &v
	}
	if d.Effective != nil {
		e := *d.Effective
		e.SetsBehindFloor = make([]SetBehindFloor, len(d.Effective.SetsBehindFloor))
		for i, b := range d.Effective.SetsBehindFloor {
			if b.Peers != nil {
				p := *b.Peers
				if p.AddressGroup != nil {
					g := *p.AddressGroup
					p.AddressGroup = &g
				}
				b.Peers = &p
			}
			e.SetsBehindFloor[i] = b
		}
		e.MissingSegmentIDs = append([]string{}, d.Effective.MissingSegmentIDs...)
		out.Effective = &e
	}
	out.Reconciliation = d.Reconciliation.clone()
	return out
}

// PromotionEstimate is how many live connections enforcement would
// revoke on a simulated direction, as the agent counted them with the
// reconciliation pass's writes off, judging the installed state as if it
// were enforced (ADR-0024 decision 12). It estimates sessions already
// open that promotion would interrupt, with no grace period; it is not a
// guarantee, and it is not the would-block count of new connections the
// simulation review shows. What the pass skips is not in it, and neither
// is a session opened after CountedAt.
type PromotionEstimate struct {
	// Revision is the installed revision the count judged against.
	Revision uint64
	// CountedAt is when the count read the tracked connections.
	CountedAt time.Time
	// Revocations is the count.
	Revocations uint64
	// Incomplete says the scan was cut short by its limit, so Revocations
	// counts only the connections it judged.
	Incomplete bool
}

// DesiredDirection is a direction's desired state as rendered: its
// revision, its mode, and when the revision was rendered.
type DesiredDirection struct {
	Revision   uint64
	Mode       innerwallv1.EnforcementMode
	RenderedAt time.Time
}

// Activation is where a direction's desired revision stands against the
// revision its kernel enforces, as the agent read it back (ADR-0024
// decision 6).
type Activation string

// Activation states. Validating is defined by the contract and never
// reported by this release; a report of it, or of no state, reads
// unknown.
const (
	// ActivationCommitted: the kernel holds the desired revision the
	// agent holds.
	ActivationCommitted Activation = "committed"
	// ActivationNotActivated: the agent holds a desired revision the
	// kernel does not; the reason says why, and the revision installed
	// before it keeps enforcing.
	ActivationNotActivated Activation = "not-activated"
	// ActivationUnknown: the agent cannot say what its kernel holds; the
	// reason says why.
	ActivationUnknown Activation = "unknown"
)

// ActivationOf is the activation state a reported one reads as.
func ActivationOf(s innerwallv1.ActivationState) Activation {
	switch s {
	case innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED:
		return ActivationCommitted
	case innerwallv1.ActivationState_ACTIVATION_STATE_NOT_ACTIVATED:
		return ActivationNotActivated
	case innerwallv1.ActivationState_ACTIVATION_STATE_UNKNOWN, innerwallv1.ActivationState_ACTIVATION_STATE_VALIDATING, innerwallv1.ActivationState_ACTIVATION_STATE_UNSPECIFIED:
		return ActivationUnknown
	default:
		return ActivationUnknown
	}
}

// EffectiveDirection is a direction's effective state as the agent last
// reported it: the revision and mode its kernel enforces and when that
// revision was activated, where the desired revision the agent holds
// stands against it, and what keeps it from activating.
type EffectiveDirection struct {
	ReportedAt time.Time
	// Revision is the revision the kernel enforces, 0 when it holds none
	// of this contract; Mode is unspecified then.
	Revision    uint64
	Mode        innerwallv1.EnforcementMode
	ActivatedAt *time.Time
	Activation  Activation
	// Reason is why the held revision is not committed: set with
	// not-activated and unknown, empty otherwise.
	Reason string
	// HeldRevision is the desired revision the agent holds, persisted and
	// not necessarily installed; 0 when it holds none.
	HeldRevision uint64
	// SetsBehindFloor are the sets the held revision references that the
	// agent does not hold at or above the floor the revision requires,
	// and MissingSegmentIDs the segments it names that the agent does not
	// hold. While either is non-empty the direction waits, and the state
	// reads pending.
	SetsBehindFloor   []SetBehindFloor
	MissingSegmentIDs []string
}

// SetBehindFloor is one set a direction waits for.
type SetBehindFloor struct {
	SetID string
	// Floor is the generation the held revision requires, and
	// HeldGeneration the one the agent holds, 0 when it holds none.
	Floor          uint64
	HeldGeneration uint64
	// Peers is what the set holds; nil when the set is no longer
	// persisted (the desired state has moved on since the report).
	Peers *SetPeers
}

// SetPeersKind is what a set stands for.
type SetPeersKind string

// Set kinds.
const (
	SetPeersSelector     SetPeersKind = "selector"
	SetPeersAddressGroup SetPeersKind = "address-group"
	SetPeersPrefixes     SetPeersKind = "prefixes"
)

// SetPeers is what a set stands for, by its identity: the workloads a
// selector matches, an address group, or literal prefixes.
type SetPeers struct {
	Kind     SetPeersKind
	Selector policy.Selector
	// AddressGroup is the group's id and its current name, empty when
	// the group no longer exists.
	AddressGroup *AddressGroupRef
	Prefixes     []string
}

// AddressGroupRef names an address group.
type AddressGroupRef struct {
	ID   uuid.UUID
	Name string
}

// Health is what the agent's heartbeats and renewals have recorded.
type Health struct {
	LastSeenAt         *time.Time
	Credential         CredentialStatus
	DroppedFlowRecords uint64
	// SourceOverruns counts the moments the kernel dropped events because
	// one of the agent's flow sources fell behind, since the agent
	// started; each is also an evidence gap with its interval.
	SourceOverruns uint64
	// ClockSkew is the latest flow report whose agent clock was beyond
	// the tolerance, and whether it is still the latest reading; nil when
	// none has been received.
	ClockSkew *registry.ClockSkew
	// OwnedTable is whether the agent's owned firewall table is in the
	// kernel, as its heartbeats last said; unspecified until one that
	// knows has arrived. OwnedTableAbsentSince is when the control plane
	// first heard it was absent, nil unless it is. An absent table means
	// the host enforces and observes nothing, whatever the sync state
	// says of the version the agent acknowledged (issue #64).
	OwnedTable            innerwallv1.OwnedTableState
	OwnedTableAbsentSince *time.Time
	// LastFlowReportAt is when the control plane last received a flow
	// report from the agent; nil when none has been. TelemetryLive says
	// one arrived within TelemetryLiveWindows flow windows of the read: the
	// agent is running and reaching the control plane, whatever its sync
	// stream's state, which travels on another connection (issue #61).
	LastFlowReportAt *time.Time
	TelemetryLive    bool
}

// TelemetryLiveWindows is how many flow windows may pass since the last
// report while a workload's telemetry is still live. The reporter ships
// one window per window length; two allow one late report.
const TelemetryLiveWindows = 2

// telemetryLive says a report arrived within TelemetryLiveWindows flow
// windows of now; never with no window to judge by.
func telemetryLive(last *time.Time, window time.Duration, now time.Time) bool {
	return window > 0 && last != nil && now.Sub(*last) <= TelemetryLiveWindows*window
}

// Workload is the one object shape the fleet list and the workload detail
// share. The degraded-state screen reads entirely from it.
type Workload struct {
	ID                identity.WorkloadID
	Hostname          string
	Labels            []registry.Label
	Mode              innerwallv1.EnforcementMode
	EnrolledAt        time.Time
	Addresses         []netip.Addr
	Facts             *innerwallv1.HostFacts
	Agent             registry.AgentInfo
	ListeningServices []registry.ListeningService
	Sync              SyncStatus
	Health            Health
	// Lifecycle is active or retired, and RetiredAt when it was retired,
	// nil while it is active.
	Lifecycle Lifecycle
	RetiredAt *time.Time
}

// WorkloadsRequest asks for one page of the fleet. An empty Selector
// means every workload, otherwise the workloads it currently matches; a
// zero Mode or SyncState means any; Lifecycle selects the active fleet
// (the default when empty) or the retired workloads; Cursor continues a
// previous page.
type WorkloadsRequest struct {
	Selector  policy.Selector
	Mode      innerwallv1.EnforcementMode
	SyncState innerwallv1.SyncState
	Lifecycle Lifecycle
	Cursor    string
	Limit     int
}

// ErrUnknownLifecycle is a fleet read asking for a lifecycle state that
// does not exist.
var ErrUnknownLifecycle = errors.New("readmodel: lifecycle must be active or retired")

// WorkloadsPage is one page of the fleet in fleet order: for the active
// fleet, attention rank (degraded or enforcement removed, offline,
// pending, synced), then most recently seen first; for the retired
// workloads, most recently retired first.
type WorkloadsPage struct {
	Workloads  []Workload
	NextCursor string
}

const workloadsCursorKind = "w1"

func encodeWorkloadCursor(c WorkloadCursor) string {
	return encodeCursor(workloadsCursorKind, strconv.FormatInt(int64(c.SyncRank), 10), strconv.FormatInt(c.SeenKey.UnixNano(), 10), c.ID.String())
}

func decodeWorkloadCursor(token string) (*WorkloadCursor, error) {
	if token == "" {
		return nil, nil //nolint:nilnil // the first page has no cursor
	}
	parts, err := decodeCursor(token, workloadsCursorKind, 3)
	if err != nil {
		return nil, err
	}
	rank, err := strconv.ParseInt(parts[0], 10, 32)
	if err != nil {
		return nil, ErrInvalidCursor
	}
	seen, err := cursorTime(parts[1])
	if err != nil {
		return nil, err
	}
	id, err := cursorUUID(parts[2])
	if err != nil {
		return nil, err
	}
	return &WorkloadCursor{SyncRank: int32(rank), SeenKey: seen, ID: identity.FromUUID(id)}, nil
}

// ListWorkloads returns one page of the fleet.
func (s *Reader) ListWorkloads(ctx context.Context, req WorkloadsRequest) (*WorkloadsPage, error) {
	after, err := decodeWorkloadCursor(req.Cursor)
	if err != nil {
		return nil, err
	}
	var retired bool
	switch req.Lifecycle {
	case "", LifecycleActive:
	case LifecycleRetired:
		retired = true
	default:
		return nil, ErrUnknownLifecycle
	}
	limit := req.Limit
	if limit <= 0 {
		limit = DefaultWorkloadPageLimit
	}
	if limit > MaxWorkloadPageLimit {
		limit = MaxWorkloadPageLimit
	}
	page := &WorkloadsPage{Workloads: []Workload{}}
	ids, scoped, err := s.scope(ctx, nil, req.Selector)
	if err != nil {
		return nil, err
	}
	if scoped && len(ids) == 0 {
		return page, nil
	}
	records, err := s.Store.ListWorkloadPage(ctx, WorkloadPageQuery{IDs: ids, Mode: req.Mode, SyncState: req.SyncState, Retired: retired, After: after, Limit: limit + 1})
	if err != nil {
		return nil, err
	}
	more := len(records) > limit
	if more {
		records = records[:limit]
	}
	now := s.now()
	for i := range records {
		page.Workloads = append(page.Workloads, s.workload(&records[i], now))
	}
	if err := s.nameAddressGroups(ctx, page.Workloads); err != nil {
		return nil, err
	}
	if more {
		last := &records[len(records)-1]
		page.NextCursor = encodeWorkloadCursor(WorkloadCursor{SyncRank: last.SyncRank, SeenKey: last.SeenKey, ID: last.ID})
	}
	return page, nil
}

// WorkloadCounts is the active fleet's size, in total, by sync state, and
// removed, beside the retired workloads. A workload whose owned table is
// recorded absent counts in Removed and in no sync state: its stored state
// is the agent's honest record of the version it acknowledged, but the
// host enforces none of it (issue #96). Every other active workload is in
// exactly one sync state, so Total is the sum of BySync and Removed. A
// retired workload is outside the attention ordering and counts in Retired
// alone, in no bucket and not in Total (ADR-0023).
type WorkloadCounts struct {
	Total   int64
	BySync  map[innerwallv1.SyncState]int64
	Removed int64
	Retired int64
}

// StatusCount is how many workloads hold one sync state with their owned
// table recorded absent (Removed), or not, and retired, or not.
type StatusCount struct {
	SyncState innerwallv1.SyncState
	Removed   bool
	Retired   bool
	Workloads int64
}

// syncStates are the states a workload can hold, each counted even when
// no workload holds it.
var syncStates = []innerwallv1.SyncState{
	innerwallv1.SyncState_SYNC_STATE_SYNCED,
	innerwallv1.SyncState_SYNC_STATE_PENDING,
	innerwallv1.SyncState_SYNC_STATE_DEGRADED,
	innerwallv1.SyncState_SYNC_STATE_OFFLINE,
}

// CountWorkloads returns how many workloads the fleet holds, in total,
// in each sync state, and removed, from one read of the store, so the
// counts agree with each other. A count is exact or the read fails: an
// active workload stored in a state outside the four is an error, removed
// or not, never left out of a total. A retired workload counts in Retired
// whatever its last sync state.
func (s *Reader) CountWorkloads(ctx context.Context) (*WorkloadCounts, error) {
	stored, err := s.Store.CountWorkloadsByStatus(ctx)
	if err != nil {
		return nil, err
	}
	out := &WorkloadCounts{BySync: make(map[innerwallv1.SyncState]int64, len(syncStates))}
	for _, st := range syncStates {
		out.BySync[st] = 0
	}
	for _, c := range stored {
		if c.Workloads == 0 {
			continue
		}
		if c.Retired {
			out.Retired += c.Workloads
			continue
		}
		if _, known := out.BySync[c.SyncState]; !known {
			return nil, fmt.Errorf("readmodel: %d workloads are stored in unknown sync state %d", c.Workloads, c.SyncState)
		}
		if c.Removed {
			out.Removed += c.Workloads
		} else {
			out.BySync[c.SyncState] += c.Workloads
		}
		out.Total += c.Workloads
	}
	return out, nil
}

// GetWorkload returns one workload, or registry.ErrWorkloadUnknown.
func (s *Reader) GetWorkload(ctx context.Context, id identity.WorkloadID) (*Workload, error) {
	rec, err := s.Store.GetWorkloadRecord(ctx, id)
	if err != nil {
		return nil, err
	}
	w := s.workload(rec, s.now())
	if err := s.nameAddressGroups(ctx, []Workload{w}); err != nil {
		return nil, err
	}
	return &w, nil
}

// nameAddressGroups adds the current name of every address group a set
// behind its floor stands for, reading the groups once and only when one
// is named. A group that no longer exists keeps an empty name.
func (s *Reader) nameAddressGroups(ctx context.Context, ws []Workload) error {
	var refs []*AddressGroupRef
	for i := range ws {
		if e := ws[i].Sync.Inbound.Effective; e != nil {
			for j := range e.SetsBehindFloor {
				if p := e.SetsBehindFloor[j].Peers; p != nil && p.AddressGroup != nil {
					refs = append(refs, p.AddressGroup)
				}
			}
		}
	}
	if len(refs) == 0 {
		return nil
	}
	groups, err := s.Store.ListAddressGroups(ctx)
	if err != nil {
		return err
	}
	names := make(map[uuid.UUID]string, len(groups))
	for i := range groups {
		names[groups[i].ID] = groups[i].Name
	}
	for _, r := range refs {
		r.Name = names[r.ID]
	}
	return nil
}

func (s *Reader) workload(rec *WorkloadRecord, now time.Time) Workload {
	w := Workload{
		ID: rec.ID, Hostname: rec.Hostname, Labels: rec.Labels, Mode: rec.Mode, EnrolledAt: rec.EnrolledAt,
		Addresses: rec.Addresses, Facts: rec.Facts, Agent: rec.Agent, ListeningServices: rec.ListeningServices,
		Sync: SyncStatus{State: rec.SyncState, Error: rec.SyncError, Inbound: rec.Inbound, LastSnapshotSentAt: rec.LastSnapshotSentAt,
			LastAckedAt: rec.LastAckedAt, LastApplyFailedAt: rec.LastApplyFailedAt, Refusal: rec.Refusal},
		Health: Health{
			LastSeenAt:            rec.LastSeenAt,
			Credential:            credentialStatus(rec, now, s.renewalGrace()),
			DroppedFlowRecords:    rec.DroppedFlowRecords,
			SourceOverruns:        rec.SourceOverruns,
			ClockSkew:             rec.ClockSkew,
			OwnedTable:            rec.OwnedTable,
			OwnedTableAbsentSince: rec.OwnedTableAbsentSince,
			LastFlowReportAt:      rec.LastFlowReportAt,
			TelemetryLive:         telemetryLive(rec.LastFlowReportAt, s.FlowWindow, now),
		},
		Lifecycle: LifecycleActive,
		RetiredAt: rec.RetiredAt,
	}
	w.Sync.Inbound = rec.Inbound.clone()
	if rec.Retired() {
		w.Lifecycle = LifecycleRetired
	}
	if w.Labels == nil {
		w.Labels = []registry.Label{}
	}
	if w.Addresses == nil {
		w.Addresses = []netip.Addr{}
	}
	if w.ListeningServices == nil {
		w.ListeningServices = []registry.ListeningService{}
	}
	if w.Agent.Capabilities == nil {
		w.Agent.Capabilities = []string{}
	}
	return w
}

// credentialStatus derives the credential state: expired once the stored
// expiry has passed, renewal-failed while the heartbeat's last renewal
// error stands, renews otherwise; and its lifecycle under grace, by the
// rule admission applies.
func credentialStatus(rec *WorkloadRecord, now time.Time, grace time.Duration) CredentialStatus {
	st := CredentialStatus{State: CredentialRenews, Serial: rec.CredentialSerial, ExpiresAt: rec.CredentialExpiresAt, LastRenewedAt: rec.LastRenewedAt, LastError: rec.CredentialRenewalError, LastLateRenewal: rec.LateRenewal, LastPresented: rec.PresentedCredential}
	switch {
	case !now.Before(rec.CredentialExpiresAt):
		st.State = CredentialExpired
	case rec.CredentialRenewalError != "":
		st.State = CredentialRenewalFailed
	}
	switch enroll.StandingAt(rec.CredentialExpiresAt, now, grace) {
	case enroll.StandingValid:
		st.Lifecycle = CredentialValid
	case enroll.StandingInGrace:
		st.Lifecycle = CredentialInGrace
	case enroll.StandingPastGrace:
		st.Lifecycle = CredentialPastGrace
	}
	st.RenewableUntil = rec.CredentialExpiresAt.Add(grace)
	return st
}

// IsUnknown reports whether err says a workload is not registered.
func IsUnknown(err error) bool {
	return errors.Is(err, registry.ErrWorkloadUnknown)
}
