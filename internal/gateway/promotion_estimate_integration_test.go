package gateway_test

import (
	"context"
	"io"
	"log/slog"
	"net/netip"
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

// TestPromotionEstimateEndToEnd moves a workload holding two live
// sessions into simulation, end to end (ADR-0024 decision 12): its agent
// counts with the pass's writes off and touches no connection, the count
// and its instant reach the control plane with effective state and are
// stored, the workload read serves them, and after promotion the pass
// revokes exactly what was estimated and the estimate is gone.
func TestPromotionEstimateEndToEnd(t *testing.T) {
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
	enrollAgent(t, h, mint("web"), "web-1", "10.0.0.20/24")

	// db holds a session from web-1, which the rule admits, and one from
	// 10.0.0.30, which no rule admits.
	session := func(id uint32, src string) conntrack.Conn {
		return conntrack.Conn{ID: id, Proto: 6, Protocol: innerwallv1.Protocol_PROTOCOL_TCP,
			Src: netip.MustParseAddr(src), Dst: netip.MustParseAddr("10.0.0.10"), SrcPort: 40000, DstPort: 5432}
	}
	conns := &trackedConns{conns: []conntrack.Conn{session(1, "10.0.0.20"), session(2, "10.0.0.30")}}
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
		Facts:               func() *innerwallv1.HostFacts { return facts("db-1", "10.0.0.10/24") },
		OnInventoryInterval: host.ScheduleEstimates,
		BackoffBase:         5 * time.Millisecond, BackoffCap: 40 * time.Millisecond, HelloTimeout: 5 * time.Second,
	})
	go func() { _ = daemon.Run(ctx) }()

	svc := fleetOver(st, h, h.gw)
	setMode := func(mode innerwallv1.EnforcementMode) {
		t.Helper()
		if _, err := svc.ChangeMode(ctx, fleet.ModeChangeRequest{WorkloadIDs: []identity.WorkloadID{db.id},
			TargetMode: mode, ExpectedMatchCount: 1}, true); err != nil {
			t.Fatal(err)
		}
	}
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

	setMode(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION)
	in := stored("simulated with an estimate", func(in *innerwallv1.DirectionEffective) bool {
		return in.GetMode() == innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION && in.GetPromotionEstimate() != nil
	})
	est := in.GetPromotionEstimate()
	if est.GetRevocations() != 1 || est.GetIncomplete() || est.GetRevision() != in.GetRevision() || est.GetCountedAt() == nil {
		t.Fatalf("stored estimate = %v (installed revision %d)", est, in.GetRevision())
	}
	if conns.mark(1) != 0 || conns.mark(2) != 0 {
		t.Fatalf("the dry pass wrote a mark: %#x %#x", conns.mark(1), conns.mark(2))
	}
	// The count recurs at the inventory interval, with a later instant.
	first := est.GetCountedAt().AsTime()
	stored("counted again at the inventory interval", func(in *innerwallv1.DirectionEffective) bool {
		return in.GetPromotionEstimate().GetCountedAt().AsTime().After(first)
	})
	rec2, err := st.GetWorkloadRecord(ctx, db.id)
	if err != nil || rec2.Inbound.PromotionEstimate == nil || rec2.Inbound.PromotionEstimate.Revocations != 1 {
		t.Fatalf("workload read estimate = %+v, %v", rec2.Inbound.PromotionEstimate, err)
	}

	setMode(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED)
	in = stored("enforced and reconciled", func(in *innerwallv1.DirectionEffective) bool {
		return in.GetMode() == innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED &&
			in.GetReconciliation().GetState() == innerwallv1.ReconciliationState_RECONCILIATION_STATE_COMPLETE
	})
	if rc := in.GetReconciliation(); rc.GetRevoked() != est.GetRevocations() || conns.mark(2) != nft.RevokedMark || conns.mark(1) != 0 {
		t.Fatalf("the pass after promotion = %v; the estimate was %d", rc, est.GetRevocations())
	}
	if in.GetPromotionEstimate() != nil {
		t.Fatalf("an enforced direction stored an estimate: %v", in.GetPromotionEstimate())
	}
}
