package sync_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/nolateral/nolateral/internal/agent/credential"
	"github.com/nolateral/nolateral/internal/agent/enforce/nft"
	"github.com/nolateral/nolateral/internal/agent/reconcile"
	agentsync "github.com/nolateral/nolateral/internal/agent/sync"
	"github.com/nolateral/nolateral/internal/contract"
	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

// fakeServer is a scriptable control plane: each Sync stream is handed to
// the test as a conn, and the test drives it message by message.
type fakeServer struct {
	nolateralv1.UnimplementedAgentServiceServer
	conns chan *conn
}

type conn struct {
	stream nolateralv1.AgentService_SyncServer
	in     chan *nolateralv1.SyncRequest
	closed chan struct{}
	once   sync.Once
}

func (f *fakeServer) Sync(stream nolateralv1.AgentService_SyncServer) error {
	c := &conn{stream: stream, in: make(chan *nolateralv1.SyncRequest, 64), closed: make(chan struct{})}
	go func() {
		for {
			m, err := stream.Recv()
			if err != nil {
				c.close()
				return
			}
			c.in <- m
		}
	}()
	f.conns <- c
	select {
	case <-c.closed:
	case <-stream.Context().Done():
	}
	return nil
}

func (c *conn) close() { c.once.Do(func() { close(c.closed) }) }

func (c *conn) send(t *testing.T, msg *nolateralv1.SyncResponse) {
	t.Helper()
	if err := c.stream.Send(msg); err != nil {
		t.Fatalf("send: %v", err)
	}
}

func (c *conn) expect(t *testing.T) *nolateralv1.SyncRequest {
	t.Helper()
	select {
	case m := <-c.in:
		return m
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for an agent message")
		return nil
	}
}

// helloAck is a HelloAck from a control plane of this release.
func helloAck(hb, inv uint32) *nolateralv1.SyncResponse {
	return helloAckAt(contract.Version, hb, inv)
}

// helloAckAt is a HelloAck announcing contract version v; zero is the
// HelloAck of a control plane that announces none.
func helloAckAt(v, hb, inv uint32) *nolateralv1.SyncResponse {
	return &nolateralv1.SyncResponse{Msg: &nolateralv1.SyncResponse_HelloAck{HelloAck: &nolateralv1.HelloAck{
		Config: &nolateralv1.SyncConfig{HeartbeatIntervalSeconds: hb, InventoryReportIntervalSeconds: inv}, ContractVersion: v,
	}}}
}

// startServer runs the fake control plane on a loopback listener without
// TLS; the daemon's dialer is substituted to match. Credentials are the
// gateway's concern and are tested there.
func startServer(t *testing.T) (*fakeServer, agentsync.Dialer) {
	t.Helper()
	srv := &fakeServer{conns: make(chan *conn, 8)}
	g := grpc.NewServer()
	nolateralv1.RegisterAgentServiceServer(g, srv)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = g.Serve(lis) }()
	t.Cleanup(g.Stop)
	addr := lis.Addr().String()
	dial := func(context.Context, string, *credential.Holder) (nolateralv1.AgentServiceClient, io.Closer, error) {
		cc, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			return nil, nil, err
		}
		return nolateralv1.NewAgentServiceClient(cc), cc, nil
	}
	return srv, dial
}

// startDaemon runs a daemon over a fresh agent's desired-state path.
func startDaemon(t *testing.T, cfg agentsync.Config) <-chan error {
	t.Helper()
	cfg.Desired = newAgent(t).host
	return runDaemon(t, cfg)
}

// runDaemon runs a daemon over the desired-state path cfg names.
func runDaemon(t *testing.T, cfg agentsync.Config) <-chan error {
	t.Helper()
	cfg.AgentVersion = "test"
	if cfg.Log == nil {
		cfg.Log = quietLog
	}
	if cfg.BackoffBase == 0 {
		cfg.BackoffBase = time.Millisecond
		cfg.BackoffCap = 20 * time.Millisecond
	}
	d := agentsync.New(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	t.Cleanup(cancel)
	return done
}

func TestReconnectIsFreshHelloWithBackoff(t *testing.T) {
	srv, realDial := startServer(t)
	var attempts atomic.Int32
	failures := int32(3)
	dial := func(ctx context.Context, server string, h *credential.Holder) (nolateralv1.AgentServiceClient, io.Closer, error) {
		if attempts.Add(1) <= failures {
			return nil, nil, errors.New("connection refused")
		}
		return realDial(ctx, server, h)
	}
	_ = startDaemon(t, agentsync.Config{Dial: dial, Facts: func() *nolateralv1.HostFacts { return &nolateralv1.HostFacts{Hostname: "h"} }})
	c := <-srv.conns
	if got := attempts.Load(); got != failures+1 {
		t.Fatalf("dial attempts = %d, want %d", got, failures+1)
	}
	hello := c.expect(t).GetHello()
	if hello == nil || hello.GetFacts().GetHostname() != "h" || hello.GetAgent().GetVersion() != "test" || hello.GetContractVersion() != contract.Version {
		t.Fatalf("hello = %v", hello)
	}
	c.send(t, helloAck(0, 0))
	c.send(t, desiredSnapshot(4))
	if e := c.expectEffective(t); e.GetInbound().GetRevision() != 4 {
		t.Fatalf("effective state = %v", e)
	}

	// The control plane drops the stream; the daemon comes back with a
	// fresh Hello and takes a snapshot again (the contract: reconnects
	// never resume within the earlier stream). A set change from the
	// generation the earlier stream sent is not applied before the new
	// stream's snapshot: the piece ends the stream.
	c.close()
	c2 := <-srv.conns
	if c2.expect(t).GetHello() == nil {
		t.Fatal("expected Hello on the second stream")
	}
	c2.send(t, helloAck(0, 0))
	c2.send(t, desiredSnapshot(5))
	if e := c2.expectEffective(t); e.GetInbound().GetRevision() != 5 || e.GetInbound().GetActivation() != nolateralv1.ActivationState_ACTIVATION_STATE_COMMITTED {
		t.Fatalf("effective state on the second stream = %v", e)
	}
}

func TestBackoffIsBoundedWithFullJitter(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4)) //nolint:gosec // test
	base, limit := time.Second, time.Minute
	for attempt := 1; attempt <= 12; attempt++ {
		ceiling := min(base<<uint(attempt), limit) //nolint:gosec // small
		sawSpread := false
		var first time.Duration
		for i := range 200 {
			w := agentsync.Backoff(attempt, base, limit, rng)
			if w < 0 || w >= ceiling {
				t.Fatalf("attempt %d: wait %v outside [0, %v)", attempt, w, ceiling)
			}
			if i == 0 {
				first = w
			} else if w != first {
				sawSpread = true
			}
		}
		if !sawSpread {
			t.Fatalf("attempt %d: no jitter", attempt)
		}
	}
}

func TestHeartbeatAndInventoryFollowConfig(t *testing.T) {
	srv, dial := startServer(t)
	facts := &nolateralv1.HostFacts{Hostname: "h", Interfaces: []*nolateralv1.NetworkInterface{{Name: "eth0", Addresses: []string{"10.0.0.7/24"}}}}
	// The desired-state path schedules its promotion estimate at the
	// inventory interval (ADR-0024 decision 12).
	var intervals atomic.Int32
	startDaemon(t, agentsync.Config{
		Dial:                dial,
		OnInventoryInterval: func() { intervals.Add(1) },
		Facts:               func() *nolateralv1.HostFacts { return facts },
		ListeningServices: func() []*nolateralv1.ListeningService {
			return []*nolateralv1.ListeningService{{Protocol: nolateralv1.Protocol_PROTOCOL_TCP, Port: 22}}
		},
		Uptime:         func() time.Duration { return 42 * time.Second },
		SourceOverruns: func() uint64 { return 3 },
		OwnedTable: func(context.Context) nolateralv1.OwnedTableState {
			return nolateralv1.OwnedTableState_OWNED_TABLE_STATE_ABSENT
		},
	})
	c := <-srv.conns
	c.expect(t)
	c.send(t, helloAck(1, 1))
	c.send(t, desiredSnapshot(1))
	c.expectEffective(t)
	var sawHeartbeat, sawInventory bool
	deadline := time.After(10 * time.Second)
	for !sawHeartbeat || !sawInventory {
		select {
		case m := <-c.in:
			if hb := m.GetHeartbeat(); hb != nil {
				if hb.GetUptimeSeconds() != 42 || hb.GetDroppedFlowRecords() != 0 || hb.GetSourceOverruns() != 3 || hb.GetOwnedTable() != nolateralv1.OwnedTableState_OWNED_TABLE_STATE_ABSENT {
					t.Fatalf("heartbeat = %v", hb)
				}
				sawHeartbeat = true
			}
			if inv := m.GetInventory(); inv != nil {
				if inv.GetFacts().GetHostname() != "h" || len(inv.GetListeningServices()) != 1 || inv.GetListeningServices()[0].GetPort() != 22 {
					t.Fatalf("inventory = %v", inv)
				}
				sawInventory = true
			}
		case <-deadline:
			t.Fatalf("heartbeat=%v inventory=%v after deadline", sawHeartbeat, sawInventory)
		}
	}
	for intervals.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("the inventory interval did not schedule the promotion estimate")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// TestRenewalCheckedWhenConnected: the daemon asks the renewer to check
// its schedule when the stream is established and on each heartbeat tick,
// the moments it has demonstrably reached the control plane.
func TestRenewalCheckedWhenConnected(t *testing.T) {
	srv, dial := startServer(t)
	checks := make(chan struct{}, 64)
	startDaemon(t, agentsync.Config{
		Dial: dial,
		CheckRenewal: func() {
			select {
			case checks <- struct{}{}:
			default:
			}
		},
	})
	waitCheck := func(what string) {
		t.Helper()
		select {
		case <-checks:
		case <-time.After(10 * time.Second):
			t.Fatalf("no renewal check %s", what)
		}
	}
	c := <-srv.conns
	c.expect(t) // Hello
	select {
	case <-checks:
		t.Fatal("renewal checked before the stream was established")
	default:
	}
	c.send(t, helloAck(1, 0))
	waitCheck("at stream establishment")
	for c.expect(t).GetHeartbeat() == nil {
		// Inventory may come first; the heartbeat is what counts.
	}
	waitCheck("on the heartbeat tick")
}

func TestReenrollDirectiveStopsTheDaemon(t *testing.T) {
	srv, dial := startServer(t)
	done := startDaemon(t, agentsync.Config{Dial: dial})
	c := <-srv.conns
	c.expect(t)
	c.send(t, helloAck(0, 0))
	c.send(t, &nolateralv1.SyncResponse{Msg: &nolateralv1.SyncResponse_Directive{Directive: &nolateralv1.Directive{Directive: &nolateralv1.Directive_Reenroll{Reenroll: &nolateralv1.Reenroll{}}}}})
	select {
	case err := <-done:
		if !errors.Is(err, agentsync.ErrReenrollRequired) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("daemon kept running after a re-enroll directive")
	}
}

func TestDirectedReconnectRedialsImmediatelyWithoutBackoff(t *testing.T) {
	srv, dial := startServer(t)
	type reconnectEvent struct {
		attempt int
		wait    time.Duration
	}
	reconnects := make(chan reconnectEvent, 8)
	cfg := agentsync.Config{
		Dial:        dial,
		BackoffBase: 10 * time.Second,
		BackoffCap:  time.Minute,
		OnReconnect: func(attempt int, wait time.Duration) {
			reconnects <- reconnectEvent{attempt: attempt, wait: wait}
		},
	}
	_ = startDaemon(t, cfg)

	c1 := <-srv.conns
	c1.expect(t)
	c1.send(t, helloAck(0, 0))

	// Control plane directs a reconnect.
	c1.send(t, &nolateralv1.SyncResponse{
		Msg: &nolateralv1.SyncResponse_Directive{
			Directive: &nolateralv1.Directive{
				Directive: &nolateralv1.Directive_Reconnect{
					Reconnect: &nolateralv1.Reconnect{},
				},
			},
		},
	})

	// Must redial immediately despite a 10-second BackoffBase.
	select {
	case c2 := <-srv.conns:
		hello := c2.expect(t).GetHello()
		if hello == nil {
			t.Fatal("expected Hello on reconnected stream")
		}
		c2.send(t, helloAck(0, 0))
	case <-time.After(500 * time.Millisecond):
		t.Fatal("directed reconnect did not redial immediately; waited on backoff")
	}

	select {
	case ev := <-reconnects:
		if ev.attempt != 0 || ev.wait != 0 {
			t.Fatalf("expected directed reconnect event (attempt=0, wait=0), got %+v", ev)
		}
	default:
		t.Fatal("expected OnReconnect event for directed reconnect")
	}
}

func TestStreamEstablishmentResetsReconnectAttemptCounter(t *testing.T) {
	srv, realDial := startServer(t)
	var dialAttempts atomic.Int32
	failures := int32(3)

	type reconnectEvent struct {
		attempt int
		wait    time.Duration
	}
	reconnects := make(chan reconnectEvent, 8)

	dial := func(ctx context.Context, server string, h *credential.Holder) (nolateralv1.AgentServiceClient, io.Closer, error) {
		if dialAttempts.Add(1) <= failures {
			return nil, nil, errors.New("connection refused")
		}
		return realDial(ctx, server, h)
	}

	cfg := agentsync.Config{
		Dial:        dial,
		BackoffBase: time.Millisecond,
		BackoffCap:  20 * time.Millisecond,
		OnReconnect: func(attempt int, wait time.Duration) {
			reconnects <- reconnectEvent{attempt: attempt, wait: wait}
		},
	}
	_ = startDaemon(t, cfg)

	// Consume the 3 initial failure backoff events.
	for i := 1; i <= 3; i++ {
		select {
		case ev := <-reconnects:
			if ev.attempt != i {
				t.Fatalf("initial failure event = %d, want %d", ev.attempt, i)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for failure event %d", i)
		}
	}

	c1 := <-srv.conns
	c1.expect(t)
	// HelloAck establishes the sync stream, which must reset attempt to 0.
	c1.send(t, helloAck(0, 0))

	// Close stream to simulate an authentic connection drop.
	c1.close()

	// Next reconnect attempt must be 1, because attempt was reset upon stream establishment.
	select {
	case ev := <-reconnects:
		if ev.attempt != 1 {
			t.Fatalf("attempt after stream established and dropped = %d, want 1", ev.attempt)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for drop reconnect event")
	}

	c2 := <-srv.conns
	c2.expect(t)
	c2.send(t, helloAck(0, 0))
}

func TestAuthenticConnectionDropUsesBackoffWithJitter(t *testing.T) {
	srv, dial := startServer(t)
	type reconnectEvent struct {
		attempt int
		wait    time.Duration
	}
	reconnects := make(chan reconnectEvent, 8)

	base := 20 * time.Millisecond
	capLimit := 200 * time.Millisecond
	cfg := agentsync.Config{
		Dial:        dial,
		BackoffBase: base,
		BackoffCap:  capLimit,
		OnReconnect: func(attempt int, wait time.Duration) {
			reconnects <- reconnectEvent{attempt: attempt, wait: wait}
		},
	}
	_ = startDaemon(t, cfg)

	c1 := <-srv.conns
	c1.expect(t)
	c1.send(t, helloAck(0, 0))

	// Authentic connection drop.
	c1.close()

	select {
	case ev := <-reconnects:
		if ev.attempt != 1 {
			t.Fatalf("reconnect attempt = %d, want 1", ev.attempt)
		}
		// Attempt 1 ceiling is min(cap, base << 1) = 40ms.
		ceiling := base << 1
		if ev.wait < 0 || ev.wait >= ceiling {
			t.Fatalf("wait %v outside [0, %v)", ev.wait, ceiling)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for drop reconnect event")
	}

	c2 := <-srv.conns
	c2.expect(t)
	c2.send(t, helloAck(0, 0))
}

// durable is what the agent holds on disk: the persisted desired state
// and the mark allocation, byte for byte.
type durable struct{ desired, marks []byte }

func (d durable) equal(o durable) bool {
	return bytes.Equal(d.desired, o.desired) && bytes.Equal(d.marks, o.marks)
}

// stateFiles reads the durable files the agent writes.
func stateFiles(t *testing.T, dir string) durable {
	t.Helper()
	desired, err := os.ReadFile(reconcile.FilePath(dir, reconcile.HostTarget))
	if err != nil {
		t.Fatal(err)
	}
	marks, err := os.ReadFile(nft.MarksPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	return durable{desired: desired, marks: marks}
}

// installed runs a daemon over a fresh agent, connects it, and has it
// activate revision 1 on a stream of this release, so the persisted
// desired state, the mark allocation and the kernel all hold it.
func installed(t *testing.T, cfg agentsync.Config, features ...string) (srv *fakeServer, c *conn, a *agent) {
	t.Helper()
	srv, dial := startServer(t)
	a = newAgent(t, features...)
	cfg.Dial, cfg.Desired = dial, a.host
	runDaemon(t, cfg)
	c = <-srv.conns
	if hello := c.expect(t).GetHello(); hello.GetContractVersion() != contract.Version {
		t.Fatalf("hello contract version = %d, want %d", hello.GetContractVersion(), contract.Version)
	}
	c.send(t, helloAck(0, 0))
	c.send(t, desiredSnapshot(1))
	if e := c.expectEffective(t); e.GetInbound().GetActivation() != nolateralv1.ActivationState_ACTIVATION_STATE_COMMITTED {
		t.Fatalf("effective state = %v", e)
	}
	return srv, c, a
}

// TestHelloAckContractVersionMismatchAppliesNothing: a HelloAck that
// announces no contract version, or another one, ends the stream before
// anything on it is applied. The snapshot the control plane pipelined
// behind it is neither persisted, installed nor answered, the persisted
// desired state, the mark allocation and the kernel keep what they held,
// and the daemon redials with backoff that the refusal does not reset
// (ADR-0024 decision 14, ADR-0011).
func TestHelloAckContractVersionMismatchAppliesNothing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version uint32
	}{{"missing", contract.Unannounced}, {"different", contract.Version + 1}} {
		t.Run(tc.name, func(t *testing.T) {
			reconnects := make(chan int, 16)
			srv, c, a := installed(t, agentsync.Config{
				BackoffBase: time.Millisecond, BackoffCap: 20 * time.Millisecond,
				OnReconnect: func(attempt int, _ time.Duration) { reconnects <- attempt },
			})
			before, kernelBefore := stateFiles(t, a.dir), len(a.k.Applied())

			// The established stream drops: the first retry is attempt 1.
			c.close()
			want := 1
			for range 2 {
				select {
				case got := <-reconnects:
					if got != want {
						t.Fatalf("reconnect attempt = %d, want %d: a refused HelloAck must not reset the backoff", got, want)
					}
				case <-time.After(10 * time.Second):
					t.Fatalf("no reconnect attempt %d", want)
				}
				next := <-srv.conns
				if next.expect(t).GetHello() == nil {
					t.Fatal("expected Hello on the redialed stream")
				}
				next.send(t, helloAckAt(tc.version, 0, 0))
				// Pipelined behind it, as a control plane sends it; the daemon
				// may already have ended the stream, so a failed send is fine.
				_ = next.stream.Send(desiredSnapshot(2))
				// The daemon ends the stream without a word on it.
				select {
				case m := <-next.in:
					t.Fatalf("agent sent %v on a stream whose contract version is not its own", m)
				case <-next.closed:
				case <-time.After(10 * time.Second):
					t.Fatal("the daemon kept the refused stream open")
				}
				want++
			}
			if !stateFiles(t, a.dir).equal(before) {
				t.Fatal("the durable state changed on a refused stream")
			}
			if len(a.k.Applied()) != kernelBefore {
				t.Fatalf("kernel transactions %d -> %d on a refused stream", kernelBefore, len(a.k.Applied()))
			}
			if eff := a.rec.Effective(context.Background()); eff.GetInbound().GetRevision() != 1 || eff.GetInbound().GetDesiredRevision() != 1 {
				t.Fatalf("effective state = %v, want revision 1", eff)
			}
		})
	}
}

// TestUnknownRequiredFeatureRefusedBeforeAnyChange: a desired state naming
// a required feature the agent does not know, in a snapshot or alone, is
// answered with effective state that carries the refusal and the unknown
// names, and nothing durable or in the kernel changes. A feature the agent
// knows passes the guard (ADR-0024 decision 14).
func TestUnknownRequiredFeatureRefusedBeforeAnyChange(t *testing.T) {
	_, c, a := installed(t, agentsync.Config{}, "known")
	before, kernelBefore := stateFiles(t, a.dir), len(a.k.Applied())

	c.send(t, desiredSnapshot(2, "known", "future-a", "future-b", "future-a"))
	if e := c.expectEffective(t); !slices.Equal(e.GetRefused().GetUnknownFeatures(), []string{"future-a", "future-b"}) || e.GetInbound().GetRevision() != 1 {
		t.Fatalf("effective state = %v, want the refusal with the unknown names", e)
	}
	c.send(t, desiredMsg(&nolateralv1.DesiredUpdate{Target: reconcile.HostTarget, Piece: &nolateralv1.DesiredUpdate_Desired{
		Desired: desiredSnapshot(3, "future-a").GetDesiredUpdate().GetSnapshot().GetDesired(),
	}}))
	if e := c.expectEffective(t); !slices.Equal(e.GetRefused().GetUnknownFeatures(), []string{"future-a"}) || e.GetInbound().GetDesiredRevision() != 1 {
		t.Fatalf("effective state = %v", e)
	}
	if len(a.k.Applied()) != kernelBefore {
		t.Fatalf("kernel transactions %d -> %d for an incompatible desired state", kernelBefore, len(a.k.Applied()))
	}
	if !stateFiles(t, a.dir).equal(before) {
		t.Fatal("the durable state changed for an incompatible desired state")
	}

	// A known feature alone is no obstacle.
	c.send(t, desiredSnapshot(2, "known"))
	if e := c.expectEffective(t); e.GetRefused() != nil || e.GetInbound().GetRevision() != 2 {
		t.Fatalf("effective state = %v, want revision 2", e)
	}
}

// TestUnpersistablePieceEndsTheStream: a piece the agent cannot persist
// ends the stream before anything acts on it; the kernel keeps what it
// held, and the next stream starts from a snapshot (ADR-0024 decision 8).
func TestUnpersistablePieceEndsTheStream(t *testing.T) {
	srv, c, a := installed(t, agentsync.Config{})
	kernelBefore := len(a.k.Applied())
	// The persisted state's place is taken by a non-empty directory: the
	// durable write's rename cannot land.
	path := reconcile.FilePath(a.dir, reconcile.HostTarget)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "occupied"), 0o700); err != nil {
		t.Fatal(err)
	}
	c.send(t, desiredChange(3, 4, "10.0.0.2"))
	c.expectEnded(t)
	if len(a.k.Applied()) != kernelBefore {
		t.Fatal("a piece that could not be persisted reached the kernel")
	}
	if tb := a.k.Snapshot(); tb.Gens[setA[:32]] != 3 {
		t.Fatalf("kernel generations = %v", tb.Gens)
	}
	if c2 := <-srv.conns; c2.expect(t).GetHello() == nil {
		t.Fatal("expected Hello on the next stream")
	}
}

func TestInitialInventoryOnEveryEnabledStream(t *testing.T) {
	srv, dial := startServer(t)
	var calls atomic.Int32
	startDaemon(t, agentsync.Config{
		Dial: dial,
		InitialInventory: true,
		LogInventory: true,
		Facts: func() *nolateralv1.HostFacts {
			return &nolateralv1.HostFacts{Hostname: "windows-lab"}
		},
		ListeningServices: func() []*nolateralv1.ListeningService {
			calls.Add(1)
			return []*nolateralv1.ListeningService{{Protocol: nolateralv1.Protocol_PROTOCOL_TCP, Port: 135}}
		},
	})
	for i := 1; i <= 2; i++ {
		c := <-srv.conns
		if c.expect(t).GetHello() == nil {
			t.Fatal("expected Hello first")
		}
		c.send(t, helloAck(0, 300))
		inv := c.expect(t).GetInventory()
		if inv == nil || inv.GetFacts().GetHostname() != "windows-lab" || len(inv.GetListeningServices()) != 1 || inv.GetListeningServices()[0].GetPort() != 135 {
			t.Fatalf("initial inventory = %v", inv)
		}
		if calls.Load() != int32(i) {
			t.Fatalf("inventory collected %d times, want %d", calls.Load(), i)
		}
		c.close()
	}
}

func TestInitialInventoryRespectsDisabledInterval(t *testing.T) {
	srv, dial := startServer(t)
	var calls atomic.Int32
	startDaemon(t, agentsync.Config{
		Dial: dial,
		InitialInventory: true,
		ListeningServices: func() []*nolateralv1.ListeningService {
			calls.Add(1)
			return nil
		},
	})
	c := <-srv.conns
	c.expect(t)
	c.send(t, helloAck(0, 0))
	c.send(t, desiredSnapshot(1))
	if c.expect(t).GetEffectiveState() == nil {
		t.Fatal("unexpected message before effective state")
	}
	if calls.Load() != 0 {
		t.Fatal("collected inventory despite disabled interval")
	}
}

func TestOutboundVisibilityCapabilityRequiresHelloAckAndResets(t *testing.T) {
	srv,dial:=startServer(t)
	changes:=make(chan bool,8)
	startDaemon(t,agentsync.Config{Dial:dial,OnOutboundVisibility:func(v bool){changes<-v}})
	expect:=func(want bool){
		t.Helper()
		select { case got:=<-changes: if got!=want { t.Fatalf("capability=%v want %v",got,want) }; case <-time.After(5*time.Second): t.Fatal("capability callback missing") }
	}
	c:=<-srv.conns
	c.expect(t)
	if err:=c.stream.SetHeader(metadata.Pairs(contract.OutboundObservationHeader,"1"));err!=nil { t.Fatal(err) }
	c.send(t,helloAck(0,0))
	expect(true)
	c.close()
	expect(false)
	c=<-srv.conns
	c.expect(t)
	c.send(t,helloAck(0,0))
	expect(false)
	c.close()
}
