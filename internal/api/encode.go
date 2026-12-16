package api

import (
	"net/netip"
	"time"

	"github.com/nolateral/nolateral/internal/flowstore"
	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
	"github.com/nolateral/nolateral/internal/policy"
	"github.com/nolateral/nolateral/internal/readmodel"
	"github.com/nolateral/nolateral/internal/registry"
)

// The JSON shapes of the read endpoints. Field names are snake_case and
// timestamps are RFC 3339 in UTC (ADR-0021); enumerations are the names
// the command line prints. These are encodings of the read model's
// types and hold nothing the read model does not.

func timestamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func optionalTimestamp(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := timestamp(*t)
	return &s
}

func optionalString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

type countersJSON struct {
	FlowCount       int64  `json:"flow_count"`
	ConnectionCount uint64 `json:"connection_count"`
	ByteCount       uint64 `json:"byte_count"`
}

func counters(c readmodel.Counters) countersJSON {
	return countersJSON{FlowCount: c.FlowCount, ConnectionCount: c.ConnectionCount, ByteCount: c.ByteCount}
}

type serviceJSON struct {
	Protocol string `json:"protocol"`
	Port     uint16 `json:"port"`
}

func service(s readmodel.Service) serviceJSON {
	return serviceJSON{Protocol: policy.ProtocolName(s.Protocol), Port: s.Port}
}

type ruleJSON struct {
	ID             string `json:"id"`
	AuthoredRuleID string `json:"authored_rule_id,omitempty"`
	Protocol       string `json:"protocol,omitempty"`
}

func rule(r *readmodel.RuleRef) *ruleJSON {
	if r == nil {
		return nil
	}
	out := &ruleJSON{ID: r.ID, AuthoredRuleID: r.AuthoredRuleID}
	if r.Protocol != nolateralv1.Protocol_PROTOCOL_UNSPECIFIED {
		out.Protocol = policy.ProtocolName(r.Protocol)
	}
	return out
}

// peerJSON is a resolved peer as stored at ingest: its kind, the identity
// behind it (a workload id, an address group id, or the bare address),
// the name the registry currently gives that identity, and the label
// snapshot captured at the time for a workload peer.
type peerJSON struct {
	Kind           string            `json:"kind"`
	WorkloadID     string            `json:"workload_id,omitempty"`
	AddressGroupID string            `json:"address_group_id,omitempty"`
	Address        string            `json:"address,omitempty"`
	Name           string            `json:"name,omitempty"`
	Labels         map[string]string `json:"labels"`
}

func peer(p *readmodel.PeerRef) *peerJSON {
	if p == nil {
		return nil
	}
	out := &peerJSON{Kind: p.Kind.String(), Name: p.Name, Labels: p.Labels}
	if out.Labels == nil {
		out.Labels = map[string]string{}
	}
	switch p.Kind {
	case flowstore.PeerWorkload:
		out.WorkloadID = p.Key
	case flowstore.PeerAddressGroup:
		out.AddressGroupID = p.Key
	case flowstore.PeerUnknown:
		out.Address = p.Key
	default:
		out.Address = p.Key
	}
	return out
}

type workloadRefJSON struct {
	ID       string            `json:"id"`
	Hostname string            `json:"hostname"`
	Labels   map[string]string `json:"labels"`
}

func workloadRef(w *readmodel.WorkloadRef) *workloadRefJSON {
	if w == nil {
		return nil
	}
	labels := w.Labels
	if labels == nil {
		labels = map[string]string{}
	}
	return &workloadRefJSON{ID: w.ID.String(), Hostname: w.Hostname, Labels: labels}
}

// --- rollup ------------------------------------------------------------------

type rollupGroupJSON struct {
	Keys map[string]any `json:"keys"`
	countersJSON
	WorkloadCount *int64 `json:"workload_count,omitempty"`
	FirstSeen     string `json:"first_seen"`
	LastSeen      string `json:"last_seen"`
}

type rollupResponse struct {
	From          string            `json:"from"`
	To            string            `json:"to"`
	EffectiveFrom *string           `json:"effective_from"`
	EffectiveTo   *string           `json:"effective_to"`
	GroupBy       []string          `json:"group_by"`
	Groups        []rollupGroupJSON `json:"groups"`
	GroupCount    int64             `json:"group_count"`
	Truncated     bool              `json:"truncated"`
	Totals        countersJSON      `json:"totals"`
}

func rollupJSON(r *readmodel.Rollup) rollupResponse {
	out := rollupResponse{
		From: timestamp(r.Range.From), To: timestamp(r.Range.To),
		EffectiveFrom: optionalTimestamp(r.EffectiveFrom), EffectiveTo: optionalTimestamp(r.EffectiveTo),
		GroupBy: r.GroupBy.Keys(), Groups: make([]rollupGroupJSON, 0, len(r.Groups)),
		GroupCount: r.GroupCount, Truncated: r.Truncated, Totals: counters(r.Totals),
	}
	for i := range r.Groups {
		g := &r.Groups[i]
		keys := make(map[string]any, len(out.GroupBy))
		for _, k := range out.GroupBy {
			switch k {
			case "rule":
				keys[k] = rule(g.Keys.Rule)
			case "peer":
				keys[k] = peer(g.Keys.Peer)
			case "src":
				keys[k] = peer(g.Keys.Src)
			case "dst":
				keys[k] = workloadRef(g.Keys.Dst)
			case "reporter":
				keys[k] = workloadRef(g.Keys.Reporter)
			case "service":
				if g.Keys.Service != nil {
					keys[k] = service(*g.Keys.Service)
				} else {
					keys[k] = nil
				}
			}
		}
		out.Groups = append(out.Groups, rollupGroupJSON{Keys: keys, countersJSON: counters(g.Counters), WorkloadCount: g.WorkloadCount, FirstSeen: timestamp(g.FirstSeen), LastSeen: timestamp(g.LastSeen)})
	}
	return out
}

// --- evidence gaps -------------------------------------------------------------

type gapJSON struct {
	Workload *workloadRefJSON `json:"workload"`
	Kind     string           `json:"kind"`
	Source   *string          `json:"source"`
	From     string           `json:"from"`
	To       string           `json:"to"`
	Count    *uint64          `json:"count"`
}

type gapsResponse struct {
	From      string    `json:"from"`
	To        string    `json:"to"`
	Gaps      []gapJSON `json:"gaps"`
	Truncated bool      `json:"truncated"`
}

func gapsJSON(r *readmodel.Gaps) gapsResponse {
	out := gapsResponse{From: timestamp(r.Range.From), To: timestamp(r.Range.To), Gaps: make([]gapJSON, 0, len(r.Gaps)), Truncated: r.Truncated}
	for i := range r.Gaps {
		g := &r.Gaps[i]
		var source *string
		if name := readmodel.GapSourceName(g.Source); name != "" {
			source = &name
		}
		out.Gaps = append(out.Gaps, gapJSON{
			Workload: workloadRef(&g.Workload), Kind: readmodel.GapKindName(g.Kind), Source: source,
			From: timestamp(g.From), To: timestamp(g.To), Count: g.Count,
		})
	}
	return out
}

// --- flows -------------------------------------------------------------------

type flowJSON struct {
	ID              int64       `json:"id"`
	WindowStart     string      `json:"window_start"`
	WindowEnd       string      `json:"window_end"`
	Peer            *peerJSON   `json:"peer"`
	SrcAddress      string      `json:"src_address"`
	DstAddress      string      `json:"dst_address"`
	Service         serviceJSON `json:"service"`
	Direction       string      `json:"direction"`
	Verdict         string      `json:"verdict"`
	Rule            *ruleJSON   `json:"rule"`
	ConnectionCount uint64      `json:"connection_count"`
	ByteCount       uint64      `json:"byte_count"`
	FirstSeen       string      `json:"first_seen"`
	LastSeen        string      `json:"last_seen"`
	ProcessName     string      `json:"process_name,omitempty"`
}

type flowsResponse struct {
	Workload   *workloadRefJSON `json:"workload"`
	From       string           `json:"from"`
	To         string           `json:"to"`
	Flows      []flowJSON       `json:"flows"`
	NextCursor *string          `json:"next_cursor"`
}

func flowsPageJSON(p *readmodel.FlowsPage) flowsResponse {
	out := flowsResponse{Workload: workloadRef(&p.Workload), From: timestamp(p.Range.From), To: timestamp(p.Range.To), Flows: make([]flowJSON, 0, len(p.Flows)), NextCursor: optionalString(p.NextCursor)}
	for i := range p.Flows {
		f := &p.Flows[i]
		out.Flows = append(out.Flows, flowJSON{
			ID: f.ID, WindowStart: timestamp(f.WindowStart), WindowEnd: timestamp(f.WindowEnd),
			Peer: peer(&f.Peer), SrcAddress: addr(f.SrcAddress), DstAddress: addr(f.DstAddress),
			Service: service(f.Service), Direction: policy.DirectionName(f.Direction), Verdict: readmodel.VerdictName(f.Verdict),
			Rule: rule(f.Rule), ConnectionCount: f.ConnectionCount, ByteCount: f.ByteCount,
			FirstSeen: timestamp(f.FirstSeen), LastSeen: timestamp(f.LastSeen), ProcessName: f.ProcessName,
		})
	}
	return out
}

func addr(a netip.Addr) string {
	if !a.IsValid() {
		return ""
	}
	return a.String()
}

// --- workloads ---------------------------------------------------------------

type osJSON struct {
	Family        string `json:"family"`
	Name          string `json:"name"`
	Version       string `json:"version"`
	KernelVersion string `json:"kernel_version"`
	Architecture  string `json:"architecture"`
}

type agentJSON struct {
	Version      string   `json:"version"`
	Capabilities []string `json:"capabilities"`
}

type listeningServiceJSON struct {
	Protocol    string `json:"protocol"`
	Port        uint32 `json:"port"`
	ProcessName string `json:"process_name"`
	ProcessPath string `json:"process_path"`
}

type syncJSON struct {
	State string `json:"state"`
	Error string `json:"error"`
	// Inbound is the inbound direction's desired state against the
	// effective state the agent reported (ADR-0024 decision 16).
	Inbound directionSyncJSON `json:"inbound"`
	// LastSnapshotSentAt is when the sync path last sent a snapshot.
	LastSnapshotSentAt *string `json:"last_snapshot_sent_at"`
	// LastAckedAt and LastApplyFailedAt are when the agent last reported
	// effective state and last reported an activation that failed.
	LastAckedAt       *string `json:"last_acked_at"`
	LastApplyFailedAt *string `json:"last_apply_failed_at"`
	// Refusal is the refusal that stands between the workload and its
	// policy, or null.
	Refusal *refusalJSON `json:"refusal"`
}

// directionSyncJSON is one direction of the sync object: desired against
// effective, and the reconciliation pass the agent reported with its
// effective state, a field of its own that the sync state never reads.
type directionSyncJSON struct {
	Desired           *desiredDirectionJSON   `json:"desired"`
	PromotionEstimate *promotionEstimateJSON  `json:"promotion_estimate"`
	Effective         *effectiveDirectionJSON `json:"effective"`
	Reconciliation    *reconciliationJSON     `json:"reconciliation"`
}

// reconciliationJSON is a direction's reconciliation pass (ADR-0024
// decision 11), as the agent reported it.
type reconciliationJSON struct {
	State      string  `json:"state"`
	Revision   uint64  `json:"revision"`
	StartedAt  *string `json:"started_at"`
	FinishedAt *string `json:"finished_at"`
	// DurationMS is finished_at less started_at in whole milliseconds;
	// null until the pass has finished.
	DurationMS *int64                    `json:"duration_ms"`
	Reason     string                    `json:"reason"`
	Counts     []reconciliationCountJSON `json:"counts"`
}

type reconciliationCountJSON struct {
	Name  string `json:"name"`
	Value uint64 `json:"value"`
}

func reconciliation(r *readmodel.Reconciliation) *reconciliationJSON {
	if r == nil {
		return nil
	}
	out := &reconciliationJSON{
		State: string(r.State), Revision: r.Revision, StartedAt: optionalTimestamp(r.StartedAt), FinishedAt: optionalTimestamp(r.FinishedAt),
		Reason: r.Reason, Counts: make([]reconciliationCountJSON, 0, len(r.Counts)),
	}
	if d, ok := r.Duration(); ok {
		ms := d.Milliseconds()
		out.DurationMS = &ms
	}
	for _, c := range r.Counts {
		out.Counts = append(out.Counts, reconciliationCountJSON{Name: c.Name, Value: c.Value})
	}
	return out
}

// promotionEstimateJSON is a simulated direction's promotion estimate
// (ADR-0024 decision 12).
type promotionEstimateJSON struct {
	Revision    uint64 `json:"revision"`
	CountedAt   string `json:"counted_at"`
	Revocations uint64 `json:"revocations"`
	Incomplete  bool   `json:"incomplete"`
}

type desiredDirectionJSON struct {
	Revision   uint64 `json:"revision"`
	Mode       string `json:"mode"`
	RenderedAt string `json:"rendered_at"`
}

type effectiveDirectionJSON struct {
	ReportedAt string `json:"reported_at"`
	Revision   uint64 `json:"revision"`
	// Mode is null while the kernel holds no revision of this contract.
	Mode              *string              `json:"mode"`
	ActivatedAt       *string              `json:"activated_at"`
	Activation        string               `json:"activation"`
	Reason            string               `json:"reason"`
	HeldRevision      uint64               `json:"held_revision"`
	SetsBehindFloor   []setBehindFloorJSON `json:"sets_behind_floor"`
	MissingSegmentIDs []string             `json:"missing_segment_ids"`
}

type setBehindFloorJSON struct {
	SetID          string        `json:"set_id"`
	Floor          uint64        `json:"floor"`
	HeldGeneration uint64        `json:"held_generation"`
	Peers          *setPeersJSON `json:"peers"`
}

// setPeersJSON is what a set stands for: exactly one of selector,
// address_group and prefixes is filled, as kind says.
type setPeersJSON struct {
	Kind         string               `json:"kind"`
	Selector     map[string][]string  `json:"selector"`
	AddressGroup *addressGroupRefJSON `json:"address_group"`
	Prefixes     []string             `json:"prefixes"`
}

type addressGroupRefJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func setPeers(p *readmodel.SetPeers) *setPeersJSON {
	if p == nil {
		return nil
	}
	out := &setPeersJSON{Kind: string(p.Kind), Prefixes: p.Prefixes}
	if p.Kind == readmodel.SetPeersSelector {
		out.Selector = map[string][]string(p.Selector)
		if out.Selector == nil {
			out.Selector = map[string][]string{}
		}
	}
	if g := p.AddressGroup; g != nil {
		out.AddressGroup = &addressGroupRefJSON{ID: g.ID.String(), Name: g.Name}
	}
	if out.Prefixes == nil {
		out.Prefixes = []string{}
	}
	return out
}

// ruleSetJSON is one set a rendered rule references, with its
// generation; null only in a dry run's rule as it would be, for a set
// the change would create.
type ruleSetJSON struct {
	ID         string       `json:"id"`
	Generation *uint64      `json:"generation"`
	Peers      setPeersJSON `json:"peers"`
}

func ruleSets(sets []readmodel.RuleSet) []ruleSetJSON {
	out := make([]ruleSetJSON, 0, len(sets))
	for i := range sets {
		r := ruleSetJSON{ID: sets[i].ID, Peers: *setPeers(&sets[i].Peers)}
		if g := sets[i].Generation; g != 0 {
			r.Generation = &g
		}
		out = append(out, r)
	}
	return out
}

func directionSync(d *readmodel.DirectionSync) directionSyncJSON {
	var out directionSyncJSON
	if ds := d.Desired; ds != nil {
		out.Desired = &desiredDirectionJSON{Revision: ds.Revision, Mode: policy.ModeName(ds.Mode), RenderedAt: timestamp(ds.RenderedAt)}
	}
	if pe := d.PromotionEstimate; pe != nil {
		out.PromotionEstimate = &promotionEstimateJSON{Revision: pe.Revision, CountedAt: timestamp(pe.CountedAt), Revocations: pe.Revocations, Incomplete: pe.Incomplete}
	}
	if e := d.Effective; e != nil {
		ej := &effectiveDirectionJSON{
			ReportedAt: timestamp(e.ReportedAt), Revision: e.Revision, ActivatedAt: optionalTimestamp(e.ActivatedAt),
			Activation: string(e.Activation), Reason: e.Reason, HeldRevision: e.HeldRevision,
			SetsBehindFloor: make([]setBehindFloorJSON, 0, len(e.SetsBehindFloor)), MissingSegmentIDs: e.MissingSegmentIDs,
		}
		if e.Revision != 0 && e.Mode != nolateralv1.EnforcementMode_ENFORCEMENT_MODE_UNSPECIFIED {
			m := policy.ModeName(e.Mode)
			ej.Mode = &m
		}
		for i := range e.SetsBehindFloor {
			b := &e.SetsBehindFloor[i]
			ej.SetsBehindFloor = append(ej.SetsBehindFloor, setBehindFloorJSON{SetID: b.SetID, Floor: b.Floor, HeldGeneration: b.HeldGeneration, Peers: setPeers(b.Peers)})
		}
		if ej.MissingSegmentIDs == nil {
			ej.MissingSegmentIDs = []string{}
		}
		out.Effective = ej
	}
	out.Reconciliation = reconciliation(d.Reconciliation)
	return out
}

// refusalJSON is a sync refusal: both contract versions for a contract
// version refusal, the unknown feature names for an incompatible policy.
type refusalJSON struct {
	Kind                        string   `json:"kind"`
	At                          string   `json:"at"`
	AgentContractVersion        *uint32  `json:"agent_contract_version"`
	ControlPlaneContractVersion *uint32  `json:"control_plane_contract_version"`
	Features                    []string `json:"features"`
}

func refusal(r *registry.SyncRefusal) *refusalJSON {
	if r == nil {
		return nil
	}
	out := &refusalJSON{Kind: readmodel.RefusalName(r.Kind), At: timestamp(r.At), Features: r.Features}
	if out.Features == nil {
		out.Features = []string{}
	}
	if r.Kind == registry.RefusalContractVersion {
		agent, cp := r.AgentContract, r.ControlPlaneContract
		out.AgentContractVersion, out.ControlPlaneContractVersion = &agent, &cp
	}
	return out
}

type credentialJSON struct {
	State           string           `json:"state"`
	Lifecycle       string           `json:"lifecycle"`
	RenewableUntil  string           `json:"renewable_until"`
	Serial          string           `json:"serial"`
	ExpiresAt       string           `json:"expires_at"`
	LastRenewedAt   *string          `json:"last_renewed_at"`
	LastError       string           `json:"last_error"`
	LastLateRenewal *lateRenewalJSON `json:"last_late_renewal"`
	LastPresented   *presentedJSON   `json:"last_presented"`
}

type presentedJSON struct {
	Serial    string `json:"serial"`
	ExpiresAt string `json:"expires_at"`
}

type lateRenewalJSON struct {
	RenewedAt string `json:"renewed_at"`
	ExpiredAt string `json:"expired_at"`
}

type healthJSON struct {
	LastSeenAt         *string        `json:"last_seen_at"`
	LastFlowReportAt   *string        `json:"last_flow_report_at"`
	TelemetryLive      bool           `json:"telemetry_live"`
	Credential         credentialJSON `json:"credential"`
	DroppedFlowRecords uint64         `json:"dropped_flow_records"`
	SourceOverruns     uint64         `json:"source_overruns"`
	ClockSkew          *clockSkewJSON `json:"clock_skew"`
	OwnedTable         ownedTableJSON `json:"owned_table"`
}

type ownedTableJSON struct {
	State       string  `json:"state"`
	AbsentSince *string `json:"absent_since"`
}

type clockSkewJSON struct {
	OffsetSeconds int64  `json:"offset_seconds"`
	ObservedAt    string `json:"observed_at"`
	Current       bool   `json:"current"`
}

type workloadResponse struct {
	ID                string                 `json:"id"`
	Hostname          string                 `json:"hostname"`
	Labels            map[string]string      `json:"labels"`
	Mode              string                 `json:"mode"`
	EnrolledAt        string                 `json:"enrolled_at"`
	Addresses         []string               `json:"addresses"`
	OS                *osJSON                `json:"os"`
	Agent             agentJSON              `json:"agent"`
	ListeningServices []listeningServiceJSON `json:"listening_services"`
	Sync              syncJSON               `json:"sync"`
	Health            healthJSON             `json:"health"`
	Lifecycle         string                 `json:"lifecycle"`
	RetiredAt         *string                `json:"retired_at"`
}

func labelMap(labels []registry.Label) map[string]string {
	m := make(map[string]string, len(labels))
	for _, l := range labels {
		m[l.Key] = l.Value
	}
	return m
}

func workloadJSON(w *readmodel.Workload) workloadResponse {
	out := workloadResponse{
		ID: w.ID.String(), Hostname: w.Hostname, Labels: labelMap(w.Labels), Mode: policy.ModeName(w.Mode), EnrolledAt: timestamp(w.EnrolledAt),
		Addresses:         make([]string, 0, len(w.Addresses)),
		Agent:             agentJSON{Version: w.Agent.Version, Capabilities: w.Agent.Capabilities},
		ListeningServices: make([]listeningServiceJSON, 0, len(w.ListeningServices)),
		Sync: syncJSON{State: readmodel.SyncStateName(w.Sync.State), Error: w.Sync.Error, Inbound: directionSync(&w.Sync.Inbound), LastSnapshotSentAt: optionalTimestamp(w.Sync.LastSnapshotSentAt),
			LastAckedAt: optionalTimestamp(w.Sync.LastAckedAt), LastApplyFailedAt: optionalTimestamp(w.Sync.LastApplyFailedAt), Refusal: refusal(w.Sync.Refusal)},
		Health: healthJSON{
			LastSeenAt:       optionalTimestamp(w.Health.LastSeenAt),
			LastFlowReportAt: optionalTimestamp(w.Health.LastFlowReportAt),
			TelemetryLive:    w.Health.TelemetryLive,
			Credential: credentialJSON{State: string(w.Health.Credential.State), Lifecycle: string(w.Health.Credential.Lifecycle),
				RenewableUntil: timestamp(w.Health.Credential.RenewableUntil), Serial: w.Health.Credential.Serial, ExpiresAt: timestamp(w.Health.Credential.ExpiresAt),
				LastRenewedAt: optionalTimestamp(w.Health.Credential.LastRenewedAt), LastError: w.Health.Credential.LastError},
			DroppedFlowRecords: w.Health.DroppedFlowRecords,
			SourceOverruns:     w.Health.SourceOverruns,
			OwnedTable:         ownedTableJSON{State: readmodel.OwnedTableStateName(w.Health.OwnedTable), AbsentSince: optionalTimestamp(w.Health.OwnedTableAbsentSince)},
		},
		Lifecycle: string(w.Lifecycle),
		RetiredAt: optionalTimestamp(w.RetiredAt),
	}
	if l := w.Health.Credential.LastLateRenewal; l != nil {
		out.Health.Credential.LastLateRenewal = &lateRenewalJSON{RenewedAt: timestamp(l.RenewedAt), ExpiredAt: timestamp(l.ExpiredAt)}
	}
	if p := w.Health.Credential.LastPresented; p != nil {
		out.Health.Credential.LastPresented = &presentedJSON{Serial: p.Serial, ExpiresAt: timestamp(p.ExpiresAt)}
	}
	if c := w.Health.ClockSkew; c != nil {
		out.Health.ClockSkew = &clockSkewJSON{OffsetSeconds: int64(c.Offset.Round(time.Second) / time.Second), ObservedAt: timestamp(c.ObservedAt), Current: c.Current}
	}
	if out.Agent.Capabilities == nil {
		out.Agent.Capabilities = []string{}
	}
	for _, a := range w.Addresses {
		out.Addresses = append(out.Addresses, a.String())
	}
	if os := w.Facts.GetOs(); os != nil {
		out.OS = &osJSON{Family: os.GetFamily(), Name: os.GetName(), Version: os.GetVersion(), KernelVersion: os.GetKernelVersion(), Architecture: os.GetArchitecture()}
	}
	for _, s := range w.ListeningServices {
		out.ListeningServices = append(out.ListeningServices, listeningServiceJSON{Protocol: policy.ProtocolName(s.Protocol), Port: s.Port, ProcessName: s.ProcessName, ProcessPath: s.ProcessPath})
	}
	return out
}

type workloadsResponse struct {
	Workloads  []workloadResponse `json:"workloads"`
	NextCursor *string            `json:"next_cursor"`
}

func workloadsPageJSON(p *readmodel.WorkloadsPage) workloadsResponse {
	out := workloadsResponse{Workloads: make([]workloadResponse, 0, len(p.Workloads)), NextCursor: optionalString(p.NextCursor)}
	for i := range p.Workloads {
		out.Workloads = append(out.Workloads, workloadJSON(&p.Workloads[i]))
	}
	return out
}

type workloadCountsResponse struct {
	Total       int64            `json:"total"`
	BySyncState map[string]int64 `json:"by_sync_state"`
	Removed     int64            `json:"removed"`
	Retired     int64            `json:"retired"`
}

func workloadCountsJSON(c *readmodel.WorkloadCounts) workloadCountsResponse {
	out := workloadCountsResponse{Total: c.Total, BySyncState: make(map[string]int64, len(c.BySync)), Removed: c.Removed, Retired: c.Retired}
	for st, n := range c.BySync {
		out.BySyncState[readmodel.SyncStateName(st)] = n
	}
	return out
}

// --- rendered policy -------------------------------------------------------

type portRangeJSON struct {
	Start uint32 `json:"start"`
	End   uint32 `json:"end"`
}

type rulesetRefJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type renderedRuleJSON struct {
	ID             string          `json:"id"`
	AuthoredRuleID string          `json:"authored_rule_id,omitempty"`
	Ruleset        *rulesetRefJSON `json:"ruleset"`
	Description    string          `json:"description"`
	CreatedAt      *string         `json:"created_at"`
	UpdatedAt      *string         `json:"updated_at"`
	Protocol       string          `json:"protocol"`
	Ports          []portRangeJSON `json:"ports"`
	PeerCIDRs      []string        `json:"peer_cidrs"`
	Sets           []ruleSetJSON   `json:"sets"`
	Verdict        string          `json:"verdict"`
}

type renderedPolicyResponse struct {
	Workload        *workloadRefJSON   `json:"workload"`
	Version         uint64             `json:"version"`
	Mode            string             `json:"mode"`
	RenderedAt      *string            `json:"rendered_at"`
	TerminalVerdict string             `json:"terminal_verdict"`
	Rules           []renderedRuleJSON `json:"rules"`
}

func renderedPolicyJSON(p *readmodel.RenderedPolicy) renderedPolicyResponse {
	out := renderedPolicyResponse{
		Workload: workloadRef(&p.Workload), Version: p.Version, Mode: policy.ModeName(p.Mode), RenderedAt: optionalTimestamp(p.RenderedAt),
		TerminalVerdict: readmodel.VerdictName(p.TerminalVerdict), Rules: make([]renderedRuleJSON, 0, len(p.Rules)),
	}
	for i := range p.Rules {
		r := &p.Rules[i]
		rj := renderedRuleJSON{ID: r.ID, AuthoredRuleID: r.AuthoredRuleID, Description: r.Description, CreatedAt: optionalTimestamp(r.CreatedAt), UpdatedAt: optionalTimestamp(r.UpdatedAt),
			Protocol: policy.ProtocolName(r.Protocol), Ports: make([]portRangeJSON, 0, len(r.Ports)), PeerCIDRs: r.PeerCIDRs, Sets: ruleSets(r.Sets), Verdict: readmodel.VerdictName(r.Verdict)}
		if rj.PeerCIDRs == nil {
			rj.PeerCIDRs = []string{}
		}
		for _, pr := range r.Ports {
			rj.Ports = append(rj.Ports, portRangeJSON{Start: pr.Start, End: pr.End})
		}
		if r.Ruleset != nil {
			rj.Ruleset = &rulesetRefJSON{ID: r.Ruleset.ID.String(), Name: r.Ruleset.Name}
		}
		out.Rules = append(out.Rules, rj)
	}
	return out
}
