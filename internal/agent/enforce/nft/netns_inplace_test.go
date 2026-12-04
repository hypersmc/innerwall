//go:build netns

package nft_test

// The in-place suite: activation changes the owned table without
// replacing it, a refused transaction changes nothing, generations read
// back from the kernel across a daemon restart, and an agent upgraded onto
// a table of the earlier layout and the earlier release's policy file
// keeps that table enforcing until its first snapshot, then rebuilds it
// once. It runs in the same topology, and the same way, as the rest of
// the network-namespace suite.

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	"github.com/innerwall-dev/innerwall/internal/agent/reconcile"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

const (
	portUDP  = 19191
	portEcho = 18081
	// udpCount datagrams are sent while the table is changed in place.
	udpCount = 400
	// ruleU admits the UDP stream.
	ruleU = "0191e5c0-0000-7000-8000-00000000000b/udp"
	// otherChain is a chain the test places in the owned table itself.
	otherChain      = "outward"
	generationsFile = "generations.json"
)

// recordingExec is the real runner, recording every script it applies.
type recordingExec struct {
	nft.ExecRunner
	mu      sync.Mutex
	scripts []string
}

func (r *recordingExec) Apply(ctx context.Context, script string) error {
	if err := r.ExecRunner.Apply(ctx, script); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.scripts = append(r.scripts, script)
	return nil
}

func (r *recordingExec) applied() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.scripts...)
}

var counters = regexp.MustCompile(`packets \d+ bytes \d+`)

// listing runs nft with args and returns its output with counter values
// removed, so two listings compare equal when only traffic moved them.
func listing(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("nft", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("nft %v: %v\n%s", args, err, out)
	}
	return counters.ReplaceAllString(string(out), "packets N bytes N")
}

// TestInPlaceActivationInNamespace is the parent of the in-place test.
// While the target changes its table in place again and again, the peer
// streams UDP datagrams and opens TCP connections the policy admits in
// every version: every datagram arrives and every connection is accepted,
// and a chain the test placed in the owned table keeps its rule handles.
// The target then shows that a transaction naming a missing set changes
// nothing, and records the generations it reads back; a second run, as a
// restarted daemon, reads the same generations back without applying.
func TestInPlaceActivationInNamespace(t *testing.T) {
	stateDir, inNamespace := namespace(t)
	child := newChild(t, inNamespace(os.Args[0], "-test.run=^TestNetnsRole$", "-test.v"), "inplace")
	child.expectReady("churn")
	c, err := net.DialUDP("udp", &net.UDPAddr{IP: net.ParseIP(peerIP)}, &net.UDPAddr{IP: net.ParseIP(targetIP), Port: portUDP})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	for i := range udpCount {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(i)) //nolint:gosec // a small loop counter
		if _, err := c.Write(b[:]); err != nil {
			t.Fatal(err)
		}
		if i%20 == 0 {
			expectDial(t, peerIP, portAllowed, connected)
		}
		time.Sleep(2 * time.Millisecond)
	}
	child.proceed()
	child.expectReady("checked")
	child.proceed()
	child.wait()

	if _, err := os.Stat(filepath.Join(stateDir, generationsFile)); err != nil {
		t.Fatalf("the target recorded no generations: %v", err)
	}
	restart := newChild(t, inNamespace(os.Args[0], "-test.run=^TestNetnsRole$", "-test.v"), "inplace-restart")
	restart.wait()
}

// TestEarlierLayoutInNamespace is the parent of the upgrade test (ADR-0024
// decision 17). The target starts with a table in the earlier layout,
// rendered by the earlier script form, the earlier release's policy file
// and its mark allocation, and an agent of this release started on them,
// which loads nothing and leaves the table as it is; the peer holds a
// connection the earlier table admits and sees an echo across it, and the
// earlier table still admits and refuses new connections. The first
// snapshot rebuilds the table once in one transaction; the held connection
// still echoes and still names the rule that admitted it, by the value
// the earlier allocation gave it; new connections are admitted and refused
// as before; the earlier file is gone; and the next changes are made in
// place.
func TestEarlierLayoutInNamespace(t *testing.T) {
	_, inNamespace := namespace(t)
	child := newChild(t, inNamespace(os.Args[0], "-test.run=^TestNetnsRole$", "-test.v"), "legacy")
	child.expectReady("legacy")
	held := holdOpen(t, heldIP, portEcho)
	expectEcho2(t, held, "before")
	expectDial(t, peerIP, portAllowed, connected)
	expectDial(t, peerIP, portDenied, timedOut)
	child.proceed()
	child.expectReady("rebuilt")
	expectEcho2(t, held, "after")
	expectDial(t, peerIP, portAllowed, connected)
	expectDial(t, peerIP, portDenied, timedOut)
	expectDial(t, peer2IP, portAllowed, timedOut)
	child.proceed()
	child.wait()
}

// expectEcho2 writes a line on a held connection and requires it back.
func expectEcho2(t *testing.T, c net.Conn, line string) {
	t.Helper()
	if _, err := c.Write([]byte(line + "\n")); err != nil {
		t.Fatalf("writing %q on the held connection: %v", line, err)
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	r := bufio.NewReader(c)
	for {
		got, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("no echo of %q on the held connection: %v", line, err)
		}
		if strings.TrimSpace(got) == line {
			return
		}
	}
}

const enforced = innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED

// inPlaceRules admit the peer to the allowed TCP port and the UDP port.
// extra adds a rule that sorts first, which changes the chain; withPeer2
// adds the second peer to the TCP rule, which changes only membership.
func inPlaceRules(extra, withPeer2 bool) []wantRule {
	tcpPeers := []string{peerIP}
	if withPeer2 {
		tcpPeers = append(tcpPeers, peer2IP)
	}
	rules := []wantRule{
		tcpRule(ruleA, portAllowed, tcpPeers...),
		{id: ruleU, proto: innerwallv1.Protocol_PROTOCOL_UDP, ports: []uint32{portUDP}, peers: []string{peerIP, "10.99.1.0/24"}},
	}
	if extra {
		rules = append([]wantRule{tcpRule(ruleEarly, portDenied, "10.99.0.200")}, rules...)
	}
	return rules
}

func runInPlace(t *testing.T) {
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

	// Count every datagram of the stream by its sequence number.
	udp, err := net.ListenPacket("udp", net.JoinHostPort(targetIP, fmt.Sprint(portUDP)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = udp.Close() }()
	var seenMu sync.Mutex
	seen := map[uint32]bool{}
	go func() {
		buf := make([]byte, 64)
		for {
			n, _, err := udp.ReadFrom(buf)
			if err != nil {
				return
			}
			if n == 4 {
				seenMu.Lock()
				seen[binary.BigEndian.Uint32(buf[:4])] = true
				seenMu.Unlock()
			}
		}
	}()

	runner := &recordingExec{}
	agent := newAgentDriver(runner)
	if _, err := agent.rec.Load(); err != nil {
		t.Fatal(err)
	}
	store := agent.rec
	if err := agent.apply(ctx, enforced, inPlaceRules(false, false)...); err != nil {
		t.Fatal(err)
	}
	if store.LastApply() != nft.ApplyFull {
		t.Fatalf("first apply = %s", store.LastApply())
	}
	// A chain of another direction, placed in the owned table by the
	// test, with rules that count what leaves.
	other := "add chain inet " + tableName + " " + otherChain + " { type filter hook output priority filter + 10; policy accept; }\n" +
		"add rule inet " + tableName + " " + otherChain + " counter\n" +
		"add rule inet " + tableName + " " + otherChain + " meta l4proto udp counter\n"
	if err := (nft.ExecRunner{}).Apply(ctx, other); err != nil {
		t.Fatal(err)
	}
	handles := listing(t, "-a", "list", "chain", "inet", tableName, otherChain)

	// Change the table in place until the parent's traffic is done:
	// alternately a change of the chain and a change of membership.
	fmt.Println("READY churn")
	done := make(chan struct{})
	churned := make(chan error, 1)
	kinds := map[nft.ApplyKind]int{}
	go func() {
		steps := []struct{ extra, peer2 bool }{{true, false}, {false, true}, {false, false}}
		for i := 0; ; i++ {
			select {
			case <-done:
				churned <- nil
				return
			default:
			}
			step := steps[i%len(steps)]
			if err := agent.apply(ctx, enforced, inPlaceRules(step.extra, step.peer2)...); err != nil {
				churned <- err
				return
			}
			kinds[store.LastApply()]++
			time.Sleep(20 * time.Millisecond)
		}
	}()
	waitGo()
	close(done)
	if err := <-churned; err != nil {
		t.Fatalf("an activation failed under traffic: %v", err)
	}
	if kinds[nft.ApplyInPlace] < 5 || kinds[nft.ApplyMembers] < 2 || kinds[nft.ApplyFull] != 0 {
		t.Fatalf("activations under traffic = %v, want in-place and membership changes and no rebuild", kinds)
	}
	for _, script := range runner.applied()[1:] {
		if strings.Contains(script, "table inet") {
			t.Fatalf("an activation addressed the table as a unit:\n%s", script)
		}
	}
	time.Sleep(300 * time.Millisecond)
	seenMu.Lock()
	got := len(seen)
	seenMu.Unlock()
	if got != udpCount {
		t.Fatalf("%d of %d datagrams arrived while the table changed in place", got, udpCount)
	}
	if after := listing(t, "-a", "list", "chain", "inet", tableName, otherChain); after != handles {
		t.Fatalf("the other chain changed across activations:\nbefore:\n%s\nafter:\n%s", handles, after)
	}

	// A transaction that names a set the table does not hold fails whole:
	// the valid changes before it in the same script are not made either.
	before := listing(t, "-a", "list", "ruleset")
	missing := strings.Repeat("0", 31) + "f"
	script := "flush chain inet " + tableName + " " + nft.ChainName + "\n" +
		"add rule inet " + tableName + " " + nft.ChainName + " iif \"lo\" accept\n" +
		"add element inet " + tableName + " " + peerSetName(ruleA) + " { 10.99.0.77 }\n" +
		"add element inet " + tableName + " " + nft.SetName(missing, false) + " { 10.99.0.9 }\n"
	if err := (nft.ExecRunner{}).Apply(ctx, script); err == nil {
		t.Fatal("a transaction naming a missing set was accepted")
	}
	if after := listing(t, "-a", "list", "ruleset"); after != before {
		t.Fatalf("a refused transaction changed the ruleset:\nbefore:\n%s\nafter:\n%s", before, after)
	}

	// The generations the kernel holds are the ones applied, and they are
	// recorded for the restarted run.
	inst, err := runner.Inspect(ctx, tableName)
	if err != nil || !inst.Current() {
		t.Fatalf("reading the table back: %v, %+v", err, inst)
	}
	gens := inst.Generations
	applied := store.Model().Generations()
	if !maps.Equal(gens, applied) || len(gens) < 3 {
		t.Fatalf("generations read back = %v, applied %v", gens, applied)
	}
	data, err := json.Marshal(gens)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(os.Getenv(envStateDir), generationsFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
	fmt.Println("READY checked")
	waitGo()
}

// runInPlaceRestart is a restarted daemon: a new reconciler loads the
// persisted desired state and reads the kernel's generations back without
// applying anything, and restoring onto the kernel whose direction map
// records the revision it holds applies nothing either.
func runInPlaceRestart(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(os.Getenv(envStateDir), generationsFile))
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]uint64
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	before := listing(t, "-a", "list", "table", "inet", tableName)
	agent := newAgentDriver(nil)
	store := agent.rec
	if loaded, err := store.Load(); err != nil || !loaded {
		t.Fatalf("no persisted desired state loaded: %v", err)
	}
	eff := store.Effective(context.Background())
	got := map[string]uint64{}
	for _, s := range eff.GetInstalledSets() {
		got[reconcile.KernelKey(s.GetSetId())] = s.GetGeneration()
	}
	if !maps.Equal(got, want) || eff.GetInbound().GetActivation() != innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED {
		t.Fatalf("effective state after a restart = %v, want generations %v", eff, want)
	}
	if store.Model() != nil || store.LastApply() != nft.ApplyNone {
		t.Fatal("reading effective state applied something")
	}
	if after := listing(t, "-a", "list", "table", "inet", tableName); after != before {
		t.Fatalf("reading effective state changed the table:\n%s", after)
	}
	if err := store.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if store.LastApply() != nft.ApplyUnchanged {
		t.Fatalf("restore onto the kernel that records its revision = %s", store.LastApply())
	}
	if after := listing(t, "-a", "list", "table", "inet", tableName); after != before {
		t.Fatalf("the restore changed the table:\n%s", after)
	}
	if !strings.Contains(listing(t, "list", "table", "inet", tableName), otherChain) {
		t.Fatal("restore removed the other chain")
	}
}

// legacyMark is the value the earlier allocation gave rule A: not the
// first value, so a rebuild that numbered rules afresh would show.
const legacyMark = 3

// legacyScript is the earlier layout, in the script form the earlier
// agent applied: the table deleted and recreated, one interval set per
// rule and family named from the rule id, no layout marker and no
// generation map. It is a fixture of this test alone.
func legacyScript(peers []string) string {
	set := "r_" + strings.NewReplacer("-", "_", "/", "_").Replace(ruleA)
	match := fmt.Sprintf("tcp dport { %d, %d }", portAllowed, portEcho)
	var b strings.Builder
	fmt.Fprintf(&b, "table inet %s {}\ndelete table inet %s\ntable inet %s {\n", tableName, tableName, tableName)
	fmt.Fprintf(&b, "\tset %s_v4 {\n\t\ttype ipv4_addr\n\t\tflags interval\n\t\telements = { %s }\n\t}\n", set, strings.Join(peers, ", "))
	fmt.Fprintf(&b, "\tset %s_v6 {\n\t\ttype ipv6_addr\n\t\tflags interval\n\t}\n", set)
	fmt.Fprintf(&b, "\tchain inbound {\n\t\ttype filter hook input priority filter + 10; policy accept;\n\t\tiif \"lo\" accept\n\t\tct state established,related accept\n")
	for _, f := range []struct{ family, suffix string }{{"ip", "_v4"}, {"ip6", "_v6"}} {
		fmt.Fprintf(&b, "\t\t%s saddr @%s%s %s ct state untracked accept comment \"innerwall rule %s untracked\"\n", f.family, set, f.suffix, match, ruleA)
		fmt.Fprintf(&b, "\t\t%s saddr @%s%s %s ct mark set (ct mark & 0x0000ffff) | %#08x accept comment \"innerwall rule %s mark %d\"\n", f.family, set, f.suffix, match, nft.RuleMark(legacyMark), ruleA, legacyMark)
	}
	fmt.Fprintf(&b, "\t\tlog prefix \"innerwall \" group %d drop comment \"innerwall terminal enforced\"\n\t}\n}\n", nflogGroup)
	return b.String()
}

func runLegacy(t *testing.T) {
	ctx := context.Background()
	stdin := bufio.NewScanner(os.Stdin)
	waitGo := func() {
		t.Helper()
		if !stdin.Scan() {
			t.Fatal("parent closed stdin")
		}
	}
	upTarget(t)
	// An echo server for the held connection.
	l, err := net.Listen("tcp", net.JoinHostPort(targetIP, fmt.Sprint(portEcho)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						_ = c.Close()
						return
					}
					_, _ = c.Write([]byte(line))
				}
			}()
		}
	}()

	// What the earlier release left on the host: its table, its policy
	// file and its mark allocation, which gave rule A the value legacyMark.
	dir := os.Getenv(envStateDir)
	if err := (nft.ExecRunner{}).Apply(ctx, legacyScript([]string{peerIP + "/32", heldIP + "/32"})); err != nil {
		t.Fatalf("installing the earlier layout: %v", err)
	}
	if err := writeEarlierPolicyFile(dir); err != nil {
		t.Fatal(err)
	}
	alloc := nft.NewAllocator()
	if _, err := alloc.AllocateIDs([]string{"retired-1/tcp", "retired-2/tcp", ruleA}, nil); err != nil {
		t.Fatal(err)
	}
	if err := alloc.Save(nft.MarksPath(dir)); err != nil {
		t.Fatal(err)
	}
	earlier := listing(t, "list", "table", "inet", tableName)

	// The agent of this release starts on it: nothing is loaded from the
	// earlier file, nothing is written to the kernel, and the target
	// reports why.
	runner := &recordingExec{}
	agent := newAgentDriver(runner)
	store := agent.rec
	if err := store.Restore(ctx); err == nil {
		t.Fatal("restoring onto the earlier policy file reported nothing")
	}
	if len(runner.applied()) != 0 || listing(t, "list", "table", "inet", tableName) != earlier {
		t.Fatal("the start changed the earlier table")
	}
	if eff := store.Effective(ctx); eff.GetInbound().GetActivation() != innerwallv1.ActivationState_ACTIVATION_STATE_UNKNOWN || !strings.Contains(eff.GetInbound().GetReason(), "earlier release") {
		t.Fatalf("effective state before the first snapshot = %v", eff)
	}
	fmt.Println("READY legacy")
	waitGo()
	if len(runner.applied()) != 0 || listing(t, "list", "table", "inet", tableName) != earlier {
		t.Fatal("the earlier table changed before the first snapshot")
	}

	// The first snapshot rebuilds the table once, in one transaction.
	ruleAEcho := wantRule{id: ruleA, proto: innerwallv1.Protocol_PROTOCOL_TCP, ports: []uint32{portAllowed, portEcho}, peers: []string{peerIP, heldIP}}
	if err := agent.apply(ctx, enforced, ruleAEcho); err != nil {
		t.Fatal(err)
	}
	if store.LastApply() != nft.ApplyFull || len(runner.applied()) != 1 {
		t.Fatalf("rebuild of the earlier layout: kind = %s, transactions = %d", store.LastApply(), len(runner.applied()))
	}
	table := listing(t, "list", "table", "inet", tableName)
	if !strings.Contains(table, nft.LayoutMarker) || !strings.Contains(table, "map "+nft.GenerationMap) || strings.Contains(table, "set r_") {
		t.Fatalf("the table is not in the current layout:\n%s", table)
	}
	// The allocation carried over: rule A keeps the earlier value, and the
	// connection the earlier table admitted still names rule A.
	if !strings.Contains(table, fmt.Sprintf("innerwall rule %s mark %d", ruleA, legacyMark)) {
		t.Fatalf("rule A did not keep its earlier value:\n%s", table)
	}
	if d, id := store.Classify(liveMarkOn(t, heldIP, portEcho)); d != innerwallv1.PolicyDecision_POLICY_DECISION_ALLOWED || id != ruleA {
		t.Fatalf("the held connection after the rebuild = %v %s, want rule A", d, id)
	}
	if _, err := os.Stat(reconcile.EarlierPolicyPath(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the earlier policy file survived the first installed desired state: %v", err)
	}
	// Rebuilt once: the next changes are made in place.
	if err := agent.apply(ctx, enforced, ruleAEcho); err != nil || store.LastApply() != nft.ApplyUnchanged {
		t.Fatalf("the same desired state again: %s, %v", store.LastApply(), err)
	}
	ruleAEcho.peers = append(ruleAEcho.peers, "10.99.0.66")
	if err := agent.apply(ctx, enforced, ruleAEcho); err != nil || store.LastApply() != nft.ApplyMembers {
		t.Fatalf("a membership change after the rebuild: %s, %v", store.LastApply(), err)
	}
	fmt.Println("READY rebuilt")
	waitGo()
}
