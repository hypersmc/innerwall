package store_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/innerwall-dev/innerwall/internal/enroll"
	"github.com/innerwall-dev/innerwall/internal/flowstore"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/ingest"
	"github.com/innerwall-dev/innerwall/internal/policy"
	"github.com/innerwall-dev/innerwall/internal/readmodel"
	"github.com/innerwall-dev/innerwall/internal/registry"
	"github.com/innerwall-dev/innerwall/internal/storetest"
)

// TestWorkloadPage checks the fleet order, the filters, the cursor walk
// under an insert, and the detail read with its latest version.
func TestWorkloadPage(t *testing.T) {
	ctx := context.Background()
	s := storetest.Open(t)
	f := storetest.SeedFleet(t, s)

	page, err := s.ListWorkloadPage(ctx, readmodel.WorkloadPageQuery{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 3 || page[0].ID != f.DB || page[1].ID != f.Cache || page[2].ID != f.Web {
		t.Fatalf("fleet order = %v, want degraded db-1, offline cache-1, synced web-1", ids(page))
	}
	if page[0].SyncRank != 0 || page[1].SyncRank != 1 || page[2].SyncRank != 3 {
		t.Fatalf("ranks = %d %d %d", page[0].SyncRank, page[1].SyncRank, page[2].SyncRank)
	}
	web := page[2].Inbound
	if web.Desired == nil || web.Desired.Revision == 0 || web.Desired.RenderedAt.IsZero() || web.Desired.Mode != innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED ||
		web.Effective == nil || web.Effective.Revision != web.Desired.Revision || web.Effective.Activation != readmodel.ActivationCommitted || web.Effective.HeldRevision != web.Desired.Revision {
		t.Fatalf("web-1 inbound = desired %+v effective %+v", web.Desired, web.Effective)
	}
	db := page[0].Inbound
	if db.Desired == nil || db.Desired.Revision != f.DBVersion || db.Effective == nil || db.Effective.Revision != 0 || db.Effective.Activation != readmodel.ActivationNotActivated ||
		db.Effective.Reason == "" || db.Effective.HeldRevision != f.DBVersion || len(page[0].ListeningServices) != 1 || page[0].ListeningServices[0].Port != 5432 {
		t.Fatalf("db-1 record = %+v, inbound desired %+v effective %+v", page[0], db.Desired, db.Effective)
	}
	// cache-1 never reported effective state.
	if page[1].Inbound.Effective != nil {
		t.Fatalf("cache-1 effective = %+v", page[1].Inbound.Effective)
	}
	if len(page[0].Labels) != 2 || len(page[0].Addresses) != 1 || page[0].Addresses[0] != f.DBAddr {
		t.Fatalf("db-1 children = labels %v addresses %v", page[0].Labels, page[0].Addresses)
	}

	// Counts agree with the page: one degraded, one offline, one synced,
	// none removed, and a pair no workload holds is absent.
	counts, err := s.CountWorkloadsByStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantCounts := []readmodel.StatusCount{
		{SyncState: innerwallv1.SyncState_SYNC_STATE_SYNCED, Workloads: 1},
		{SyncState: innerwallv1.SyncState_SYNC_STATE_DEGRADED, Workloads: 1},
		{SyncState: innerwallv1.SyncState_SYNC_STATE_OFFLINE, Workloads: 1},
	}
	if fmt.Sprint(counts) != fmt.Sprint(wantCounts) {
		t.Fatalf("counts = %v, want %v", counts, wantCounts)
	}

	// Filters.
	sim, err := s.ListWorkloadPage(ctx, readmodel.WorkloadPageQuery{Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(sim) != 1 || sim[0].ID != f.DB {
		t.Fatalf("mode filter = %v", ids(sim))
	}
	off, err := s.ListWorkloadPage(ctx, readmodel.WorkloadPageQuery{SyncState: innerwallv1.SyncState_SYNC_STATE_OFFLINE, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(off) != 1 || off[0].ID != f.Cache {
		t.Fatalf("sync state filter = %v", ids(off))
	}
	some, err := s.ListWorkloadPage(ctx, readmodel.WorkloadPageQuery{IDs: []identity.WorkloadID{f.Web, f.DB}, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(some) != 2 || some[0].ID != f.DB || some[1].ID != f.Web {
		t.Fatalf("id filter = %v", ids(some))
	}

	// A cursor walk of one row per page, with a workload enrolled after
	// the first page: every row that existed when the walk began is
	// served exactly once, and the newcomer lands in its place.
	first, err := s.ListWorkloadPage(ctx, readmodel.WorkloadPageQuery{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	newcomer, _ := identity.NewWorkloadID()
	if err := s.CreateWorkload(ctx, enroll.Workload{ID: newcomer, TokenID: f.Token.ID, Hostname: "web-2", EnrolledAt: f.Now, CredentialSerial: "web-2-1", CredentialExpiresAt: f.Now.Add(time.Hour)}, f.Now); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSyncState(ctx, newcomer, innerwallv1.SyncState_SYNC_STATE_PENDING, "", f.Now); err != nil {
		t.Fatal(err)
	}
	walked := ids(first)
	after := &readmodel.WorkloadCursor{SyncRank: first[0].SyncRank, SeenKey: first[0].SeenKey, ID: first[0].ID}
	for {
		p, err := s.ListWorkloadPage(ctx, readmodel.WorkloadPageQuery{Limit: 1, After: after})
		if err != nil {
			t.Fatal(err)
		}
		if len(p) == 0 {
			break
		}
		walked = append(walked, p[0].ID)
		after = &readmodel.WorkloadCursor{SyncRank: p[0].SyncRank, SeenKey: p[0].SeenKey, ID: p[0].ID}
	}
	want := []identity.WorkloadID{f.DB, f.Cache, newcomer, f.Web}
	if len(walked) != len(want) {
		t.Fatalf("walked %v, want %v", walked, want)
	}
	for i := range want {
		if walked[i] != want[i] {
			t.Fatalf("walked %v, want %v", walked, want)
		}
	}

	// The detail read.
	rec, err := s.GetWorkloadRecord(ctx, f.DB)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Hostname != "db-1" || rec.Inbound.Desired == nil || rec.Inbound.Desired.Revision != f.DBVersion || rec.CredentialRenewalError == "" || rec.DroppedFlowRecords != 42 || rec.LastRenewedAt != nil {
		t.Fatalf("db-1 detail = %+v", rec)
	}
	if rec.SyncState != innerwallv1.SyncState_SYNC_STATE_DEGRADED || rec.SyncError == "" || rec.LastApplyFailedAt == nil {
		t.Fatalf("db-1 sync = %v %q", rec.SyncState, rec.SyncError)
	}
	if len(rec.ListeningServices) != 1 || rec.ListeningServices[0].ProcessName != "postgres" {
		t.Fatalf("db-1 listening = %+v", rec.ListeningServices)
	}
	if _, err := s.GetWorkloadRecord(ctx, identity.FromUUID(uuid.New())); !errors.Is(err, registry.ErrWorkloadUnknown) {
		t.Fatalf("unknown detail err = %v", err)
	}
	none, err := s.GetWorkloadRecord(ctx, newcomer)
	if err != nil {
		t.Fatal(err)
	}
	if none.Inbound.Desired != nil || none.Inbound.Effective != nil {
		t.Fatalf("unrendered workload = %+v", none.Inbound)
	}

	index, err := s.ListWorkloadLabelIndex(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(index) != 4 || index[f.DB]["role"] != "db" || len(index[newcomer]) != 0 {
		t.Fatalf("label index = %v", index)
	}
}

func ids(records []readmodel.WorkloadRecord) []identity.WorkloadID {
	out := make([]identity.WorkloadID, 0, len(records))
	for i := range records {
		out = append(out, records[i].ID)
	}
	return out
}

// TestSeedTokens checks the seed's token listing: the prod token without
// a listing hint, one revoked and one expired with hints, and only prod
// used.
func TestSeedTokens(t *testing.T) {
	ctx := context.Background()
	s := storetest.Open(t)
	f := storetest.SeedFleet(t, s)

	tokens, err := s.ListTokens(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[uuid.UUID]enroll.Token{}
	for _, tok := range tokens {
		byID[tok.ID] = tok
	}
	if len(tokens) != 3 {
		t.Fatalf("tokens = %d, want 3", len(tokens))
	}
	if prod := byID[f.Token.ID]; prod.Prefix != nil || prod.UseCount != 3 {
		t.Fatalf("prod = prefix %v, uses %d", prod.Prefix, prod.UseCount)
	}
	revoked := byID[f.RevokedToken.ID]
	if revoked.RevokedAt == nil || revoked.Prefix == nil || revoked.UseCount != 0 {
		t.Fatalf("revoked = %+v", revoked)
	}
	expired := byID[f.ExpiredToken.ID]
	if !expired.ExpiresAt.Before(f.Now) || expired.RevokedAt != nil || expired.Prefix == nil || expired.LastUsedAt != nil {
		t.Fatalf("expired = %+v", expired)
	}
}

// The review estate loads onto the seed fleet: its label groups, its
// unlabeled workloads, and its extra groups, each with flows, and it
// leaves the seed fleet's own workloads as they were.
func TestSeedEstate(t *testing.T) {
	ctx := context.Background()
	s := storetest.Open(t)
	f := storetest.SeedFleet(t, s)
	if err := storetest.SeedEstate(ctx, s, f, 2); err != nil {
		t.Fatal(err)
	}
	workloads, err := s.ListWorkloads(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Three seed workloads, 190 in ten app groups, 30 unlabeled, and two
	// extra groups of three.
	if len(workloads) != 3+190+30+6 {
		t.Fatalf("workloads = %d, want %d", len(workloads), 3+190+30+6)
	}
	// db-1 lost evidence: an overrun inside the second window and a
	// buffer overflow before the first, with three overruns counted.
	gaps, err := s.Flows().ListGaps(ctx, flowstore.GapQuery{WorkloadIDs: []identity.WorkloadID{f.DB}, Since: f.Now.Add(-24 * time.Hour), Until: f.Now})
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) != 2 || gaps[0].Kind != innerwallv1.EvidenceGapKind_EVIDENCE_GAP_KIND_SOURCE_OVERRUN || gaps[0].From.Before(f.Window2) || gaps[1].Count == nil || *gaps[1].Count != 42 {
		t.Fatalf("db-1 gaps = %+v", gaps)
	}
	db, err := s.LookupWorkload(ctx, f.DB)
	if err != nil {
		t.Fatal(err)
	}
	if db.SourceOverruns != 3 || db.DroppedFlowRecords != 42 || db.CredentialRenewalError == "" {
		t.Fatalf("db-1 health = %d overruns, %d dropped, %q", db.SourceOverruns, db.DroppedFlowRecords, db.CredentialRenewalError)
	}
	// The bastion reaches checkout through the ssh definition, which
	// the rule references rather than stating inline.
	services, err := s.ListServices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ssh *policy.Service
	for i := range services {
		if services[i].Name == "ssh" {
			ssh = &services[i]
		}
	}
	if ssh == nil {
		t.Fatalf("services = %+v, want ssh", services)
	}
	rulesets, err := s.ListRulesets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var bastion *policy.Rule
	for i := range rulesets {
		for j := range rulesets[i].Rules {
			if rulesets[i].Name == "checkout-inbound" && rulesets[i].Rules[j].Description == "bastion to checkout" {
				bastion = &rulesets[i].Rules[j]
			}
		}
	}
	if bastion == nil || len(bastion.ServiceIDs) != 1 || bastion.ServiceIDs[0] != ssh.ID || len(bastion.Entries) != 0 {
		t.Fatalf("bastion rule = %+v", bastion)
	}
	if err := storetest.SeedEstate(ctx, s, f, 701); err == nil {
		t.Fatal("701 extra groups accepted")
	}
}

// The dev seed's retired workload is retired through the domain
// function, readable by its id with the instant, outside the active
// fleet, and counted in retired alone.
func TestSeedRetired(t *testing.T) {
	ctx := context.Background()
	s := storetest.Open(t)
	f := storetest.SeedFleet(t, s)
	id, err := storetest.SeedRetired(ctx, s, f)
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.LookupWorkload(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if w.Hostname != storetest.RetiredHost || w.RetiredAt == nil || !w.RetiredAt.Equal(f.Now.Add(-26*time.Hour)) {
		t.Fatalf("retired workload = %s retired at %v", w.Hostname, w.RetiredAt)
	}
	counts, err := s.CountWorkloadsByStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var active, retired int64
	for _, c := range counts {
		if c.Retired {
			retired += c.Workloads
		} else {
			active += c.Workloads
		}
	}
	if active != 3 || retired != 1 {
		t.Fatalf("counts = %+v, want 3 active and 1 retired", counts)
	}
}

// TestLabelScopedRollup checks the read model's label scope against the
// seeded fleet in Postgres: a selector matching reporting workloads, one
// that matches every workload, one that matches none, and either-endpoint
// matching, under which a workload that only sends traffic (ops-1, which
// reaches web-1 and reports nothing) is seen by its outbound records.
func TestLabelScopedRollup(t *testing.T) {
	ctx := context.Background()
	s := storetest.Open(t)
	f := storetest.SeedFleet(t, s)
	reads := &readmodel.Reader{Store: s, Flows: s.Flows(), Now: func() time.Time { return f.Now }}

	// ops-1 enrolls with an address and reaches web-1 over ssh; web-1
	// reports it, and ingestion resolves the source to ops-1.
	ops, err := identity.NewWorkloadID()
	if err != nil {
		t.Fatal(err)
	}
	enrolled := f.Now.Add(-6 * time.Hour)
	if err := s.CreateWorkload(ctx, enroll.Workload{ID: ops, TokenID: f.Token.ID, Hostname: "ops-1", Labels: []enroll.Label{{Key: "env", Value: "prod"}, {Key: "role", Value: "ops"}}, EnrolledAt: enrolled, CredentialSerial: "ops-1-1", CredentialExpiresAt: f.Now.Add(time.Hour)}, enrolled); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordFacts(ctx, ops, &innerwallv1.HostFacts{Hostname: "ops-1", Interfaces: []*innerwallv1.NetworkInterface{{Name: "eth0", Addresses: []string{"10.0.0.40/24"}}}}, enrolled); err != nil {
		t.Fatal(err)
	}
	start := f.Window2.Add(10 * time.Minute)
	ing := &ingest.Service{Directory: s, Flows: s.Flows()}
	if _, err := ing.Ingest(ctx, f.Web, &innerwallv1.ReportFlowsRequest{
		WindowStart: timestamppb.New(start), WindowEnd: timestamppb.New(start.Add(f.WindowLength)),
		Records: []*innerwallv1.FlowRecord{{
			SrcAddress: "10.0.0.40", DstAddress: f.WebAddr.String(), DstPort: 22, Protocol: innerwallv1.Protocol_PROTOCOL_TCP,
			Direction: innerwallv1.Direction_DIRECTION_INBOUND, Decision: innerwallv1.PolicyDecision_POLICY_DECISION_BLOCKED, ConnectionCount: 7,
		}},
	}); err != nil {
		t.Fatal(err)
	}

	type edge struct{ src, dst string }
	rollup := func(endpoint flowstore.Endpoint, sel policy.Selector) (*readmodel.Rollup, map[edge]bool) {
		t.Helper()
		res, err := reads.Rollup(ctx, readmodel.RollupRequest{GroupBy: flowstore.GroupBySrcDst, Selector: sel, Endpoint: endpoint})
		if err != nil {
			t.Fatal(err)
		}
		edges := map[edge]bool{}
		for _, g := range res.Groups {
			src := g.Keys.Src.Name
			if src == "" {
				src = g.Keys.Src.Key
			}
			edges[edge{src, g.Keys.Dst.Hostname}] = true
		}
		if int64(len(res.Groups)) != res.GroupCount {
			t.Fatalf("%s %v: %d groups returned, %d counted", endpoint, sel, len(res.Groups), res.GroupCount)
		}
		return res, edges
	}
	all, allEdges := rollup("", nil)
	if len(allEdges) != 7 || !allEdges[edge{"ops-1", "web-1"}] {
		t.Fatalf("unscoped edges = %v, want the seed's six and ops-1 to web-1", allEdges)
	}

	// A selector matching the reporting workloads: the traffic they saw.
	_, dbEdges := rollup(flowstore.EndpointDst, policy.Selector{"role": {"db"}})
	if len(dbEdges) != 3 || !dbEdges[edge{"web-1", "db-1"}] || !dbEdges[edge{"office", "db-1"}] || !dbEdges[edge{"198.51.100.7", "db-1"}] {
		t.Fatalf("role=db edges = %v", dbEdges)
	}
	// A selector matching every workload is the whole rollup, under
	// either endpoint, and a record with both ends in scope counts once.
	for _, e := range []flowstore.Endpoint{flowstore.EndpointDst, flowstore.EndpointEither} {
		res, _ := rollup(e, policy.Selector{"env": {"prod"}})
		if res.GroupCount != all.GroupCount || res.Totals != all.Totals {
			t.Fatalf("env=prod %s = %d groups %+v, want the unscoped %d groups %+v", e, res.GroupCount, res.Totals, all.GroupCount, all.Totals)
		}
	}
	// A selector matching nothing is empty, never every workload.
	for _, e := range []flowstore.Endpoint{flowstore.EndpointDst, flowstore.EndpointEither} {
		res, _ := rollup(e, policy.Selector{"role": {"nothing"}})
		if res.GroupCount != 0 || len(res.Groups) != 0 || res.Totals.FlowCount != 0 || res.EffectiveFrom != nil {
			t.Fatalf("role=nothing %s = %+v", e, res)
		}
	}

	// Either endpoint: web-1 is the destination of three edges and the
	// source of two; destination matching sees only the first three.
	_, webDst := rollup(flowstore.EndpointDst, policy.Selector{"role": {"web"}})
	if len(webDst) != 3 || webDst[edge{"web-1", "db-1"}] {
		t.Fatalf("role=web dst edges = %v", webDst)
	}
	_, webEither := rollup(flowstore.EndpointEither, policy.Selector{"role": {"web"}})
	if len(webEither) != 5 || !webEither[edge{"web-1", "db-1"}] || !webEither[edge{"web-1", "cache-1"}] || !webEither[edge{"ops-1", "web-1"}] {
		t.Fatalf("role=web either edges = %v", webEither)
	}
	// The source-only workload: honestly empty by destination, its
	// outbound edge under either endpoint.
	opsDst, _ := rollup(flowstore.EndpointDst, policy.Selector{"role": {"ops"}})
	if opsDst.GroupCount != 0 {
		t.Fatalf("role=ops dst = %d groups, want none: ops-1 reports nothing", opsDst.GroupCount)
	}
	opsEither, opsEdges := rollup(flowstore.EndpointEither, policy.Selector{"role": {"ops"}})
	if len(opsEdges) != 1 || !opsEdges[edge{"ops-1", "web-1"}] || opsEither.Totals.ConnectionCount != 7 {
		t.Fatalf("role=ops either = %v, %+v", opsEdges, opsEither.Totals)
	}
	// The workload scope intersects the selector under either endpoint
	// too: web-1 and role=ops share no workload.
	res, err := reads.Rollup(ctx, readmodel.RollupRequest{GroupBy: flowstore.GroupBySrcDst, Workload: &f.Web, Selector: policy.Selector{"role": {"ops"}}, Endpoint: flowstore.EndpointEither})
	if err != nil {
		t.Fatal(err)
	}
	if res.GroupCount != 0 {
		t.Fatalf("web-1 and role=ops = %d groups", res.GroupCount)
	}
	// Every grouping takes the endpoint: ops-1's one service, by peer.
	ps, err := reads.Rollup(ctx, readmodel.RollupRequest{GroupBy: flowstore.GroupByPeerService, Selector: policy.Selector{"role": {"ops"}}, Endpoint: flowstore.EndpointEither})
	if err != nil {
		t.Fatal(err)
	}
	if len(ps.Groups) != 1 || ps.Groups[0].Keys.Peer.Name != "ops-1" || ps.Groups[0].Keys.Service.Port != 22 {
		t.Fatalf("role=ops peer,service = %+v", ps.Groups)
	}
	if _, err := reads.Rollup(ctx, readmodel.RollupRequest{GroupBy: flowstore.GroupBySrcDst, Endpoint: "src"}); !errors.Is(err, flowstore.ErrUnknownEndpoint) {
		t.Fatalf("endpoint src: err = %v", err)
	}
}

// TestWorkloadRecordNamesTheSetsBehindTheFloor checks the inbound
// effective state the read carries for a direction waiting for sets: each
// set named with its floor and the generation held, and with what it
// stands for while it is persisted; a set no longer persisted is named
// without.
func TestWorkloadRecordNamesTheSetsBehindTheFloor(t *testing.T) {
	ctx := context.Background()
	s := storetest.Open(t)
	f := storetest.SeedFleet(t, s)
	target, err := s.GetTarget(ctx, f.DB)
	if err != nil || target == nil || len(target.Sets) != 1 {
		t.Fatalf("db-1 target = %+v %v", target, err)
	}
	var setID string
	for id := range target.Sets {
		setID = id
	}
	gone := "f00d0000f00d0000f00d0000f00d0000f00d0000f00d0000f00d0000f00d0000"
	r := registry.EffectiveReport{
		State: innerwallv1.SyncState_SYNC_STATE_PENDING, Detail: "waiting for 2 sets",
		Effective: &innerwallv1.EffectiveState{Target: "host", Inbound: &innerwallv1.DirectionEffective{
			Direction: innerwallv1.Direction_DIRECTION_INBOUND, Revision: 1, DesiredRevision: f.DBVersion,
			Mode:       innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION,
			Activation: innerwallv1.ActivationState_ACTIVATION_STATE_NOT_ACTIVATED, Reason: "waiting for 2 sets",
			ActivatedAt:     timestamppb.New(f.Now.Add(-time.Hour)),
			SetsBehindFloor: []*innerwallv1.SetBehindFloor{{SetId: setID, Floor: 9, HeldGeneration: 8}, {SetId: gone, Floor: 3}},
		}},
	}
	if _, err := storetest.Report(ctx, s, f.DB, r, f.Now); err != nil {
		t.Fatal(err)
	}
	for _, read := range []func() (*readmodel.WorkloadRecord, error){
		func() (*readmodel.WorkloadRecord, error) { return s.GetWorkloadRecord(ctx, f.DB) },
		func() (*readmodel.WorkloadRecord, error) {
			page, err := s.ListWorkloadPage(ctx, readmodel.WorkloadPageQuery{IDs: []identity.WorkloadID{f.DB}, Limit: 10})
			if err != nil || len(page) != 1 {
				return nil, fmt.Errorf("page = %d records: %w", len(page), err)
			}
			return &page[0], nil
		},
	} {
		rec, err := read()
		if err != nil {
			t.Fatal(err)
		}
		e := rec.Inbound.Effective
		if rec.SyncState != innerwallv1.SyncState_SYNC_STATE_PENDING || e == nil || e.Activation != readmodel.ActivationNotActivated || e.Revision != 1 || e.HeldRevision != f.DBVersion || e.ActivatedAt == nil || len(e.SetsBehindFloor) != 2 {
			t.Fatalf("db-1 = %v %+v", rec.SyncState, e)
		}
		b0, b1 := e.SetsBehindFloor[0], e.SetsBehindFloor[1]
		if b0.SetID != setID || b0.Floor != 9 || b0.HeldGeneration != 8 || b0.Peers == nil || b0.Peers.Kind != readmodel.SetPeersSelector || b0.Peers.Selector["role"][0] != "web" {
			t.Fatalf("persisted set = %+v peers %+v", b0, b0.Peers)
		}
		if b1.SetID != gone || b1.Floor != 3 || b1.HeldGeneration != 0 || b1.Peers != nil {
			t.Fatalf("set no longer persisted = %+v", b1)
		}
	}
}
