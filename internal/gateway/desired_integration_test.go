package gateway_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/innerwall-dev/innerwall/internal/enroll"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/policy"
	"github.com/innerwall-dev/innerwall/internal/registry"
	"github.com/innerwall-dev/innerwall/internal/store"
	"github.com/innerwall-dev/innerwall/internal/storetest"
)

// desiredEstate is db-1, in the scope of one ruleset that admits every
// web workload on 5432, three web workloads, and other-1, in no rule's
// scope or peers. Every agent is connected and has received its snapshot.
type desiredEstate struct {
	db, other *testAgent
	webs      []*testAgent
}

func newDesiredEstate(t *testing.T, h *harness, st *store.Store) *desiredEstate {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	mint := func(role string) string {
		t.Helper()
		token, _, err := h.service.MintToken(ctx, role, []enroll.Label{{Key: "role", Value: role}}, 0)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	e := &desiredEstate{
		db:    enrollAgent(t, h, mint("db"), "db-1", "10.0.0.10/24"),
		other: enrollAgent(t, h, mint("other"), "other-1", "10.0.0.30/24"),
	}
	webToken := mint("web")
	for i, addr := range []string{"10.0.0.21/24", "10.0.0.22/24", "10.0.0.23/24"} {
		e.webs = append(e.webs, enrollAgent(t, h, webToken, "web-"+string(rune('1'+i)), addr))
	}
	authoring := &policy.Authoring{Store: st, Renderer: renderer{h.engine}}
	if err := authoring.CreateRuleset(ctx, &policy.Ruleset{Name: "web-to-db", Enabled: true, Scope: policy.Selector{"role": {"db"}}, Rules: []policy.Rule{{
		Direction: innerwallv1.Direction_DIRECTION_INBOUND, Enabled: true,
		Peers:   []policy.Peer{{Kind: policy.PeerWorkloads, Workloads: policy.Selector{"role": {"web"}}}},
		Entries: []policy.ServiceEntry{{Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []policy.PortRange{{Start: 5432, End: 5432}}}},
	}}}); err != nil {
		t.Fatal(err)
	}
	for _, a := range e.all() {
		a.connect(nil)
		a.expectHelloAck()
		a.expectSnapshot()
	}
	return e
}

func (e *desiredEstate) all() []*testAgent {
	return append([]*testAgent{e.db, e.other}, e.webs...)
}

// TestSnapshotCarriesDesiredStateSegmentsAndSets: a stream's snapshot
// holds the target's desired state, every segment it names and every set
// those segments reference, each whole, and every set is at or above the
// floor its barrier names (ADR-0024 decision 7).
func TestSnapshotCarriesDesiredStateSegmentsAndSets(t *testing.T) {
	st := storetest.Open(t)
	h := newHarness(t, st)
	e := newDesiredEstate(t, h, st)

	held := e.db.held
	d := held.desired.GetInbound()
	if held.desired.GetTarget() != "host" || d.GetDirection() != innerwallv1.Direction_DIRECTION_INBOUND || d.GetRevision() == 0 || len(d.GetSegmentIds()) != 1 {
		t.Fatalf("snapshot desired state = %v", held.desired)
	}
	seg := held.segments[d.GetSegmentIds()[0]]
	if seg == nil || len(seg.GetRules()) != 1 || len(seg.GetRules()[0].GetSetIds()) != 1 {
		t.Fatalf("snapshot segments = %v", held.segments)
	}
	setID := seg.GetRules()[0].GetSetIds()[0]
	set := held.sets[setID]
	if len(held.sets) != 1 || set == nil || !slices.Equal(set.GetMembers(), []string{"10.0.0.21", "10.0.0.22", "10.0.0.23"}) ||
		set.GetElementType() != innerwallv1.SetElementType_SET_ELEMENT_TYPE_ADDRESS || set.GetReach() != innerwallv1.Reach_REACH_EXACT {
		t.Fatalf("snapshot sets = %v", held.sets)
	}
	if floor := d.GetBarrier()[setID]; floor == 0 || set.GetGeneration() < floor {
		t.Fatalf("set at generation %d against floor %d", set.GetGeneration(), floor)
	}
	// What was sent is what is persisted.
	p, err := st.GetWorkloadPolicy(context.Background(), e.db.id)
	if err != nil || p.GetVersion() != d.GetRevision() || len(p.GetInboundRules()) != 1 || !slices.Equal(p.GetInboundRules()[0].GetPeerCidrs(), e.db.joined().GetInboundRules()[0].GetPeerCidrs()) {
		t.Fatalf("persisted %v, sent %v (err %v)", p, e.db.joined(), err)
	}
	// A workload in no rule holds no set.
	if len(e.other.held.sets) != 0 || len(e.other.held.desired.GetInbound().GetSegmentIds()) != 1 {
		t.Fatalf("other-1 snapshot = %v / %v", e.other.held.desired, e.other.held.sets)
	}
}

// TestMembershipChangeReachesOnlySubscribers: a web workload changing its
// address changes the members of the one set db-1's rule references. It
// reaches db-1's stream as one set change, from the generation last sent,
// and reaches no stream that does not reference the set; no desired
// revision advances. A refused set change is answered with the set whole,
// once.
func TestMembershipChangeReachesOnlySubscribers(t *testing.T) {
	st := storetest.Open(t)
	h := newHarness(t, st)
	e := newDesiredEstate(t, h, st)
	rev := e.db.held.desired.GetInbound().GetRevision()
	var setID string
	for id := range e.db.held.sets {
		setID = id
	}
	before := e.db.held.sets[setID].GetGeneration()

	e.webs[1].send(&innerwallv1.SyncRequest{Msg: &innerwallv1.SyncRequest_Inventory{Inventory: &innerwallv1.InventoryReport{Facts: facts("web-2", "10.0.0.99/24")}}})
	got := e.db.expectUpdate()
	if len(e.db.held.pieces) != 1 {
		t.Fatalf("db-1 was sent %v, want one set change", pieceKinds(e.db.held.pieces))
	}
	change := e.db.held.pieces[0].GetSetChange()
	if change == nil || change.GetSetId() != setID || change.GetFromGeneration() != before || change.GetToGeneration() <= before ||
		!slices.Equal(change.GetAdded(), []string{"10.0.0.99"}) || !slices.Equal(change.GetRemoved(), []string{"10.0.0.22"}) {
		t.Fatalf("set change = %v", e.db.held.pieces[0])
	}
	if got.GetVersion() != rev || !slices.Equal(got.GetInboundRules()[0].GetPeerCidrs(), []string{"10.0.0.21/32", "10.0.0.23/32", "10.0.0.99/32"}) {
		t.Fatalf("db-1 after the change = %v", got)
	}
	for _, a := range append([]*testAgent{e.other}, e.webs...) {
		a.expectNothing(200 * time.Millisecond)
	}
	waitFor(t, st, e.db.id, "pending on the change", func(w *registry.Workload) bool { return w.SyncState == innerwallv1.SyncState_SYNC_STATE_PENDING })

	// The agent reports the change refused: it did not hold the base.
	es := e.db.effective(0, innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED, "")
	es.RefusedSetChanges = []*innerwallv1.RefusedSetChange{{SetId: setID, FromGeneration: before, ToGeneration: change.GetToGeneration(), HeldGeneration: 0}}
	delete(e.db.held.sets, setID)
	e.db.report(es)
	e.db.expectUpdate()
	if kinds := pieceKinds(e.db.held.pieces); !slices.Equal(kinds, []string{"set"}) || e.db.held.sets[setID].GetGeneration() != change.GetToGeneration() {
		t.Fatalf("refusal answered with %v at %v, want the set whole", kinds, e.db.held.sets[setID])
	}
	// Reported again, it is not answered again.
	e.db.report(es)
	e.db.expectNothing(300 * time.Millisecond)

	// Once the agent reports the set installed at the generation sent,
	// the workload is synced.
	e.db.applied()
	waitFor(t, st, e.db.id, "synced", func(w *registry.Workload) bool { return w.SyncState == innerwallv1.SyncState_SYNC_STATE_SYNCED })
}

// TestNewSegmentAndSetsPrecedeDesiredState: an authored rule that makes a
// new segment and a new set reaches the stream as the segment, then the
// set, then the desired state that names them.
func TestNewSegmentAndSetsPrecedeDesiredState(t *testing.T) {
	st := storetest.Open(t)
	h := newHarness(t, st)
	e := newDesiredEstate(t, h, st)
	ctx := context.Background()
	authoring := &policy.Authoring{Store: st, Renderer: renderer{h.engine}}
	if err := authoring.CreateRuleset(ctx, &policy.Ruleset{Name: "other-to-db", Enabled: true, Scope: policy.Selector{"role": {"db"}}, Rules: []policy.Rule{{
		Direction: innerwallv1.Direction_DIRECTION_INBOUND, Enabled: true,
		Peers:   []policy.Peer{{Kind: policy.PeerWorkloads, Workloads: policy.Selector{"role": {"other"}}}},
		Entries: []policy.ServiceEntry{{Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []policy.PortRange{{Start: 22, End: 22}}}},
	}}}); err != nil {
		t.Fatal(err)
	}
	got := e.db.expectUpdate()
	if kinds := pieceKinds(e.db.held.pieces); !slices.Equal(kinds, []string{"segment", "set", "desired"}) {
		t.Fatalf("pieces = %v, want segment, set, desired", kinds)
	}
	if len(got.GetInboundRules()) != 2 {
		t.Fatalf("db-1 after the edit = %v", got)
	}
	for _, a := range append([]*testAgent{e.other}, e.webs...) {
		a.expectNothing(200 * time.Millisecond)
	}
}

// TestDirectionWaitingForASetReadsPending: an agent whose new revision
// waits for a set below its floor reports the revision it still enforces
// with the reason; the workload reads pending with that reason, and the
// previous revision as effective.
func TestDirectionWaitingForASetReadsPending(t *testing.T) {
	st := storetest.Open(t)
	h := newHarness(t, st)
	e := newDesiredEstate(t, h, st)
	e.db.applied()
	rev := e.db.active
	waitFor(t, st, e.db.id, "synced", func(w *registry.Workload) bool { return w.SyncState == innerwallv1.SyncState_SYNC_STATE_SYNCED })

	es := e.db.effective(rev, innerwallv1.ActivationState_ACTIVATION_STATE_NOT_ACTIVATED, "waiting for 1 set at or above its floor")
	es.Inbound.DesiredRevision = rev + 1
	es.Inbound.SetsBehindFloor = []*innerwallv1.SetBehindFloor{{SetId: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", Floor: 9, HeldGeneration: 0}}
	e.db.report(es)
	w := waitFor(t, st, e.db.id, "pending with the reason", func(w *registry.Workload) bool {
		return w.SyncState == innerwallv1.SyncState_SYNC_STATE_PENDING && w.SyncError == "waiting for 1 set at or above its floor"
	})
	if w.EffectiveRevision != rev || w.LastApplyFailedAt != nil {
		t.Fatalf("waiting workload = effective %d, failed at %v; want %d and none", w.EffectiveRevision, w.LastApplyFailedAt, rev)
	}
	stored, err := st.GetEffectiveState(context.Background(), e.db.id, "host")
	if err != nil || stored == nil || len(stored.Effective.GetInbound().GetSetsBehindFloor()) != 1 || stored.Effective.GetInbound().GetDesiredRevision() != rev+1 {
		t.Fatalf("stored effective state = %+v err=%v", stored, err)
	}
}

// TestOlderStreamReportNeverOverwritesNewer: two streams of one identity
// on two replicas. The newer one's report is recorded; the older one's is
// not, and the older stream is ended as superseded (issue #263).
func TestOlderStreamReportNeverOverwritesNewer(t *testing.T) {
	st := storetest.Open(t)
	a := newHarness(t, st)
	b := newHarnessWith(t, st, a.authority)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	token, _, err := a.service.MintToken(ctx, "t", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	older := enrollAgent(t, a, token, "h-1", "10.0.0.10/24")
	older.connect(nil)
	older.expectHelloAck()
	older.expectSnapshot()

	newer := older.twin()
	newer.h = b
	newer.connect(nil)
	newer.expectHelloAck()
	newer.expectSnapshot()
	waitFor(t, st, newer.id, "pending on replica b", func(w *registry.Workload) bool { return w.SyncState == innerwallv1.SyncState_SYNC_STATE_PENDING })
	newer.applied()
	waitFor(t, st, newer.id, "synced on replica b", func(w *registry.Workload) bool { return w.SyncState == innerwallv1.SyncState_SYNC_STATE_SYNCED })
	stored, err := st.GetEffectiveState(ctx, newer.id, "host")
	if err != nil || stored == nil {
		t.Fatalf("stored = %v err=%v", stored, err)
	}
	newerStream := stored.Stream

	// The older stream, still live on replica a, reports a failure.
	older.failed("a report from the older stream")
	err = streamEnded(t, older)
	if s, _ := status.FromError(err); s.Code() != codes.Aborted {
		t.Fatalf("older stream ended with %v, want Aborted as superseded", err)
	}
	w, err := st.LookupWorkload(ctx, newer.id)
	if err != nil || w.SyncState != innerwallv1.SyncState_SYNC_STATE_SYNCED || w.SyncError != "" || w.LastApplyFailedAt != nil {
		t.Fatalf("the older stream's report landed: %+v err=%v", w, err)
	}
	if stored, err := st.GetEffectiveState(ctx, newer.id, "host"); err != nil || stored.Stream != newerStream || stored.Effective.GetInbound().GetReason() != "" {
		t.Fatalf("stored effective state after the older report = %+v err=%v", stored, err)
	}
	// The newer stream is untouched.
	newer.expectNothing(200 * time.Millisecond)
	newer.disconnect()
}
