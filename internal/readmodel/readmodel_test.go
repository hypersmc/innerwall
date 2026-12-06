package readmodel_test

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/innerwall-dev/innerwall/internal/compiler"
	"github.com/innerwall-dev/innerwall/internal/flowstore"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/policy"
	"github.com/innerwall-dev/innerwall/internal/readmodel"
	"github.com/innerwall-dev/innerwall/internal/readmodel/readmodeltest"
	"github.com/innerwall-dev/innerwall/internal/registry"
	"github.com/innerwall-dev/innerwall/internal/rendered"
)

var now = time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)

type fixture struct {
	store  *readmodeltest.MemStore
	flows  *readmodeltest.MemFlows
	reader *readmodel.Reader
	web    identity.WorkloadID
	db     identity.WorkloadID
	group  policy.AddressGroup
	rule   policy.Rule
	ruleID string
}

func newFixture() *fixture {
	web, _ := identity.NewWorkloadID()
	db, _ := identity.NewWorkloadID()
	seen := now.Add(-time.Minute)
	rule := policy.Rule{ID: uuid.New(), Direction: innerwallv1.Direction_DIRECTION_INBOUND, Enabled: true, Description: "postgres from web"}
	rs := policy.Ruleset{ID: uuid.New(), Name: "web-to-db", Enabled: true, Scope: policy.Selector{"role": {"db"}}, Rules: []policy.Rule{rule}, CreatedAt: now.Add(-2 * time.Hour), UpdatedAt: now.Add(-time.Hour)}
	ruleID := rendered.RuleID(rule.ID.String(), innerwallv1.Protocol_PROTOCOL_TCP)
	group := policy.AddressGroup{ID: uuid.New(), Name: "office", CIDRs: []string{"192.0.2.0/24"}}
	renderedAt := now.Add(-30 * time.Minute)
	st := &readmodeltest.MemStore{
		Workloads: []readmodel.WorkloadRecord{
			{Workload: registry.Workload{ID: web, Hostname: "web-1", Labels: []registry.Label{{Key: "role", Value: "web"}}, Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED, Addresses: []netip.Addr{netip.MustParseAddr("10.0.0.10")}, EnrolledAt: now.Add(-24 * time.Hour), LastSeenAt: &seen, SyncState: innerwallv1.SyncState_SYNC_STATE_SYNCED, EffectiveRevision: 3, CredentialExpiresAt: now.Add(20 * time.Hour)},
				Inbound: readmodel.DirectionSync{Desired: &readmodel.DesiredDirection{Revision: 3, Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED, RenderedAt: renderedAt}}},
			{Workload: registry.Workload{ID: db, Hostname: "db-1", Labels: []registry.Label{{Key: "role", Value: "db"}}, Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION, EnrolledAt: now.Add(-20 * time.Hour), SyncState: innerwallv1.SyncState_SYNC_STATE_DEGRADED, SyncError: "apply refused", CredentialExpiresAt: now.Add(2 * time.Hour), CredentialRenewalError: "authority unreachable", DroppedFlowRecords: 42},
				Inbound: readmodel.DirectionSync{Desired: &readmodel.DesiredDirection{Revision: 5, Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION, RenderedAt: renderedAt},
					Effective: &readmodel.EffectiveDirection{ReportedAt: renderedAt, Activation: readmodel.ActivationNotActivated, Reason: "apply refused", HeldRevision: 5}}},
		},
		AddressGroups: []policy.AddressGroup{group},
		Rulesets:      []policy.Ruleset{rs},
		Targets:       map[identity.WorkloadID]*compiler.Target{db: readmodeltest.SelectorTarget(5, innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION, ruleID, 5432, policy.Selector{"role": {"web"}}, []string{"10.0.0.10"}, 7)},
	}
	fl := &readmodeltest.MemFlows{}
	return &fixture{store: st, flows: fl, reader: &readmodel.Reader{Store: st, Flows: fl, Now: func() time.Time { return now }}, web: web, db: db, group: group, rule: rule, ruleID: ruleID}
}

func TestRollupScopeAndKeys(t *testing.T) {
	ctx := context.Background()
	f := newFixture()
	f.flows.Result = &flowstore.GroupResult{
		Groups: []flowstore.Group{
			{RuleID: f.ruleID, Peer: flowstore.Peer{Kind: flowstore.PeerWorkload, Key: f.web.String(), Labels: map[string]string{"role": "web", "env": "prod"}}, FlowCount: 2, ConnectionCount: 240, FirstSeen: now.Add(-2 * time.Hour), LastSeen: now.Add(-time.Hour)},
			{RuleID: "", Peer: flowstore.Peer{Kind: flowstore.PeerAddressGroup, Key: f.group.ID.String()}, FlowCount: 2, ConnectionCount: 6},
			{RuleID: "", Peer: flowstore.Peer{Kind: flowstore.PeerUnknown, Key: "198.51.100.7"}, FlowCount: 2, ConnectionCount: 18},
		},
		EffectiveFrom: now.Add(-2 * time.Hour), EffectiveTo: now.Add(-55 * time.Minute), GroupCount: 3, FlowCount: 6, ConnectionCount: 264,
	}

	// Defaults: the last day, every workload.
	res, err := f.reader.Rollup(ctx, readmodel.RollupRequest{GroupBy: flowstore.GroupByRulePeer})
	if err != nil {
		t.Fatal(err)
	}
	q := f.flows.LastGroup
	if q == nil || !q.Until.Equal(now) || !q.Since.Equal(now.Add(-readmodel.DefaultRange)) || len(q.WorkloadIDs) != 0 || q.GroupBy != flowstore.GroupByRulePeer {
		t.Fatalf("store query = %+v", q)
	}
	if res.EffectiveFrom == nil || !res.EffectiveFrom.Equal(now.Add(-2*time.Hour)) || res.GroupCount != 3 || res.Truncated || res.Totals.ConnectionCount != 264 {
		t.Fatalf("rollup = %+v", res)
	}
	if len(res.Groups) != 3 {
		t.Fatalf("groups = %d", len(res.Groups))
	}
	g := res.Groups[0]
	if g.Keys.Rule == nil || g.Keys.Rule.ID != f.ruleID || g.Keys.Rule.AuthoredRuleID != f.rule.ID.String() || g.Keys.Rule.Protocol != innerwallv1.Protocol_PROTOCOL_TCP {
		t.Fatalf("rule key = %+v", g.Keys.Rule)
	}
	// The peer carries the stored snapshot (env=prod is not a current
	// label of web-1) and the current name of the stored identity.
	if g.Keys.Peer == nil || g.Keys.Peer.Name != "web-1" || g.Keys.Peer.Labels["env"] != "prod" || g.Keys.Src != nil || g.Keys.Dst != nil {
		t.Fatalf("peer key = %+v", g.Keys.Peer)
	}
	if res.Groups[1].Keys.Rule != nil || res.Groups[1].Keys.Peer.Name != "office" || res.Groups[2].Keys.Peer.Name != "" || res.Groups[2].Keys.Peer.Key != "198.51.100.7" {
		t.Fatalf("other keys = %+v %+v", res.Groups[1].Keys, res.Groups[2].Keys)
	}

	// A selector resolves to ids at read time; one matching nothing
	// answers empty without asking the store.
	f.flows.LastGroup = nil
	res, err = f.reader.Rollup(ctx, readmodel.RollupRequest{GroupBy: flowstore.GroupByRule, Selector: policy.Selector{"role": {"cache"}}})
	if err != nil || len(res.Groups) != 0 || res.GroupCount != 0 || res.EffectiveFrom != nil {
		t.Fatalf("empty scope = %+v, %v", res, err)
	}
	if f.flows.LastGroup != nil {
		t.Fatal("an empty scope reached the store, where it would mean every workload")
	}
	if _, err := f.reader.Rollup(ctx, readmodel.RollupRequest{GroupBy: flowstore.GroupByRule, Selector: policy.Selector{"role": {"db", "web"}}, Workload: &f.db}); err != nil {
		t.Fatal(err)
	}
	if q := f.flows.LastGroup; len(q.WorkloadIDs) != 1 || q.WorkloadIDs[0] != f.db {
		t.Fatalf("intersected scope = %v", q.WorkloadIDs)
	}
	svc := readmodel.Service{Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Port: 5432}
	if _, err := f.reader.Rollup(ctx, readmodel.RollupRequest{GroupBy: flowstore.GroupByDstService, Service: &svc, Verdict: innerwallv1.PolicyDecision_POLICY_DECISION_WOULD_BLOCK, Order: flowstore.OrderByRecency, Limit: 7}); err != nil {
		t.Fatal(err)
	}
	if q := f.flows.LastGroup; q.Protocol != svc.Protocol || q.DstPort != 5432 || q.Decision != innerwallv1.PolicyDecision_POLICY_DECISION_WOULD_BLOCK || q.Order != flowstore.OrderByRecency || q.Limit != 7 {
		t.Fatalf("filters not passed through: %+v", q)
	}

	// Only rule and peer,service carry a workload count; rule,peer
	// leaves it nil.
	if g.WorkloadCount != nil {
		t.Fatalf("rule,peer group carries a workload count: %d", *g.WorkloadCount)
	}
	f.flows.Result = &flowstore.GroupResult{
		Groups: []flowstore.Group{
			{Peer: flowstore.Peer{Kind: flowstore.PeerAddressGroup, Key: f.group.ID.String()}, DstPort: 5432, Protocol: innerwallv1.Protocol_PROTOCOL_TCP, WorkloadCount: 2, FlowCount: 4, ConnectionCount: 9, FirstSeen: now.Add(-2 * time.Hour), LastSeen: now.Add(-time.Hour)},
		},
		EffectiveFrom: now.Add(-2 * time.Hour), EffectiveTo: now.Add(-55 * time.Minute), GroupCount: 1, FlowCount: 4, ConnectionCount: 9,
	}
	res, err = f.reader.Rollup(ctx, readmodel.RollupRequest{GroupBy: flowstore.GroupByPeerService, Verdict: innerwallv1.PolicyDecision_POLICY_DECISION_WOULD_BLOCK})
	if err != nil {
		t.Fatal(err)
	}
	if q := f.flows.LastGroup; q.GroupBy != flowstore.GroupByPeerService {
		t.Fatalf("store query = %+v", q)
	}
	ps := res.Groups[0]
	if ps.Keys.Peer == nil || ps.Keys.Peer.Name != "office" || ps.Keys.Service == nil || *ps.Keys.Service != svc || ps.Keys.Rule != nil || ps.Keys.Src != nil || ps.Keys.Dst != nil {
		t.Fatalf("peer,service keys = %+v", ps.Keys)
	}
	if ps.WorkloadCount == nil || *ps.WorkloadCount != 2 || ps.ConnectionCount != 9 {
		t.Fatalf("peer,service group = %+v", ps)
	}
	// A rule's hit counter carries the workloads that reported it.
	f.flows.Result = &flowstore.GroupResult{
		Groups:        []flowstore.Group{{RuleID: f.ruleID, WorkloadCount: 3, FlowCount: 6, ConnectionCount: 360, FirstSeen: now.Add(-2 * time.Hour), LastSeen: now.Add(-time.Hour)}},
		EffectiveFrom: now.Add(-2 * time.Hour), EffectiveTo: now.Add(-55 * time.Minute), GroupCount: 1, FlowCount: 6, ConnectionCount: 360,
	}
	res, err = f.reader.Rollup(ctx, readmodel.RollupRequest{GroupBy: flowstore.GroupByRule, Verdict: innerwallv1.PolicyDecision_POLICY_DECISION_ALLOWED})
	if err != nil {
		t.Fatal(err)
	}
	if rg := res.Groups[0]; rg.Keys.Rule == nil || rg.Keys.Rule.ID != f.ruleID || rg.Keys.Peer != nil || rg.WorkloadCount == nil || *rg.WorkloadCount != 3 {
		t.Fatalf("rule group = %+v", rg)
	}

	// Refusals.
	unknown := identity.FromUUID(uuid.New())
	if _, err := f.reader.Rollup(ctx, readmodel.RollupRequest{GroupBy: flowstore.GroupByRule, Workload: &unknown}); !readmodel.IsUnknown(err) {
		t.Fatalf("unknown workload err = %v", err)
	}
	if _, err := f.reader.Rollup(ctx, readmodel.RollupRequest{GroupBy: "peer"}); !errors.Is(err, flowstore.ErrUnknownGroupBy) {
		t.Fatalf("bad grouping err = %v", err)
	}
	if _, err := f.reader.Rollup(ctx, readmodel.RollupRequest{GroupBy: flowstore.GroupByRule, From: now, To: now.Add(-time.Hour)}); !errors.Is(err, readmodel.ErrInvalidRange) {
		t.Fatalf("bad range err = %v", err)
	}
}

func TestListFlowsPages(t *testing.T) {
	ctx := context.Background()
	f := newFixture()
	base := now.Add(-2 * time.Hour)
	for i := range 5 {
		start := base.Add(time.Duration(i) * 10 * time.Minute)
		f.flows.Rows = append(f.flows.Rows, flowstore.WindowRow{ID: int64(i + 1), WorkloadID: f.db, WindowStart: start, WindowEnd: start.Add(5 * time.Minute), Record: flowstore.Record{
			Peer: flowstore.Peer{Kind: flowstore.PeerWorkload, Key: f.web.String(), Labels: map[string]string{"role": "web"}}, SrcAddress: netip.MustParseAddr("10.0.0.10"), DstAddress: netip.MustParseAddr("10.0.0.20"),
			DstPort: 5432, Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Direction: innerwallv1.Direction_DIRECTION_INBOUND, Decision: innerwallv1.PolicyDecision_POLICY_DECISION_ALLOWED, MatchedRuleID: f.ruleID, ConnectionCount: 10,
		}})
	}
	if _, err := f.reader.ListFlows(ctx, readmodel.FlowsRequest{}); !errors.Is(err, readmodel.ErrWorkloadRequired) {
		t.Fatalf("no workload err = %v", err)
	}
	page, err := f.reader.ListFlows(ctx, readmodel.FlowsRequest{Workload: f.db, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if page.Workload.Hostname != "db-1" || len(page.Flows) != 2 || page.NextCursor == "" || page.Flows[0].ID != 5 || page.Flows[1].ID != 4 {
		t.Fatalf("page 1 = %+v", page)
	}
	if fl := page.Flows[0]; fl.Peer.Name != "web-1" || fl.Rule == nil || fl.Rule.AuthoredRuleID != f.rule.ID.String() || fl.Service.Port != 5432 || fl.Verdict != innerwallv1.PolicyDecision_POLICY_DECISION_ALLOWED {
		t.Fatalf("flow = %+v", fl)
	}
	if q := f.flows.LastPage; q.Limit != 3 || q.Before != nil {
		t.Fatalf("page query = %+v; the store is asked for one row more than the page", q)
	}
	var ids []int64
	for _, fl := range page.Flows {
		ids = append(ids, fl.ID)
	}
	cursor := page.NextCursor
	for cursor != "" {
		page, err = f.reader.ListFlows(ctx, readmodel.FlowsRequest{Workload: f.db, Limit: 2, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, fl := range page.Flows {
			ids = append(ids, fl.ID)
		}
		cursor = page.NextCursor
	}
	if len(ids) != 5 || ids[0] != 5 || ids[4] != 1 {
		t.Fatalf("walked %v", ids)
	}
	if _, err := f.reader.ListFlows(ctx, readmodel.FlowsRequest{Workload: f.db, Cursor: "nonsense"}); !errors.Is(err, readmodel.ErrInvalidCursor) {
		t.Fatalf("bad cursor err = %v", err)
	}
	unknown := identity.FromUUID(uuid.New())
	if _, err := f.reader.ListFlows(ctx, readmodel.FlowsRequest{Workload: unknown}); !readmodel.IsUnknown(err) {
		t.Fatalf("unknown workload err = %v", err)
	}
}

func TestWorkloadsAndPolicy(t *testing.T) {
	ctx := context.Background()
	f := newFixture()
	page, err := f.reader.ListWorkloads(ctx, readmodel.WorkloadsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Workloads) != 2 || page.Workloads[0].ID != f.db || page.Workloads[1].ID != f.web || page.NextCursor != "" {
		t.Fatalf("fleet = %+v", page)
	}
	db := page.Workloads[0]
	if db.Sync.State != innerwallv1.SyncState_SYNC_STATE_DEGRADED || db.Sync.Inbound.Desired == nil || db.Sync.Inbound.Desired.Revision != 5 || db.Sync.Inbound.Effective == nil || db.Sync.Inbound.Effective.Revision != 0 || db.Sync.Inbound.Effective.Activation != readmodel.ActivationNotActivated || db.Sync.Error != "apply refused" {
		t.Fatalf("db sync = %+v", db.Sync)
	}
	if db.Health.Credential.State != readmodel.CredentialRenewalFailed || db.Health.DroppedFlowRecords != 42 || db.Health.LastSeenAt != nil {
		t.Fatalf("db health = %+v", db.Health)
	}
	if page.Workloads[1].Health.Credential.State != readmodel.CredentialRenews {
		t.Fatalf("web health = %+v", page.Workloads[1].Health)
	}
	one, err := f.reader.ListWorkloads(ctx, readmodel.WorkloadsRequest{Limit: 1})
	if err != nil || len(one.Workloads) != 1 || one.NextCursor == "" {
		t.Fatalf("first page = %+v, %v", one, err)
	}
	two, err := f.reader.ListWorkloads(ctx, readmodel.WorkloadsRequest{Limit: 1, Cursor: one.NextCursor})
	if err != nil || len(two.Workloads) != 1 || two.Workloads[0].ID != f.web || two.NextCursor != "" {
		t.Fatalf("second page = %+v, %v", two, err)
	}
	if _, err := f.reader.ListWorkloads(ctx, readmodel.WorkloadsRequest{Cursor: "x"}); !errors.Is(err, readmodel.ErrInvalidCursor) {
		t.Fatalf("bad cursor err = %v", err)
	}
	none, err := f.reader.ListWorkloads(ctx, readmodel.WorkloadsRequest{Selector: policy.Selector{"role": {"cache"}}})
	if err != nil || len(none.Workloads) != 0 {
		t.Fatalf("no match = %+v, %v", none, err)
	}
	if f.store.LastPage != nil && len(f.store.LastPage.IDs) == 0 && f.store.LastPage.Limit == 0 {
		t.Fatal("an empty selector match reached the store as every workload")
	}
	got, err := f.reader.GetWorkload(ctx, f.web)
	if err != nil || got.Hostname != "web-1" || got.Sync.State != innerwallv1.SyncState_SYNC_STATE_SYNCED {
		t.Fatalf("detail = %+v, %v", got, err)
	}

	p, err := f.reader.RenderedPolicy(ctx, f.db)
	if err != nil {
		t.Fatal(err)
	}
	if p.Version != 5 || p.Mode != innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION || p.TerminalVerdict != innerwallv1.PolicyDecision_POLICY_DECISION_WOULD_BLOCK || p.RenderedAt == nil || len(p.Rules) != 1 {
		t.Fatalf("policy = %+v", p)
	}
	r := p.Rules[0]
	if r.ID != f.ruleID || r.AuthoredRuleID != f.rule.ID.String() || r.Ruleset == nil || r.Ruleset.Name != "web-to-db" || r.Description != "postgres from web" || r.Verdict != innerwallv1.PolicyDecision_POLICY_DECISION_ALLOWED || len(r.Ports) != 1 || r.Ports[0].Start != 5432 || len(r.PeerCIDRs) != 1 {
		t.Fatalf("rule = %+v", r)
	}
	if len(r.Sets) != 1 || r.Sets[0].Generation != 7 || r.Sets[0].Peers.Kind != readmodel.SetPeersSelector || r.Sets[0].Peers.Selector["role"][0] != "web" {
		t.Fatalf("rule sets = %+v", r.Sets)
	}
	// No render yet: version zero, no rules, the mode's terminal verdict.
	p, err = f.reader.RenderedPolicy(ctx, f.web)
	if err != nil || p.Version != 0 || len(p.Rules) != 0 || p.TerminalVerdict != innerwallv1.PolicyDecision_POLICY_DECISION_BLOCKED {
		t.Fatalf("unrendered policy = %+v, %v", p, err)
	}
	if _, err := f.reader.RenderedPolicy(ctx, identity.FromUUID(uuid.New())); !readmodel.IsUnknown(err) {
		t.Fatalf("unknown err = %v", err)
	}
}

// TestCountWorkloads checks the fleet counts: every state present, zero
// included, the total their sum, and a stored state outside the four
// refused rather than left out of the total.
func TestCountWorkloads(t *testing.T) {
	ctx := context.Background()
	f := newFixture()
	c, err := f.reader.CountWorkloads(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if c.Total != 2 || len(c.BySync) != 4 || c.BySync[innerwallv1.SyncState_SYNC_STATE_DEGRADED] != 1 || c.BySync[innerwallv1.SyncState_SYNC_STATE_SYNCED] != 1 ||
		c.BySync[innerwallv1.SyncState_SYNC_STATE_PENDING] != 0 || c.BySync[innerwallv1.SyncState_SYNC_STATE_OFFLINE] != 0 {
		t.Fatalf("counts = %+v", c)
	}
	f.store.Workloads[0].SyncState = innerwallv1.SyncState_SYNC_STATE_UNSPECIFIED
	if _, err := f.reader.CountWorkloads(ctx); err == nil {
		t.Fatal("a workload in no known sync state was counted")
	}
}

// TestCountWorkloadsRemoved checks the removed bucket (issue #96): a
// workload whose owned table is recorded absent counts in removed and in
// no sync state, whatever state it is stored in, so a kill-switched host
// that acknowledged its version is not counted synced, nothing is counted
// twice, and the total is still every workload once. An unknown sync state
// is refused even under a removed table.
func TestCountWorkloadsRemoved(t *testing.T) {
	ctx := context.Background()
	f := newFixture()
	absent := innerwallv1.OwnedTableState_OWNED_TABLE_STATE_ABSENT
	add := func(st innerwallv1.SyncState, table innerwallv1.OwnedTableState) {
		id, _ := identity.NewWorkloadID()
		f.store.Workloads = append(f.store.Workloads, readmodel.WorkloadRecord{Workload: registry.Workload{ID: id, Hostname: "w-" + id.String()[:8], SyncState: st, OwnedTable: table, CredentialExpiresAt: now.Add(time.Hour)}})
	}
	// Beside the fixture's synced web-1 and degraded db-1: two more synced
	// hosts, one of them kill-switched; an offline host whose table was
	// removed before it went quiet; and a present table, counted as usual.
	add(innerwallv1.SyncState_SYNC_STATE_SYNCED, absent)
	add(innerwallv1.SyncState_SYNC_STATE_SYNCED, innerwallv1.OwnedTableState_OWNED_TABLE_STATE_PRESENT)
	add(innerwallv1.SyncState_SYNC_STATE_OFFLINE, absent)
	c, err := f.reader.CountWorkloads(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := map[innerwallv1.SyncState]int64{
		innerwallv1.SyncState_SYNC_STATE_SYNCED:   2,
		innerwallv1.SyncState_SYNC_STATE_DEGRADED: 1,
		innerwallv1.SyncState_SYNC_STATE_PENDING:  0,
		innerwallv1.SyncState_SYNC_STATE_OFFLINE:  0,
	}
	if c.Total != 5 || c.Removed != 2 || len(c.BySync) != len(want) {
		t.Fatalf("counts = %+v, want total 5, removed 2", c)
	}
	sum := c.Removed
	for st, n := range want {
		if c.BySync[st] != n {
			t.Fatalf("%v = %d, want %d (counts %+v)", st, c.BySync[st], n, c)
		}
		sum += c.BySync[st]
	}
	if sum != c.Total {
		t.Fatalf("buckets sum to %d, total %d", sum, c.Total)
	}

	// Restored: the apply that reinstalls the table leaves the host synced.
	for i := range f.store.Workloads {
		f.store.Workloads[i].OwnedTable = innerwallv1.OwnedTableState_OWNED_TABLE_STATE_PRESENT
	}
	c, err = f.reader.CountWorkloads(ctx)
	if err != nil || c.Removed != 0 || c.BySync[innerwallv1.SyncState_SYNC_STATE_SYNCED] != 3 || c.BySync[innerwallv1.SyncState_SYNC_STATE_OFFLINE] != 1 || c.Total != 5 {
		t.Fatalf("restored counts = %+v, %v", c, err)
	}

	f.store.Workloads[2].SyncState = innerwallv1.SyncState_SYNC_STATE_UNSPECIFIED
	f.store.Workloads[2].OwnedTable = absent
	if _, err := f.reader.CountWorkloads(ctx); err == nil {
		t.Fatal("a removed workload in no known sync state was counted")
	}
}

// TestGapsScopeAndBound checks the gaps read: the default range, a label
// scope resolved to the workloads it matches now (a scope matching none
// reads nothing, never everything), the workload named on each gap, the
// count only where one is known, and the bound with its truncation flag.
func TestGapsScopeAndBound(t *testing.T) {
	ctx := context.Background()
	f := newFixture()
	five := uint64(5)
	f.flows.Gaps = []flowstore.GapRow{
		{ID: 1, WorkloadID: f.db, Gap: flowstore.Gap{Kind: innerwallv1.EvidenceGapKind_EVIDENCE_GAP_KIND_SOURCE_OVERRUN, Source: innerwallv1.EvidenceSource_EVIDENCE_SOURCE_NFLOG, From: now.Add(-3 * time.Hour), To: now.Add(-3*time.Hour + time.Second)}},
		{ID: 2, WorkloadID: f.db, Gap: flowstore.Gap{Kind: innerwallv1.EvidenceGapKind_EVIDENCE_GAP_KIND_BUFFER_OVERFLOW, From: now.Add(-2 * time.Hour), To: now.Add(-time.Hour), Count: &five}},
		{ID: 3, WorkloadID: f.web, Gap: flowstore.Gap{Kind: innerwallv1.EvidenceGapKind_EVIDENCE_GAP_KIND_SOURCE_RESTART, Source: innerwallv1.EvidenceSource_EVIDENCE_SOURCE_CONNTRACK, From: now.Add(-10 * time.Minute), To: now.Add(-9 * time.Minute)}},
		{ID: 4, WorkloadID: f.db, Gap: flowstore.Gap{Kind: innerwallv1.EvidenceGapKind_EVIDENCE_GAP_KIND_SOURCE_RESTART, From: now.Add(-48 * time.Hour), To: now.Add(-47 * time.Hour)}},
	}

	res, err := f.reader.Gaps(ctx, readmodel.GapsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	q := f.flows.LastGaps
	if !q.Until.Equal(now) || !q.Since.Equal(now.Add(-readmodel.DefaultRange)) || len(q.WorkloadIDs) != 0 || q.Limit != readmodel.DefaultGapLimit+1 {
		t.Fatalf("default query = %+v", q)
	}
	if len(res.Gaps) != 3 || res.Truncated || res.Gaps[0].Workload.Hostname != "web-1" || res.Gaps[2].Count != nil || res.Gaps[1].Count == nil || *res.Gaps[1].Count != 5 {
		t.Fatalf("every workload, last day = %+v", res)
	}

	res, err = f.reader.Gaps(ctx, readmodel.GapsRequest{Selector: policy.Selector{"role": {"db"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Gaps) != 2 || res.Gaps[0].Workload.ID != f.db || len(f.flows.LastGaps.WorkloadIDs) != 1 {
		t.Fatalf("role=db = %+v", res)
	}

	f.flows.LastGaps = nil
	res, err = f.reader.Gaps(ctx, readmodel.GapsRequest{Selector: policy.Selector{"role": {"nothing"}}})
	if err != nil || len(res.Gaps) != 0 || f.flows.LastGaps != nil {
		t.Fatalf("a scope matching nothing = %+v, %v; store asked %v", res, err, f.flows.LastGaps)
	}

	res, err = f.reader.Gaps(ctx, readmodel.GapsRequest{Limit: 2})
	if err != nil || len(res.Gaps) != 2 || !res.Truncated {
		t.Fatalf("bounded = %+v, %v", res, err)
	}
	if _, err := f.reader.Gaps(ctx, readmodel.GapsRequest{From: now, To: now.Add(-time.Hour)}); !errors.Is(err, readmodel.ErrInvalidRange) {
		t.Fatalf("inverted range err = %v", err)
	}
}

// TestSyncStatesFromEffectiveState checks the workload read in every
// state the surface distinguishes: the derived sync state as stored, and
// beside it the inbound desired state against the effective state, the
// sets a waiting direction needs named with what they hold (an address
// group by its current name), the last report kept while offline, and a
// contract version refusal with nothing reported (ADR-0024 decision 16).
func TestSyncStatesFromEffectiveState(t *testing.T) {
	ctx := context.Background()
	st, cases := readmodeltest.SyncCaseStore(now)
	r := &readmodel.Reader{Store: st, Flows: &readmodeltest.MemFlows{}, Now: func() time.Time { return now }}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			w, err := r.GetWorkload(ctx, c.Record.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got := readmodel.SyncStateName(w.Sync.State); got != c.State {
				t.Fatalf("state = %s, want %s", got, c.State)
			}
			if w.Sync.Inbound.Desired == nil {
				t.Fatal("no desired state")
			}
			e := w.Sync.Inbound.Effective
			if c.Activation == "" {
				if e != nil {
					t.Fatalf("effective = %+v, want none reported", e)
				}
			} else if e == nil || string(e.Activation) != c.Activation {
				t.Fatalf("effective = %+v, want activation %s", e, c.Activation)
			}
			var waits []string
			if e != nil {
				for _, b := range e.SetsBehindFloor {
					waits = append(waits, b.SetID)
					if b.Peers == nil {
						t.Fatalf("set %s names nothing", b.SetID)
					}
					if b.Peers.Kind == readmodel.SetPeersAddressGroup && (b.Peers.AddressGroup == nil || b.Peers.AddressGroup.Name != readmodeltest.SyncCaseGroup.Name) {
						t.Fatalf("address group set = %+v", b.Peers.AddressGroup)
					}
				}
			}
			if strings.Join(waits, ",") != strings.Join(c.WaitsFor, ",") {
				t.Fatalf("waits for %v, want %v", waits, c.WaitsFor)
			}
			rc := w.Sync.Inbound.Reconciliation
			if c.Reconciliation == "" {
				if rc != nil {
					t.Fatalf("reconciliation = %+v, want none reported", rc)
				}
			} else if rc == nil || string(rc.State) != c.Reconciliation || rc.Revision != 4 || len(rc.Counts) != len(readmodel.ReconciliationCountNames()) {
				t.Fatalf("reconciliation = %+v, want %s against revision 4 with every count", rc, c.Reconciliation)
			}
			switch c.Name {
			case "synced, pass pending":
				if rc.StartedAt != nil || rc.FinishedAt != nil {
					t.Fatalf("a pending pass ran: %+v", rc)
				}
			case "synced, pass complete":
				if d, ok := rc.Duration(); !ok || d != 1250*time.Millisecond || rc.Reason != "" {
					t.Fatalf("complete pass = %+v, duration %v", rc, d)
				}
				for i, name := range readmodel.ReconciliationCountNames() {
					if rc.Counts[i].Name != name {
						t.Fatalf("count %d = %s, want %s", i, rc.Counts[i].Name, name)
					}
				}
				want := map[string]uint64{"examined": 120, "retained": 101, "skipped_system": 0, "skipped_ambiguous": 4, "revoked": 12,
					"revocations_failed": 1, "deletions_attempted": 2, "deletions_succeeded": 2, "deletions_failed": 0}
				for _, n := range rc.Counts {
					if v, ok := want[n.Name]; ok && n.Value != v {
						t.Fatalf("count %s = %d, want %d as the agent reported it", n.Name, n.Value, v)
					}
				}
			case "synced, scan incomplete", "synced, pass failed":
				if rc.Reason == "" || rc.FinishedAt == nil {
					t.Fatalf("incomplete pass = %+v", rc)
				}
			case "degraded, not activated", "degraded, unknown":
				if w.Sync.Error == "" || w.Sync.Error != e.Reason {
					t.Fatalf("error %q, reason %q", w.Sync.Error, e.Reason)
				}
			case "offline":
				if e.Revision != 4 || e.ReportedAt.IsZero() {
					t.Fatalf("offline keeps no report: %+v", e)
				}
			case "contract version refused":
				if w.Sync.Refusal == nil || w.Sync.Refusal.Kind != registry.RefusalContractVersion || w.Sync.Refusal.ControlPlaneContract != 1 {
					t.Fatalf("refusal = %+v", w.Sync.Refusal)
				}
			}
		})
	}
	// Reading the pass writes nothing back into the record read.
	w, err := r.GetWorkload(ctx, cases[2].Record.ID)
	if err != nil {
		t.Fatal(err)
	}
	w.Sync.Inbound.Reconciliation.Counts[0].Value = 9999
	if got := cases[2].Record.Inbound.Reconciliation.Counts[0].Value; got != 120 {
		t.Fatalf("the read shares the store's counts: %d", got)
	}
	// Naming the address group writes nothing back into the record read.
	for i := range st.Workloads {
		if e := st.Workloads[i].Inbound.Effective; e != nil {
			for _, b := range e.SetsBehindFloor {
				if b.Peers.AddressGroup != nil && b.Peers.AddressGroup.Name != "" {
					t.Fatal("the read wrote the group name into the store's record")
				}
			}
		}
	}
}

// TestReconciliationAddsNoFleetState: the fleet keeps its four sync
// states (ADR-0024 decision 16). Every case with a reconciliation pass is
// synced, listed under the synced filter and counted synced, whatever its
// pass says; nothing filters or ranks by the pass.
func TestReconciliationAddsNoFleetState(t *testing.T) {
	ctx := context.Background()
	st, cases := readmodeltest.SyncCaseStore(now)
	r := &readmodel.Reader{Store: st, Flows: &readmodeltest.MemFlows{}, Now: func() time.Time { return now }}
	page, err := r.ListWorkloads(ctx, readmodel.WorkloadsRequest{SyncState: innerwallv1.SyncState_SYNC_STATE_SYNCED, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	listed := map[identity.WorkloadID]bool{}
	for _, w := range page.Workloads {
		listed[w.ID] = true
	}
	passes := 0
	for _, c := range cases {
		if c.Reconciliation == "" {
			continue
		}
		passes++
		if c.State != "synced" || !listed[c.Record.ID] {
			t.Errorf("%s: state %s, listed synced %v", c.Name, c.State, listed[c.Record.ID])
		}
	}
	if passes != 5 {
		t.Fatalf("%d cases report a pass, want 5", passes)
	}
	if len(page.Workloads) != passes+1 {
		t.Fatalf("synced filter lists %d, want the %d with a pass and the one without", len(page.Workloads), passes)
	}
	counts, err := r.CountWorkloads(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts.BySync[innerwallv1.SyncState_SYNC_STATE_SYNCED] != int64(passes+1) || len(counts.BySync) > 4 {
		t.Fatalf("counts = %+v", counts.BySync)
	}
}
