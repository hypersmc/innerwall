//go:build netns

package nft_test

// The promotion estimate (ADR-0024 decision 12), in the topology of the
// revocation suite: a workload simulates rules that admit one peer of
// each family and not the other while both hold live sessions to it. The
// agent counts with the pass's writes off over a connection table that
// refuses writes, and every session keeps carrying traffic; the workload
// is then promoted, the pass revokes what the estimate counted, and the
// sessions of the peer the rules do not admit are cut.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vishvananda/netlink"

	"github.com/innerwall-dev/innerwall/internal/agent/collect/conntrack"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	"github.com/innerwall-dev/innerwall/internal/agent/reconcile"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

var simulationMode = innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION

// guardedTable is the kernel's connection-tracking table, refusing every
// write until writable is set; refused counts the writes it refused.
type guardedTable struct {
	*conntrack.Table
	writable atomic.Bool
	refused  atomic.Int32
}

func (g *guardedTable) SetMark(ctx context.Context, c conntrack.Conn, value, mask uint32) error {
	if !g.writable.Load() {
		g.refused.Add(1)
		return errors.New("this table refuses writes")
	}
	return g.Table.SetMark(ctx, c, value, mask)
}

func (g *guardedTable) Delete(ctx context.Context, c conntrack.Conn) error {
	if !g.writable.Load() {
		g.refused.Add(1)
		return errors.New("this table refuses writes")
	}
	return g.Table.Delete(ctx, c)
}

// TestPromotionEstimateInNamespace is the parent of the promotion
// estimate suite.
func TestPromotionEstimateInNamespace(t *testing.T) {
	_, inNamespace := namespace(t)
	if ipv6Available() {
		peer, err := netlink.LinkByName(vethPeer)
		if err != nil {
			t.Fatal(err)
		}
		addNoDAD(t, peer, peerIP6+"/64")
		addNoDAD(t, peer, peer2IP6+"/64")
	} else {
		t.Log("this kernel has no IPv6: the IPv6 half of the suite does not run here")
	}
	removed := map[string]bool{peerIP: true, peerIP6: true}
	both := func(f family) []string { return []string{f.removed, f.kept} }

	child := newChild(t, inNamespace(os.Args[0], "-test.run=^TestNetnsRole$", "-test.v"), "estimate")
	child.expectReady("simulating")
	peerFirst, _, _ := sessions(t, both)
	child.proceed()

	// Counted with writes off: simulation cuts nothing, and neither does
	// the count.
	child.expectReady("estimated")
	for _, s := range peerFirst {
		if !s.peerTalks() {
			t.Errorf("peer-first %s from %s was cut in simulation, after the count", s.proto, s.peer)
		}
	}
	child.proceed()

	// Promoted: the pass revoked what was estimated, and the sessions of
	// the peer the rules do not admit are cut.
	child.expectReady("promoted")
	for _, s := range peerFirst {
		if got := s.peerTalks(); got == removed[s.peer] {
			t.Errorf("peer-first %s from %s answered = %v after promotion", s.proto, s.peer, got)
		}
	}
	child.proceed()
	child.wait()
}

// runEstimate is the target of the promotion estimate suite.
func runEstimate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdin := bufio.NewScanner(os.Stdin)
	wait := func() {
		for stdin.Scan() {
			if strings.TrimSpace(stdin.Text()) == "go" {
				return
			}
		}
		t.Fatal("parent closed stdin")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	upTarget(t)
	fams := families()
	if len(fams) > 1 {
		link, err := netlink.LinkByName(vethTarget)
		if err != nil {
			t.Fatal(err)
		}
		addNoDAD(t, link, targetIP6+"/64")
	}
	startEchoServers(t)

	dir := os.Getenv(envStateDir)
	table := &guardedTable{Table: &conntrack.Table{}}
	d := &agentDriver{
		rec: reconcile.New(reconcile.Config{
			Target: reconcile.HostTarget, Runner: nft.ExecRunner{},
			File: reconcile.File{Path: reconcile.FilePath(dir, reconcile.HostTarget)}, MarksPath: nft.MarksPath(dir),
			Table: tableName, NflogGroup: nflogGroup,
			Connections: table, PendingPath: reconcile.PendingPath(dir, reconcile.HostTarget), PassBatch: 1,
		}),
		sets: map[string]heldSet{},
	}
	var keptOnly []string
	for _, f := range fams {
		keptOnly = append(keptOnly, f.kept)
	}

	must(d.apply(ctx, simulationMode, echoRules(keptOnly...)...))
	fmt.Println("READY simulating")
	wait()

	// The activation scheduled the count; the inventory interval would
	// schedule the next.
	est := d.rec.RunEstimate(ctx)
	fmt.Printf("estimate: %v\n", est)
	// Per family the removed peer holds two sessions of each protocol.
	var want uint64
	for range fams {
		want += 4
	}
	if est.GetRevocations() != want || est.GetIncomplete() {
		t.Fatalf("estimate = %v, want %d complete", est, want)
	}
	if n := table.refused.Load(); n != 0 {
		t.Fatalf("the dry pass tried %d writes", n)
	}
	for _, c := range mustList(t, table.Table) {
		if nft.RuleIndex(c.Mark) == nft.RevokedIndex {
			t.Fatalf("a connection carries the revoked value after the count: %+v", c)
		}
	}
	if _, err := os.Stat(reconcile.PendingPath(dir, reconcile.HostTarget)); err == nil {
		t.Fatal("the count recorded pending reconciliation work")
	}
	if got := d.rec.Effective(ctx).GetInbound().GetPromotionEstimate(); got.GetRevocations() != want {
		t.Fatalf("effective state carries %v", got)
	}
	fmt.Println("READY estimated")
	wait()

	// Promotion, with writes on: the pass revokes what was counted.
	table.writable.Store(true)
	must(d.apply(ctx, enforcedMode, echoRules(keptOnly...)...))
	rc := d.rec.RunPending(ctx)
	fmt.Printf("pass: %v\n", rc)
	if rc.GetState() != innerwallv1.ReconciliationState_RECONCILIATION_STATE_COMPLETE || rc.GetRevoked() != est.GetRevocations() {
		t.Fatalf("the pass after promotion = %v; the estimate was %d", rc, est.GetRevocations())
	}
	if got := d.rec.Effective(ctx).GetInbound().GetPromotionEstimate(); got != nil {
		t.Fatalf("an enforced direction still reports an estimate: %v", got)
	}
	fmt.Println("READY promoted")
	wait()
}
