package reconcile

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/innerwall-dev/innerwall/internal/agent/collect/conntrack"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft/nfttest"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

const local = "10.0.0.10"

// table is a connection-tracking table in memory.
type table struct {
	mu      sync.Mutex
	conns   []conntrack.Conn
	lists   int
	marks   []conntrack.Conn
	deletes []conntrack.Conn
	listErr error
}

func (t *table) List(_ context.Context, mark, mask uint32) ([]conntrack.Conn, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lists++
	if t.listErr != nil {
		return nil, t.listErr
	}
	var out []conntrack.Conn
	for _, c := range t.conns {
		if mask == 0 || c.Mark&mask == mark {
			out = append(out, c)
		}
	}
	return out, nil
}

func (t *table) SetMark(_ context.Context, c conntrack.Conn, value, mask uint32) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.conns {
		if t.conns[i].ID == c.ID {
			t.conns[i].Mark = t.conns[i].Mark&^mask | value&mask
			t.marks = append(t.marks, c)
			return nil
		}
	}
	return errors.New("no such connection")
}

func (t *table) Delete(_ context.Context, c conntrack.Conn) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.conns {
		if t.conns[i].ID == c.ID {
			t.conns = slices.Delete(t.conns, i, i+1)
			t.deletes = append(t.deletes, c)
			return nil
		}
	}
	return errors.New("no such connection")
}

func (t *table) Close() error { return nil }

func (t *table) mark(id uint32) uint32 {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, c := range t.conns {
		if c.ID == id {
			return c.Mark
		}
	}
	return 0
}

func (t *table) has(id uint32) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.ContainsFunc(t.conns, func(c conntrack.Conn) bool { return c.ID == id })
}

// tcpIn is a TCP connection the peer src opened to the target's port 80.
func tcpIn(id uint16, src string, mark uint32) conntrack.Conn {
	return conntrack.Conn{ID: uint32(id), Mark: mark, Proto: 6, Protocol: innerwallv1.Protocol_PROTOCOL_TCP,
		Src: netip.MustParseAddr(src), Dst: netip.MustParseAddr(local), SrcPort: 40000 + id, DstPort: 80}
}

// passRig is a rig whose reconciler runs passes over an in-memory table,
// recording pending work in the state directory.
type passRig struct {
	*rig
	conns *table
	batch int
	hook  func(ctx context.Context)
}

func newPassRig(t *testing.T, conns ...conntrack.Conn) *passRig {
	t.Helper()
	g := &passRig{rig: &rig{t: t, dir: t.TempDir(), k: &nfttest.Kernel{}}, conns: &table{conns: conns}}
	g.r = g.reconciler()
	return g
}

func (g *passRig) reconciler() *Reconciler {
	r := g.rig.reconciler()
	r.cfg.Connections = g.conns
	r.cfg.PendingPath = PendingPath(g.dir, HostTarget)
	r.cfg.LocalAddresses = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr(local)} }
	if g.batch > 0 {
		r.cfg.PassBatch = g.batch
	}
	r.cfg.BeforeBatch = func(ctx context.Context) {
		if g.hook != nil {
			g.hook(ctx)
		}
	}
	return r
}

func (g *passRig) pendingOnDisk() bool {
	_, err := os.Stat(PendingPath(g.dir, HostTarget))
	return err == nil
}

// enforce activates revision 1, enforced: rule a admits set A, members,
// to port 80.
func (g *passRig) enforce(members ...string) {
	g.t.Helper()
	eff := g.send(snap(desired(1, enforced, []string{"seg1"}, map[string]uint64{"A": 1}),
		[]*innerwallv1.Segment{segment("seg1", tcpRule("a/tcp", 80, "A"))}, addrSet("A", 1, members...)))
	if eff.GetInbound().GetActivation() != committed {
		g.t.Fatalf("enforce: %v", eff)
	}
}

func counts(rc *innerwallv1.Reconciliation) [8]uint64 {
	return [8]uint64{rc.GetExamined(), rc.GetRetained(), rc.GetSkippedSystem(), rc.GetSkippedAmbiguous(), rc.GetRevoked(),
		rc.GetDeletionsAttempted(), rc.GetDeletionsSucceeded(), rc.GetDeletionsFailed()}
}

// TestClassify covers what the pass does with each kind of tracked
// connection (ADR-0024 decision 11): what it skips and counts, what it
// leaves, what it revokes and what it deletes.
func TestClassify(t *testing.T) {
	in := &nft.Inbound{Mode: enforced,
		Rules: []nft.Rule{
			{ID: "web/tcp", Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []nft.PortRange{{Start: 80, End: 80}, {Start: 8000, End: 8010}}, Mark: 1, Sets: []string{"h"}},
			{ID: "dns/udp", Protocol: innerwallv1.Protocol_PROTOCOL_UDP, Ports: []nft.PortRange{{Start: 53, End: 53}}, Mark: 2, Sets: []string{"p"}},
			{ID: "ping/icmp", Protocol: innerwallv1.Protocol_PROTOCOL_ICMP, Mark: 3, Sets: []string{"p"}},
		},
		Sets: []nft.Set{
			{ID: "h", Type: nft.ElementHosts, Members: []string{"10.0.0.1", "fd00::1"}, Generation: 1},
			{ID: "p", Type: nft.ElementPrefixes, Members: []string{"192.168.0.0/24", "fd00:1::/64"}, Generation: 1},
		},
	}
	j := newJudge(in)
	isLocal := func(a netip.Addr) bool {
		return a == netip.MustParseAddr(local) || a == netip.MustParseAddr("fd00::10")
	}
	conn := func(proto uint8, src, dst string, port uint16, mark uint32) conntrack.Conn {
		c := conntrack.Conn{Proto: proto, Src: netip.MustParseAddr(src), Dst: netip.MustParseAddr(dst), DstPort: port, Mark: mark}
		switch proto {
		case 6:
			c.Protocol = innerwallv1.Protocol_PROTOCOL_TCP
		case 17:
			c.Protocol = innerwallv1.Protocol_PROTOCOL_UDP
		case 1, 58:
			c.Protocol = innerwallv1.Protocol_PROTOCOL_ICMP
		}
		return c
	}
	revokedMark := nft.RevokedMark | 0x2a
	for _, c := range []struct {
		name string
		conn conntrack.Conn
		kind passKind
		want verdict
	}{
		{"admitted host", conn(6, "10.0.0.1", local, 80, nft.RuleMark(1)), passFull, keep},
		{"admitted host, v6", conn(6, "fd00::1", "fd00::10", 8005, 0), passFull, keep},
		{"admitted prefix", conn(17, "192.168.0.9", local, 53, nft.RuleMark(2)), passFull, keep},
		{"admitted icmp", conn(1, "192.168.0.9", local, 0, nft.RuleMark(3)), passFull, keep},
		{"admitted icmpv6", conn(58, "fd00:1::9", "fd00::10", 0, 0), passFull, keep},
		{"removed peer", conn(6, "10.0.0.2", local, 80, nft.RuleMark(1)), passFull, revoke},
		{"removed peer, v6", conn(6, "fd00::2", "fd00::10", 80, nft.RuleMark(1)), passFull, revoke},
		{"port no longer admitted", conn(6, "10.0.0.1", local, 443, nft.RuleMark(1)), passFull, revoke},
		{"protocol no longer admitted", conn(17, "10.0.0.1", local, 80, 0), passFull, revoke},
		{"never marked, not admitted", conn(6, "10.9.9.9", local, 22, 0), passFull, revoke},
		{"a revoked pass revokes nothing", conn(6, "10.0.0.2", local, 80, nft.RuleMark(1)), passRevoked, keep},
		{"revoked, admitted again", conn(6, "10.0.0.1", local, 80, revokedMark), passRevoked, unrevoke},
		{"revoked, still not admitted", conn(6, "10.0.0.2", local, 80, revokedMark), passFull, stayRevoked},
		{"management and system", conn(6, "10.0.0.2", local, 80, nft.SystemIndex<<nft.MarkShift|0x2a), passFull, skipSystem},
		{"loopback", conn(6, "127.0.0.1", "127.0.0.1", 80, 0), passFull, skipAmbiguous},
		{"loopback v6", conn(6, "::1", "::1", 80, 0), passFull, skipAmbiguous},
		{"both ends local", conn(6, local, "fd00::10", 80, 0), passFull, skipAmbiguous},
		{"no local endpoint", conn(6, "10.0.0.2", "10.0.0.3", 80, 0), passFull, skipAmbiguous},
		{"unmodeled protocol", conn(47, "10.0.0.2", local, 0, 0), passFull, skipAmbiguous},
		{"the target originated it", conn(6, local, "10.0.0.2", 443, 0), passFull, keep},
		{"translated, not admitted as named", func() conntrack.Conn {
			c := conn(6, "10.0.0.2", local, 80, nft.RuleMark(1))
			c.Translated = true
			return c
		}(), passFull, skipAmbiguous},
		{"expected by another connection", func() conntrack.Conn {
			c := conn(6, "10.0.0.2", local, 2021, 0)
			c.Related = true
			return c
		}(), passFull, skipAmbiguous},
		{"invalid address", conntrack.Conn{Proto: 6, Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Dst: netip.MustParseAddr(local)}, passFull, skipAmbiguous},
	} {
		if got := classify(c.conn, isLocal, j, c.kind); got != c.want {
			t.Errorf("%s: verdict %d, want %d", c.name, got, c.want)
		}
	}

	// Out of enforced mode every revoked connection is deleted and nothing
	// else is touched.
	sim := in.Clone()
	sim.Mode = simulation
	js := newJudge(sim)
	if got := classify(conn(6, "10.0.0.2", local, 80, revokedMark), isLocal, js, passRevoked); got != unrevoke {
		t.Errorf("revoked under simulation: %d", got)
	}
	if got := classify(conn(6, "10.0.0.2", local, 80, nft.RuleMark(1)), isLocal, js, passFull); got != keep {
		t.Errorf("not admitted under simulation: %d", got)
	}
}

// TestPassFor covers which changes are restrictive: a removed member, a
// removed or narrowed rule, a move to enforced; and what any other change
// to an enforced direction, or one leaving it, needs.
func TestPassFor(t *testing.T) {
	base := &nft.Inbound{Mode: enforced,
		Rules: []nft.Rule{{ID: "a/tcp", Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []nft.PortRange{{Start: 80, End: 90}}, Mark: 1, Sets: []string{"s"}}},
		Sets:  []nft.Set{{ID: "s", Type: nft.ElementHosts, Members: []string{"10.0.0.1", "10.0.0.2"}, Generation: 1}},
	}
	with := func(f func(*nft.Inbound)) *nft.Inbound {
		c := base.Clone()
		f(c)
		return c
	}
	for _, c := range []struct {
		name      string
		old, next *nft.Inbound
		want      passKind
	}{
		{"unknown before", nil, base, passFull},
		{"to enforced", with(func(i *nft.Inbound) { i.Mode = simulation }), base, passFull},
		{"member removed", base, with(func(i *nft.Inbound) { i.Sets[0].Members = []string{"10.0.0.2"} }), passFull},
		{"rule removed", base, with(func(i *nft.Inbound) { i.Rules, i.Sets = nil, nil }), passFull},
		{"ports narrowed", base, with(func(i *nft.Inbound) { i.Rules[0].Ports = []nft.PortRange{{Start: 80, End: 85}} }), passFull},
		{"set replaced", base, with(func(i *nft.Inbound) { i.Rules[0].Sets = []string{"t"}; i.Sets[0].ID = "t" }), passFull},
		{"member added", base, with(func(i *nft.Inbound) { i.Sets[0].Members = append(i.Sets[0].Members, "10.0.0.3") }), passRevoked},
		{"ports widened", base, with(func(i *nft.Inbound) { i.Rules[0].Ports = nil }), passRevoked},
		{"to simulation", base, with(func(i *nft.Inbound) { i.Mode = simulation }), passRevoked},
		{"to visibility", base, &nft.Inbound{Mode: visibility}, passRevoked},
		{"simulation changes", with(func(i *nft.Inbound) { i.Mode = simulation }), &nft.Inbound{Mode: simulation}, passNone},
	} {
		if got := passFor(c.old, c.next); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// TestPassRevokesRemovedPeer removes one peer from an enforced rule's set:
// the pending work is on disk before the kernel sees the change, the pass
// revokes the removed peer's connection with the revoked value, keeping
// the low bits, and leaves the other peer's connection on the same rule
// alone; effective state reports the pass apart from activation, and the
// pending record goes.
func TestPassRevokesRemovedPeer(t *testing.T) {
	g := newPassRig(t,
		tcpIn(1, "10.0.0.1", nft.RuleMark(1)|0x2a),
		tcpIn(2, "10.0.0.2", nft.RuleMark(1)),
		conntrack.Conn{ID: 3, Mark: nft.SystemIndex << nft.MarkShift, Proto: 6, Protocol: innerwallv1.Protocol_PROTOCOL_TCP,
			Src: netip.MustParseAddr("10.0.0.1"), Dst: netip.MustParseAddr(local), DstPort: 22},
	)
	g.enforce("10.0.0.1", "10.0.0.2")
	// The host's first enforcement is a move to enforced: a full pass,
	// which keeps every admitted session.
	if rc := g.r.RunPending(context.Background()); counts(rc) != [8]uint64{3, 2, 1, 0, 0, 0, 0, 0} || g.pendingOnDisk() {
		t.Fatalf("the pass after the first enforcement = %v", rc)
	}

	// The kernel refuses the change once: the work is recorded and the
	// kernel is unchanged.
	g.k.Fail(3)
	eff := g.send(pieceChange("A", 1, 2, nil, []string{"10.0.0.1"}))
	if !g.pendingOnDisk() || installed(eff)[sid("A")] != 1 {
		t.Fatalf("after a refused apply: pending on disk %v, installed %v", g.pendingOnDisk(), installed(eff))
	}
	eff = g.r.Converge(context.Background())
	if installed(eff)[sid("A")] != 2 {
		t.Fatalf("installed after the retry = %v", installed(eff))
	}
	if rc := eff.GetInbound().GetReconciliation(); rc.GetState() != innerwallv1.ReconciliationState_RECONCILIATION_STATE_PENDING || rc.GetRevision() != 1 {
		t.Fatalf("reconciliation before the pass = %v", rc)
	}
	if eff.GetInbound().GetActivation() != committed {
		t.Fatalf("activation is not reported apart from the pass: %v", eff.GetInbound())
	}

	rc := g.r.RunPending(context.Background())
	if rc.GetState() != innerwallv1.ReconciliationState_RECONCILIATION_STATE_COMPLETE || rc.GetRevision() != 1 ||
		counts(rc) != [8]uint64{3, 1, 1, 0, 1, 0, 0, 0} || rc.GetStartedAt() == nil || rc.GetFinishedAt() == nil {
		t.Fatalf("pass = %v", rc)
	}
	if got := g.conns.mark(1); got != nft.RevokedMark|0x2a {
		t.Fatalf("removed peer's mark = %#x, want the revoked value with the low bits kept", got)
	}
	if got := g.conns.mark(2); got != nft.RuleMark(1) {
		t.Fatalf("the other peer's mark = %#x", got)
	}
	if g.conns.mark(3) != nft.SystemIndex<<nft.MarkShift || len(g.conns.deletes) != 0 {
		t.Fatalf("the management and system connection was touched, or something deleted: %v", g.conns.deletes)
	}
	if g.pendingOnDisk() {
		t.Fatal("the pending record outlived the pass")
	}
	if eff := g.r.Effective(context.Background()); eff.GetInbound().GetReconciliation().GetState() != innerwallv1.ReconciliationState_RECONCILIATION_STATE_COMPLETE {
		t.Fatalf("effective reconciliation = %v", eff.GetInbound().GetReconciliation())
	}

	// The peer returns: a revoked pass deletes its revoked entry by id, so
	// the session's next packet is judged afresh.
	g.send(pieceChange("A", 2, 3, []string{"10.0.0.1"}, nil))
	rc = g.r.RunPending(context.Background())
	if counts(rc) != [8]uint64{1, 0, 0, 0, 0, 1, 1, 0} || g.conns.has(1) || !g.conns.has(2) {
		t.Fatalf("after the peer returned: pass %v, deletes %v", rc, g.conns.deletes)
	}

	// The next revoked entry is cleared when the direction leaves
	// enforced mode.
	g.conns.conns = append(g.conns.conns, tcpIn(4, "10.0.0.7", nft.RevokedMark))
	g.send(snap(desired(2, simulation, []string{"seg1"}, map[string]uint64{"A": 3}),
		[]*innerwallv1.Segment{segment("seg1", tcpRule("a/tcp", 80, "A"))}, addrSet("A", 3, "10.0.0.1", "10.0.0.2")))
	rc = g.r.RunPending(context.Background())
	if counts(rc) != [8]uint64{1, 0, 0, 0, 0, 1, 1, 0} || g.conns.has(4) || rc.GetRevision() != 2 {
		t.Fatalf("leaving enforced: pass %v", rc)
	}
}

// TestPendingPassResumesAfterRestart records a pass and stops before it
// runs: the next start loads the pending record and the pass runs against
// what the kernel holds; a start with nothing pending runs none.
func TestPendingPassResumesAfterRestart(t *testing.T) {
	g := newPassRig(t, tcpIn(1, "10.0.0.1", nft.RuleMark(1)), tcpIn(2, "10.0.0.2", nft.RuleMark(1)))
	g.enforce("10.0.0.1", "10.0.0.2")
	g.r.RunPending(context.Background())
	lists := g.conns.lists
	g.send(pieceChange("A", 1, 2, nil, []string{"10.0.0.1"}))
	if !g.pendingOnDisk() || g.conns.lists != lists {
		t.Fatal("the pass was not left pending")
	}

	g.r = g.reconciler()
	if err := g.r.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if eff := g.r.Effective(context.Background()); eff.GetInbound().GetReconciliation().GetState() != innerwallv1.ReconciliationState_RECONCILIATION_STATE_PENDING {
		t.Fatalf("after the restart: %v", eff.GetInbound().GetReconciliation())
	}
	rc := g.r.RunPending(context.Background())
	if rc.GetState() != innerwallv1.ReconciliationState_RECONCILIATION_STATE_COMPLETE || g.conns.mark(1) != nft.RevokedMark || g.conns.mark(2) != nft.RuleMark(1) {
		t.Fatalf("resumed pass = %v; marks %#x %#x", rc, g.conns.mark(1), g.conns.mark(2))
	}
	if g.pendingOnDisk() {
		t.Fatal("the pending record outlived the resumed pass")
	}

	lists = g.conns.lists
	g.r = g.reconciler()
	if err := g.r.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rc := g.r.RunPending(context.Background()); rc != nil || g.conns.lists != lists {
		t.Fatalf("a start with nothing pending ran a pass: %v", rc)
	}
	if eff := g.r.Effective(context.Background()); eff.GetInbound().GetReconciliation() != nil {
		t.Fatalf("a start with nothing pending reports %v", eff.GetInbound().GetReconciliation())
	}

	// A start after a reboot rebuilds the table from the persisted state
	// and runs no pass for it.
	g.k.Drop()
	g.r = g.reconciler()
	if err := g.r.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if g.r.LastApply() != nft.ApplyFull {
		t.Fatalf("restore after a reboot = %s", g.r.LastApply())
	}
	if rc := g.r.RunPending(context.Background()); rc != nil || g.conns.lists != lists || g.pendingOnDisk() {
		t.Fatalf("a start after a reboot ran a pass: %v", rc)
	}

	// A record that does not verify resumes a full pass.
	if err := os.WriteFile(PendingPath(g.dir, HostTarget), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	g.r = g.reconciler()
	if err := g.r.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rc := g.r.RunPending(context.Background()); rc.GetState() != innerwallv1.ReconciliationState_RECONCILIATION_STATE_COMPLETE || rc.GetExamined() != 2 {
		t.Fatalf("pass after a corrupt record = %v", rc)
	}
}

// TestSupersededPassStops restores a permission while a pass runs: the
// worker checks before its next batch, stops without writing anything
// more, and the pass that follows judges against the restored state, so
// the restored peer's connection is never revoked.
func TestSupersededPassStops(t *testing.T) {
	g := newPassRig(t,
		tcpIn(1, "10.0.0.3", nft.RuleMark(1)), // never admitted: revoked in the first batch
		tcpIn(2, "10.0.0.1", nft.RuleMark(1)), // removed, then restored before the second batch
	)
	g.batch = 1
	g.r = g.reconciler()
	g.enforce("10.0.0.1", "10.0.0.2")
	g.r.RunPending(context.Background())
	g.send(pieceChange("A", 1, 2, nil, []string{"10.0.0.1"}))

	batches := 0
	g.hook = func(context.Context) {
		batches++
		if batches == 2 {
			g.send(pieceChange("A", 2, 3, []string{"10.0.0.1"}, nil))
		}
	}
	first, end := g.r.runPass(context.Background(), passFull, g.r.pass.snap, false)
	if end != passSuperseded || first.GetState() != innerwallv1.ReconciliationState_RECONCILIATION_STATE_INCOMPLETE || first.GetExamined() != 1 {
		t.Fatalf("superseded pass = %v, end %d", first, end)
	}
	if g.conns.mark(2) != nft.RuleMark(1) {
		t.Fatalf("the restored peer was revoked: %#x", g.conns.mark(2))
	}
	g.hook = nil
	rc := g.r.RunPending(context.Background())
	if rc.GetState() != innerwallv1.ReconciliationState_RECONCILIATION_STATE_COMPLETE || g.conns.mark(2) != nft.RuleMark(1) || g.conns.mark(1) != nft.RevokedMark {
		t.Fatalf("pass after the restore = %v; marks %#x %#x", rc, g.conns.mark(1), g.conns.mark(2))
	}
	if g.pendingOnDisk() {
		t.Fatal("pending work outlived the pass that followed")
	}
}

// TestPassReportsFailureAndLimit covers the two ways a pass ends short: a
// table that cannot be read keeps the work pending, and a scan cut short
// at its limit is reported incomplete and is not run again.
func TestPassReportsFailureAndLimit(t *testing.T) {
	g := newPassRig(t, tcpIn(1, "10.0.0.3", 0), tcpIn(2, "10.0.0.4", 0), tcpIn(3, "10.0.0.5", 0))
	g.enforce("10.0.0.1")
	g.r.RunPending(context.Background())
	g.send(pieceChange("A", 1, 2, nil, []string{"10.0.0.1"}))
	g.conns.listErr = errors.New("netlink is unhappy")
	rc := g.r.RunPending(context.Background())
	if rc.GetState() != innerwallv1.ReconciliationState_RECONCILIATION_STATE_INCOMPLETE || rc.GetReason() == "" || !g.pendingOnDisk() {
		t.Fatalf("failed pass = %v, pending %v", rc, g.pendingOnDisk())
	}
	g.conns.listErr = nil
	g.r.cfg.PassLimit = 2
	rc = g.r.RunPending(context.Background())
	if rc.GetState() != innerwallv1.ReconciliationState_RECONCILIATION_STATE_INCOMPLETE || rc.GetExamined() != 2 || g.pendingOnDisk() {
		t.Fatalf("limited pass = %v, pending %v", rc, g.pendingOnDisk())
	}
}

// TestPoolBoundsWorkers runs two targets' passes through a pool of one:
// the second waits until the first releases its slot.
func TestPoolBoundsWorkers(t *testing.T) {
	pool := NewPool(1)
	var mu sync.Mutex
	active, peak := 0, 0
	block := make(chan struct{})
	var rigs []*passRig
	for range 2 {
		g := newPassRig(t, tcpIn(1, "10.0.0.3", 0))
		g.r.cfg.Connections = g.conns
		g.r.pool = pool
		g.hook = func(context.Context) {
			mu.Lock()
			active++
			peak = max(peak, active)
			mu.Unlock()
			<-block
			mu.Lock()
			active--
			mu.Unlock()
		}
		g.enforce("10.0.0.1")
		g.send(pieceChange("A", 1, 2, nil, []string{"10.0.0.1"}))
		rigs = append(rigs, g)
	}
	var wg sync.WaitGroup
	for _, g := range rigs {
		wg.Add(1)
		go func() { defer wg.Done(); g.r.RunPending(context.Background()) }()
	}
	time.Sleep(100 * time.Millisecond)
	close(block)
	wg.Wait()
	if peak != 1 {
		t.Fatalf("passes running at once = %d, want 1", peak)
	}
	for _, g := range rigs {
		if g.conns.mark(1) != nft.RevokedMark {
			t.Fatal("a pass did not run")
		}
	}
}

// TestReinstallAfterKillSwitchRunsAPass removes the owned table under a
// running reconciler, as the local kill switch does: nothing was enforced
// while it was gone, so the convergence that reinstalls it is followed by
// a full pass.
func TestReinstallAfterKillSwitchRunsAPass(t *testing.T) {
	g := newPassRig(t, tcpIn(1, "10.0.0.1", 0), tcpIn(2, "10.0.0.9", 0))
	g.enforce("10.0.0.1")
	g.r.RunPending(context.Background())
	g.conns.conns[1].Mark = 0 // opened while the table was gone
	g.k.Drop()
	g.r.Converge(context.Background())
	if g.r.LastApply() != nft.ApplyFull || !g.pendingOnDisk() {
		t.Fatalf("reinstall = %s, pending %v", g.r.LastApply(), g.pendingOnDisk())
	}
	if rc := g.r.RunPending(context.Background()); rc.GetRevoked() != 1 || g.conns.mark(2) != nft.RevokedMark || g.conns.mark(1) != 0 {
		t.Fatalf("the pass after the reinstall = %v", rc)
	}
}
