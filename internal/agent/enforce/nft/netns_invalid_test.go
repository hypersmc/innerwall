//go:build netns

package nft_test

// The invalid-packet suite (issue #324): a packet that belongs to no
// connection keeps its verdict and stays out of the flow evidence. In
// the same topology as the rest of the network-namespace suite, the
// policy admits the peer to the allowed port over TCP, and the peer
// sends that port a segment connection tracking classes as invalid. It
// matches the admitting rule's addresses and port, but no rule can
// admit it: the marking accept reads the connection mark first, and a
// packet with no connection entry has none, so the kernel ends that rule
// before its accept. Unless the chain gives such a packet its verdict
// ahead of the per-rule accepts, it reaches the terminal rule, which
// logs it, and the collector records a blocked or would-block
// connection from a peer the policy admits, on the port it admits.
//
// Under enforcement the packet is dropped and under simulation accepted,
// exactly as before, and in neither mode is anything recorded for it.
// An untracked packet no rule admits is still logged in both modes: it
// is not invalid, and the terminal rule records it on purpose.

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nolateral/nolateral/internal/agent/collect"
	"github.com/nolateral/nolateral/internal/agent/collect/conntrack"
	"github.com/nolateral/nolateral/internal/agent/collect/nflog"
	"github.com/nolateral/nolateral/internal/agent/enforce/nft"
	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

// invalidSourcePort is the source port of the crafted segment; no socket
// on either side holds it.
const invalidSourcePort = 40404

// tcpHeaderLen is the crafted segment's length: a TCP header with no
// options and no payload.
const tcpHeaderLen = 20

// TestInvalidPacketInNamespace is the parent of the invalid-packet test.
// In each mode the peer sends one segment that belongs to no connection
// to the port the policy admits it to, then one untracked ICMP echo,
// which no rule admits and which therefore reaches the terminal rule.
// The echo's record is the witness that the log path is live and has
// delivered everything logged before it.
func TestInvalidPacketInNamespace(t *testing.T) {
	_, inNamespace := namespace(t)
	child := newChild(t, inNamespace(os.Args[0], "-test.run=^TestNetnsRole$", "-test.v"), "invalid")
	child.expectReady("enforced")
	sendInvalid(t, peerIP, portAllowed)
	expectEcho(t, peerIP, 1, false)
	child.proceed()
	child.expectReady("simulation")
	sendInvalid(t, peerIP, portAllowed)
	expectEcho(t, peerIP, 2, true)
	child.proceed()
	child.wait()
}

// sendInvalid sends, from a local address to the target's port, one bare
// TCP segment with RST and ACK set that belongs to no connection: 40
// bytes on the wire, a 20-byte IP header and a 20-byte TCP header.
//
// RST is chosen because connection tracking classes it invalid whatever
// the host's settings. A bare ACK is not a reliable choice: under loose
// pickup (net.netfilter.nf_conntrack_tcp_loose, on by default) the
// tracker takes an ACK with no connection as the middle of one and
// creates an entry for it, so the packet is new, not invalid, and the
// admitting rule marks and accepts it. A segment with RST set indexes the
// tracker's RST transitions before any other flag, and from no
// connection that transition is to invalid, with or without loose
// pickup. That holds on every kernel the suite and the release gate run
// on; nothing here depends on a setting only one of them has. The
// checksum is correct, so the packet is invalid for its state alone.
func sendInvalid(t *testing.T, local string, port uint16) {
	t.Helper()
	c, err := net.ListenPacket("ip4:tcp", local)
	if err != nil {
		t.Fatalf("opening a raw TCP socket on %s: %v", local, err)
	}
	defer func() { _ = c.Close() }()
	src, dst := netip.MustParseAddr(local).As4(), netip.MustParseAddr(targetIP).As4()
	seg := make([]byte, tcpHeaderLen)
	binary.BigEndian.PutUint16(seg[0:2], invalidSourcePort)
	binary.BigEndian.PutUint16(seg[2:4], port)
	binary.BigEndian.PutUint32(seg[4:8], 0x1e1e0001)
	binary.BigEndian.PutUint32(seg[8:12], 0x1e1e0002)
	seg[12] = 5 << 4 // data offset: five words, no options
	seg[13] = 0x14   // RST and ACK
	// Window, checksum and urgent pointer start at zero.
	pseudo := make([]byte, 0, 12+tcpHeaderLen)
	pseudo = append(pseudo, src[:]...)
	pseudo = append(pseudo, dst[:]...)
	pseudo = append(pseudo, 0, 6, 0, tcpHeaderLen)
	pseudo = append(pseudo, seg...)
	var sum uint32
	for i := 0; i+1 < len(pseudo); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(pseudo[i:]))
	}
	for sum > 0xffff {
		sum = sum>>16 + sum&0xffff
	}
	binary.BigEndian.PutUint16(seg[16:18], ^uint16(sum))
	if _, err := c.WriteTo(seg, &net.IPAddr{IP: net.ParseIP(targetIP)}); err != nil {
		t.Fatalf("sending the invalid segment from %s: %v", local, err)
	}
}

// tcpInSegs reads the TCP segments this namespace's stack has received,
// from /proc/net/snmp: a segment the chain drops never reaches the stack,
// and one it accepts does, whether or not a socket wants it.
func tcpInSegs(t *testing.T) uint64 {
	t.Helper()
	data, err := os.ReadFile("/proc/net/snmp")
	if err != nil {
		t.Fatal(err)
	}
	var rows [][]string
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "Tcp:") {
			rows = append(rows, strings.Fields(line))
		}
	}
	if len(rows) != 2 || len(rows[0]) != len(rows[1]) {
		t.Fatalf("no Tcp header and values in /proc/net/snmp:\n%s", data)
	}
	for i, name := range rows[0] {
		if name == "InSegs" {
			n, err := strconv.ParseUint(rows[1][i], 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
	}
	t.Fatalf("no InSegs in /proc/net/snmp:\n%s", data)
	return 0
}

var counterPackets = regexp.MustCompile(`counter packets (\d+) `)

// invalidLineCount returns the packets the chain's invalid line has
// counted, or -1 when the chain holds no such line.
func invalidLineCount(ctx context.Context, t *testing.T) int {
	t.Helper()
	listing, err := (nft.ExecRunner{}).List(ctx, tableName)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(listing, "\n") {
		if !strings.Contains(line, "comment \"nolateral invalid\"") {
			continue
		}
		m := counterPackets.FindStringSubmatch(line)
		if m == nil {
			t.Errorf("the invalid line counts nothing: %q", line)
			return -1
		}
		n, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	return -1
}

// runInvalid is the target of the invalid-packet test. Failures after the
// witness are reported with Errorf, so one run shows every mode's result.
func runInvalid(t *testing.T) {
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
	// ICMP untracked, as in the untracked-traffic test: the witness is an
	// untracked packet no rule admits, which must still be logged.
	if err := (nft.ExecRunner{}).Apply(ctx, notrackScript); err != nil {
		t.Fatalf("installing the notrack table: %v", err)
	}
	agent := newAgentDriver(nil)
	if _, err := agent.rec.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	store := agent.rec
	// Both sources, as the daemon runs them: neither may record the
	// invalid packet, by the log or by a connection-tracking event.
	obs := &observed{}
	sources := collect.Sources{
		&conntrack.Source{Classify: store.Classify},
		&nflog.Source{Group: nflogGroup, Decide: store.TerminalDecision},
	}
	go func() { _ = sources.Run(ctx, obs.add) }()
	time.Sleep(300 * time.Millisecond) // let both subscriptions register

	peer := netip.MustParseAddr(peerIP)
	invalid := func(o collect.Observation) bool {
		return o.Src == peer && o.Protocol == nolateralv1.Protocol_PROTOCOL_TCP && o.DstPort == portAllowed
	}

	for _, phase := range []struct {
		name     string
		mode     nolateralv1.EnforcementMode
		decision nolateralv1.PolicyDecision
		// delivered is whether the chain's verdict on the invalid
		// segment lets it reach the stack: dropped enforced, accepted in
		// simulation, as before the chain gave it a line of its own.
		delivered bool
	}{
		{"enforced", nolateralv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED, nolateralv1.PolicyDecision_POLICY_DECISION_BLOCKED, false},
		{"simulation", nolateralv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION, nolateralv1.PolicyDecision_POLICY_DECISION_WOULD_BLOCK, true},
	} {
		if err := agent.apply(ctx, phase.mode, ruleAFor(peerIP)); err != nil {
			t.Fatal(err)
		}
		before := tcpInSegs(t)
		obs.mu.Lock()
		seen := len(obs.obs)
		obs.mu.Unlock()
		fmt.Println("READY " + phase.name)
		waitGo()

		// The witness: the untracked echo the peer sent after the invalid
		// segment reached the terminal rule and was recorded. The log
		// group delivers in order; the pause covers a segment still in
		// another CPU's backlog when the echo was logged.
		obs.waitFor(t, phase.name+": the untracked echo no rule admits recorded", func(o collect.Observation) bool {
			return o.Src == peer && o.Protocol == nolateralv1.Protocol_PROTOCOL_ICMP && o.Decision == phase.decision
		})
		time.Sleep(500 * time.Millisecond)

		obs.mu.Lock()
		for _, o := range obs.obs[seen:] {
			if invalid(o) {
				t.Errorf("%s: the invalid segment from the admitted peer was recorded: %+v", phase.name, o)
			}
		}
		obs.mu.Unlock()

		delivered := tcpInSegs(t) > before
		if delivered != phase.delivered {
			t.Errorf("%s: the invalid segment reached the stack = %v, want %v", phase.name, delivered, phase.delivered)
		}
		if n := invalidLineCount(ctx, t); n < 1 {
			t.Errorf("%s: the chain's invalid line counted %d packets, want the segment (-1: no such line)", phase.name, n)
		}
	}
}
