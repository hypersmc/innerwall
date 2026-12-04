package gateway_test

import (
	"context"
	"io"
	"log/slog"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/innerwall-dev/innerwall/internal/agent/collect/conntrack"
	"github.com/innerwall-dev/innerwall/internal/agent/credential"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft/nfttest"
	"github.com/innerwall-dev/innerwall/internal/agent/reconcile"
	agentsync "github.com/innerwall-dev/innerwall/internal/agent/sync"
	"github.com/innerwall-dev/innerwall/internal/enroll"
	"github.com/innerwall-dev/innerwall/internal/fleet"
	"github.com/innerwall-dev/innerwall/internal/gateway"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/policy"
	"github.com/innerwall-dev/innerwall/internal/storetest"
)

// trackedConns is a host's connection-tracking table in memory.
type trackedConns struct {
	mu    sync.Mutex
	conns []conntrack.Conn
}

func (t *trackedConns) List(_ context.Context, mark, mask uint32) ([]conntrack.Conn, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []conntrack.Conn
	for _, c := range t.conns {
		if mask == 0 || c.Mark&mask == mark {
			out = append(out, c)
		}
	}
	return out, nil
}

func (t *trackedConns) SetMark(_ context.Context, c conntrack.Conn, value, mask uint32) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.conns {
		if t.conns[i].ID == c.ID {
			t.conns[i].Mark = t.conns[i].Mark&^mask | value&mask
		}
	}
	return nil
}

func (t *trackedConns) Delete(context.Context, conntrack.Conn) error { return nil }
func (t *trackedConns) Close() error                                 { return nil }

func (t *trackedConns) mark(id uint32) uint32 {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, c := range t.conns {
		if c.ID == id {
			return c.Mark
		}
	}
	return 0
}

// TestRetirementRevokesLiveSession retires a workload holding a live
// session to an enforced peer, end to end (ADR-0023, ADR-0024 decision
// 11, issue #251): the control plane removes its address from the
// peer's set, which reaches the peer's agent as a change of membership,
// a restrictive change there; the agent's reconciliation pass revokes
// the retired workload's tracked connection by mark and leaves another
// workload's session on the same rule alone; and the pass's report
// reaches the control plane with the effective state, apart from the
// activation.
func TestRetirementRevokesLiveSession(t *testing.T) {
	st := storetest.Open(t)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := newHarness(t, st, func(d *gateway.Deps) {
		d.SyncConfig = &innerwallv1.SyncConfig{HeartbeatIntervalSeconds: 1, InventoryReportIntervalSeconds: 1, FlowAggregationWindowSeconds: 60, FlowBatchMaxRecords: 100}
		d.Log = quiet
	})
	ctx, cancel := context.WithTimeout(operatorContext(context.Background()), 90*time.Second)
	defer cancel()
	mint := func(role string) string {
		tok, _, err := h.service.MintToken(ctx, role, []enroll.Label{{Key: "role", Value: role}}, 0)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	authoring := &policy.Authoring{Store: st, Renderer: renderer{h.engine}}
	if err := authoring.CreateRuleset(ctx, &policy.Ruleset{Name: "web-to-db", Enabled: true, Scope: policy.Selector{"role": {"db"}}, Rules: []policy.Rule{{
		Direction: innerwallv1.Direction_DIRECTION_INBOUND, Enabled: true,
		Peers:   []policy.Peer{{Kind: policy.PeerWorkloads, Workloads: policy.Selector{"role": {"web"}}}},
		Entries: []policy.ServiceEntry{{Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []policy.PortRange{{Start: 5432, End: 5432}}}},
	}}}); err != nil {
		t.Fatal(err)
	}
	retired := enrollAgent(t, h, mint("web"), "web-1", "10.0.0.20/24")
	enrollAgent(t, h, mint("web"), "web-2", "10.0.0.21/24")

	// db: a real daemon over a real reconciler, the model of its owned
	// table, and a table of tracked connections holding one session from
	// each web workload.
	session := func(id uint32, src string) conntrack.Conn {
		return conntrack.Conn{ID: id, Proto: 6, Protocol: innerwallv1.Protocol_PROTOCOL_TCP,
			Src: netip.MustParseAddr(src), Dst: netip.MustParseAddr("10.0.0.10"), SrcPort: 40000, DstPort: 5432}
	}
	conns := &trackedConns{conns: []conntrack.Conn{session(1, "10.0.0.20"), session(2, "10.0.0.21")}}
	db := enrollAgent(t, h, mint("db"), "db-1", "10.0.0.10/24")
	dir := t.TempDir()
	rec := reconcile.New(reconcile.Config{
		Target: reconcile.HostTarget, Runner: &nfttest.Kernel{},
		File: reconcile.File{Path: reconcile.FilePath(dir, reconcile.HostTarget)}, MarksPath: nft.MarksPath(dir),
		Sleep: func(context.Context, time.Duration) {}, Log: quiet,
		Connections: conns, PendingPath: reconcile.PendingPath(dir, reconcile.HostTarget),
		LocalAddresses: func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("10.0.0.10")} },
	})
	host := reconcile.NewHost(rec)
	go host.RunPasses(ctx)
	holder, err := credential.LoadHolder(*db.cred)
	if err != nil {
		t.Fatal(err)
	}
	daemon := agentsync.New(agentsync.Config{
		Server: h.addr, Holder: holder, Desired: host, AgentVersion: "test", Log: quiet,
		Facts:       func() *innerwallv1.HostFacts { return facts("db-1", "10.0.0.10/24") },
		BackoffBase: 5 * time.Millisecond, BackoffCap: 40 * time.Millisecond, HelloTimeout: 5 * time.Second,
	})
	go func() { _ = daemon.Run(ctx) }()

	svc := fleetOver(st, h, h.gw)
	if _, err := svc.ChangeMode(ctx, fleet.ModeChangeRequest{WorkloadIDs: []identity.WorkloadID{db.id},
		TargetMode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED, ExpectedMatchCount: 1}, true); err != nil {
		t.Fatal(err)
	}
	// stored waits until the effective state the control plane stores for
	// db satisfies ok.
	stored := func(what string, ok func(*innerwallv1.DirectionEffective) bool) *innerwallv1.DirectionEffective {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			s, err := st.GetEffectiveState(ctx, db.id, reconcile.HostTarget)
			if err != nil {
				t.Fatal(err)
			}
			if s != nil && ok(s.Effective.GetInbound()) {
				return s.Effective.GetInbound()
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: stored effective state = %v", what, s)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	complete := innerwallv1.ReconciliationState_RECONCILIATION_STATE_COMPLETE
	// The move to enforced is restrictive: a pass reviews both sessions
	// and keeps them, each admitted.
	in := stored("enforced", func(in *innerwallv1.DirectionEffective) bool {
		return in.GetMode() == innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED &&
			in.GetActivation() == innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED &&
			in.GetReconciliation().GetState() == complete
	})
	if rc := in.GetReconciliation(); rc.GetRetained() != 2 || rc.GetRevoked() != 0 || conns.mark(1) != 0 || conns.mark(2) != 0 {
		t.Fatalf("the pass after enforcement = %v", rc)
	}
	enforcedAt := in.GetReconciliation().GetStartedAt().AsTime()

	if _, err := svc.Retire(ctx, retired.id); err != nil {
		t.Fatal(err)
	}
	in = stored("retired", func(in *innerwallv1.DirectionEffective) bool {
		rc := in.GetReconciliation()
		return rc.GetState() == complete && rc.GetStartedAt().AsTime().After(enforcedAt)
	})
	if rc := in.GetReconciliation(); rc.GetRevoked() != 1 || rc.GetRetained() != 1 || rc.GetExamined() != 2 {
		t.Fatalf("the pass after retirement = %v", rc)
	}
	if conns.mark(1) != nft.RevokedMark || conns.mark(2) != 0 {
		t.Fatalf("marks after retirement: retired workload's %#x, other's %#x", conns.mark(1), conns.mark(2))
	}
	if in.GetActivation() != innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED {
		t.Fatalf("activation after retirement = %v", in)
	}
}
