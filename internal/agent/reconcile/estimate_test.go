package reconcile

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"testing"

	"github.com/innerwall-dev/innerwall/internal/agent/collect/conntrack"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// readOnly is a connection-tracking table that refuses every write and
// fails the test on one: the promotion estimate writes nothing.
type readOnly struct {
	*table
	t *testing.T
}

func (r readOnly) SetMark(context.Context, conntrack.Conn, uint32, uint32) error {
	r.t.Error("the dry pass wrote a connection mark")
	return errors.New("this table refuses writes")
}

func (r readOnly) Delete(context.Context, conntrack.Conn) error {
	r.t.Error("the dry pass deleted a connection")
	return errors.New("this table refuses writes")
}

// estate is a fixed set of tracked connections on the target, against a
// policy whose rule a/tcp admits 10.0.0.1 to port 80: three would be
// revoked on enforcement and the rest would not.
func estate() []conntrack.Conn {
	system := tcpIn(5, "10.0.0.8", nft.SystemIndex<<nft.MarkShift)
	outbound := conntrack.Conn{ID: 6, Proto: 6, Protocol: innerwallv1.Protocol_PROTOCOL_TCP,
		Src: netip.MustParseAddr(local), Dst: netip.MustParseAddr("10.0.0.9"), SrcPort: 50000, DstPort: 443}
	loop := conntrack.Conn{ID: 7, Proto: 6, Protocol: innerwallv1.Protocol_PROTOCOL_TCP,
		Src: netip.MustParseAddr("127.0.0.1"), Dst: netip.MustParseAddr("127.0.0.1"), SrcPort: 50001, DstPort: 80}
	translated := tcpIn(8, "10.0.0.6", 0)
	translated.Translated = true
	wrongPort := tcpIn(9, "10.0.0.1", nft.WouldBlockIndex<<nft.MarkShift)
	wrongPort.DstPort = 22
	return []conntrack.Conn{
		tcpIn(1, "10.0.0.1", 0),                                       // admitted, opened before any ruleset
		tcpIn(2, "10.0.0.2", nft.WouldBlockIndex<<nft.MarkShift),      // would-block in simulation: revoked
		tcpIn(3, "10.0.0.3", nft.WouldBlockIndex<<nft.MarkShift|0x2a), // revoked, low bits kept
		tcpIn(4, "10.0.0.1", 0),                                       // admitted
		system,                                                        // management and system: skipped
		outbound,                                                      // the target opened it: retained
		loop,                                                          // loopback: skipped
		translated,                                                    // rewritten by the kernel: skipped
		wrongPort,                                                     // port the rule does not admit: revoked
	}
}

// simulate activates revision 1, simulated: rule a admits set A, members,
// to port 80.
func (g *passRig) simulate(members ...string) *innerwallv1.EffectiveState {
	g.t.Helper()
	eff := g.send(snap(desired(1, simulation, []string{"seg1"}, map[string]uint64{"A": 1}),
		[]*innerwallv1.Segment{segment("seg1", tcpRule("a/tcp", 80, "A"))}, addrSet("A", 1, members...)))
	if eff.GetInbound().GetActivation() != committed {
		g.t.Fatalf("simulate: %v", eff)
	}
	return eff
}

// promote moves revision 1's rules to enforced as revision 2.
func (g *passRig) promote() {
	g.t.Helper()
	eff := g.send(pieceDesired(desired(2, enforced, []string{"seg1"}, map[string]uint64{"A": 1})))
	if eff.GetInbound().GetActivation() != committed || eff.GetInbound().GetMode() != enforced {
		g.t.Fatalf("promote: %v", eff)
	}
}

// TestEstimateEqualsPassAfterPromotion is the acceptance test of the
// promotion estimate (ADR-0024 decision 12): on a fixed estate, the count
// the dry pass reports in simulation equals what the pass revokes after
// promotion, and the dry pass writes nothing on the way.
func TestEstimateEqualsPassAfterPromotion(t *testing.T) {
	g := newPassRig(t, estate()...)
	ro := readOnly{table: g.conns, t: t}
	g.r.cfg.Connections = ro
	applied := len(g.k.Applied())
	g.simulate("10.0.0.1")
	applied = len(g.k.Applied()) - applied
	if g.pendingOnDisk() {
		t.Fatal("simulation recorded pending reconciliation work")
	}

	est := g.r.RunEstimate(context.Background())
	if est == nil || est.GetRevocations() != 3 || est.GetIncomplete() || est.GetRevision() != 1 || est.GetCountedAt() == nil {
		t.Fatalf("estimate = %v, want 3 complete against revision 1", est)
	}
	if len(g.conns.marks) != 0 || len(g.conns.deletes) != 0 || len(g.k.Applied()) != applied || g.pendingOnDisk() {
		t.Fatalf("the dry pass wrote: marks %v, deletes %v, kernel transactions %d, pending on disk %v",
			g.conns.marks, g.conns.deletes, len(g.k.Applied())-applied, g.pendingOnDisk())
	}
	eff := g.r.Effective(context.Background())
	if got := eff.GetInbound().GetPromotionEstimate(); got.GetRevocations() != 3 || !got.GetCountedAt().AsTime().Equal(est.GetCountedAt().AsTime()) {
		t.Fatalf("effective state carries %v", got)
	}
	if eff.GetInbound().GetReconciliation() != nil {
		t.Fatalf("the dry pass reported itself as a reconciliation pass: %v", eff.GetInbound().GetReconciliation())
	}

	// Promotion: the pass that follows, with writes on, revokes exactly
	// what the estimate counted.
	g.r.cfg.Connections = g.conns
	g.promote()
	rc := g.r.RunPending(context.Background())
	if rc.GetState() != innerwallv1.ReconciliationState_RECONCILIATION_STATE_COMPLETE || rc.GetRevoked() != est.GetRevocations() {
		t.Fatalf("the pass after promotion revoked %d (%v), the estimate said %d", rc.GetRevoked(), rc, est.GetRevocations())
	}
	for _, id := range []uint32{2, 3, 9} {
		if g.conns.mark(id)&nft.MarkMask != nft.RevokedMark {
			t.Errorf("connection %d not revoked: %#x", id, g.conns.mark(id))
		}
	}
	if eff := g.r.Effective(context.Background()); eff.GetInbound().GetPromotionEstimate() != nil {
		t.Fatalf("an enforced direction still reports an estimate: %v", eff.GetInbound().GetPromotionEstimate())
	}
}

// TestEstimateSchedule covers when the dry pass runs: after an activation
// of a simulated direction and at the inventory interval, and not
// otherwise, not after a change of membership alone, and never once the
// direction has left simulation.
func TestEstimateSchedule(t *testing.T) {
	g := newPassRig(t, tcpIn(1, "10.0.0.2", 0))
	g.r.cfg.Connections = readOnly{table: g.conns, t: t}
	ctx := context.Background()

	// Visibility counts nothing, even when asked at the interval.
	g.send(snap(desired(1, visibility, []string{"seg1"}, map[string]uint64{"A": 1}),
		[]*innerwallv1.Segment{segment("seg1", tcpRule("a/tcp", 80, "A"))}, addrSet("A", 1, "10.0.0.1")))
	g.r.ScheduleEstimate()
	if est := g.r.RunEstimate(ctx); est != nil || g.conns.lists != 0 {
		t.Fatalf("visibility counted: %v", est)
	}

	// An activation into simulation schedules one count.
	g.send(pieceDesired(desired(2, simulation, []string{"seg1"}, map[string]uint64{"A": 1})))
	if est := g.r.RunEstimate(ctx); est.GetRevocations() != 1 || g.conns.lists != 1 {
		t.Fatalf("after the activation: %v, lists %d", est, g.conns.lists)
	}
	if est := g.r.RunEstimate(ctx); est != nil || g.conns.lists != 1 {
		t.Fatalf("counted again unscheduled: %v", est)
	}

	// A change of membership alone activates nothing and schedules
	// nothing; the count keeps its instant.
	g.send(pieceChange("A", 1, 2, []string{"10.0.0.2"}, nil))
	if g.r.LastApply() != nft.ApplyMembers {
		t.Fatalf("membership change applied as %s", g.r.LastApply())
	}
	if est := g.r.RunEstimate(ctx); est != nil || g.conns.lists != 1 {
		t.Fatalf("a change of membership counted: %v", est)
	}
	if got := g.r.Effective(ctx).GetInbound().GetPromotionEstimate().GetRevocations(); got != 1 {
		t.Fatalf("the last count was dropped: %d", got)
	}

	// The inventory interval schedules one, against what is installed now.
	g.r.ScheduleEstimate()
	if est := g.r.RunEstimate(ctx); est.GetRevocations() != 0 || g.conns.lists != 2 {
		t.Fatalf("at the interval: %v, lists %d", est, g.conns.lists)
	}

	// A table that cannot be read leaves the last count, and the next
	// interval tries again.
	g.conns.listErr = errors.New("netlink is unhappy")
	g.r.ScheduleEstimate()
	if est := g.r.RunEstimate(ctx); est != nil || g.r.Effective(ctx).GetInbound().GetPromotionEstimate() == nil {
		t.Fatalf("a failed count: %v", est)
	}
	g.conns.listErr = nil

	// Leaving simulation drops the estimate and stops the counting.
	g.r.ScheduleEstimate()
	g.send(pieceDesired(desired(3, visibility, []string{"seg1"}, map[string]uint64{"A": 2})))
	lists := g.conns.lists
	if est := g.r.RunEstimate(ctx); est != nil || g.conns.lists != lists {
		t.Fatalf("counted after leaving simulation: %v", est)
	}
	g.r.ScheduleEstimate()
	if est := g.r.RunEstimate(ctx); est != nil || g.conns.lists != lists {
		t.Fatalf("the interval counted after leaving simulation: %v", est)
	}
	if got := g.r.Effective(ctx).GetInbound().GetPromotionEstimate(); got != nil {
		t.Fatalf("an estimate outlived simulation: %v", got)
	}
}

// TestEstimateBounded runs the dry pass under the real pass's bounds: a
// scan cut short at its limit is reported incomplete with the count of
// what it judged, and a count a newer installed state supersedes runs
// again against it.
func TestEstimateBounded(t *testing.T) {
	g := newPassRig(t, tcpIn(1, "10.0.0.2", 0), tcpIn(2, "10.0.0.3", 0), tcpIn(3, "10.0.0.4", 0))
	g.batch = 1
	g.r = g.reconciler()
	g.r.cfg.Connections = readOnly{table: g.conns, t: t}
	g.r.cfg.PassLimit = 2
	g.simulate("10.0.0.1")
	if est := g.r.RunEstimate(context.Background()); est.GetRevocations() != 2 || !est.GetIncomplete() {
		t.Fatalf("limited count = %v", est)
	}
	g.r.cfg.PassLimit = DefaultPassLimit

	// 10.0.0.3 is admitted while the count runs: the count stops before
	// its next batch and runs again against the newer state.
	batches := 0
	g.hook = func(context.Context) {
		batches++
		if batches == 2 {
			g.send(pieceChange("A", 1, 2, []string{"10.0.0.3"}, nil))
		}
	}
	g.r.ScheduleEstimate()
	est := g.r.RunEstimate(context.Background())
	if est.GetRevocations() != 2 || est.GetIncomplete() || batches < 4 {
		t.Fatalf("count after a superseding change = %v after %d batches", est, batches)
	}
}

// TestEstimateNeverDelaysConvergence holds the dry pass in its scan and
// converges meanwhile: policy distribution never waits for the count.
func TestEstimateNeverDelaysConvergence(t *testing.T) {
	g := newPassRig(t, tcpIn(1, "10.0.0.2", 0))
	g.r.cfg.Connections = readOnly{table: g.conns, t: t}
	g.simulate("10.0.0.1")
	block, entered := make(chan struct{}), make(chan struct{})
	g.hook = func(context.Context) {
		close(entered)
		<-block
	}
	done := make(chan *innerwallv1.PromotionEstimate)
	go func() { done <- g.r.RunEstimate(context.Background()) }()
	<-entered
	g.hook = nil
	eff := g.send(pieceChange("A", 1, 2, []string{"10.0.0.5"}, nil))
	if installed(eff)[sid("A")] != 2 {
		t.Fatalf("convergence waited for the count: %v", installed(eff))
	}
	close(block)
	if est := <-done; est == nil || est.GetRevocations() != 1 {
		t.Fatalf("count = %v", est)
	}
	if _, err := os.Stat(PendingPath(g.dir, HostTarget)); err == nil {
		t.Fatal("the count left pending work on disk")
	}
}
