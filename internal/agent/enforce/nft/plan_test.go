package nft

import (
	"errors"
	"slices"
	"strings"
	"testing"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// kernelOf is what the kernel reads back as after in was installed whole
// or in place: a table of this layout holding in's chain and generations.
func kernelOf(in *Inbound) Installed {
	if in == nil {
		return Installed{}
	}
	return Installed{Present: true, Layout: LayoutMarker, Chains: []string{chainOf(in.Mode)}, HasGenerations: true, Generations: in.Generations()}
}

// sequence models each policy in turn through one adapter and one
// allocator, as a store does, with the kernel holding the previous model.
func sequence(t *testing.T, policies ...*innerwallv1.WorkloadPolicy) []*Inbound {
	t.Helper()
	alloc, adapter := NewAllocator(), NewAdapter()
	var out []*Inbound
	var prevPolicy *innerwallv1.WorkloadPolicy
	for _, p := range policies {
		marks, err := alloc.Allocate(p, prevPolicy)
		if err != nil {
			t.Fatal(err)
		}
		var floor map[string]uint64
		if len(out) > 0 {
			floor = out[len(out)-1].Generations()
		}
		in, err := adapter.Inbound(p, marks, floor)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, in)
		prevPolicy = p
	}
	return out
}

// structureChanged is multiRule with the DNS rule removed, the web rule's
// ports changed and a host added to its set in each family, and a prefix
// in each family replacing ping's.
func structureChanged() *innerwallv1.WorkloadPolicy {
	p := multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED)
	p.Version = 8
	p.InboundRules = []*innerwallv1.ResolvedRule{
		{RuleId: rulePng, Protocol: innerwallv1.Protocol_PROTOCOL_ICMP, PeerCidrs: []string{"172.16.0.0/12", "fd01::/64"}},
		{RuleId: ruleWeb, Protocol: innerwallv1.Protocol_PROTOCOL_TCP, PeerCidrs: []string{"10.0.0.20/32", "10.0.0.21/32", "fd00::20/128", "fd00::21/128", "192.168.1.0/24"}, Ports: []*innerwallv1.PortRange{{Start: 443, End: 443}}},
	}
	return p
}

// membersChanged is multiRule with peers changed in both families and
// nothing else: a host replaced and one added in the web rule's host
// set, and an IPv6 prefix added to ping's.
func membersChanged() *innerwallv1.WorkloadPolicy {
	p := multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED)
	p.Version = 8
	p.InboundRules[0].PeerCidrs = []string{"10.0.0.0/8", "fd00::/64", "fd01::/64"}
	p.InboundRules[1].PeerCidrs = []string{"10.0.0.21", "fd00::20/128", "fd00::21/128", "192.168.1.0/24"}
	return p
}

// TestPlanGolden pins the in-place activation and the membership-only
// transaction, each with IPv4 and IPv6 members, from a kernel holding
// multiRule's table.
func TestPlanGolden(t *testing.T) {
	for _, c := range []struct {
		name string
		next *innerwallv1.WorkloadPolicy
		kind ApplyKind
	}{
		{"inplace", structureChanged(), ApplyInPlace},
		{"members", membersChanged(), ApplyMembers},
	} {
		t.Run(c.name, func(t *testing.T) {
			ms := sequence(t, multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED), c.next)
			kind, script, err := Plan(ms[1], kernelOf(ms[0]), ms[0], Options{})
			if err != nil {
				t.Fatal(err)
			}
			if kind != c.kind {
				t.Fatalf("kind = %s, want %s", kind, c.kind)
			}
			golden(t, c.name, script)
		})
	}
}

// TestInPlaceTouchesOnlyChainSetsAndMap is the structural statement of
// in-place activation: nothing in the script names the table itself,
// another chain, or any object but the direction's chain, the sets and
// the generation map, and nothing is replaced as a unit.
func TestInPlaceTouchesOnlyChainSetsAndMap(t *testing.T) {
	ms := sequence(t, multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED), structureChanged())
	_, script, err := Plan(ms[1], kernelOf(ms[0]), ms[0], Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(script), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || f[2] != "inet" || f[3] != DefaultTable {
			t.Fatalf("line does not address an object in the owned table: %q", line)
		}
		obj, name := f[1], f[4]
		switch {
		case obj == "chain" || obj == "rule":
			if name != ChainName {
				t.Fatalf("line touches chain %s: %q", name, line)
			}
		case obj == "set" || obj == "element":
			if name != GenerationMap && !strings.HasPrefix(name, "s_") {
				t.Fatalf("line touches %s: %q", name, line)
			}
		default:
			t.Fatalf("line touches a %s: %q", obj, line)
		}
		if f[0] == "delete" && obj == "table" {
			t.Fatalf("the table is deleted: %q", line)
		}
	}
	// The removed rule's set goes after the chain stops referencing it,
	// and the new prefix set comes before any rule references it.
	gone := SetName(AdapterSetID(ruleDNS, ElementPrefixes), false)
	if !strings.Contains(script, "delete set inet innerwall "+gone) || strings.Index(script, "delete set inet innerwall "+gone) < strings.LastIndex(script, "add rule") {
		t.Fatalf("removed set not deleted after the chain is refilled:\n%s", script)
	}
	chainAt := strings.Index(script, "flush chain")
	for _, op := range []string{"add set inet innerwall s_", "add element inet innerwall s_", "delete element inet innerwall s_", "flush set inet innerwall s_"} {
		if i := strings.LastIndex(script, op); i > chainAt {
			t.Fatalf("%q after the chain is refilled:\n%s", op, script)
		}
	}
}

// TestPlanBuildsWholeOnlyWhenAbsentOrForeign checks the two cases in
// which the table is built whole: absent, and of another layout (no
// marker, another marker, or no generation map). Every other change is
// in place.
func TestPlanBuildsWholeOnlyWhenAbsentOrForeign(t *testing.T) {
	ms := sequence(t, multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED), structureChanged())
	current := kernelOf(ms[0])
	noMarker, otherMarker, noMap := current, current, current
	noMarker.Layout = ""
	otherMarker.Layout = "innerwall layout 3"
	noMap.HasGenerations, noMap.Generations = false, nil
	for name, inst := range map[string]Installed{"absent": {}, "no marker": noMarker, "other marker": otherMarker, "no generation map": noMap} {
		kind, script, err := Plan(ms[1], inst, ms[0], Options{})
		if err != nil || kind != ApplyFull {
			t.Fatalf("%s: kind = %s, %v", name, kind, err)
		}
		want, _ := RenderFull(ms[1], Options{})
		if script != want {
			t.Fatalf("%s: script is not the full build", name)
		}
	}
	if kind, _, _ := Plan(ms[1], current, ms[0], Options{}); kind != ApplyInPlace {
		t.Fatalf("a current table was not changed in place: %s", kind)
	}
}

// TestPlanUnchangedAndRestart checks that a kernel already holding the
// desired state needs no transaction, and that a store with no memory of
// what it installed (a start) refills the chain and rewrites any set whose
// generation the kernel records differently, never trusting memory it
// does not have.
func TestPlanUnchangedAndRestart(t *testing.T) {
	ms := sequence(t, multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED), multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED))
	if !slices.Equal(ms[0].Sets[0].Members, ms[1].Sets[0].Members) || ms[0].Sets[0].Generation != ms[1].Sets[0].Generation {
		t.Fatal("an unchanged policy changed a generation")
	}
	kind, script, err := Plan(ms[1], kernelOf(ms[0]), ms[0], Options{})
	if err != nil || kind != ApplyUnchanged || script != "" {
		t.Fatalf("unchanged: kind = %s, script = %q, %v", kind, script, err)
	}

	// A start: a fresh adapter seeds past the kernel's generations, and
	// the store has no previous model.
	kernel := kernelOf(ms[0])
	marks, _ := NewAllocator().Allocate(multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED), nil)
	restarted, err := NewAdapter().Inbound(multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED), marks, kernel.Generations)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range restarted.Sets {
		if s.Generation != kernel.Generations[s.ID]+1 {
			t.Fatalf("set %s seeded at %d, kernel holds %d", s.ID, s.Generation, kernel.Generations[s.ID])
		}
	}
	kind, script, err = Plan(restarted, kernel, nil, Options{})
	if err != nil || kind != ApplyInPlace {
		t.Fatalf("restart: kind = %s, %v", kind, err)
	}
	for _, s := range restarted.Sets {
		if !strings.Contains(script, "flush set inet innerwall "+SetName(s.ID, false)+"\n") {
			t.Fatalf("set %s not refilled after a start:\n%s", s.ID, script)
		}
	}
	if strings.Contains(script, "delete element inet innerwall s_") {
		t.Fatalf("an element delete computed from memory the store does not have:\n%s", script)
	}
}

// TestPlanModeChanges checks a change of mode in place: to visibility the
// enforced chain and every set leave and the observation chain arrives;
// back, the reverse.
func TestPlanModeChanges(t *testing.T) {
	vis := multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY)
	ms := sequence(t, multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED), vis, multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED))
	kind, script, err := Plan(ms[1], kernelOf(ms[0]), ms[0], Options{})
	if err != nil || kind != ApplyInPlace {
		t.Fatalf("to visibility: %s, %v", kind, err)
	}
	for _, want := range []string{"flush chain inet innerwall inbound\ndelete chain inet innerwall inbound\n", "add chain inet innerwall observe", "add rule inet innerwall observe ct state new counter accept", "delete set inet innerwall s_", "delete element inet innerwall generations"} {
		if !strings.Contains(script, want) {
			t.Fatalf("to visibility: %q missing:\n%s", want, script)
		}
	}
	if strings.Contains(script, "add element inet innerwall generations") {
		t.Fatalf("visibility adds generations:\n%s", script)
	}
	kind, script, err = Plan(ms[2], kernelOf(ms[1]), ms[1], Options{})
	if err != nil || kind != ApplyInPlace || !strings.Contains(script, "delete chain inet innerwall observe") || !strings.Contains(script, "add set inet innerwall s_") {
		t.Fatalf("back to enforced: %s, %v:\n%s", kind, err, script)
	}
	// Visibility to visibility with peers changed holds nothing to change.
	vis2 := multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY)
	vis2.InboundRules[1].PeerCidrs = append(vis2.InboundRules[1].PeerCidrs, "10.0.0.99/32")
	vs := sequence(t, vis, vis2)
	if kind, script, _ := Plan(vs[1], kernelOf(vs[0]), vs[0], Options{}); kind != ApplyUnchanged || script != "" {
		t.Fatalf("peer change in visibility: %s %q", kind, script)
	}
}

// TestAdapterGenerations checks that a set's generation advances exactly
// when its membership changes: not for a version bump, a port change, a
// mode change or another set's change, and once for each change of its own
// members, including a change back to earlier members. A set seen first
// starts past the kernel's generation for it.
func TestAdapterGenerations(t *testing.T) {
	a := NewAdapter()
	marks := map[string]uint32{ruleWeb: 1, ruleDNS: 2, rulePng: 3}
	gens := func(p *innerwallv1.WorkloadPolicy, floor map[string]uint64) map[string]uint64 {
		t.Helper()
		in, err := a.Inbound(p, marks, floor)
		if err != nil {
			t.Fatal(err)
		}
		return in.Generations()
	}
	webHosts, webPrefixes, dns := AdapterSetID(ruleWeb, ElementHosts), AdapterSetID(ruleWeb, ElementPrefixes), AdapterSetID(ruleDNS, ElementPrefixes)

	base := multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED)
	g := gens(base, nil)
	if g[webHosts] != 1 || g[webPrefixes] != 1 || g[dns] != 1 || len(g) != 4 {
		t.Fatalf("first generations = %v", g)
	}
	bumped := multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION)
	bumped.Version = 99
	bumped.InboundRules[2].Ports = []*innerwallv1.PortRange{{Start: 5353, End: 5353}}
	if g := gens(bumped, nil); g[webHosts] != 1 || g[webPrefixes] != 1 || g[dns] != 1 {
		t.Fatalf("version, mode and port changes advanced a generation: %v", g)
	}
	hostAdded := multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED)
	hostAdded.InboundRules[1].PeerCidrs = append(hostAdded.InboundRules[1].PeerCidrs, "10.0.0.21/32")
	if g := gens(hostAdded, nil); g[webHosts] != 2 || g[webPrefixes] != 1 || g[dns] != 1 {
		t.Fatalf("a host added: %v", g)
	}
	if g := gens(hostAdded, nil); g[webHosts] != 2 {
		t.Fatalf("the same members again advanced: %v", g)
	}
	if g := gens(base, nil); g[webHosts] != 3 || g[webPrefixes] != 1 {
		t.Fatalf("back to the earlier members: %v", g)
	}
	// Visibility models no sets and leaves the generations where they are.
	if g := gens(multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY), nil); len(g) != 0 {
		t.Fatalf("visibility modeled sets: %v", g)
	}
	if g := gens(base, nil); g[webHosts] != 3 {
		t.Fatalf("after visibility: %v", g)
	}
	// The kernel holding a later generation than the adapter's (written by
	// an earlier process) moves it past that one.
	if g := gens(base, map[string]uint64{webHosts: 10}); g[webHosts] != 11 || g[webPrefixes] != 1 {
		t.Fatalf("past the kernel's generation: %v", g)
	}
	// A fresh adapter starts past the kernel, or at 1.
	if in, _ := NewAdapter().Inbound(base, marks, map[string]uint64{dns: 4}); in.Generations()[dns] != 5 || in.Generations()[webHosts] != 1 {
		t.Fatalf("fresh adapter: %v", in.Generations())
	}
}

// TestAdapterSets checks how peers become sets: host addresses bare in a
// host set, prefixes in a prefix set, a rule with both referencing both
// (hosts first), a rule with no peers an empty host set, and malformed
// values dropped.
func TestAdapterSets(t *testing.T) {
	p := &innerwallv1.WorkloadPolicy{Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED, InboundRules: []*innerwallv1.ResolvedRule{
		{RuleId: "mixed/tcp", Protocol: innerwallv1.Protocol_PROTOCOL_TCP, PeerCidrs: []string{"10.0.0.5/32", "fd00::5", "10.1.0.0/16", "fd01::/48", "not-an-address"}},
		{RuleId: "none/tcp", Protocol: innerwallv1.Protocol_PROTOCOL_TCP},
	}}
	in, err := NewAdapter().Inbound(p, map[string]uint32{"mixed/tcp": 1, "none/tcp": 2}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := in.Validate(); err != nil {
		t.Fatal(err)
	}
	mixed, none := in.Rules[0], in.Rules[1]
	if !slices.Equal(mixed.Sets, []string{AdapterSetID("mixed/tcp", ElementHosts), AdapterSetID("mixed/tcp", ElementPrefixes)}) {
		t.Fatalf("mixed rule sets = %v", mixed.Sets)
	}
	if h := in.Set(mixed.Sets[0]); h.Type != ElementHosts || !slices.Equal(h.Members, []string{"10.0.0.5", "fd00::5"}) {
		t.Fatalf("host set = %+v", h)
	}
	if pf := in.Set(mixed.Sets[1]); pf.Type != ElementPrefixes || !slices.Equal(pf.Members, []string{"10.1.0.0/16", "fd01::/48"}) {
		t.Fatalf("prefix set = %+v", pf)
	}
	if len(none.Sets) != 1 || in.Set(none.Sets[0]).Type != ElementHosts || len(in.Set(none.Sets[0]).Members) != 0 {
		t.Fatalf("rule with no peers = %+v", none)
	}
}

// TestValidate checks what the renderer refuses before a transaction.
func TestValidate(t *testing.T) {
	good := func() *Inbound { return model(t, multiRule(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED)) }
	if err := good().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, damage := range map[string]func(in *Inbound){
		"missing set":      func(in *Inbound) { in.Sets = in.Sets[1:] },
		"bad set id":       func(in *Inbound) { in.Sets[0].ID = "ABC" },
		"generation zero":  func(in *Inbound) { in.Sets[0].Generation = 0 },
		"host as prefix":   func(in *Inbound) { in.Set(AdapterSetID(ruleWeb, ElementHosts)).Members = []string{"10.0.0.20/32"} },
		"unmasked prefix":  func(in *Inbound) { in.Set(AdapterSetID(ruleDNS, ElementPrefixes)).Members = []string{"10.0.0.1/24"} },
		"no mark":          func(in *Inbound) { in.Rules[0].Mark = 0 },
		"no set":           func(in *Inbound) { in.Rules[0].Sets = nil },
		"duplicate rule":   func(in *Inbound) { in.Rules[1].ID = in.Rules[0].ID },
		"visibility rules": func(in *Inbound) { in.Mode = innerwallv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY },
	} {
		in := good()
		damage(in)
		if err := in.Validate(); err == nil {
			t.Fatalf("%s: accepted", name)
		}
		if _, err := RenderFull(in, Options{}); err == nil {
			t.Fatalf("%s: rendered", name)
		}
	}
	if _, err := RenderFull(&Inbound{Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED, Rules: make([]Rule, MaxRules+1)}, Options{}); !errors.Is(err, ErrTooManyRules) {
		t.Fatalf("too many rules: %v", err)
	}
}
