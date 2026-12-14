package nft

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

var update = flag.Bool("update", false, "rewrite the golden files from the current rendering")

const (
	ruleWeb = "0191e5c0-0000-7000-8000-000000000001/tcp"
	ruleDNS = "0191e5c0-0000-7000-8000-000000000002/udp"
	rulePng = "0191e5c0-0000-7000-8000-000000000003/icmp"
)

func multiRule(mode nolateralv1.EnforcementMode) *nolateralv1.WorkloadPolicy {
	return &nolateralv1.WorkloadPolicy{Version: 7, Mode: mode, InboundRules: []*nolateralv1.ResolvedRule{
		// Deliberately out of canonical order, with a duplicate peer and an
		// unmasked prefix: the rendering canonicalizes first.
		{RuleId: rulePng, Protocol: nolateralv1.Protocol_PROTOCOL_ICMP, PeerCidrs: []string{"10.0.0.0/8", "fd00::/64"}},
		{RuleId: ruleWeb, Protocol: nolateralv1.Protocol_PROTOCOL_TCP, PeerCidrs: []string{"10.0.0.20/32", "10.0.0.20", "fd00::20/128", "192.168.1.7/24"}, Ports: []*nolateralv1.PortRange{{Start: 443, End: 443}, {Start: 8000, End: 8010}, {Start: 80, End: 80}}},
		{RuleId: ruleDNS, Protocol: nolateralv1.Protocol_PROTOCOL_UDP, PeerCidrs: []string{"10.0.0.0/24"}, Ports: []*nolateralv1.PortRange{{Start: 53, End: 53}}},
	}}
}

// model models policy with a fresh allocation, which numbers rules in
// canonical order from 1, and a fresh adapter, which starts every set at
// generation 1: the numbering every golden file pins.
func model(t *testing.T, policy *nolateralv1.WorkloadPolicy) *Inbound {
	t.Helper()
	marks, err := NewAllocator().Allocate(policy, nil)
	if err != nil {
		t.Fatal(err)
	}
	in, err := NewAdapter().Inbound(policy, marks, nil)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

// render renders the full build of policy's model.
func render(t *testing.T, policy *nolateralv1.WorkloadPolicy, opts Options) string {
	t.Helper()
	script, err := RenderFull(model(t, policy), opts)
	if err != nil {
		t.Fatal(err)
	}
	return script
}

func goldenCases() map[string]*nolateralv1.WorkloadPolicy {
	return map[string]*nolateralv1.WorkloadPolicy{
		"enforced":       multiRule(nolateralv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED),
		"simulation":     multiRule(nolateralv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION),
		"visibility":     multiRule(nolateralv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY),
		"empty-enforced": {Version: 1, Mode: nolateralv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED},
		"no-peers-any-port": {Version: 2, Mode: nolateralv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED, InboundRules: []*nolateralv1.ResolvedRule{
			{RuleId: ruleWeb, Protocol: nolateralv1.Protocol_PROTOCOL_TCP},
		}},
	}
}

// golden compares got with the golden file name, or rewrites it with
// -update.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".nft")
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil { //nolint:gosec // test fixture
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path) //nolint:gosec // test fixture
	if err != nil {
		t.Fatalf("reading golden file: %v (run with -update to create it)", err)
	}
	if got != string(want) {
		t.Fatalf("rendering differs from %s:\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
	}
}

// TestRenderGolden pins the exact full build each policy shape renders
// to. Run with -update to rewrite the files after a deliberate change.
func TestRenderGolden(t *testing.T) {
	for name, policy := range goldenCases() {
		t.Run(name, func(t *testing.T) {
			golden(t, name, render(t, policy, Options{}))
		})
	}
}

// TestSimulationDiffersInThreeLines is the structural statement of the
// simulation contract (ADR-0020 decision 5 as amended, ADR-0024): the
// enforced and simulated renderings of one policy differ in exactly
// three lines, the revoked refusal, which only the enforced chain holds,
// ahead of the established accept, the invalid line, whose verdict is
// the mode's, and the terminal rule; everything else is identical line
// for line, so a simulation verdict is evidence about exactly the
// ruleset enforcement would install for a new connection.
func TestSimulationDiffersInThreeLines(t *testing.T) {
	enforced := strings.Split(render(t, multiRule(nolateralv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED), Options{}), "\n")
	simulated := strings.Split(render(t, multiRule(nolateralv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION), Options{}), "\n")
	if len(enforced) != len(simulated)+1 {
		t.Fatalf("line counts: enforced %d, simulated %d; want the enforced rendering one line longer", len(enforced), len(simulated))
	}
	// The one line only the enforced rendering holds.
	extra := -1
	for i := range simulated {
		if enforced[i] != simulated[i] && strings.Contains(enforced[i], "nolateral revoked") {
			extra = i
			break
		}
	}
	if extra < 0 {
		t.Fatal("the enforced rendering holds no revoked refusal")
	}
	revoked := enforced[extra]
	if !strings.Contains(revoked, "ct mark & 0xffff0000 == 0xfffd0000") || !strings.Contains(revoked, "drop") ||
		!strings.Contains(revoked, "log prefix \"nolateral \" group 200") {
		t.Fatalf("revoked refusal = %q", revoked)
	}
	if strings.TrimSpace(enforced[extra-1]) != "iif \"lo\" accept" || strings.TrimSpace(enforced[extra+1]) != "ct state established,related accept" {
		t.Fatalf("the revoked refusal is not between the loopback accept and the established accept:\n%s", strings.Join(enforced, "\n"))
	}
	rest := append(append([]string{}, enforced[:extra]...), enforced[extra+1:]...)
	var differing []int
	for i := range rest {
		if rest[i] != simulated[i] {
			differing = append(differing, i)
		}
	}
	if len(differing) != 2 {
		t.Fatalf("beside the revoked refusal, differing lines = %v, want exactly two, the invalid line and the terminal rule", differing)
	}
	ei, si := strings.TrimSpace(rest[differing[0]]), strings.TrimSpace(simulated[differing[0]])
	if ei != "ct state invalid counter drop comment \"nolateral invalid\"" || si != "ct state invalid counter accept comment \"nolateral invalid\"" {
		t.Fatalf("invalid lines = %q / %q, want a counted drop enforced and a counted accept simulated", ei, si)
	}
	if strings.TrimSpace(simulated[differing[0]-1]) != "ct state established,related accept" {
		t.Fatalf("the invalid line does not directly follow the established accept:\n%s", strings.Join(simulated, "\n"))
	}
	e, s := rest[differing[1]], simulated[differing[1]]
	if !strings.Contains(e, "drop") || !strings.Contains(e, "nolateral terminal enforced") {
		t.Fatalf("enforced terminal line = %q", e)
	}
	if !strings.Contains(s, "accept") || !strings.Contains(s, "ct mark set (ct mark & 0x0000ffff) | 0xffff0000") || !strings.Contains(s, "nolateral terminal simulation") {
		t.Fatalf("simulation terminal line = %q", s)
	}
	// Both log to the same group before their verdict.
	if !strings.Contains(e, "log prefix \"nolateral \" group 200") || !strings.Contains(s, "log prefix \"nolateral \" group 200") {
		t.Fatalf("terminal lines do not both log: %q / %q", e, s)
	}
}

// TestInvalidLine holds the place and shape of the line that gives a
// packet connection tracking classes as invalid its verdict (issue
// #324): in every table that carries sets, with or without rules, it
// directly follows the established accept and precedes every per-rule
// accept; it counts, never logs and touches no connection state; it
// drops enforced and accepts in simulation, the verdict the terminal
// rule and the chain's policy gave such a packet before; nothing else in
// the chain names the invalid state; and the untracked accepts and the
// terminal rule are untouched, so an untracked packet no rule admits is
// still logged. Visibility holds no such line.
func TestInvalidLine(t *testing.T) {
	for _, mode := range []nolateralv1.EnforcementMode{nolateralv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED, nolateralv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION} {
		for _, c := range []struct {
			name   string
			policy *nolateralv1.WorkloadPolicy
		}{{"rules", multiRule(mode)}, {"no rules", &nolateralv1.WorkloadPolicy{Version: 1, Mode: mode}}} {
			policy := c.policy
			t.Run(mode.String()+"/"+c.name, func(t *testing.T) {
				verdict := "accept"
				if mode == nolateralv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED {
					verdict = "drop"
				}
				want := "ct state invalid counter " + verdict + " comment \"" + InvalidComment + "\""
				script := render(t, policy, Options{})
				lines := strings.Split(script, "\n")
				at := -1
				for i, line := range lines {
					line = strings.TrimSpace(line)
					if strings.Contains(line, "invalid") {
						if line != want || at >= 0 {
							t.Fatalf("line naming the invalid state = %q, want exactly one, %q:\n%s", line, want, script)
						}
						at = i
					}
				}
				if at < 0 {
					t.Fatalf("no invalid line:\n%s", script)
				}
				if strings.TrimSpace(lines[at-1]) != "ct state established,related accept" {
					t.Fatalf("the invalid line does not directly follow the established accept:\n%s", script)
				}
				next := strings.TrimSpace(lines[at+1])
				if !strings.Contains(next, "nolateral rule ") && !strings.Contains(next, "nolateral terminal ") {
					t.Fatalf("the invalid line is followed by %q, want the first per-rule accept or the terminal rule", next)
				}
				for _, line := range lines[:at] {
					if strings.Contains(line, "nolateral rule ") {
						t.Fatalf("a per-rule accept precedes the invalid line:\n%s", script)
					}
				}
			})
		}
	}
	vis := render(t, multiRule(nolateralv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY), Options{})
	if strings.Contains(vis, "invalid") {
		t.Fatalf("the visibility table names the invalid state:\n%s", vis)
	}
}

// TestVisibilityObservesOnly is the structural statement of the
// visibility contract: the table holds one base chain on the input hook
// with a policy of accept and one rule, which references connection
// tracking, so the kernel tracks connections for the agent to observe,
// and accepts. Nothing in it drops, rejects, logs, marks, or reads a set,
// whatever rules the policy carries, and an unspecified mode renders the
// same table.
func TestVisibilityObservesOnly(t *testing.T) {
	script := render(t, multiRule(nolateralv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY), Options{Table: "iwtest", NflogGroup: 7})
	want := "table inet iwtest {}\n" +
		"delete table inet iwtest\n" +
		"table inet iwtest {\n" +
		"\tcomment \"" + LayoutMarker + "\"\n" +
		"\tmap " + GenerationMap + " {\n" +
		"\t\ttype " + generationMapType + "\n" +
		"\t}\n" +
		"\tchain " + ObserveChainName + " {\n" +
		"\t\ttype filter hook input priority " + Priority + "; policy accept;\n" +
		"\t\tct state new counter accept comment \"nolateral observation visibility\"\n" +
		"\t}\n" +
		"}\n"
	if script != want {
		t.Fatalf("visibility rendering:\n%s\nwant:\n%s", script, want)
	}
	_, chain, _ := strings.Cut(script, "\tchain ")
	for _, never := range []string{"drop", "reject", "log", "mark", "set ", "@", "policy drop"} {
		if strings.Contains(chain, never) {
			t.Fatalf("visibility rendering contains %q:\n%s", never, script)
		}
	}
	unspecified := multiRule(nolateralv1.EnforcementMode_ENFORCEMENT_MODE_UNSPECIFIED)
	if got := render(t, unspecified, Options{Table: "iwtest", NflogGroup: 7}); got != script {
		t.Fatalf("unspecified mode renders differently from visibility:\n%s", got)
	}
}

// TestRenderStructure checks the invariants every enforced full build
// has: one transaction (declare, delete, create), the layout marker and
// the generation map, loopback and established accepted and invalid
// packets given their verdict before any rule,
// one kernel set per model set and family, host addresses in plain sets
// and prefixes in interval sets, rules in canonical order carrying the
// rule id and mark in their comment, and the terminal rule last.
func TestRenderStructure(t *testing.T) {
	script := render(t, multiRule(nolateralv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED), Options{Table: "iwtest", NflogGroup: 7})
	lines := strings.Split(strings.TrimSpace(script), "\n")
	if lines[0] != "table inet iwtest {}" || lines[1] != "delete table inet iwtest" || lines[2] != "table inet iwtest {" ||
		lines[3] != "\tcomment \""+LayoutMarker+"\"" || lines[4] != "\tmap "+GenerationMap+" {" {
		t.Fatalf("transaction prologue = %v", lines[:5])
	}
	if !strings.Contains(script, "hook input priority filter + 10; policy accept;") {
		t.Fatal("chain priority or policy missing")
	}
	order := []string{
		`iif "lo" accept`,
		"ct mark & 0xffff0000 == 0xfffd0000 log prefix \"nolateral \" group 7 drop comment \"nolateral revoked\"",
		"ct state established,related accept",
		"ct state invalid counter drop comment \"nolateral invalid\"",
		"nolateral rule " + ruleWeb + " untracked",
		"nolateral rule " + ruleWeb + " mark 1",
		"nolateral rule " + ruleDNS + " untracked",
		"nolateral rule " + ruleDNS + " mark 2",
		"nolateral rule " + rulePng + " untracked",
		"nolateral rule " + rulePng + " mark 3",
		"log prefix \"nolateral \" group 7 drop comment \"nolateral terminal enforced\"",
	}
	last := -1
	for _, want := range order {
		i := strings.Index(script, want)
		if i < 0 || i < last {
			t.Fatalf("%q missing or out of order", want)
		}
		last = i
	}
	for _, c := range []struct {
		rule string
		t    ElementType
	}{{ruleWeb, ElementHosts}, {ruleWeb, ElementPrefixes}, {ruleDNS, ElementPrefixes}, {rulePng, ElementPrefixes}} {
		id := AdapterSetID(c.rule, c.t)
		for _, v6 := range []bool{false, true} {
			kind := "ipv4_addr"
			if v6 {
				kind = "ipv6_addr"
			}
			decl := "set " + SetName(id, v6) + " {\n\t\ttype " + kind + "\n"
			if c.t == ElementPrefixes {
				decl += "\t\tflags interval\n"
			}
			if !strings.Contains(script, decl) {
				t.Fatalf("%s set for %s v6=%v missing or of the wrong kind:\n%s", c.t, c.rule, v6, script)
			}
			if c.t == ElementHosts && strings.Contains(script, decl+"\t\tflags interval") {
				t.Fatalf("host set for %s is an interval set", c.rule)
			}
		}
		if !strings.Contains(script, generationKey(id)+" : "+generationValue(1)) {
			t.Fatalf("generation map has no entry for %s %s", c.rule, c.t)
		}
	}
	if strings.Contains(script, AdapterSetID(ruleDNS, ElementHosts)) || strings.Contains(script, AdapterSetID(rulePng, ElementHosts)) {
		t.Fatalf("a rule with no host peers has a host set:\n%s", script)
	}
	// Canonicalized peers: the host route written bare in its plain set,
	// and the unmasked prefix masked in its interval set.
	if !strings.Contains(script, "elements = { 10.0.0.20 }") || !strings.Contains(script, "elements = { 192.168.1.0/24 }") || !strings.Contains(script, "elements = { fd00::20 }") {
		t.Fatalf("web elements not canonical:\n%s", script)
	}
	if !strings.Contains(script, "tcp dport { 80, 443, 8000-8010 }") {
		t.Fatalf("ports not canonical:\n%s", script)
	}
	if !strings.Contains(script, "meta l4proto icmp") || !strings.Contains(script, "meta l4proto ipv6-icmp") {
		t.Fatalf("icmp match missing:\n%s", script)
	}
	// Every mark write keeps the foreign bits and sets only the region.
	for _, want := range []string{
		"ct mark set (ct mark & 0x0000ffff) | 0x00010000 accept",
		"ct mark set (ct mark & 0x0000ffff) | 0x00020000 accept",
		"ct mark set (ct mark & 0x0000ffff) | 0x00030000 accept",
	} {
		if strings.Count(script, want) < 2 {
			t.Fatalf("%q should appear once per set and family:\n%s", want, script)
		}
	}
	if strings.Contains(script, "ct mark set 0x") || strings.Contains(script, "ct mark set 1") {
		t.Fatalf("an unmasked mark write:\n%s", script)
	}
}

// TestAdmitVerdictIndependentOfConnectionTracking holds the property
// issue #142 broke: a packet the kernel does not track (IPv6 neighbor
// discovery, or anything a host exempts with notrack) has no connection
// mark, a rule that reads one ends at the read, and an admitted packet
// must not fall through to the terminal rule because of it. Every
// marking accept is therefore preceded, directly, by an accept with the
// same match that admits untracked traffic and touches no connection
// state, and no other rule before the terminal one reads it. In both
// modes the terminal rule records before any connection step: the
// enforced one has none, and the simulated one logs and counts before
// its mark write, whose verdict on an untracked packet is the chain's
// policy of accept.
func TestAdmitVerdictIndependentOfConnectionTracking(t *testing.T) {
	for _, mode := range []nolateralv1.EnforcementMode{nolateralv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED, nolateralv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION} {
		t.Run(mode.String(), func(t *testing.T) {
			lines := strings.Split(render(t, multiRule(mode), Options{}), "\n")
			marking, untracked := 0, 0
			for i, line := range lines {
				line = strings.TrimSpace(line)
				switch {
				case strings.Contains(line, "ct state untracked"):
					untracked++
					if strings.Contains(line, "ct mark") || !strings.Contains(line, "ct state untracked accept comment") {
						t.Fatalf("untracked accept touches connection state or is not a plain accept: %q", line)
					}
				case strings.Contains(line, "ct mark set") && !strings.Contains(line, "nolateral terminal"):
					marking++
					prev := strings.TrimSpace(lines[i-1])
					match, _, _ := strings.Cut(line, " ct mark set ")
					if !strings.HasPrefix(prev, match+" ct state untracked accept ") {
						t.Fatalf("marking accept %q is not directly preceded by its untracked accept; got %q", line, prev)
					}
				}
			}
			// Web has a host set and a prefix set, DNS and ping one prefix
			// set each: four sets, two families.
			if marking != 8 || untracked != 8 {
				t.Fatalf("marking accepts = %d, untracked accepts = %d, want one each per set and family", marking, untracked)
			}
			terminal := strings.TrimSpace(lines[len(lines)-4])
			if mode == nolateralv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED {
				if !strings.HasPrefix(terminal, "log ") || strings.Contains(terminal, "ct ") || !strings.Contains(terminal, " drop comment") {
					t.Fatalf("enforced terminal rule = %q, want a log and a drop with no connection step", terminal)
				}
			} else {
				logAt, counterAt, ctAt := strings.Index(terminal, "log "), strings.Index(terminal, " counter "), strings.Index(terminal, " ct ")
				if logAt != 0 || counterAt < 0 || ctAt < counterAt || strings.Count(terminal, " ct ") != 1 {
					t.Fatalf("simulation terminal rule = %q, want log and counter before its one connection step", terminal)
				}
			}
		})
	}
}

// TestMarkWriteMask pins the mask every marking accept writes with: the
// foreign bits, 0x0000ffff, and never anything in the region, beside the
// rule's own value in the region (issue #143). `nft list` reads the
// kernel's (mask, xor) pair back as `ct mark & (mask | value) | value`,
// so an installed rule lists as `& 0x000Nffff | 0x000N0000`; the
// arithmetic part checks that the listed form writes exactly what the
// rendered one does, for every value and any prior mark, so no earlier
// region bits survive either way.
func TestMarkWriteMask(t *testing.T) {
	in := model(t, multiRule(nolateralv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED))
	script, err := RenderFull(in, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range in.Rules {
		want := fmt.Sprintf("ct mark set (ct mark & 0x0000ffff) | 0x%08x accept comment \"nolateral rule %s mark %d\"", RuleMark(r.Mark), r.ID, r.Mark)
		if strings.Count(script, want) != 2*len(r.Sets) {
			t.Fatalf("rule %s: want %q once per set and family:\n%s", r.ID, want, script)
		}
	}
	// Every write masks with the foreign bits; the one other use of the
	// mark is the revoked refusal's read of the region.
	if strings.Count(script, "ct mark set (ct mark & 0x0000ffff)") != 8 || strings.Count(script, "ct mark set") != 8 ||
		strings.Count(script, "ct mark & 0xffff0000 == 0xfffd0000") != 1 {
		t.Fatalf("a mark write masks with something other than the foreign bits:\n%s", script)
	}
	priors := []uint32{0, 0x2a, 0xffff, 0x00010000, 0x00040000, 0x0005002a, 0xfffe0000, 0xffffffff, 0xdeadbeef}
	for index := uint32(1); index <= WouldBlockIndex; index++ {
		v := index << MarkShift
		for _, x := range priors {
			rendered, listed := (x&ForeignMask)|v, (x&(ForeignMask|v))|v
			if rendered != listed || RuleIndex(rendered) != index || rendered&ForeignMask != x&ForeignMask {
				t.Fatalf("value %#x over prior %#x: rendered %#x, listed %#x", v, x, rendered, listed)
			}
		}
	}
}

// TestMarkRegion checks the region arithmetic: a rule's mark occupies
// bits 16 through 31, the foreign bits are never part of a mark the agent
// writes, and reading a mark ignores whatever the foreign bits hold.
func TestMarkRegion(t *testing.T) {
	if RuleMark(1) != 0x00010000 || RuleMark(0xfffc) != 0xfffc0000 || WouldBlockMark != 0xffff0000 || RevokedMark != 0xfffd0000 {
		t.Fatalf("RuleMark(1)=%#x RuleMark(max)=%#x WouldBlockMark=%#x RevokedMark=%#x", RuleMark(1), RuleMark(0xfffc), WouldBlockMark, RevokedMark)
	}
	if RuleMark(1)&ForeignMask != 0 || WouldBlockMark&ForeignMask != 0 || RevokedMark&ForeignMask != 0 {
		t.Fatal("a mark the agent writes touches the foreign bits")
	}
	if RuleIndex(RuleMark(7)|0x2a) != 7 || RuleIndex(WouldBlockMark|0xbeef) != WouldBlockIndex || RuleIndex(0x2a) != 0 || RuleIndex(0) != 0 {
		t.Fatal("RuleIndex does not ignore the foreign bits")
	}
	// Three values are reserved (ADR-0024 decision 13): a policy may carry
	// 65,532 rules.
	if MaxRules != 65532 || WouldBlockIndex != 0xffff || SystemIndex != 0xfffe || RevokedIndex != 0xfffd {
		t.Fatalf("MaxRules = %d, reserved %#x %#x %#x", MaxRules, WouldBlockIndex, SystemIndex, RevokedIndex)
	}
	for index := uint32(1); index <= WouldBlockIndex; index++ {
		if Reserved(index) != (index == WouldBlockIndex || index == SystemIndex || index == RevokedIndex) {
			t.Fatalf("Reserved(%#x) = %v", index, Reserved(index))
		}
	}
}

func TestSetNameAndMarks(t *testing.T) {
	id := AdapterSetID(ruleWeb, ElementHosts)
	if got := SetName(id, false); got != "s_"+id+"_v4" || len(id) != 32 {
		t.Fatalf("SetName = %s", got)
	}
	if got := SetName(id, true); got != "s_"+id+"_v6" {
		t.Fatalf("SetName = %s", got)
	}
	if AdapterSetID(ruleWeb, ElementPrefixes) == id || AdapterSetID(ruleDNS, ElementHosts) == id {
		t.Fatal("set ids collide across element types or rules")
	}
	marks, err := NewAllocator().Allocate(multiRule(nolateralv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(marks) != 3 || marks[ruleWeb] != 1 || marks[ruleDNS] != 2 || marks[rulePng] != 3 {
		t.Fatalf("fresh allocation = %v", marks)
	}
	// A rule the allocation gives no value is refused, never rendered
	// with a made-up one.
	delete(marks, ruleDNS)
	if _, err := NewAdapter().Inbound(multiRule(nolateralv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED), marks, nil); !errors.Is(err, ErrUnallocatedRule) {
		t.Fatalf("modeling without a value for every rule: %v", err)
	}
}
