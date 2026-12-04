//go:build netns

package nft_test

// The revocation suite (ADR-0024 decisions 11 and 13): sessions held open
// across a restrictive change, in the same topology as the rest of the
// network-namespace suite. A peer leaves the set of the rules that
// admitted it, the way retirement removes a workload from every peer
// set, and the agent's reconciliation pass revokes its sessions by mark:
// TCP and UDP, whether the peer or the workload talks next, IPv4 and,
// where the kernel has it, IPv6. Another peer's sessions on the same
// rules are kept, a connection carrying the management and system value
// is skipped, and a permission restored while a pass runs is not undone.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/innerwall-dev/innerwall/internal/agent/collect/conntrack"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	"github.com/innerwall-dev/innerwall/internal/agent/reconcile"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

const (
	targetIP6 = "fd99::1"
	peerIP6   = "fd99::2"
	peer2IP6  = "fd99::3"

	portEchoTCP = 18181
	portEchoUDP = 18282

	ruleEchoTCP = "0191e5c0-0000-7000-8000-0000000000e1/tcp"
	ruleEchoUDP = "0191e5c0-0000-7000-8000-0000000000e1/udp"
	// ruleNeighbors admits ICMPv6 from the link, as an enforced IPv6 host
	// needs for neighbor discovery, which the kernel never tracks.
	ruleNeighbors = "0191e5c0-0000-7000-8000-0000000000e2/icmp"

	// How long a reply may take before the session counts as cut.
	cutAfter = 1500 * time.Millisecond
)

// ipv6Available reports whether the kernel has IPv6; the IPv6 half of
// the suite runs only where it does.
func ipv6Available() bool {
	_, err := os.Stat("/proc/sys/net/ipv6")
	return err == nil
}

// family is one address family's target and peers: removed is the peer
// that leaves the rules' sets, kept the one that stays.
type family struct {
	name, target, removed, kept string
}

func families() []family {
	out := []family{{"ipv4", targetIP, peerIP, peer2IP}}
	if ipv6Available() {
		out = append(out, family{"ipv6", targetIP6, peerIP6, peer2IP6})
	}
	return out
}

// addNoDAD adds an IPv6 address that is usable at once.
func addNoDAD(t *testing.T, link netlink.Link, cidr string) {
	t.Helper()
	addr, err := netlink.ParseAddr(cidr)
	if err != nil {
		t.Fatal(err)
	}
	addr.Flags = unix.IFA_F_NODAD
	if err := netlink.AddrAdd(link, addr); err != nil {
		t.Fatalf("adding %s: %v", cidr, err)
	}
}

// peerSession is one session a peer holds open to the target's echo
// servers. A peer-first session is driven from here; a workload-first
// one answers what the target sends.
type peerSession struct {
	proto, peer string
	tcp         net.Conn
	rd          *bufio.Reader
	udp         *net.UDPConn
}

func (s *peerSession) local() string {
	if s.tcp != nil {
		return s.tcp.LocalAddr().String()
	}
	return s.udp.LocalAddr().String()
}

// openSession opens a session from peer to the target's echo server and
// checks one exchange on it, which leaves the connection tracked.
func openSession(t *testing.T, proto, peer, target string) *peerSession {
	t.Helper()
	s := &peerSession{proto: proto, peer: peer}
	if proto == "tcp" {
		d := net.Dialer{Timeout: 2 * time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(peer)}}
		c, err := d.Dial("tcp", net.JoinHostPort(target, fmt.Sprint(portEchoTCP)))
		if err != nil {
			t.Fatalf("tcp session %s -> %s: %v", peer, target, err)
		}
		s.tcp, s.rd = c, bufio.NewReader(c)
	} else {
		c, err := net.DialUDP("udp", &net.UDPAddr{IP: net.ParseIP(peer)}, &net.UDPAddr{IP: net.ParseIP(target), Port: portEchoUDP})
		if err != nil {
			t.Fatalf("udp session %s -> %s: %v", peer, target, err)
		}
		s.udp = c
	}
	t.Cleanup(func() {
		if s.tcp != nil {
			_ = s.tcp.Close()
		}
		if s.udp != nil {
			_ = s.udp.Close()
		}
	})
	if !s.peerTalks() {
		t.Fatalf("%s session %s -> %s carries nothing", proto, peer, target)
	}
	return s
}

// peerTalks sends one message from the peer and reports whether the echo
// came back.
func (s *peerSession) peerTalks() bool {
	if s.tcp != nil {
		if _, err := s.tcp.Write([]byte("p\n")); err != nil {
			return false
		}
		_ = s.tcp.SetReadDeadline(time.Now().Add(cutAfter))
		line, err := s.rd.ReadString('\n')
		return err == nil && line == "p\n"
	}
	if _, err := s.udp.Write([]byte("p")); err != nil {
		return false
	}
	_ = s.udp.SetReadDeadline(time.Now().Add(cutAfter))
	buf := make([]byte, 16)
	n, err := s.udp.Read(buf)
	return err == nil && string(buf[:n]) == "p"
}

// answer echoes, until the session closes, every message the target
// sends: what a workload-first session needs from its peer.
func (s *peerSession) answer() {
	go func() {
		if s.tcp != nil {
			_ = s.tcp.SetReadDeadline(time.Time{})
			for {
				line, err := s.rd.ReadString('\n')
				if err != nil {
					return
				}
				if line == "w\n" {
					_, _ = s.tcp.Write([]byte("w\n"))
				}
			}
		}
		_ = s.udp.SetReadDeadline(time.Time{})
		buf := make([]byte, 16)
		for {
			n, err := s.udp.Read(buf)
			if err != nil {
				return
			}
			if string(buf[:n]) == "w" {
				_, _ = s.udp.Write([]byte("w"))
			}
		}
	}()
}

// sessions opens, for every family and each of its two peers, a
// peer-first and a workload-first session of each protocol, and returns
// them with the workload-first list the target needs, each entry
// `<proto> <peer endpoint>`.
func sessions(t *testing.T, peers func(family) []string) (peerFirst []*peerSession, workloadFirst []string, owner map[string]string) {
	t.Helper()
	owner = map[string]string{}
	for _, f := range families() {
		for _, peer := range peers(f) {
			for _, proto := range []string{"tcp", "udp"} {
				peerFirst = append(peerFirst, openSession(t, proto, peer, f.target))
				wf := openSession(t, proto, peer, f.target)
				wf.answer()
				workloadFirst = append(workloadFirst, proto+" "+wf.local())
				owner[proto+" "+wf.local()] = peer
			}
		}
	}
	return peerFirst, workloadFirst, owner
}

// expectResults reads one RESULT line per workload-first session and
// checks it against cut, which says whether a peer's sessions must be
// cut.
func expectResults(t *testing.T, c *child, owner map[string]string, cut func(peer string) bool) {
	t.Helper()
	for range owner {
		select {
		case line := <-c.results:
			key, got, _ := strings.Cut(strings.TrimSpace(line), " = ")
			peer, ok := owner[key]
			if !ok {
				t.Fatalf("result for an unknown session: %q", line)
			}
			want := "answered"
			if cut(peer) {
				want = "cut"
			}
			if got != want {
				t.Errorf("workload-first %s from %s: %s, want %s", key, peer, got, want)
			}
		case <-time.After(60 * time.Second):
			t.Fatal("timed out waiting for workload-first results")
		}
	}
}

// TestRevocationInNamespace is the parent of the revocation suite.
func TestRevocationInNamespace(t *testing.T) {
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

	child := newChild(t, inNamespace(os.Args[0], "-test.run=^TestNetnsRole$", "-test.v"), "revoke")
	child.expectReady("open")
	peerFirst, workloadFirst, owner := sessions(t, both)
	// One more session from each removed peer, which the target marks with
	// the management and system value before the change.
	var system []*peerSession
	var systemPorts []string
	for _, f := range families() {
		s := openSession(t, "tcp", f.removed, f.target)
		system = append(system, s)
		_, port, _ := net.SplitHostPort(s.local())
		systemPorts = append(systemPorts, port)
	}
	child.say("system " + strings.Join(systemPorts, " "))
	child.say("workload-first " + strings.Join(workloadFirst, ","))
	child.proceed()

	// The removed peer's sessions are cut when it talks; the kept peer's
	// and the system-marked one are not.
	child.expectReady("revoked")
	for _, s := range peerFirst {
		if got := s.peerTalks(); got == removed[s.peer] {
			t.Errorf("peer-first %s from %s answered = %v after the peer was removed", s.proto, s.peer, got)
		}
	}
	for _, s := range system {
		if !s.peerTalks() {
			t.Errorf("the session carrying the management and system value from %s was cut", s.peer)
		}
	}
	child.proceed()
	// ... and when the workload talks.
	child.expectReady("workload")
	expectResults(t, child, owner, func(peer string) bool { return removed[peer] })
	child.proceed()

	// The peer is admitted again, opens new sessions, and is removed and
	// restored while the pass for its removal runs: its sessions survive.
	child.expectReady("readmitted")
	removedOnly := func(f family) []string { return []string{f.removed} }
	peerFirst, workloadFirst, owner = sessions(t, removedOnly)
	child.say("workload-first " + strings.Join(workloadFirst, ","))
	child.proceed()
	child.expectReady("restored")
	for _, s := range peerFirst {
		if !s.peerTalks() {
			t.Errorf("peer-first %s from %s was cut although its permission was restored during the pass", s.proto, s.peer)
		}
	}
	child.proceed()
	child.expectReady("restored-workload")
	expectResults(t, child, owner, func(string) bool { return false })
	child.proceed()
	child.wait()
}

// echoServers are the target's TCP and UDP echo servers. A peer's "p" is
// echoed; a "w", the answer to what the target sent on a workload-first
// session, is handed to whoever waits for it.
type echoServers struct {
	mu      sync.Mutex
	tcp     map[string]net.Conn
	waiting map[string]chan struct{}
	udp     *net.UDPConn
}

func startEchoServers(t *testing.T) *echoServers {
	t.Helper()
	e := &echoServers{tcp: map[string]net.Conn{}, waiting: map[string]chan struct{}{}}
	l, err := net.Listen("tcp", fmt.Sprintf(":%d", portEchoTCP))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			key := "tcp " + c.RemoteAddr().String()
			e.mu.Lock()
			e.tcp[key] = c
			e.mu.Unlock()
			go func() {
				rd := bufio.NewReader(c)
				for {
					line, err := rd.ReadString('\n')
					if err != nil {
						return
					}
					switch line {
					case "p\n":
						_, _ = c.Write([]byte("p\n"))
					case "w\n":
						e.answered(key)
					}
				}
			}()
		}
	}()
	u, err := net.ListenUDP("udp", &net.UDPAddr{Port: portEchoUDP})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = u.Close() })
	e.udp = u
	go func() {
		buf := make([]byte, 16)
		for {
			n, from, err := u.ReadFromUDP(buf)
			if err != nil {
				return
			}
			from = &net.UDPAddr{IP: from.IP.To16(), Port: from.Port}
			if v4 := from.IP.To4(); v4 != nil {
				from.IP = v4
			}
			switch string(buf[:n]) {
			case "p":
				_, _ = u.WriteToUDP([]byte("p"), from)
			case "w":
				e.answered("udp " + from.String())
			}
		}
	}()
	return e
}

func (e *echoServers) answered(key string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if ch, ok := e.waiting[key]; ok {
		close(ch)
		delete(e.waiting, key)
	}
}

// workloadTalks sends one message to the peer of a workload-first session
// and reports whether the peer's answer arrived.
func (e *echoServers) workloadTalks(key string) (bool, error) {
	ch := make(chan struct{})
	e.mu.Lock()
	e.waiting[key] = ch
	conn := e.tcp[key]
	e.mu.Unlock()
	proto, ep, _ := strings.Cut(key, " ")
	if proto == "tcp" {
		if conn == nil {
			return false, fmt.Errorf("no session %s", key)
		}
		if _, err := conn.Write([]byte("w\n")); err != nil {
			return false, nil
		}
	} else {
		addr, err := net.ResolveUDPAddr("udp", ep)
		if err != nil {
			return false, err
		}
		if _, err := e.udp.WriteToUDP([]byte("w"), addr); err != nil {
			return false, nil
		}
	}
	select {
	case <-ch:
		return true, nil
	case <-time.After(cutAfter):
		return false, nil
	}
}

// reportWorkloadFirst runs every workload-first session and prints its
// RESULT line.
func reportWorkloadFirst(t *testing.T, e *echoServers, list []string) {
	t.Helper()
	for _, key := range list {
		ok, err := e.workloadTalks(key)
		if err != nil {
			t.Fatal(err)
		}
		got := "cut"
		if ok {
			got = "answered"
		}
		fmt.Printf("RESULT %s = %s\n", key, got)
	}
}

// echoRules are the two rules admitting peers to the echo servers, and,
// where the kernel has IPv6, the rule admitting neighbor discovery from
// the link, which no session is tracked under.
func echoRules(peers ...string) []wantRule {
	rules := []wantRule{
		{id: ruleEchoTCP, proto: innerwallv1.Protocol_PROTOCOL_TCP, ports: []uint32{portEchoTCP}, peers: peers},
		{id: ruleEchoUDP, proto: innerwallv1.Protocol_PROTOCOL_UDP, ports: []uint32{portEchoUDP}, peers: peers},
	}
	if ipv6Available() {
		rules = append(rules, wantRule{id: ruleNeighbors, proto: innerwallv1.Protocol_PROTOCOL_ICMP, peers: []string{"fe80::/10", "fd99::/64"}})
	}
	return rules
}

// runRevoke is the target of the revocation suite.
func runRevoke(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdin := bufio.NewScanner(os.Stdin)
	// lines reads the parent's lines up to its go, by their first word.
	lines := func() map[string]string {
		out := map[string]string{}
		for stdin.Scan() {
			word, rest, _ := strings.Cut(stdin.Text(), " ")
			if word == "go" {
				return out
			}
			out[word] = rest
		}
		t.Fatal("parent closed stdin")
		return nil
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
	echo := startEchoServers(t)

	dir := os.Getenv(envStateDir)
	table := &conntrack.Table{}
	var hook func(context.Context)
	d := &agentDriver{
		rec: reconcile.New(reconcile.Config{
			Target: reconcile.HostTarget, Runner: nft.ExecRunner{},
			File: reconcile.File{Path: reconcile.FilePath(dir, reconcile.HostTarget)}, MarksPath: nft.MarksPath(dir),
			Table: tableName, NflogGroup: nflogGroup,
			Connections: table, PendingPath: reconcile.PendingPath(dir, reconcile.HostTarget), PassBatch: 1,
			BeforeBatch: func(ctx context.Context) {
				if hook != nil {
					hook(ctx)
				}
			},
		}),
		sets: map[string]heldSet{},
	}
	var all, keptOnly []string
	for _, f := range fams {
		all = append(all, f.removed, f.kept)
		keptOnly = append(keptOnly, f.kept)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pass := func() *innerwallv1.Reconciliation {
		t.Helper()
		rc := d.rec.RunPending(ctx)
		fmt.Printf("pass: %v\n", rc)
		if rc.GetState() != innerwallv1.ReconciliationState_RECONCILIATION_STATE_COMPLETE {
			t.Fatalf("the pass did not complete: %v", rc)
		}
		return rc
	}

	must(d.apply(ctx, enforcedMode, echoRules(all...)...))
	fmt.Println("READY open")
	got := lines()
	systemPorts := strings.Fields(got["system"])
	workloadFirst := strings.Split(got["workload-first"], ",")

	// The connections the parent named carry the management and system
	// value from here on.
	conns, err := table.List(ctx, 0, 0)
	must(err)
	marked := 0
	for _, c := range conns {
		if slices.Contains(systemPorts, fmt.Sprint(c.SrcPort)) {
			must(table.SetMark(ctx, c, nft.SystemIndex<<nft.MarkShift, nft.MarkMask))
			marked++
		}
	}
	if marked != len(fams) {
		t.Fatalf("marked %d connections with the management and system value, want %d", marked, len(fams))
	}

	// The removed peers leave the rules' sets: a membership change, as
	// retirement makes in every peer set that held the workload.
	must(d.apply(ctx, enforcedMode, echoRules(keptOnly...)...))
	rc := pass()
	// Per family the removed peer holds two sessions of each protocol, and
	// so does the kept one.
	var perFamily uint64
	for range fams {
		perFamily++
	}
	if rc.GetRevoked() != 4*perFamily || rc.GetSkippedSystem() != perFamily || rc.GetRetained() != 4*perFamily {
		t.Fatalf("pass counts = %v", rc)
	}
	listing, err := (nft.ExecRunner{}).List(ctx, tableName)
	must(err)
	if !strings.Contains(listing, "innerwall revoked") {
		t.Fatalf("no revoked refusal in the enforced chain:\n%s", listing)
	}
	fmt.Println("READY revoked")
	lines()
	reportWorkloadFirst(t, echo, workloadFirst)
	conns, err = table.List(ctx, 0, 0)
	must(err)
	for _, c := range conns {
		if slices.Contains(systemPorts, fmt.Sprint(c.SrcPort)) && nft.RuleIndex(c.Mark) != nft.SystemIndex {
			t.Fatalf("a connection carrying the management and system value was changed: %#x", c.Mark)
		}
	}
	fmt.Println("READY workload")
	lines()

	// Admitted again: every revoked entry is deleted by its id.
	must(d.apply(ctx, enforcedMode, echoRules(all...)...))
	if rc := pass(); rc.GetDeletionsSucceeded() == 0 || rc.GetDeletionsFailed() != 0 {
		t.Fatalf("readmission deleted no revoked entry: %v", rc)
	}
	fmt.Println("READY readmitted")
	got = lines()
	workloadFirst = strings.Split(got["workload-first"], ",")

	// Removed, and restored before the pass's second batch.
	batches, restored := 0, false
	hook = func(ctx context.Context) {
		batches++
		if batches == 2 && !restored {
			restored = true
			must(d.apply(ctx, enforcedMode, echoRules(all...)...))
		}
	}
	must(d.apply(ctx, enforcedMode, echoRules(keptOnly...)...))
	pass()
	hook = nil
	if !restored {
		t.Fatal("the permission was not restored during the pass")
	}
	for _, c := range mustList(t, table) {
		if nft.RuleIndex(c.Mark) == nft.RevokedIndex {
			t.Fatalf("a connection is still revoked after its permission was restored: %+v", c)
		}
	}
	fmt.Println("READY restored")
	lines()
	reportWorkloadFirst(t, echo, workloadFirst)
	fmt.Println("READY restored-workload")
	lines()
}

func mustList(t *testing.T, table *conntrack.Table) []conntrack.Conn {
	t.Helper()
	conns, err := table.List(context.Background(), 0, 0)
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	return conns
}
