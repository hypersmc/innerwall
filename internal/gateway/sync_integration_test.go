package gateway_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"

	"github.com/innerwall-dev/innerwall/internal/compiler"
	"github.com/innerwall-dev/innerwall/internal/enroll"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/policy"
	"github.com/innerwall-dev/innerwall/internal/registry"
	"github.com/innerwall-dev/innerwall/internal/rendered"
	"github.com/innerwall-dev/innerwall/internal/store"
	"github.com/innerwall-dev/innerwall/internal/storetest"
)

// waitFor polls the registry for a workload condition. Polling is a test
// device only; the system under test never polls.
func waitFor(t *testing.T, st *store.Store, id identity.WorkloadID, what string, cond func(*registry.Workload) bool) *registry.Workload {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		w, err := st.LookupWorkload(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if cond(w) {
			return w
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s; workload = %+v", what, w)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestSyncStreamEndToEnd runs the stream lifecycle against Postgres and a
// real TLS listener: two workloads enroll and connect, both receive
// snapshots, authoring a ruleset scoped to one with the other as peer
// delivers the new segment and set ahead of the desired revision that
// names them, effective state and sync states land in the store, a
// reconnect yields a fresh snapshot at the current revision, a facts
// change on the peer is one piece of one set, a failed activation reads
// DEGRADED and is never answered with a snapshot, a mode change is a new
// revision alone, and a control-plane restart preserves every revision.
func TestSyncStreamEndToEnd(t *testing.T) {
	st := storetest.Open(t)
	h := newHarness(t, st)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	dbToken, _, err := h.service.MintToken(ctx, "db", []enroll.Label{{Key: "role", Value: "db"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	webToken, _, err := h.service.MintToken(ctx, "web", []enroll.Label{{Key: "role", Value: "web"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	db := enrollAgent(t, h, dbToken, "db-1", "10.0.0.10/24")
	web := enrollAgent(t, h, webToken, "web-1", "10.0.0.20/24", "fd00::20/64")

	// Enrollment rendered a snapshot for each: version 1, empty rules.
	for _, a := range []*testAgent{db, web} {
		p, err := st.GetWorkloadPolicy(ctx, a.id)
		if err != nil || p == nil || p.GetVersion() != 1 || len(p.GetInboundRules()) != 0 {
			t.Fatalf("policy after enrollment = %v err=%v", p, err)
		}
	}

	// Connect both; each gets HelloAck then a snapshot at version 1.
	db.connect(facts("db-1", "10.0.0.10/24"))
	web.connect(facts("web-1", "10.0.0.20/24", "fd00::20/64"))
	if cfg := db.expectHelloAck(); cfg.GetHeartbeatIntervalSeconds() == 0 {
		t.Fatalf("config = %v", cfg)
	}
	web.expectHelloAck()
	dbSnap := db.expectSnapshot()
	webSnap := web.expectSnapshot()
	if len(dbSnap.GetInboundRules())+len(webSnap.GetInboundRules()) != 0 {
		t.Fatalf("snapshots = %v / %v", dbSnap, webSnap)
	}
	if dbSnap.GetVersion() != 1 || webSnap.GetVersion() != 1 {
		t.Fatalf("snapshot versions %d/%d", dbSnap.GetVersion(), webSnap.GetVersion())
	}
	waitFor(t, st, db.id, "pending after snapshot", func(w *registry.Workload) bool { return w.SyncState == innerwallv1.SyncState_SYNC_STATE_PENDING })
	db.applied()
	web.applied()
	waitFor(t, st, db.id, "synced at 1", func(w *registry.Workload) bool {
		return w.SyncState == innerwallv1.SyncState_SYNC_STATE_SYNCED && w.EffectiveRevision == 1 && w.Agent.Version == "test" && w.LastSeenAt != nil
	})
	waitFor(t, st, web.id, "synced at 1", func(w *registry.Workload) bool {
		return w.SyncState == innerwallv1.SyncState_SYNC_STATE_SYNCED && w.EffectiveRevision == 1
	})

	// Author a ruleset scoped to db with web as the peer, through the
	// authoring service exactly as the command line does.
	authoring := &policy.Authoring{Store: st, Renderer: renderer{h.engine}}
	pg := &policy.Service{Name: "postgres", Entries: []policy.ServiceEntry{{Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []policy.PortRange{{Start: 5432, End: 5432}}}}}
	if err := authoring.CreateService(ctx, pg); err != nil {
		t.Fatal(err)
	}
	// A service alone changes no rendered policy: no push to anyone.
	db.expectNothing(300 * time.Millisecond)
	rs := &policy.Ruleset{Name: "web-to-db", Enabled: true, Scope: policy.Selector{"role": {"db"}}, Rules: []policy.Rule{{
		Direction: innerwallv1.Direction_DIRECTION_INBOUND, Enabled: true,
		Peers:      []policy.Peer{{Kind: policy.PeerWorkloads, Workloads: policy.Selector{"role": {"web"}}}},
		ServiceIDs: []uuid.UUID{pg.ID},
	}}}
	if err := authoring.CreateRuleset(ctx, rs); err != nil {
		t.Fatal(err)
	}
	ruleID := rendered.RuleID(rs.Rules[0].ID.String(), innerwallv1.Protocol_PROTOCOL_TCP)

	// db receives the new segment, then the set holding web's addresses,
	// then desired revision 2 naming them, in that order.
	got := db.expectUpdate()
	if kinds := pieceKinds(db.held.pieces); !slices.Equal(kinds, []string{"segment", "set", "desired"}) {
		t.Fatalf("pieces = %v, want segment, set, desired", kinds)
	}
	if got.GetVersion() != 2 || len(got.GetInboundRules()) != 1 {
		t.Fatalf("desired after authoring = %v", got)
	}
	up := got.GetInboundRules()[0]
	if up.GetRuleId() != ruleID || len(up.GetPeerCidrs()) != 2 || up.GetPeerCidrs()[0] != "10.0.0.20/32" || up.GetPeerCidrs()[1] != "fd00::20/128" || up.GetPorts()[0].GetStart() != 5432 {
		t.Fatalf("rule = %v", up)
	}
	// web is not in scope: nothing pushed, revision unchanged.
	web.expectNothing(300 * time.Millisecond)
	if p, _ := st.GetWorkloadPolicy(ctx, web.id); p.GetVersion() != 1 {
		t.Fatalf("web revision = %d", p.GetVersion())
	}
	waitFor(t, st, db.id, "pending at 2", func(w *registry.Workload) bool { return w.SyncState == innerwallv1.SyncState_SYNC_STATE_PENDING })
	db.applied()
	waitFor(t, st, db.id, "synced at 2", func(w *registry.Workload) bool {
		return w.SyncState == innerwallv1.SyncState_SYNC_STATE_SYNCED && w.EffectiveRevision == 2
	})
	persisted, _ := st.GetWorkloadPolicy(ctx, db.id)
	if persisted.GetVersion() != 2 || !rendered.Equal(persisted, got) {
		t.Fatalf("persisted %v != sent %v", persisted, got)
	}
	stored, err := st.GetEffectiveState(ctx, db.id, "host")
	if err != nil || stored == nil || stored.Effective.GetInbound().GetRevision() != 2 {
		t.Fatalf("stored effective state = %+v err=%v", stored, err)
	}

	// Disconnect and reconnect: a fresh snapshot at the current revision;
	// OFFLINE in between.
	db.disconnect()
	waitFor(t, st, db.id, "offline", func(w *registry.Workload) bool { return w.SyncState == innerwallv1.SyncState_SYNC_STATE_OFFLINE })
	db.connect(facts("db-1", "10.0.0.10/24"))
	db.expectHelloAck()
	if snap := db.expectSnapshot(); snap.GetVersion() != 2 || !rendered.Equal(snap, got) {
		t.Fatalf("reconnect snapshot = %v", snap)
	}
	db.applied()
	waitFor(t, st, db.id, "synced after reconnect", func(w *registry.Workload) bool { return w.SyncState == innerwallv1.SyncState_SYNC_STATE_SYNCED })

	// A facts change on the peer changes the set's members and nothing
	// else: one piece of that set, and db's revision stays.
	web.send(&innerwallv1.SyncRequest{Msg: &innerwallv1.SyncRequest_Inventory{Inventory: &innerwallv1.InventoryReport{
		Facts:             facts("web-1", "10.0.0.99/24"),
		ListeningServices: []*innerwallv1.ListeningService{{Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Port: 443, ProcessName: "httpd"}},
	}}})
	got = db.expectUpdate()
	if kinds := pieceKinds(db.held.pieces); len(kinds) != 1 || (kinds[0] != "set" && kinds[0] != "set_change") {
		t.Fatalf("facts change pieces = %v, want one piece of the set", kinds)
	}
	if got.GetVersion() != 2 || !slices.Equal(got.GetInboundRules()[0].GetPeerCidrs(), []string{"10.0.0.99/32"}) {
		t.Fatalf("after the facts change = %v", got)
	}
	waitFor(t, st, db.id, "pending on the set change", func(w *registry.Workload) bool { return w.SyncState == innerwallv1.SyncState_SYNC_STATE_PENDING })
	db.applied()
	waitFor(t, st, db.id, "synced on the set change", func(w *registry.Workload) bool { return w.SyncState == innerwallv1.SyncState_SYNC_STATE_SYNCED })
	if svcs, _ := st.ListListeningServices(ctx, web.id); len(svcs) != 1 || svcs[0].Port != 443 || svcs[0].ProcessName != "httpd" {
		t.Fatalf("listening services = %+v", svcs)
	}
	// An identical report changes nothing.
	web.send(&innerwallv1.SyncRequest{Msg: &innerwallv1.SyncRequest_Inventory{Inventory: &innerwallv1.InventoryReport{Facts: facts("web-1", "10.0.0.99/24")}}})
	db.expectNothing(300 * time.Millisecond)

	// A failed activation: DEGRADED with the reason, and never answered
	// with a snapshot, which would loop (ADR-0024 decision 8); SYNCED once
	// the agent reports the revision committed.
	db.failed("simulated apply failure")
	waitFor(t, st, db.id, "degraded", func(w *registry.Workload) bool {
		return w.SyncState == innerwallv1.SyncState_SYNC_STATE_DEGRADED && w.SyncError == "simulated apply failure" && w.LastApplyFailedAt != nil
	})
	db.expectNothing(300 * time.Millisecond)
	db.applied()
	waitFor(t, st, db.id, "synced after recovery", func(w *registry.Workload) bool {
		return w.SyncState == innerwallv1.SyncState_SYNC_STATE_SYNCED && w.EffectiveRevision == 2 && w.SyncError == ""
	})

	// Heartbeat lands in the record.
	db.send(&innerwallv1.SyncRequest{Msg: &innerwallv1.SyncRequest_Heartbeat{Heartbeat: &innerwallv1.Heartbeat{UptimeSeconds: 5, DroppedFlowRecords: 9}}})
	waitFor(t, st, db.id, "heartbeat", func(w *registry.Workload) bool { return w.DroppedFlowRecords == 9 })

	// A mode change is a new desired revision and nothing else.
	if err := st.SetWorkloadMode(ctx, db.id, innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED); err != nil {
		t.Fatal(err)
	}
	if _, err := h.engine.Render(ctx); err != nil {
		t.Fatal(err)
	}
	got = db.expectUpdate()
	if kinds := pieceKinds(db.held.pieces); !slices.Equal(kinds, []string{"desired"}) || got.GetVersion() != 3 || got.GetMode() != innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED {
		t.Fatalf("mode change = %v %v", kinds, got)
	}
	db.applied()
	waitFor(t, st, db.id, "synced at 3", func(w *registry.Workload) bool { return w.EffectiveRevision == 3 })

	// Restart the control plane against the same database: revisions are
	// exactly what they were, and a re-render moves nothing.
	db.disconnect()
	web.disconnect()
	h2 := newHarnessWith(t, st, h.authority)
	if rep, err := h2.engine.Render(ctx); err != nil || len(rep.Changed) != 0 || len(rep.SetsChanged) != 0 {
		t.Fatalf("render after restart = %+v err=%v", rep, err)
	}
	for _, want := range []struct {
		id identity.WorkloadID
		v  uint64
	}{{db.id, 3}, {web.id, 1}} {
		p, err := st.GetWorkloadPolicy(ctx, want.id)
		if err != nil || p.GetVersion() != want.v {
			t.Fatalf("revision after restart = %d, want %d (err %v)", p.GetVersion(), want.v, err)
		}
	}
	db.h = h2
	db.connect(nil)
	db.expectHelloAck()
	if snap := db.expectSnapshot(); snap.GetVersion() != 3 || snap.GetMode() != innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED {
		t.Fatalf("snapshot after restart = %v", snap)
	}
	db.disconnect()
}

func TestSyncRequiresHelloFirst(t *testing.T) {
	st := storetest.Open(t)
	h := newHarness(t, st)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	token, _, err := h.service.MintToken(ctx, "t", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	a := enrollAgent(t, h, token, "h")
	cred, _, _ := a.cred.Load()
	conn := h.dial(t, &cred)
	stream, err := innerwallv1.NewAgentServiceClient(conn).Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&innerwallv1.SyncRequest{Msg: &innerwallv1.SyncRequest_Heartbeat{Heartbeat: &innerwallv1.Heartbeat{}}}); err != nil {
		t.Fatal(err)
	}
	_, err = stream.Recv()
	wantCode(t, err, codes.InvalidArgument)
}

func TestSecondStreamSupersedesFirst(t *testing.T) {
	st := storetest.Open(t)
	h := newHarness(t, st)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	token, _, err := h.service.MintToken(ctx, "t", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	a := enrollAgent(t, h, token, "h")
	a.connect(nil)
	a.expectHelloAck()
	a.expectSnapshot()
	firstErrs := a.errs
	a.connect(nil)
	a.expectHelloAck()
	a.expectSnapshot()
	// The first stream ends with Aborted; the workload stays online.
	select {
	case err := <-firstErrs:
		wantCode(t, err, codes.Aborted)
	case <-time.After(10 * time.Second):
		t.Fatal("first stream was not ended")
	}
	a.applied()
	waitFor(t, st, a.id, "synced on second stream", func(w *registry.Workload) bool { return w.SyncState == innerwallv1.SyncState_SYNC_STATE_SYNCED })
}

// renderer adapts the engine to the authoring service's interface, as the
// command line does.
type renderer struct{ e *compiler.Engine }

func (r renderer) Render(ctx context.Context) error {
	_, err := r.e.Render(ctx)
	return err
}
