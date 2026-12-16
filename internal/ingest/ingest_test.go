package ingest

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/nolateral/nolateral/internal/flowstore"
	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
	"github.com/nolateral/nolateral/internal/identity"
	"github.com/nolateral/nolateral/internal/policy"
	"github.com/nolateral/nolateral/internal/registry"
)

func mustID(t *testing.T) identity.WorkloadID {
	t.Helper()
	id, err := identity.NewWorkloadID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// TestResolvePrecedence checks that a workload's current address beats an
// address group containing it, that the most specific group beats a wider
// one, that an address matching nothing resolves to itself, and that the
// label snapshot is a copy of the workload's labels at that moment.
func TestResolvePrecedence(t *testing.T) {
	web := registry.Workload{ID: mustID(t), Labels: []registry.Label{{Key: "role", Value: "web"}, {Key: "env", Value: "prod"}}, Addresses: []netip.Addr{netip.MustParseAddr("10.0.0.20"), netip.MustParseAddr("fd00::20")}}
	wide := policy.AddressGroup{ID: uuid.MustParse("00000000-0000-0000-0000-00000000aaaa"), Name: "corp", CIDRs: []string{"10.0.0.0/8"}}
	narrow := policy.AddressGroup{ID: uuid.MustParse("00000000-0000-0000-0000-00000000bbbb"), Name: "office", CIDRs: []string{"10.0.0.0/24", "192.168.1.7"}}
	idx := BuildIndex([]registry.Workload{web}, []policy.AddressGroup{wide, narrow})

	// Workload beats every group, and the labels are a snapshot.
	p := idx.Resolve(netip.MustParseAddr("10.0.0.20"))
	if p.Kind != flowstore.PeerWorkload || p.Key != web.ID.String() || p.Labels["role"] != "web" || p.Labels["env"] != "prod" {
		t.Fatalf("workload address resolved to %+v", p)
	}
	p.Labels["role"] = "changed"
	if idx.Resolve(netip.MustParseAddr("10.0.0.20")).Labels["role"] != "web" {
		t.Fatal("label snapshot aliases the index")
	}
	if p := idx.Resolve(netip.MustParseAddr("::ffff:10.0.0.20")); p.Kind != flowstore.PeerWorkload {
		t.Fatalf("mapped v4 address resolved to %+v", p)
	}
	// Most specific group wins.
	if p := idx.Resolve(netip.MustParseAddr("10.0.0.99")); p.Kind != flowstore.PeerAddressGroup || p.Key != narrow.ID.String() {
		t.Fatalf("10.0.0.99 resolved to %+v", p)
	}
	if p := idx.Resolve(netip.MustParseAddr("10.9.9.9")); p.Kind != flowstore.PeerAddressGroup || p.Key != wide.ID.String() {
		t.Fatalf("10.9.9.9 resolved to %+v", p)
	}
	// A bare address in a group is a host route.
	if p := idx.Resolve(netip.MustParseAddr("192.168.1.7")); p.Key != narrow.ID.String() {
		t.Fatalf("192.168.1.7 resolved to %+v", p)
	}
	// Nothing matches: the address is the peer.
	if p := idx.Resolve(netip.MustParseAddr("192.168.1.8")); p.Kind != flowstore.PeerUnknown || p.Key != "192.168.1.8" || len(p.Labels) != 0 {
		t.Fatalf("unknown resolved to %+v", p)
	}
}

type fakeDirectory struct {
	workloads []registry.Workload
	groups    []policy.AddressGroup
}

func (f *fakeDirectory) ListWorkloads(context.Context) ([]registry.Workload, error) {
	return f.workloads, nil
}

func (f *fakeDirectory) ListAddressGroups(context.Context) ([]policy.AddressGroup, error) {
	return f.groups, nil
}

type fakeFlows struct {
	flowstore.FlowStore
	windows []flowstore.Window
	derived []flowstore.Gap
	gapsErr error
}

func (f *fakeFlows) WriteWindow(_ context.Context, w flowstore.Window) (int, error) {
	f.windows = append(f.windows, w)
	return len(w.Records), nil
}

func (f *fakeFlows) WriteGaps(_ context.Context, _ identity.WorkloadID, gaps []flowstore.Gap) error {
	if f.gapsErr != nil {
		return f.gapsErr
	}
	f.derived = append(f.derived, gaps...)
	return nil
}

// TestIngestValidatesAndResolves checks that malformed records are skipped
// while the rest of the window lands resolved, that an inverted window is
// refused, and that an unregistered reporter is refused.
func TestIngestValidatesAndResolves(t *testing.T) {
	db := registry.Workload{ID: mustID(t), Addresses: []netip.Addr{netip.MustParseAddr("10.0.0.10")}}
	web := registry.Workload{ID: mustID(t), Labels: []registry.Label{{Key: "role", Value: "web"}}, Addresses: []netip.Addr{netip.MustParseAddr("10.0.0.20")}}
	flows := &fakeFlows{}
	svc := &Service{Directory: &fakeDirectory{workloads: []registry.Workload{db, web}}, Flows: flows}
	start := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	good := &nolateralv1.FlowRecord{SrcAddress: "10.0.0.20", DstAddress: "10.0.0.10", DstPort: 5432, Protocol: nolateralv1.Protocol_PROTOCOL_TCP, Direction: nolateralv1.Direction_DIRECTION_INBOUND, Decision: nolateralv1.PolicyDecision_POLICY_DECISION_OBSERVED, ConnectionCount: 3, ByteCount: 300}
	bad := []*nolateralv1.FlowRecord{
		{SrcAddress: "not-an-address", DstAddress: "10.0.0.10", Protocol: nolateralv1.Protocol_PROTOCOL_TCP, Direction: nolateralv1.Direction_DIRECTION_INBOUND, Decision: nolateralv1.PolicyDecision_POLICY_DECISION_OBSERVED},
		{SrcAddress: "10.0.0.20", DstAddress: "10.0.0.10", DstPort: 70000, Protocol: nolateralv1.Protocol_PROTOCOL_TCP, Direction: nolateralv1.Direction_DIRECTION_INBOUND, Decision: nolateralv1.PolicyDecision_POLICY_DECISION_OBSERVED},
		{SrcAddress: "10.0.0.20", DstAddress: "10.0.0.10", DstPort: 80, Direction: nolateralv1.Direction_DIRECTION_INBOUND, Decision: nolateralv1.PolicyDecision_POLICY_DECISION_OBSERVED},
		{SrcAddress: "10.0.0.20", DstAddress: "10.0.0.10", DstPort: 80, Protocol: nolateralv1.Protocol_PROTOCOL_TCP, Direction: nolateralv1.Direction_DIRECTION_OUTBOUND, Decision: nolateralv1.PolicyDecision_POLICY_DECISION_OBSERVED},
		{SrcAddress: "10.0.0.20", DstAddress: "10.0.0.10", DstPort: 80, Protocol: nolateralv1.Protocol_PROTOCOL_TCP, Direction: nolateralv1.Direction_DIRECTION_INBOUND},
		{SrcAddress: "10.0.0.20", DstAddress: "10.0.0.10", DstPort: 80, Protocol: nolateralv1.Protocol_PROTOCOL_TCP, Direction: nolateralv1.Direction_DIRECTION_INBOUND, Decision: nolateralv1.PolicyDecision_POLICY_DECISION_OBSERVED, FirstSeen: timestamppb.New(end), LastSeen: timestamppb.New(start)},
	}
	req := &nolateralv1.ReportFlowsRequest{WindowStart: timestamppb.New(start), WindowEnd: timestamppb.New(end), Records: append([]*nolateralv1.FlowRecord{good}, bad...)}
	res, err := svc.Ingest(context.Background(), db.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Accepted != 1 || res.Rejected != len(bad) {
		t.Fatalf("result = %+v, want 1 accepted and %d rejected", res, len(bad))
	}
	w := flows.windows[0]
	if w.WorkloadID != db.ID || !w.Start.Equal(start) || !w.End.Equal(end) || len(w.Records) != 1 {
		t.Fatalf("window = %+v", w)
	}
	r := w.Records[0]
	if r.Peer.Kind != flowstore.PeerWorkload || r.Peer.Key != web.ID.String() || r.Peer.Labels["role"] != "web" {
		t.Fatalf("peer = %+v", r.Peer)
	}
	// Unset instants default to the window bounds.
	if !r.FirstSeen.Equal(start) || !r.LastSeen.Equal(end) || r.ConnectionCount != 3 || r.ByteCount != 300 || r.DstPort != 5432 {
		t.Fatalf("record = %+v", r)
	}

	// Inverted window.
	_, err = svc.Ingest(context.Background(), db.ID, &nolateralv1.ReportFlowsRequest{WindowStart: timestamppb.New(end), WindowEnd: timestamppb.New(start)})
	if err != ErrInvalidWindow { //nolint:errorlint // sentinel returned directly
		t.Fatalf("inverted window err = %v", err)
	}
	// Unknown reporter.
	_, err = svc.Ingest(context.Background(), mustID(t), req)
	if err != registry.ErrWorkloadUnknown { //nolint:errorlint // sentinel returned directly
		t.Fatalf("unknown reporter err = %v", err)
	}
}

// TestIngestGaps checks evidence gaps on a report: valid gaps are stored
// with the window under the credential's workload, whatever their bounds
// relative to the window, with a count only where one was sent; malformed
// ones are skipped and counted; and a report carrying gaps and no records
// still lands its gaps.
func TestIngestGaps(t *testing.T) {
	db := registry.Workload{ID: mustID(t), Addresses: []netip.Addr{netip.MustParseAddr("10.0.0.10")}}
	flows := &fakeFlows{}
	svc := &Service{Directory: &fakeDirectory{workloads: []registry.Workload{db}}, Flows: flows}
	start := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	ts := func(d time.Duration) *timestamppb.Timestamp { return timestamppb.New(start.Add(d)) }
	five := uint64(5)
	req := &nolateralv1.ReportFlowsRequest{WindowStart: timestamppb.New(start), WindowEnd: timestamppb.New(end), Gaps: []*nolateralv1.EvidenceGap{
		{Kind: nolateralv1.EvidenceGapKind_EVIDENCE_GAP_KIND_SOURCE_OVERRUN, Source: nolateralv1.EvidenceSource_EVIDENCE_SOURCE_NFLOG, From: ts(-time.Hour), To: ts(-59 * time.Minute)},
		{Kind: nolateralv1.EvidenceGapKind_EVIDENCE_GAP_KIND_BUFFER_OVERFLOW, From: ts(-2 * time.Hour), To: ts(-time.Hour), Count: &five},
		{Kind: nolateralv1.EvidenceGapKind_EVIDENCE_GAP_KIND_TABLE_REMOVED, From: ts(-3 * time.Minute), To: ts(time.Minute)},
		{Source: nolateralv1.EvidenceSource_EVIDENCE_SOURCE_NFLOG, From: ts(0), To: ts(time.Second)}, // no kind
		{Kind: 9, From: ts(0), To: ts(time.Second)}, // unknown kind
		{Kind: nolateralv1.EvidenceGapKind_EVIDENCE_GAP_KIND_SOURCE_RESTART, Source: 7, From: ts(0), To: ts(time.Second)},                                                    // unknown source
		{Kind: nolateralv1.EvidenceGapKind_EVIDENCE_GAP_KIND_SOURCE_RESTART, From: ts(0)},                                                                                    // no end
		{Kind: nolateralv1.EvidenceGapKind_EVIDENCE_GAP_KIND_SOURCE_RESTART, Source: nolateralv1.EvidenceSource_EVIDENCE_SOURCE_CONNTRACK, From: ts(time.Second), To: ts(0)}, // inverted
	}}
	res, err := svc.Ingest(context.Background(), db.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Accepted != 0 || res.Gaps != 3 || res.GapsRejected != 5 {
		t.Fatalf("result = %+v, want 3 gaps accepted and 5 rejected", res)
	}
	w := flows.windows[0]
	if w.WorkloadID != db.ID || len(w.Records) != 0 || len(w.Gaps) != 3 {
		t.Fatalf("window = %+v", w)
	}
	overrun, overflow, removed := w.Gaps[0], w.Gaps[1], w.Gaps[2]
	if removed.Kind != nolateralv1.EvidenceGapKind_EVIDENCE_GAP_KIND_TABLE_REMOVED || removed.Count != nil || !removed.To.Equal(end) {
		t.Fatalf("table removed = %+v", removed)
	}
	if overrun.Kind != nolateralv1.EvidenceGapKind_EVIDENCE_GAP_KIND_SOURCE_OVERRUN || overrun.Source != nolateralv1.EvidenceSource_EVIDENCE_SOURCE_NFLOG || overrun.Count != nil || !overrun.From.Equal(start.Add(-time.Hour)) {
		t.Fatalf("overrun = %+v", overrun)
	}
	if overflow.Count == nil || *overflow.Count != 5 || overflow.Source != nolateralv1.EvidenceSource_EVIDENCE_SOURCE_UNSPECIFIED {
		t.Fatalf("overflow = %+v", overflow)
	}
}

type reportCall struct {
	id identity.WorkloadID
	at time.Time
}

// fakeReports keeps the latest receipt per workload and hands back the one
// a record replaces, as the store's locking statement does, with the agent
// process the latest heartbeat proved running, which tests set in proc.
type fakeReports struct {
	calls []reportCall
	last  map[identity.WorkloadID]time.Time
	proc  *registry.AgentProcess
	err   error
}

func (f *fakeReports) RecordFlowReport(_ context.Context, id identity.WorkloadID, at time.Time) (*time.Time, *registry.AgentProcess, bool, error) {
	if f.err != nil {
		return nil, nil, false, f.err
	}
	f.calls = append(f.calls, reportCall{id, at})
	if f.last == nil {
		f.last = map[identity.WorkloadID]time.Time{}
	}
	prev, ok := f.last[id]
	if ok && !prev.Before(at) {
		return nil, nil, false, nil
	}
	f.last[id] = at
	if !ok {
		return nil, f.proc, true, nil
	}
	return &prev, f.proc, true, nil
}

// TestIngestRecordsEveryReportReceipt checks that every report from a
// registered workload stamps its receipt on the workload, a quiet window
// and one refused for its bounds alike, since each proves the agent is
// running whatever its sync stream is doing (issue #61); a report from an
// unregistered workload stamps nothing.
func TestIngestRecordsEveryReportReceipt(t *testing.T) {
	db := registry.Workload{ID: mustID(t)}
	now := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	reports := &fakeReports{}
	svc := &Service{Directory: &fakeDirectory{workloads: []registry.Workload{db}}, Flows: &fakeFlows{}, Reports: reports, Now: func() time.Time { return now }}
	quiet := &nolateralv1.ReportFlowsRequest{WindowStart: timestamppb.New(now.Add(-time.Minute)), WindowEnd: timestamppb.New(now)}
	if _, err := svc.Ingest(context.Background(), db.ID, quiet); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Ingest(context.Background(), db.ID, &nolateralv1.ReportFlowsRequest{}); !errors.Is(err, ErrInvalidWindow) {
		t.Fatalf("bare report: err = %v", err)
	}
	if _, err := svc.Ingest(context.Background(), mustID(t), quiet); !errors.Is(err, registry.ErrWorkloadUnknown) {
		t.Fatalf("unknown reporter: err = %v", err)
	}
	if len(reports.calls) != 2 || reports.calls[0] != (reportCall{db.ID, now}) || reports.calls[1] != (reportCall{db.ID, now}) {
		t.Fatalf("receipts = %+v, want two for %s at %v", reports.calls, db.ID, now)
	}
}

// TestRetiredWorkloadResolvesNothing checks that a retired workload's
// last addresses no longer resolve to it at ingest: they may already
// belong to whatever replaced it, and fall through to the address groups,
// then to the address itself (ADR-0023).
func TestRetiredWorkloadResolvesNothing(t *testing.T) {
	retiredAt := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	gone := registry.Workload{ID: mustID(t), Labels: []registry.Label{{Key: "role", Value: "web"}}, Addresses: []netip.Addr{netip.MustParseAddr("10.0.0.20"), netip.MustParseAddr("192.168.1.8")}, RetiredAt: &retiredAt}
	group := policy.AddressGroup{ID: uuid.MustParse("00000000-0000-0000-0000-00000000aaaa"), Name: "corp", CIDRs: []string{"10.0.0.0/8"}}
	idx := BuildIndex([]registry.Workload{gone}, []policy.AddressGroup{group})
	if p := idx.Resolve(netip.MustParseAddr("10.0.0.20")); p.Kind != flowstore.PeerAddressGroup || p.Key != group.ID.String() {
		t.Fatalf("a retired workload's address resolved to %+v, want the group", p)
	}
	if p := idx.Resolve(netip.MustParseAddr("192.168.1.8")); p.Kind != flowstore.PeerUnknown || p.Key != "192.168.1.8" {
		t.Fatalf("a retired workload's address resolved to %+v, want the address", p)
	}
}

// TestSilenceAtRetirement checks the retirement form of the silence
// derivation against the report form's rules (ADR-0023, issue #126).
func TestSilenceAtRetirement(t *testing.T) {
	at := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	window := time.Minute
	old := at.Add(-10 * time.Minute)
	recent := at.Add(-2 * window)
	ran := &registry.AgentProcess{StartedAt: old.Add(-time.Hour), HeartbeatAt: at.Add(-20 * time.Second)}
	restarted := &registry.AgentProcess{StartedAt: old.Add(time.Minute), HeartbeatAt: at.Add(-20 * time.Second)}
	for _, c := range []struct {
		name   string
		prev   *time.Time
		proc   *registry.AgentProcess
		window time.Duration
		gap    bool
	}{
		{"silent past the allowance", &old, nil, window, true},
		{"a restart inside the silence", &old, restarted, window, true},
		{"within the allowance", &recent, nil, window, false},
		{"one process ran through", &old, ran, window, false},
		{"never reported", nil, nil, window, false},
		{"no window to judge by", &old, nil, 0, false},
	} {
		g, ok := SilenceAtRetirement(c.prev, c.proc, at, c.window)
		if ok != c.gap {
			t.Fatalf("%s: gap %v, want %v", c.name, ok, c.gap)
		}
		if ok && (g.Kind != nolateralv1.EvidenceGapKind_EVIDENCE_GAP_KIND_AGENT_SILENT || !g.From.Equal(*c.prev) || !g.To.Equal(at) || g.Count != nil) {
			t.Fatalf("%s: gap %+v, want agent_silent from %v to %v", c.name, g, *c.prev, at)
		}
	}
}

func TestOutboundObservationIngest(t *testing.T) {
	client := registry.Workload{ID: mustID(t), Addresses: []netip.Addr{netip.MustParseAddr("10.0.0.10")}}
	server := registry.Workload{ID: mustID(t), Addresses: []netip.Addr{netip.MustParseAddr("10.0.0.20")}, Labels: []registry.Label{{Key:"role", Value:"web"}}}
	flows := &fakeFlows{}
	svc := &Service{Directory:&fakeDirectory{workloads:[]registry.Workload{client,server}}, Flows:flows, AllowOutbound:true}
	start := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	record := func(dst string, decision nolateralv1.PolicyDecision, rule string) *nolateralv1.FlowRecord {
		return &nolateralv1.FlowRecord{SrcAddress:"10.0.0.10", DstAddress:dst, DstPort:443,
			Protocol:nolateralv1.Protocol_PROTOCOL_TCP, Direction:nolateralv1.Direction_DIRECTION_OUTBOUND,
			Decision:decision, MatchedRuleId:rule, ConnectionCount:1}
	}
	observed := nolateralv1.PolicyDecision_POLICY_DECISION_OBSERVED
	req := &nolateralv1.ReportFlowsRequest{WindowStart:timestamppb.New(start), WindowEnd:timestamppb.New(end),
		Records:[]*nolateralv1.FlowRecord{
			record("10.0.0.20", observed, ""),
			record("192.0.2.10", observed, ""),
			record("10.0.0.20", nolateralv1.PolicyDecision_POLICY_DECISION_ALLOWED, ""),
			record("10.0.0.20", nolateralv1.PolicyDecision_POLICY_DECISION_WOULD_BLOCK, ""),
			record("10.0.0.20", nolateralv1.PolicyDecision_POLICY_DECISION_BLOCKED, ""),
			record("10.0.0.20", observed, "fake-rule"),
		}}
	res, err := svc.Ingest(context.Background(), client.ID, req)
	if err != nil || res.Accepted != 2 || res.Rejected != 4 {
		t.Fatalf("outbound ingest = %+v, %v", res, err)
	}
	w := flows.windows[0]
	if w.WorkloadID != client.ID || len(w.Records) != 2 {
		t.Fatalf("outbound reporter or count changed: %+v", w)
	}
	if p := w.Records[0].Peer; p.Kind != flowstore.PeerWorkload || p.Key != server.ID.String() || p.Labels["role"] != "web" {
		t.Fatalf("expected destination workload peer, got %+v", p)
	}
	if p := w.Records[1].Peer; p.Kind != flowstore.PeerUnknown || p.Key != "192.0.2.10" {
		t.Fatalf("expected unmanaged destination peer, got %+v", p)
	}
	for _, r := range w.Records {
		if r.Direction != nolateralv1.Direction_DIRECTION_OUTBOUND || r.Decision != observed || r.MatchedRuleID != "" {
			t.Fatalf("outbound observation changed: %+v", r)
		}
	}
	svc.AllowOutbound = false
	res, err = svc.Ingest(context.Background(), client.ID, req)
	if err != nil || res.Accepted != 0 || res.Rejected != len(req.Records) {
		t.Fatalf("disabled outbound ingest = %+v, %v", res, err)
	}
}
