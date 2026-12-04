//go:build netns

package nft_test

// The desired-state suite: the agent's desired-state path (ADR-0024),
// one reconciler for the host target over real nftables, in the same
// topology and the same way as the rest of the network-namespace suite.
// An activation enforces with traffic, admitting, dropping and
// attributing by mark; a set change updates membership without touching
// the chain; a pending structure whose set has not arrived leaves the
// previous rules enforcing on the wire; and after a restart the
// revision, mode and generations read back from the kernel with nothing
// applied.

import (
	"bufio"
	"context"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/innerwall-dev/innerwall/internal/agent/collect"
	"github.com/innerwall-dev/innerwall/internal/agent/collect/conntrack"
	"github.com/innerwall-dev/innerwall/internal/agent/collect/nflog"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	"github.com/innerwall-dev/innerwall/internal/agent/reconcile"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

const (
	// Two sets, as the control plane names them: 64 hexadecimal
	// characters.
	desiredSetP = "1111111111111111111111111111111111111111111111111111111111111111"
	desiredSetQ = "2222222222222222222222222222222222222222222222222222222222222222"
	ruleB       = "0191e5c0-0000-7000-8000-00000000000c/tcp"
)

var (
	committedState = innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED
	enforcedMode   = innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED
)

// TestDesiredStateInNamespace is the parent of the desired-state suite.
func TestDesiredStateInNamespace(t *testing.T) {
	_, inNamespace := namespace(t)
	child := newChild(t, inNamespace(os.Args[0], "-test.run=^TestNetnsRole$", "-test.v"), "desired")

	// Revision 1: rule A admits set P, the peer, to the allowed port.
	child.expectReady("activated")
	expectDial(t, peerIP, portAllowed, connected)
	expectDial(t, peerIP, portDenied, timedOut)
	expectDial(t, peer2IP, portAllowed, timedOut)
	child.proceed()

	// P gains the second peer, by a set change: membership only.
	child.expectReady("member")
	expectDial(t, peer2IP, portAllowed, connected)
	child.proceed()

	// Revision 2 adds rule B on the denied port over set Q, which has not
	// arrived: revision 1 keeps enforcing on the wire.
	child.expectReady("pending")
	expectDial(t, peerIP, portDenied, timedOut)
	expectDial(t, peerIP, portAllowed, connected)
	expectDial(t, peer2IP, portAllowed, connected)
	child.proceed()

	// Q arrives: revision 2 activates.
	child.expectReady("activated2")
	expectDial(t, peerIP, portDenied, connected)
	expectDial(t, peer2IP, portDenied, timedOut)
	expectDial(t, peer2IP, portAllowed, connected)
	child.proceed()
	child.wait()

	restart := newChild(t, inNamespace(os.Args[0], "-test.run=^TestNetnsRole$", "-test.v"), "desired-restart")
	restart.wait()
}

func desiredReconciler(runner nft.Runner) *reconcile.Reconciler {
	dir := os.Getenv(envStateDir)
	return reconcile.New(reconcile.Config{
		Target: reconcile.HostTarget, Runner: runner, File: reconcile.File{Path: reconcile.FilePath(dir, reconcile.HostTarget)},
		MarksPath: nft.MarksPath(dir), Table: tableName, NflogGroup: nflogGroup,
	})
}

func netnsSegment(id string, withB bool) *innerwallv1.Segment {
	s := &innerwallv1.Segment{Id: id, Rules: []*innerwallv1.SegmentRule{{
		RuleId: ruleA, Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []*innerwallv1.PortRange{{Start: portAllowed, End: portAllowed}}, SetIds: []string{desiredSetP},
	}}}
	if withB {
		s.Rules = append(s.Rules, &innerwallv1.SegmentRule{
			RuleId: ruleB, Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []*innerwallv1.PortRange{{Start: portDenied, End: portDenied}}, SetIds: []string{desiredSetQ},
		})
	}
	return s
}

func netnsDesired(rev uint64, seg string, barrier map[string]uint64) *innerwallv1.TargetDesiredState {
	return &innerwallv1.TargetDesiredState{Target: reconcile.HostTarget, Inbound: &innerwallv1.DirectionDesired{
		Direction: innerwallv1.Direction_DIRECTION_INBOUND, Revision: rev, SegmentIds: []string{seg}, Mode: enforcedMode, Barrier: barrier,
	}}
}

func netnsSet(id string, gen uint64, members ...string) *innerwallv1.PeerSet {
	return &innerwallv1.PeerSet{SetId: id, ElementType: innerwallv1.SetElementType_SET_ELEMENT_TYPE_ADDRESS, Reach: innerwallv1.Reach_REACH_EXACT, Generation: gen, Members: members}
}

func update(piece any) *innerwallv1.DesiredUpdate {
	u := &innerwallv1.DesiredUpdate{Target: reconcile.HostTarget}
	switch p := piece.(type) {
	case *innerwallv1.DesiredSnapshot:
		u.Piece = &innerwallv1.DesiredUpdate_Snapshot{Snapshot: p}
	case *innerwallv1.Segment:
		u.Piece = &innerwallv1.DesiredUpdate_Segment{Segment: p}
	case *innerwallv1.PeerSet:
		u.Piece = &innerwallv1.DesiredUpdate_Set{Set: p}
	case *innerwallv1.PeerSetChange:
		u.Piece = &innerwallv1.DesiredUpdate_SetChange{SetChange: p}
	case *innerwallv1.TargetDesiredState:
		u.Piece = &innerwallv1.DesiredUpdate_Desired{Desired: p}
	}
	return u
}

// deliver accepts u and converges, as the daemon does for each piece.
func deliver(t *testing.T, r *reconcile.Reconciler, u *innerwallv1.DesiredUpdate) *innerwallv1.EffectiveState {
	t.Helper()
	if _, err := r.Accept(u); err != nil {
		t.Fatal(err)
	}
	return r.Converge(context.Background())
}

func runDesired(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdin := bufio.NewScanner(os.Stdin)
	waitGo := func() {
		t.Helper()
		if !stdin.Scan() {
			t.Fatal("parent closed stdin")
		}
	}
	upTarget(t)

	runner := &recordingExec{}
	r := desiredReconciler(runner)
	if _, err := r.Load(); err != nil {
		t.Fatal(err)
	}
	obs := &observed{}
	sources := collect.Sources{
		&conntrack.Source{Classify: r.Classify},
		&nflog.Source{Group: nflogGroup, Decide: r.TerminalDecision},
	}
	go func() { _ = sources.Run(ctx, obs.add) }()
	time.Sleep(300 * time.Millisecond) // let both subscriptions register
	from := func(ip string, port uint16, d innerwallv1.PolicyDecision) func(collect.Observation) bool {
		return func(o collect.Observation) bool {
			return o.Src == netip.MustParseAddr(ip) && o.DstPort == port && o.Decision == d && o.Protocol == innerwallv1.Protocol_PROTOCOL_TCP
		}
	}

	// Revision 1, from a snapshot.
	eff := deliver(t, r, update(&innerwallv1.DesiredSnapshot{
		Desired:  netnsDesired(1, "seg1", map[string]uint64{desiredSetP: 1}),
		Segments: []*innerwallv1.Segment{netnsSegment("seg1", false)},
		Sets:     []*innerwallv1.PeerSet{netnsSet(desiredSetP, 1, peerIP)},
	}))
	if in := eff.GetInbound(); in.GetActivation() != committedState || in.GetRevision() != 1 || in.GetMode() != enforcedMode {
		t.Fatalf("effective after the snapshot = %v", eff)
	}
	fmt.Println("READY activated")
	waitGo()
	obs.waitFor(t, "allowed connection attributed to rule A", func(o collect.Observation) bool {
		return from(peerIP, portAllowed, innerwallv1.PolicyDecision_POLICY_DECISION_ALLOWED)(o) && o.RuleID == ruleA
	})
	obs.waitFor(t, "blocked attempt on the denied port", from(peerIP, portDenied, innerwallv1.PolicyDecision_POLICY_DECISION_BLOCKED))
	obs.waitFor(t, "blocked attempt from the unlisted peer", from(peer2IP, portAllowed, innerwallv1.PolicyDecision_POLICY_DECISION_BLOCKED))
	if d, id := r.Classify(nft.RuleMark(1)); d != innerwallv1.PolicyDecision_POLICY_DECISION_ALLOWED || id != ruleA {
		t.Fatalf("value 1 classifies as %v %s", d, id)
	}
	if got := liveMark(t, peerIP); nft.RuleIndex(got) != 1 {
		t.Fatalf("live connection mark %#x, want rule A's value 1", got)
	}

	// A set change: element updates and a generation entry, the chain
	// keeping every rule handle.
	chain := listing(t, "-a", "list", "chain", "inet", tableName, nft.ChainName)
	applies := len(runner.applied())
	eff = deliver(t, r, update(&innerwallv1.PeerSetChange{SetId: desiredSetP, FromGeneration: 1, ToGeneration: 2, Added: []string{peer2IP}}))
	scripts := runner.applied()
	if len(scripts) != applies+1 || strings.Contains(scripts[applies], "chain") || strings.Contains(scripts[applies], nft.DirectionMap) {
		t.Fatalf("the set change was not membership alone:\n%s", strings.Join(scripts[applies:], "\n---\n"))
	}
	if after := listing(t, "-a", "list", "chain", "inet", tableName, nft.ChainName); after != chain {
		t.Fatalf("the chain changed for a set change:\nbefore:\n%s\nafter:\n%s", chain, after)
	}
	if gens := installedGens(eff); gens[desiredSetP] != 2 || eff.GetInbound().GetRevision() != 1 {
		t.Fatalf("effective after the set change = %v", eff)
	}
	fmt.Println("READY member")
	waitGo()
	obs.waitFor(t, "second peer allowed after the set change", func(o collect.Observation) bool {
		return from(peer2IP, portAllowed, innerwallv1.PolicyDecision_POLICY_DECISION_ALLOWED)(o) && o.RuleID == ruleA
	})

	// Revision 2 names set Q, not yet sent.
	deliver(t, r, update(netnsSegment("seg2", true)))
	eff = deliver(t, r, update(netnsDesired(2, "seg2", map[string]uint64{desiredSetP: 2, desiredSetQ: 1})))
	if in := eff.GetInbound(); in.GetActivation() != innerwallv1.ActivationState_ACTIVATION_STATE_NOT_ACTIVATED || in.GetRevision() != 1 ||
		in.GetDesiredRevision() != 2 || !strings.Contains(in.GetReason(), desiredSetQ) {
		t.Fatalf("effective while Q is missing = %v", eff)
	}
	if after := listing(t, "-a", "list", "chain", "inet", tableName, nft.ChainName); after != chain {
		t.Fatalf("the chain changed while revision 2 waited:\n%s", after)
	}
	fmt.Println("READY pending")
	waitGo()

	eff = deliver(t, r, update(netnsSet(desiredSetQ, 1, peerIP)))
	if in := eff.GetInbound(); in.GetActivation() != committedState || in.GetRevision() != 2 {
		t.Fatalf("effective after Q arrived = %v", eff)
	}
	fmt.Println("READY activated2")
	waitGo()
	obs.waitFor(t, "denied port allowed by rule B", func(o collect.Observation) bool {
		return from(peerIP, portDenied, innerwallv1.PolicyDecision_POLICY_DECISION_ALLOWED)(o) && o.RuleID == ruleB
	})
}

// runDesiredRestart is a restarted daemon: a new reconciler restores the
// persisted desired state onto the table the earlier one left, reads the
// revision, mode, activation instant and generations back from the
// kernel, and applies nothing.
func runDesiredRestart(t *testing.T) {
	before := listing(t, "-a", "list", "table", "inet", tableName)
	runner := &recordingExec{}
	r := desiredReconciler(runner)
	if err := r.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := runner.applied(); len(got) != 0 {
		t.Fatalf("the restart applied:\n%s", strings.Join(got, "\n---\n"))
	}
	if after := listing(t, "-a", "list", "table", "inet", tableName); after != before {
		t.Fatalf("the restart changed the table:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	eff := r.Effective(context.Background())
	in := eff.GetInbound()
	if in.GetActivation() != committedState || in.GetRevision() != 2 || in.GetMode() != enforcedMode || in.GetActivatedAt() == nil ||
		time.Since(in.GetActivatedAt().AsTime()) > 5*time.Minute {
		t.Fatalf("effective after the restart = %v", eff)
	}
	if gens := installedGens(eff); len(gens) != 2 || gens[desiredSetP] != 2 || gens[desiredSetQ] != 1 {
		t.Fatalf("generations after the restart = %v", gens)
	}
}

func installedGens(e *innerwallv1.EffectiveState) map[string]uint64 {
	out := map[string]uint64{}
	for _, s := range e.GetInstalledSets() {
		out[s.GetSetId()] = s.GetGeneration()
	}
	return out
}
