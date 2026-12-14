// Package nft is the Linux enforcement backend: it installs a target's
// inbound state into one nftables table this agent owns, and never touches
// state outside that table (ADR-0003, ADR-0020, ADR-0024).
//
// The applier works on its own model of that state (Inbound): rules that
// reference sets by id, and sets that carry their members and a
// generation. The desired-state path (agent/reconcile) builds it straight
// from segments and sets; nothing here knows the wire's shape.
//
// The table holds a layout marker in its comment, a generation map, the
// sets, and one base chain on the input hook. Each model set is one kernel
// set per address family, named from the set id: host addresses go in
// plain sets, and only prefixes go in interval sets. The generation map,
// GenerationMap, records each installed set's generation under its id; it
// is written in the same transaction as the set it describes, and it is
// what the agent reads back to say which generation of each set the
// kernel holds, so that answer survives a crash and never comes from the
// agent's memory. The chain accepts loopback; when enforced, refuses
// every packet of a connection carrying the revoked value, logging it as
// the terminal rule does; accepts established and related traffic; gives
// a packet that connection tracking classes as invalid its verdict,
// unlogged (InvalidComment); then for every rule, every set it references
// and every
// address family accepts what the rule permits (source in the set, the
// rule's protocol and ports) while marking the connection with the rule's
// one stable value from the Allocator, admitting the same traffic unmarked
// when the kernel does not track it; every rule comment carries the rule
// id and value, so `nft list ruleset` reads back to authored rules. The
// chain ends in a terminal rule that decides what the policy did not
// permit: in enforced mode it logs the packet and drops it; in simulation
// mode it logs the packet, marks the connection as one enforcement would
// have dropped, and accepts it. The terminal rule, the invalid line and
// the revoked refusal are the three lines that differ between the two
// modes; everything else is identical, so a simulation verdict is
// evidence about exactly the ruleset enforcement would install for a new
// connection.
//
// The table is changed in place. An activation is one `nft -f`
// transaction that touches the chain, the sets it references and the
// generation map, and nothing else in the table: sets are added, element
// changes are made, the chain is flushed and refilled, sets no longer
// referenced are deleted, and the map entries of every changed set are
// replaced. A change of membership alone is element additions and
// deletions plus the map entries, and leaves the chain untouched. The
// table is built whole, in one transaction, in two cases only: when it is
// absent (a start after a reboot, an apply after the local kill switch),
// and once when the installed table carries no generation map or another
// layout marker (a table of a layout this package does not install). A transaction the kernel refuses leaves the ruleset exactly as
// it was.
//
// The desired-state path also records, in a second map, DirectionMap,
// each direction's activated revision, mode and activation instant,
// written by PlanActivation in the activation's own transaction and read
// back by Inspect, so effective state is read from the kernel.
//
// Visibility mode installs no sets and no verdict: beside the layout
// marker and an empty generation map, the table holds one base chain on
// the input hook, ObserveChainName, whose one rule counts and accepts each
// new inbound connection. The kernel registers its connection tracking
// hooks in a network namespace only once a loaded ruleset references
// connection tracking, so without that rule a host on which nothing else
// does would track nothing, and the agent, which observes through
// connection tracking, would observe nothing. The chain accepts under a
// policy of accept, and an accept in one base chain never skips another,
// so it decides nothing: traffic is observed, never blocked (ADR-0001,
// ADR-0020). Nothing in it logs, so the log source has nothing to report
// in visibility; it observes what enforcement drops and what simulation
// would have, and nothing else.
package nft

import (
	"errors"
	"fmt"
	"strings"

	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

// DefaultTable is the name of the owned table.
const DefaultTable = "nolateral"

// DefaultNflogGroup is the netlink log group the terminal rule logs to.
const DefaultNflogGroup uint16 = 200

// ChainName is the one base chain in an enforced or simulated table.
const ChainName = "inbound"

// ObserveChainName is the one base chain in a visibility table.
const ObserveChainName = "observe"

// Priority is the input-hook priority of either chain, as nft spells it: ten
// after the conventional filter priority, so that a host's own filter
// chains run first and their verdict on traffic they reject stands. An
// accept in one base chain never skips another, so both this chain and
// the host's must accept a packet for it to be delivered; a drop in
// either is final. That is the coexistence stance: the agent adds
// constraints and removes none (ADR-0003).
const Priority = "filter + 10"

// The agent claims one sixteen-bit region of the 32-bit connection mark,
// bits 16 through 31, and nothing outside it. Every write the ruleset
// makes keeps the other sixteen bits as they were, and every read the
// collector makes looks only at the region, so a host that already uses
// the connection mark for something else in the low bits keeps working
// and its marks survive ours (ADR-0020).
const (
	// MarkShift is the position of the region's lowest bit.
	MarkShift = 16
	// MarkMask selects the region.
	MarkMask uint32 = 0xffff0000
	// ForeignMask selects the bits the agent never writes.
	ForeignMask uint32 = 0x0000ffff
	// Three region values are reserved and never given to a rule
	// (ADR-0024 decision 13). Marks attribute and never authorize; the
	// revoked value only denies.
	//
	// WouldBlockIndex is the region value the simulation terminal rule
	// sets: the connection is one enforcement would have dropped.
	WouldBlockIndex uint32 = 0xffff
	// SystemIndex marks management and system connections. Nothing writes
	// it yet; the reconciliation pass never touches a connection carrying
	// it.
	SystemIndex uint32 = 0xfffe
	// RevokedIndex marks a connection policy no longer admits: the
	// reconciliation pass writes it, and an enforced chain refuses every
	// packet on such a connection ahead of the established accept.
	RevokedIndex uint32 = 0xfffd
	// MaxRules is how many rules one policy can carry, one region value
	// each, from 1 up to the first reserved value: 65,532.
	MaxRules = int(RevokedIndex) - 1
)

// WouldBlockMark is the region value of a would-block connection, in
// place: the mark with all region bits set and the foreign bits clear.
const WouldBlockMark uint32 = WouldBlockIndex << MarkShift

// RevokedMark is the revoked value in place, the foreign bits clear.
const RevokedMark uint32 = RevokedIndex << MarkShift

// Reserved reports whether a region value is one no rule is given.
func Reserved(index uint32) bool { return index >= RevokedIndex }

// RuleMark returns the mark value, in place, of region value index (from
// 1, as the Allocator hands them out), with the foreign bits clear.
func RuleMark(index uint32) uint32 { return index << MarkShift }

// RuleIndex reads the region out of a connection mark: the value of the
// rule that accepted the connection, a reserved value, or 0 when the agent
// never marked it. The foreign bits are ignored.
func RuleIndex(mark uint32) uint32 { return (mark & MarkMask) >> MarkShift }

// ErrTooManyRules is returned when a policy has more rules than the mark
// region can number.
var ErrTooManyRules = errors.New("nft: policy has more rules than the connection-mark region can number")

// ErrUnallocatedRule is returned for a rule the mark allocation gives no
// value. The reconciler allocates every rule before modeling it, so it is a
// defect, refused before the kernel sees it.
var ErrUnallocatedRule = errors.New("nft: rule has no allocated connection-mark value")

// LogPrefix is the prefix on every logged packet.
const LogPrefix = "nolateral "

// InvalidComment is the comment on the chain's invalid line, which gives
// a packet that connection tracking classes as invalid its verdict
// without logging it.
const InvalidComment = "nolateral invalid"

// Options parameterize a rendering.
type Options struct {
	// Table is the owned table's name; DefaultTable when empty.
	Table string
	// NflogGroup is the log group; DefaultNflogGroup when zero.
	NflogGroup uint16
}

func (o Options) table() string {
	if o.Table != "" {
		return o.Table
	}
	return DefaultTable
}

func (o Options) group() uint16 {
	if o.NflogGroup != 0 {
		return o.NflogGroup
	}
	return DefaultNflogGroup
}

// LayoutMarker is the owned table's comment, which names the layout this
// package installs: a generation map, sets named from set ids, host
// addresses in plain sets. A table whose comment is anything else, or
// none, is of another layout, and the next apply builds the table whole,
// once.
const LayoutMarker = "nolateral layout 2"

// GenerationMap is the map in the owned table that records the generation
// of every installed set. Its key is the set id's 128 bits as four 32-bit
// words, most significant first, and its value the generation's 64 bits as
// two, high then low: `nft list` prints an entry as
// `0x0123abcd . 0x… . 0x… . 0x… : 0x00000000 . 0x00000007`, which reads
// back to set 0123abcd… at generation 7.
const GenerationMap = "generations"

// generationMapType is the map's declared type: words of the integer type
// nft calls mark, the only fixed-width integer it can declare a map with
// in every version the agent supports.
const generationMapType = "mark . mark . mark . mark : mark . mark"

// SetName returns the name of the kernel set holding one address family
// of the set with id.
func SetName(setID string, v6 bool) string {
	if v6 {
		return "s_" + setID + "_v6"
	}
	return "s_" + setID + "_v4"
}

// chainOf names the base chain a state of mode installs.
func chainOf(mode nolateralv1.EnforcementMode) string {
	if carriesSets(mode) {
		return ChainName
	}
	return ObserveChainName
}

// chainSpec is a base chain's declaration: the input hook at Priority,
// policy accept.
func chainSpec() string {
	return fmt.Sprintf("type filter hook input priority %s; policy accept;", Priority)
}

// RenderFull returns the script that builds the owned table whole as in,
// as one transaction: the table is declared (a no-op when it exists),
// deleted, and created with the layout marker, the generation map holding
// every set's generation, the sets and the chain. The kernel holds either
// what it held before or this table, never a mixture. It is used only when
// the table is absent or of another layout; every other change is made in
// place (Plan).
func RenderFull(in *Inbound, opts Options) (string, error) {
	if err := in.Validate(); err != nil {
		return "", err
	}
	table := opts.table()
	var b strings.Builder
	fmt.Fprintf(&b, "table inet %s {}\n", table)
	fmt.Fprintf(&b, "delete table inet %s\n", table)
	fmt.Fprintf(&b, "table inet %s {\n", table)
	fmt.Fprintf(&b, "\tcomment %q\n", LayoutMarker)
	fmt.Fprintf(&b, "\tmap %s {\n\t\ttype %s\n", GenerationMap, generationMapType)
	if len(in.Sets) > 0 {
		entries := make([]string, 0, len(in.Sets))
		for _, s := range in.Sets {
			entries = append(entries, generationKey(s.ID)+" : "+generationValue(s.Generation))
		}
		fmt.Fprintf(&b, "\t\telements = { %s }\n", strings.Join(entries, ", "))
	}
	b.WriteString("\t}\n")
	for _, s := range in.Sets {
		v4, v6 := byFamily(s.Members)
		writeSetBlock(&b, SetName(s.ID, false), "ipv4_addr", s.Type, v4)
		writeSetBlock(&b, SetName(s.ID, true), "ipv6_addr", s.Type, v6)
	}
	fmt.Fprintf(&b, "\tchain %s {\n", chainOf(in.Mode))
	fmt.Fprintf(&b, "\t\t%s\n", chainSpec())
	for _, r := range chainRules(in, opts.group()) {
		fmt.Fprintf(&b, "\t\t%s\n", r)
	}
	b.WriteString("\t}\n}\n")
	return b.String(), nil
}

func writeSetBlock(b *strings.Builder, name, kind string, t ElementType, elements []string) {
	fmt.Fprintf(b, "\tset %s {\n\t\ttype %s\n", name, kind)
	if t == ElementPrefixes {
		b.WriteString("\t\tflags interval\n")
	}
	if len(elements) > 0 {
		fmt.Fprintf(b, "\t\telements = { %s }\n", strings.Join(elements, ", "))
	}
	b.WriteString("\t}\n")
}

// setSpec is the body of an `add set` command for one family of a set.
func setSpec(kind string, t ElementType) string {
	if t == ElementPrefixes {
		return fmt.Sprintf("{ type %s; flags interval; }", kind)
	}
	return fmt.Sprintf("{ type %s; }", kind)
}

// chainRules returns the chain's rules in order, as nft statements.
func chainRules(in *Inbound, group uint16) []string {
	if !carriesSets(in.Mode) {
		// Visibility decides nothing. The one rule exists to reference
		// connection tracking, which is what makes the kernel track
		// connections in this namespace at all; it accepts, and the chain's
		// policy is accept, so no packet is dropped or altered.
		return []string{"ct state new counter accept comment \"nolateral observation visibility\""}
	}
	rules := []string{"iif \"lo\" accept"}
	if in.Mode == nolateralv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED {
		// A connection the reconciliation pass revoked is refused, every
		// packet, ahead of the established accept, with the terminal
		// rule's log and drop, so traffic cut by revocation reaches the
		// flow evidence as blocked attempts. The match reads the region
		// alone; nothing is evaluated again (ADR-0024 decisions 11, 13).
		rules = append(rules, revokedRule(group))
	}
	// Established and related traffic is accepted before any per-rule
	// accept. With inbound-only scope (ADR-0010) this is what makes it
	// impossible for the agent to sever its own control-plane stream: that
	// stream is an outbound connection the agent initiated, its return
	// traffic is established, the reconciliation pass never revokes a
	// connection this host originated, and nothing after this line can
	// touch it.
	rules = append(rules, "ct state established,related accept", invalidRule(in.Mode))
	for _, r := range in.Rules {
		match := l4Match(r)
		for _, id := range r.Sets {
			rules = append(rules, admit("ip", SetName(id, false), match.v4, r.ID, r.Mark)...)
			rules = append(rules, admit("ip6", SetName(id, true), match.v6, r.ID, r.Mark)...)
		}
	}
	switch in.Mode {
	case nolateralv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED:
		rules = append(rules, fmt.Sprintf("log prefix \"%s\" group %d drop comment \"nolateral terminal enforced\"", LogPrefix, group))
	case nolateralv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION:
		// The log and the counter come before the mark write. A packet
		// with no connection entry ends the rule at the mark write's
		// read of the connection mark, so it is logged and counted
		// first, then falls to the chain's policy, which is accept: the
		// same verdict. The only such packets that reach this rule are
		// untracked ones no rule admitted, and recording them is
		// deliberate: they are traffic the policy did not permit.
		// Packets classed invalid never get here (invalidRule).
		rules = append(rules, fmt.Sprintf("log prefix \"%s\" group %d counter ct mark set (ct mark & 0x%08x) | 0x%08x accept comment \"nolateral terminal simulation\"", LogPrefix, group, ForeignMask, WouldBlockMark))
	case nolateralv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY, nolateralv1.EnforcementMode_ENFORCEMENT_MODE_UNSPECIFIED:
		// Handled above.
	}
	return rules
}

// invalidRule is the line, directly after the established accept, that
// gives a packet connection tracking classes as invalid its verdict: a
// packet that belongs to no connection and starts none, such as a late
// segment of a connection already closed or one outside the window. It
// is not a connection, so it must not be counted as one. Without this
// line it would match a rule's addresses and ports and still fall
// through, because the marking accept reads the connection mark and the
// kernel ends the rule for a packet with no entry; the untracked accept
// does not match it either, since it is invalid, not untracked. It would
// reach the terminal rule, be logged, and be recorded as a blocked or
// would-block connection, against a peer the policy may well admit.
//
// The line changes no packet's verdict in any mode. Enforced, such a
// packet was dropped by the terminal rule and is dropped here; in
// simulation the terminal rule's mark write ended it and the chain's
// policy accepted it, and it is accepted here. Only the log is gone. The
// counter lets `nft list` show how many such packets a host sees; the
// agent never reads rules back, and an activation refills the chain, so
// it takes no part in any comparison. Untracked traffic is not invalid
// and does not match: an untracked packet no rule admits still reaches
// the terminal rule and is logged. A revoked connection has an entry, so
// it is not invalid either, and the revoked refusal ahead of the
// established accept still sees it first.
func invalidRule(mode nolateralv1.EnforcementMode) string {
	verdict := "accept"
	if mode == nolateralv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED {
		verdict = "drop"
	}
	return fmt.Sprintf("ct state invalid counter %s comment %q", verdict, InvalidComment)
}

// revokedRule is the enforced chain's refusal of a revoked connection.
func revokedRule(group uint16) string {
	return fmt.Sprintf("ct mark & 0x%08x == 0x%08x log prefix \"%s\" group %d drop comment \"nolateral revoked\"", MarkMask, RevokedMark, LogPrefix, group)
}

// admit renders one rule's two accepts for one set and address family.
// The marking accept writes the rule's value into the connection mark,
// keeping the foreign bits: (ct mark & foreign) | ours. That write reads
// the connection mark, and a packet the kernel does not track (IPv6
// neighbor discovery is never tracked, and a host's own notrack rules
// exempt more) has none to read: the kernel ends the rule there, before
// its accept, and the packet would fall through to the terminal rule. So
// the untracked accept comes first, with the same match and no connection
// step: such a packet is admitted unmarked, and tracked traffic, which it
// never matches, is marked exactly as before. Untracked traffic leaves no
// connection to attribute, so admitting it records nothing. A rule that
// references several sets renders one such pair per set and family, every
// one writing the rule's one value.
func admit(family, set, match, ruleID string, index uint32) []string {
	return []string{
		fmt.Sprintf("%s saddr @%s %s ct state untracked accept comment \"nolateral rule %s untracked\"", family, set, match, ruleID),
		fmt.Sprintf("%s saddr @%s %s ct mark set (ct mark & 0x%08x) | 0x%08x accept comment \"nolateral rule %s mark %d\"", family, set, match, ForeignMask, RuleMark(index), ruleID, index),
	}
}

// carriesSets reports whether the table a state of mode installs holds
// sets and rules. Enforced and simulated tables do; a visibility table,
// which is also what an unspecified mode renders, holds only the
// observation chain. It is the one place that says so.
func carriesSets(mode nolateralv1.EnforcementMode) bool {
	switch mode {
	case nolateralv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED, nolateralv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION:
		return true
	case nolateralv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY, nolateralv1.EnforcementMode_ENFORCEMENT_MODE_UNSPECIFIED:
		return false
	default:
		return false
	}
}

// RenderTeardown returns the script that deletes the owned table and
// nothing else: the local kill switch (ADR-0011).
func RenderTeardown(opts Options) string {
	return fmt.Sprintf("table inet %s {}\ndelete table inet %s\n", opts.table(), opts.table())
}

// generationKey renders a set id as the generation map's key. The id is
// validated (32 lowercase hexadecimal characters) before it gets here.
func generationKey(id string) string {
	return "0x" + id[0:8] + " . 0x" + id[8:16] + " . 0x" + id[16:24] + " . 0x" + id[24:32]
}

// generationValue renders a generation as the generation map's value.
func generationValue(gen uint64) string {
	return fmt.Sprintf("0x%08x . 0x%08x", uint32(gen>>32), uint32(gen)) //nolint:gosec // the two halves of the generation, by construction
}

type l4 struct{ v4, v6 string }

// l4Match renders a rule's protocol and ports. No ports means every port
// of the protocol; ICMP has none and matches the family's ICMP protocol.
func l4Match(r Rule) l4 {
	switch r.Protocol {
	case nolateralv1.Protocol_PROTOCOL_TCP:
		m := ports("tcp", r.Ports)
		return l4{m, m}
	case nolateralv1.Protocol_PROTOCOL_UDP:
		m := ports("udp", r.Ports)
		return l4{m, m}
	case nolateralv1.Protocol_PROTOCOL_ICMP:
		return l4{"meta l4proto icmp", "meta l4proto ipv6-icmp"}
	case nolateralv1.Protocol_PROTOCOL_UNSPECIFIED:
		fallthrough
	default:
		// Unrenderable protocol: a match no packet satisfies rather than
		// one every packet satisfies.
		return l4{"meta l4proto 255", "meta l4proto 255"}
	}
}

// ports renders a transport match: every port of the protocol when no
// range is given, else the listed ports and ranges.
func ports(proto string, ranges []PortRange) string {
	if len(ranges) == 0 {
		return "meta l4proto " + proto
	}
	parts := make([]string, 0, len(ranges))
	for _, p := range ranges {
		if p.Start == p.End {
			parts = append(parts, fmt.Sprint(p.Start))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", p.Start, p.End))
		}
	}
	return proto + " dport { " + strings.Join(parts, ", ") + " }"
}
