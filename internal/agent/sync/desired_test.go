package sync_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/innerwall-dev/innerwall/internal/agent/enforce"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft/nfttest"
	"github.com/innerwall-dev/innerwall/internal/agent/reconcile"
	agentsync "github.com/innerwall-dev/innerwall/internal/agent/sync"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// The daemon's desired-state path, over the model of the owned table:
// which path a stream carries is decided by what the control plane sends
// first on it, every piece of desired state is answered with effective
// state read back from the kernel, and one gate lets exactly one path
// write the kernel, handed over only when a full snapshot of the other
// path is accepted.

var quietLog = slog.New(slog.NewTextHandler(io.Discard, nil))

// setA is the id of the one set these tests use, 64 hexadecimal
// characters as the control plane's ids are.
var setA = func() string {
	sum := sha256.Sum256([]byte("set A"))
	return hex.EncodeToString(sum[:])
}()

// desiredSnapshot is a snapshot of revision rev: rule a/tcp admits set A,
// at generation 3, to port 22.
func desiredSnapshot(rev uint64, features ...string) *innerwallv1.SyncResponse {
	const gen = 3
	return desiredMsg(&innerwallv1.DesiredUpdate{Target: reconcile.HostTarget, Piece: &innerwallv1.DesiredUpdate_Snapshot{Snapshot: &innerwallv1.DesiredSnapshot{
		Desired: &innerwallv1.TargetDesiredState{Target: reconcile.HostTarget, RequiredFeatures: features, Inbound: &innerwallv1.DirectionDesired{
			Direction: innerwallv1.Direction_DIRECTION_INBOUND, Revision: rev, SegmentIds: []string{"seg"},
			Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED, Barrier: map[string]uint64{setA: gen},
		}},
		Segments: []*innerwallv1.Segment{{Id: "seg", Rules: []*innerwallv1.SegmentRule{{
			RuleId: "a/tcp", Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []*innerwallv1.PortRange{{Start: 22, End: 22}}, SetIds: []string{setA},
		}}}},
		Sets: []*innerwallv1.PeerSet{{SetId: setA, ElementType: innerwallv1.SetElementType_SET_ELEMENT_TYPE_ADDRESS, Reach: innerwallv1.Reach_REACH_EXACT, Generation: gen, Members: []string{"10.0.0.1"}}},
	}}})
}

func desiredChange(from, to uint64, added ...string) *innerwallv1.SyncResponse {
	return desiredMsg(&innerwallv1.DesiredUpdate{Target: reconcile.HostTarget, Piece: &innerwallv1.DesiredUpdate_SetChange{SetChange: &innerwallv1.PeerSetChange{
		SetId: setA, FromGeneration: from, ToGeneration: to, Added: added,
	}}})
}

func desiredMsg(u *innerwallv1.DesiredUpdate) *innerwallv1.SyncResponse {
	return &innerwallv1.SyncResponse{Msg: &innerwallv1.SyncResponse_DesiredUpdate{DesiredUpdate: u}}
}

// expectEffective returns the next effective state the agent sends,
// skipping heartbeats and inventory; it fails on a policy acknowledgement,
// which a stream carrying desired state never sees.
func (c *conn) expectEffective(t *testing.T) *innerwallv1.EffectiveState {
	t.Helper()
	for {
		m := c.expect(t)
		if m.GetPolicyAck() != nil {
			t.Fatalf("policy acknowledgement %v on a stream carrying desired state", m.GetPolicyAck())
		}
		if e := m.GetEffectiveState(); e != nil {
			return e
		}
	}
}

// expectEnded waits for the daemon to end the stream, and fails if the
// agent says anything on it first other than heartbeats and inventory.
func (c *conn) expectEnded(t *testing.T) {
	t.Helper()
	for {
		select {
		case m := <-c.in:
			if m.GetPolicyAck() != nil || m.GetEffectiveState() != nil {
				t.Fatalf("agent answered %v on a stream it should have ended", m)
			}
		case <-c.closed:
			return
		case <-time.After(10 * time.Second):
			t.Fatal("the daemon kept the stream open")
		}
	}
}

// bothPaths is an agent with both paths over one modeled kernel, each
// writing through its own gated runner, as the agent binary builds them.
type bothPaths struct {
	dir   string
	k     *nfttest.Kernel
	gate  *enforce.Gate
	store *nft.Store
	rec   *reconcile.Reconciler
	host  *reconcile.Host
}

func newBothPaths(t *testing.T) *bothPaths {
	t.Helper()
	b := &bothPaths{dir: t.TempDir(), k: &nfttest.Kernel{}, gate: &enforce.Gate{}}
	b.store = nft.New(nft.Config{Runner: nft.GatedRunner{Runner: b.k, Gate: b.gate, Writer: enforce.WriterPolicy}, StateDir: b.dir, Log: quietLog})
	b.rec = reconcile.New(reconcile.Config{
		Target: reconcile.HostTarget, Runner: nft.GatedRunner{Runner: b.k, Gate: b.gate, Writer: enforce.WriterDesired},
		File: reconcile.File{Path: reconcile.FilePath(b.dir, reconcile.HostTarget)}, MarksPath: nft.MarksPath(b.dir),
		Sleep: func(context.Context, time.Duration) {}, Log: quietLog,
	})
	b.host = reconcile.NewHost(b.rec)
	return b
}

func (b *bothPaths) config(dial agentsync.Dialer) agentsync.Config {
	return agentsync.Config{
		Dial: dial, Store: b.store, Desired: b.host, Gate: b.gate, Log: quietLog,
		ReleasePolicy: enforce.PolicyFile{Path: enforce.PolicyPath(b.dir)}.Remove,
		TakePolicy:    b.store.Load,
	}
}

func connect(t *testing.T, srv *fakeServer) *conn {
	t.Helper()
	c := <-srv.conns
	if c.expect(t).GetHello() == nil {
		t.Fatal("expected Hello")
	}
	c.send(t, helloAck(0, 0))
	return c
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// TestDesiredStreamIsAnsweredWithEffectiveState: a stream whose first
// snapshot is desired state is the desired-state path's. Every piece is
// answered with effective state read back from the kernel, a set change
// included, and a set change whose base is not held is reported refused.
func TestDesiredStreamIsAnsweredWithEffectiveState(t *testing.T) {
	srv, dial := startServer(t)
	b := newBothPaths(t)
	runDaemon(t, b.config(dial))
	c := connect(t, srv)

	c.send(t, desiredSnapshot(1))
	e := c.expectEffective(t)
	if e.GetTarget() != reconcile.HostTarget || e.GetInbound().GetActivation() != innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED ||
		e.GetInbound().GetRevision() != 1 || len(e.GetInstalledSets()) != 1 || e.GetInstalledSets()[0].GetGeneration() != 3 {
		t.Fatalf("effective state = %v", e)
	}
	if b.gate.Holder() != enforce.WriterDesired {
		t.Fatalf("gate held by %v", b.gate.Holder())
	}
	if tb := b.k.Snapshot(); tb.Dirs[uint32(innerwallv1.Direction_DIRECTION_INBOUND)].Revision != 1 {
		t.Fatalf("kernel direction map = %v", tb.Dirs)
	}

	c.send(t, desiredChange(3, 4, "10.0.0.2"))
	e = c.expectEffective(t)
	if e.GetInstalledSets()[0].GetGeneration() != 4 || len(e.GetRefusedSetChanges()) != 0 {
		t.Fatalf("after the change: %v", e)
	}
	c.send(t, desiredChange(9, 10, "10.0.0.3"))
	e = c.expectEffective(t)
	if rs := e.GetRefusedSetChanges(); len(rs) != 1 || rs[0].GetHeldGeneration() != 4 || e.GetInstalledSets()[0].GetGeneration() != 4 {
		t.Fatalf("refused change: %v", e)
	}
}

// TestStreamPathIsDecidedByWhatComesFirst: on a stream that carries
// desired state, a policy update ends the stream and nothing of it is
// applied; on a stream that carries policy updates, desired state ends
// it; and a piece of desired state before the stream's snapshot ends it.
// Each next stream starts afresh.
func TestStreamPathIsDecidedByWhatComesFirst(t *testing.T) {
	srv, dial := startServer(t)
	b := newBothPaths(t)
	runDaemon(t, b.config(dial))

	c := connect(t, srv)
	c.send(t, desiredSnapshot(1))
	c.expectEffective(t)
	applies := len(b.k.Applied())
	c.send(t, snapshot(policy(5, rule("x/tcp", "10.0.0.9/32"))))
	c.expectEnded(t)
	if len(b.k.Applied()) != applies || b.store.Current() != nil || b.gate.Holder() != enforce.WriterDesired {
		t.Fatal("a policy update on a desired-state stream changed something")
	}

	c = connect(t, srv)
	c.send(t, desiredChange(3, 4, "10.0.0.2"))
	c.expectEnded(t)
	if len(b.k.Applied()) != applies {
		t.Fatal("a piece before the stream's snapshot was applied")
	}

	c = connect(t, srv)
	c.send(t, snapshot(policy(5, rule("x/tcp", "10.0.0.9/32"))))
	c.expectAck(t, 5, innerwallv1.AckStatus_ACK_STATUS_APPLIED)
	applies = len(b.k.Applied())
	c.send(t, desiredSnapshot(2))
	c.expectEnded(t)
	if len(b.k.Applied()) != applies || b.gate.Holder() != enforce.WriterPolicy {
		t.Fatal("desired state on a policy stream changed something")
	}
}

// TestKernelWriterChangesHandsOnlyAtAFullSnapshot: the gate moves to a
// path only when a full snapshot of that path is accepted, and the path
// that does not hold it cannot write the kernel at all. The persisted
// state of the path that lost the kernel is removed once the other path
// holds its snapshot, so a start restores the path that holds the
// kernel. A desired-state snapshot refused for a required feature hands
// nothing over.
func TestKernelWriterChangesHandsOnlyAtAFullSnapshot(t *testing.T) {
	srv, dial := startServer(t)
	b := newBothPaths(t)
	runDaemon(t, b.config(dial))
	desiredFile := reconcile.FilePath(b.dir, reconcile.HostTarget)
	policyFile := enforce.PolicyPath(b.dir)

	// Stream 1 carries policy updates: the policy path takes the kernel.
	c := connect(t, srv)
	c.send(t, snapshot(policy(1, rule("a/tcp", "10.0.0.1/32"))))
	c.expectAck(t, 1, innerwallv1.AckStatus_ACK_STATUS_APPLIED)
	if b.gate.Holder() != enforce.WriterPolicy || !exists(policyFile) {
		t.Fatalf("after a policy snapshot: gate %v, policy file %v", b.gate.Holder(), exists(policyFile))
	}
	// The desired-state path cannot write while the policy path holds it.
	if err := (nft.GatedRunner{Runner: b.k, Gate: b.gate, Writer: enforce.WriterDesired}).Apply(context.Background(), "x"); !errors.Is(err, enforce.ErrNotKernelWriter) {
		t.Fatalf("desired-state write while the policy path holds the kernel = %v", err)
	}

	// Stream 2 carries desired state; its snapshot names a feature this
	// agent does not know: refused, nothing handed over.
	c.close()
	c = connect(t, srv)
	applies := len(b.k.Applied())
	c.send(t, desiredSnapshot(1, "future"))
	e := c.expectEffective(t)
	if !slices.Equal(e.GetRefused().GetUnknownFeatures(), []string{"future"}) || b.gate.Holder() != enforce.WriterPolicy ||
		len(b.k.Applied()) != applies || exists(desiredFile) || !exists(policyFile) {
		t.Fatalf("incompatible snapshot: %v, gate %v", e, b.gate.Holder())
	}

	// Its next snapshot is accepted: the desired-state path takes the
	// kernel and the persisted policy is removed.
	c.send(t, desiredSnapshot(1))
	if e = c.expectEffective(t); e.GetInbound().GetActivation() != innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED {
		t.Fatalf("effective state = %v", e)
	}
	if b.gate.Holder() != enforce.WriterDesired || exists(policyFile) || !exists(desiredFile) {
		t.Fatalf("after a desired snapshot: gate %v, policy file %v, desired file %v", b.gate.Holder(), exists(policyFile), exists(desiredFile))
	}
	if err := b.store.Apply(context.Background(), policy(9, rule("z/tcp", "10.0.0.9/32"))); !errors.Is(err, enforce.ErrNotKernelWriter) {
		t.Fatalf("policy write while the desired-state path holds the kernel = %v", err)
	}

	// Stream 3 carries policy updates again: the policy path takes the
	// kernel back, and the persisted desired state is removed once the
	// snapshot is installed.
	c.close()
	c = connect(t, srv)
	c.send(t, snapshot(policy(2, rule("b/tcp", "10.0.0.2/32"))))
	c.expectAck(t, 2, innerwallv1.AckStatus_ACK_STATUS_APPLIED)
	if b.gate.Holder() != enforce.WriterPolicy || exists(desiredFile) || !exists(policyFile) {
		t.Fatalf("after the policy snapshot: gate %v, desired file %v, policy file %v", b.gate.Holder(), exists(desiredFile), exists(policyFile))
	}
	if eff := b.rec.Converge(context.Background()); eff.GetInbound().GetDesiredRevision() != 0 {
		t.Fatalf("the desired-state path still holds desired state: %v", eff)
	}
}
