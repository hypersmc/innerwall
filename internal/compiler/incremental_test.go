package compiler_test

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/netip"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/innerwall-dev/innerwall/internal/compiler"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/policy"
	"github.com/innerwall-dev/innerwall/internal/registry"
	"github.com/innerwall-dev/innerwall/internal/rendered"
)

// --- a random estate and random edits to it ----------------------------------

var (
	labelValues = map[string][]string{
		"app":  {"a1", "a2", "a3"},
		"tier": {"web", "api", "db"},
		"role": {"mon", "bastion"},
	}
	labelKeys = []string{"app", "tier", "role"}
	modes     = []innerwallv1.EnforcementMode{
		innerwallv1.EnforcementMode_ENFORCEMENT_MODE_UNSPECIFIED,
		innerwallv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY,
		innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION,
		innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED,
	}
)

type estate struct {
	rng *rand.Rand
	in  *compiler.Inputs
}

func (e *estate) pick(n int) int { return e.rng.IntN(n) }

func (e *estate) labels() []registry.Label {
	var out []registry.Label
	for _, k := range labelKeys {
		if e.pick(4) > 0 {
			vs := labelValues[k]
			out = append(out, registry.Label{Key: k, Value: vs[e.pick(len(vs))]})
		}
	}
	return out
}

func (e *estate) addresses() []netip.Addr {
	n := e.pick(3)
	var out []netip.Addr
	for range n {
		switch e.pick(4) {
		case 0:
			out = append(out, netip.MustParseAddr(fmt.Sprintf("fd00::%x", 1+e.pick(12))))
		case 1:
			// IPv4-mapped forms resolve to the same member as the plain one.
			out = append(out, netip.MustParseAddr(fmt.Sprintf("::ffff:10.0.0.%d", 1+e.pick(12))))
		default:
			out = append(out, netip.MustParseAddr(fmt.Sprintf("10.0.0.%d", 1+e.pick(12))))
		}
	}
	return out
}

func (e *estate) selector() policy.Selector {
	s := policy.Selector{}
	for _, k := range labelKeys {
		if e.pick(3) == 0 {
			vs := labelValues[k]
			n := 1 + e.pick(2)
			for range n {
				s[k] = append(s[k], vs[e.pick(len(vs))])
			}
		}
	}
	if len(s) == 0 {
		k := labelKeys[e.pick(len(labelKeys))]
		s[k] = []string{labelValues[k][e.pick(len(labelValues[k]))]}
	}
	return s
}

func (e *estate) entries() []policy.ServiceEntry {
	var out []policy.ServiceEntry
	for range 1 + e.pick(2) {
		switch e.pick(4) {
		case 0:
			out = append(out, policy.ServiceEntry{Protocol: innerwallv1.Protocol_PROTOCOL_UDP})
		case 1:
			out = append(out, policy.ServiceEntry{Protocol: innerwallv1.Protocol_PROTOCOL_ICMP})
		default:
			ports := []policy.PortRange{{Start: 8000, End: 8000}, {Start: 8001, End: 8001}, {Start: 8000, End: 8002}, {Start: 8003, End: 8003}}
			out = append(out, policy.ServiceEntry{Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []policy.PortRange{ports[e.pick(len(ports))]}})
		}
	}
	return out
}

func (e *estate) rule() policy.Rule {
	r := policy.Rule{ID: uuid.New(), Direction: innerwallv1.Direction_DIRECTION_INBOUND, Enabled: e.pick(6) > 0, Entries: e.entries()}
	for range 1 + e.pick(3) {
		switch e.pick(5) {
		case 0:
			if len(e.in.AddressGroups) > 0 {
				r.Peers = append(r.Peers, policy.Peer{Kind: policy.PeerAddressGroup, AddressGroupID: e.in.AddressGroups[e.pick(len(e.in.AddressGroups))].ID})
				continue
			}
			fallthrough
		case 1:
			r.Peers = append(r.Peers, policy.Peer{Kind: policy.PeerCIDR, CIDR: fmt.Sprintf("192.0.2.%d/32", e.pick(4))})
		default:
			r.Peers = append(r.Peers, policy.Peer{Kind: policy.PeerWorkloads, Workloads: e.selector()})
		}
	}
	if len(e.in.Services) > 0 && e.pick(2) == 0 {
		r.ServiceIDs = []uuid.UUID{e.in.Services[e.pick(len(e.in.Services))].ID}
	}
	return r
}

func (e *estate) ruleset() policy.Ruleset {
	rs := policy.Ruleset{ID: uuid.New(), Name: uuid.NewString(), Enabled: e.pick(6) > 0, Scope: e.selector()}
	for range 1 + e.pick(2) {
		rs.Rules = append(rs.Rules, e.rule())
	}
	return rs
}

func (e *estate) cidrs() []string {
	var out []string
	for range 1 + e.pick(2) {
		out = append(out, fmt.Sprintf("198.51.100.%d/31", 2*e.pick(4)))
	}
	return out
}

func (e *estate) enroll() {
	id, err := identity.NewWorkloadID()
	if err != nil {
		panic(err)
	}
	e.in.Workloads = append(e.in.Workloads, registry.Workload{ID: id, Labels: e.labels(), Addresses: e.addresses(), Mode: modes[e.pick(len(modes))]})
}

func (e *estate) activeWorkload() *registry.Workload {
	var idx []int
	for i := range e.in.Workloads {
		if !e.in.Workloads[i].Retired() {
			idx = append(idx, i)
		}
	}
	if len(idx) == 0 {
		return nil
	}
	return &e.in.Workloads[idx[e.pick(len(idx))]]
}

func newEstate(seed uint64) *estate {
	e := &estate{rng: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)), in: &compiler.Inputs{}} //nolint:gosec // reproducible test sequences, not secrecy
	e.in.Services = []policy.Service{{ID: uuid.New(), Name: "svc", Entries: e.entries()}}
	e.in.AddressGroups = []policy.AddressGroup{{ID: uuid.New(), Name: "grp", CIDRs: e.cidrs()}}
	for range 6 {
		e.enroll()
	}
	for range 3 {
		e.in.Rulesets = append(e.in.Rulesets, e.ruleset())
	}
	return e
}

// step applies one random change: an authored edit, an enrollment, a
// label, address or mode change, or a retirement. It returns its name.
func (e *estate) step() string {
	switch e.pick(14) {
	case 0:
		e.in.Rulesets = append(e.in.Rulesets, e.ruleset())
		return "ruleset created"
	case 1:
		if len(e.in.Rulesets) > 0 {
			rs := &e.in.Rulesets[e.pick(len(e.in.Rulesets))]
			rs.Scope = e.selector()
			return "ruleset scope edited"
		}
	case 2:
		if len(e.in.Rulesets) > 0 {
			rs := &e.in.Rulesets[e.pick(len(e.in.Rulesets))]
			switch e.pick(3) {
			case 0:
				rs.Rules = append(rs.Rules, e.rule())
			case 1:
				if len(rs.Rules) > 0 {
					rs.Rules = slices.Delete(slices.Clone(rs.Rules), 0, 1)
				}
			default:
				if len(rs.Rules) > 0 {
					rules := slices.Clone(rs.Rules)
					nr := e.rule()
					nr.ID = rules[0].ID
					rules[0] = nr
					rs.Rules = rules
				}
			}
			return "ruleset rules edited"
		}
	case 3:
		if len(e.in.Rulesets) > 0 {
			rs := &e.in.Rulesets[e.pick(len(e.in.Rulesets))]
			rs.Enabled = !rs.Enabled
			return "ruleset toggled"
		}
	case 4:
		if len(e.in.Rulesets) > 0 {
			i := e.pick(len(e.in.Rulesets))
			e.in.Rulesets = slices.Delete(slices.Clone(e.in.Rulesets), i, i+1)
			return "ruleset deleted"
		}
	case 5:
		e.in.Services = slices.Clone(e.in.Services)
		e.in.Services[0].Entries = e.entries()
		return "service edited"
	case 6:
		e.in.AddressGroups = slices.Clone(e.in.AddressGroups)
		e.in.AddressGroups[0].CIDRs = e.cidrs()
		return "address group edited"
	case 7, 8:
		e.enroll()
		return "workload enrolled"
	case 9:
		if w := e.activeWorkload(); w != nil {
			w.Labels = e.labels()
			return "labels changed"
		}
	case 10, 11:
		if w := e.activeWorkload(); w != nil {
			w.Addresses = e.addresses()
			return "addresses changed"
		}
	case 12:
		if w := e.activeWorkload(); w != nil {
			w.Mode = modes[e.pick(len(modes))]
			return "mode changed"
		}
	case 13:
		if w := e.activeWorkload(); w != nil {
			at := time.Unix(1, 0)
			w.RetiredAt = &at
			return "workload retired"
		}
	}
	return "nothing"
}

// --- comparisons ---------------------------------------------------------------

func setMembers(e *compiler.Effective) map[string][]string {
	out := map[string][]string{}
	for id, s := range e.Sets {
		out[id] = s.Members
	}
	return out
}

func targetShape(e *compiler.Effective) map[identity.WorkloadID]string {
	out := map[identity.WorkloadID]string{}
	for id, d := range e.Targets {
		out[id] = fmt.Sprintf("%v %v", d.Segments, d.Mode)
	}
	return out
}

func referencedSets(e *compiler.Effective, d *compiler.Desired) []string {
	var out []string
	for _, sid := range d.Segments {
		for _, r := range e.Segments[sid].Rules {
			out = append(out, r.Sets...)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// equalStructure compares what the oracle fixes: sets with their
// identities and members, segments, per-target segment lists and modes,
// the label index, and the basis.
func equalStructure(t *testing.T, got, want *compiler.Effective) {
	t.Helper()
	if !maps.EqualFunc(setMembers(got), setMembers(want), slices.Equal[[]string]) {
		t.Fatalf("set members differ:\n got %v\nwant %v", setMembers(got), setMembers(want))
	}
	for id, s := range got.Sets {
		if s.Identity.ID() != id || want.Sets[id].Identity.ID() != id {
			t.Fatalf("set %s carries another identity", id)
		}
	}
	if !slices.Equal(slices.Sorted(maps.Keys(got.Segments)), slices.Sorted(maps.Keys(want.Segments))) {
		t.Fatalf("segments differ:\n got %v\nwant %v", slices.Sorted(maps.Keys(got.Segments)), slices.Sorted(maps.Keys(want.Segments)))
	}
	for id, s := range got.Segments {
		if compiler.NewSegment(s.Rules).ID != id {
			t.Fatalf("segment %s is not the hash of its rules", id)
		}
	}
	if !maps.Equal(targetShape(got), targetShape(want)) {
		t.Fatalf("targets differ:\n got %v\nwant %v", targetShape(got), targetShape(want))
	}
	if !slices.Equal(got.IndexEntries(), want.IndexEntries()) {
		t.Fatalf("label index differs:\n got %v\nwant %v", got.IndexEntries(), want.IndexEntries())
	}
	if len(got.Workloads) != len(want.Workloads) || len(got.Authored) != len(want.Authored) {
		t.Fatalf("basis differs: %d/%d workloads, %d/%d authored", len(got.Workloads), len(want.Workloads), len(got.Authored), len(want.Authored))
	}
	for k, b := range want.Authored {
		if g := got.Authored[k]; g == nil || g.Digest != b.Digest {
			t.Fatalf("authored basis of %v differs", k)
		}
	}
}

// checkAdvancement holds generations, revisions and barriers to the rules:
// a generation advances exactly when its members change, a revision
// exactly when the segment list or the mode changes, and a barrier is the
// generations the sets had when the revision was rendered.
func checkAdvancement(t *testing.T, prev *compiler.Effective, ch *compiler.EffectiveChange) {
	t.Helper()
	next := ch.Next
	if next.GenerationHigh < prev.GenerationHigh {
		t.Fatalf("generation counter moved back: %d -> %d", prev.GenerationHigh, next.GenerationHigh)
	}
	for id, s := range next.Sets {
		old, existed := prev.Sets[id]
		switch {
		case !existed:
			if s.Generation <= prev.GenerationHigh || s.Generation != next.GenerationHigh {
				t.Fatalf("new set %s at generation %d, counter %d -> %d", id, s.Generation, prev.GenerationHigh, next.GenerationHigh)
			}
		case slices.Equal(old.Members, s.Members):
			if s.Generation != old.Generation {
				t.Fatalf("set %s advanced %d -> %d with unchanged members", id, old.Generation, s.Generation)
			}
		default:
			if s.Generation <= old.Generation || s.Generation != next.GenerationHigh {
				t.Fatalf("set %s changed members and went %d -> %d", id, old.Generation, s.Generation)
			}
		}
	}
	for id, d := range next.Targets {
		refs := referencedSets(next, d)
		if !slices.Equal(slices.Sorted(maps.Keys(d.Barrier)), refs) {
			t.Fatalf("target %s barrier %v does not name exactly its sets %v", id, d.Barrier, refs)
		}
		old, existed := prev.Targets[id]
		switch {
		case !existed:
			if d.Revision != 1 {
				t.Fatalf("new target %s at revision %d", id, d.Revision)
			}
		case slices.Equal(old.Segments, d.Segments) && old.Mode == d.Mode:
			if d.Revision != old.Revision || !maps.Equal(d.Barrier, old.Barrier) {
				t.Fatalf("target %s moved with unchanged segments and mode", id)
			}
			continue
		default:
			if d.Revision != old.Revision+1 {
				t.Fatalf("target %s changed and went revision %d -> %d", id, old.Revision, d.Revision)
			}
		}
		for sid, floor := range d.Barrier {
			if next.Sets[sid].Generation != floor {
				t.Fatalf("target %s rendered at revision %d with floor %d for set %s at generation %d", id, d.Revision, floor, sid, next.Sets[sid].Generation)
			}
		}
	}
}

// persisted is what a store that writes exactly the rows a change names
// would hold after the change: prev with those rows replaced from Next.
func persisted(prev *compiler.Effective, ch *compiler.EffectiveChange) *compiler.Effective {
	out := prev.Clone()
	n := ch.Next
	for _, id := range ch.TargetsDeleted {
		delete(out.Targets, id)
	}
	for _, id := range ch.SegmentsDeleted {
		delete(out.Segments, id)
	}
	for _, id := range ch.SetsDeleted {
		delete(out.Sets, id)
	}
	for _, en := range ch.IndexRemoved {
		delete(out.Index[en.Label], en.IndexRef)
		if len(out.Index[en.Label]) == 0 {
			delete(out.Index, en.Label)
		}
	}
	for _, id := range ch.SetsUpserted {
		out.Sets[id] = n.Sets[id]
	}
	for _, id := range ch.SegmentsInserted {
		out.Segments[id] = n.Segments[id]
	}
	for _, id := range ch.TargetsUpserted {
		out.Targets[id] = n.Targets[id]
	}
	for _, en := range ch.IndexAdded {
		out.AddIndex(en)
	}
	for _, id := range ch.WorkloadsDeleted {
		delete(out.Workloads, id)
	}
	for _, id := range ch.WorkloadsUpserted {
		out.Workloads[id] = n.Workloads[id]
	}
	for _, k := range ch.AuthoredDeleted {
		delete(out.Authored, k)
	}
	for _, k := range ch.AuthoredUpserted {
		out.Authored[k] = n.Authored[k]
	}
	if ch.GenerationAdvanced {
		out.GenerationHigh = n.GenerationHigh
	}
	return out
}

func equalPersisted(t *testing.T, got, want *compiler.Effective) {
	t.Helper()
	equalStructure(t, got, want)
	if got.GenerationHigh != want.GenerationHigh {
		t.Fatalf("generation counter %d, want %d", got.GenerationHigh, want.GenerationHigh)
	}
	for id, s := range want.Sets {
		if got.Sets[id].Generation != s.Generation {
			t.Fatalf("set %s persisted at generation %d, want %d", id, got.Sets[id].Generation, s.Generation)
		}
	}
	for id, d := range want.Targets {
		g := got.Targets[id]
		if g.Revision != d.Revision || !maps.Equal(g.Barrier, d.Barrier) {
			t.Fatalf("target %s persisted at revision %d %v, want %d %v", id, g.Revision, g.Barrier, d.Revision, d.Barrier)
		}
	}
	for id, b := range want.Workloads {
		g := got.Workloads[id]
		if g == nil || !maps.Equal(g.Labels, b.Labels) || !slices.Equal(g.Addresses, b.Addresses) || g.Mode != b.Mode {
			t.Fatalf("workload basis of %s persisted as %+v, want %+v", id, g, b)
		}
	}
}

// --- the property --------------------------------------------------------------

// TestIncrementalEqualsFullDerivation is the executable contract of the
// incremental render (ADR-0024 decision 10). Over random sequences of
// authored edits, enrollments, label, address and mode changes and
// retirements, after every step:
//
//   - the incremental result equals the full derivation from the whole
//     authored model: sets with members, segments, per-target segment lists
//     and modes, the label index;
//   - joining the result back into per-workload policies equals the render
//     of everything (Render, the oracle);
//   - generations and revisions advance exactly when the rules say;
//   - writing only the rows the change names reproduces the result;
//   - through the engine, each workload's persisted policy and version are
//     what the whole-estate render and Plan would have persisted.
func TestIncrementalEqualsFullDerivation(t *testing.T) {
	ctx := context.Background()
	for seed := range uint64(60) {
		e := newEstate(seed)
		prev := compiler.NewEffective()
		ms := newMemStore(e.in)
		engine := &compiler.Engine{Store: ms, Log: quiet}
		oracle := map[identity.WorkloadID]*innerwallv1.WorkloadPolicy{}
		for step := range 60 {
			what := "initial build"
			if step > 0 {
				what = e.step()
			}
			fail := func(format string, args ...any) {
				t.Helper()
				t.Fatalf("seed %d step %d (%s): %s", seed, step, what, fmt.Sprintf(format, args...))
			}
			ch, err := compiler.Advance(prev, e.in)
			if err != nil {
				fail("advance: %v", err)
			}
			func() {
				defer func() {
					if t.Failed() {
						t.Logf("seed %d step %d (%s)", seed, step, what)
					}
				}()
				equalStructure(t, ch.Next, compiler.Derive(e.in))
				checkAdvancement(t, prev, ch)
				equalPersisted(t, persisted(prev, ch), ch.Next)
				full := compiler.Render(e.in)
				if len(full) != len(ch.Next.Targets) {
					t.Fatalf("%d targets for %d rendered workloads", len(ch.Next.Targets), len(full))
				}
				for id, p := range full {
					if j := compiler.Join(ch.Next, ch.Next.Targets[id]); !rendered.Equal(j, p) || j.GetMode() != p.GetMode() {
						t.Fatalf("joined policy of %s differs from the render:\n got %v\nwant %v", id, j, p)
					}
				}
			}()
			// A second render over the same inputs changes nothing.
			if again, err := compiler.Advance(ch.Next, e.in); err != nil || !again.Empty() {
				fail("re-render of unchanged inputs changed %+v (%v)", again, err)
			}
			prev = ch.Next

			if _, err := engine.Render(ctx); err != nil {
				fail("engine render: %v", err)
			}
			for _, o := range compiler.Plan(oracle, compiler.Render(e.in)) {
				if o.Changed {
					oracle[o.ID] = o.Policy
				}
			}
			if len(ms.policies) != len(oracle) {
				fail("persisted %d policies, the whole-estate render %d", len(ms.policies), len(oracle))
			}
			for id, want := range oracle {
				got := ms.policies[id]
				gb, _ := rendered.Marshal(got)
				wb, _ := rendered.Marshal(want)
				if got.GetVersion() != want.GetVersion() || string(gb) != string(wb) {
					fail("policy of %s persisted at %d as %v, the whole-estate render at %d as %v", id, got.GetVersion(), got, want.GetVersion(), want)
				}
			}
		}
	}
}

// TestRenderRebuildsWithoutVersionChange: a control plane starting on a
// database from the previous release has policies and no structure. Its
// first render builds the structure whole and advances no version whose
// joined output is unchanged.
func TestRenderRebuildsWithoutVersionChange(t *testing.T) {
	ctx := context.Background()
	e := newEstate(7)
	ms := newMemStore(e.in)
	// The previous release persisted the whole-estate render.
	for _, o := range compiler.Plan(nil, compiler.Render(e.in)) {
		ms.policies[o.ID] = o.Policy
	}
	rep, err := (&compiler.Engine{Store: ms, Log: quiet}).Render(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Changed) != 0 {
		t.Fatalf("first render advanced %d versions", len(rep.Changed))
	}
	if ms.last == nil || len(ms.effective.Targets) != len(ms.policies) {
		t.Fatalf("structure not built: %+v", ms.effective)
	}
	equalStructure(t, ms.effective, compiler.Derive(e.in))
}

// TestRenderRepairsMissingPolicy: an active workload with no persisted
// policy gets one on the next render even when nothing changed.
func TestRenderRepairsMissingPolicy(t *testing.T) {
	ctx := context.Background()
	e := newEstate(11)
	ms := newMemStore(e.in)
	engine := &compiler.Engine{Store: ms, Log: quiet}
	if _, err := engine.Render(ctx); err != nil {
		t.Fatal(err)
	}
	var victim identity.WorkloadID
	for id := range ms.policies {
		victim = id
		break
	}
	delete(ms.policies, victim)
	rep, err := engine.Render(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Changed) != 1 || rep.Changed[0].ID != victim || ms.policies[victim].GetVersion() != 1 {
		t.Fatalf("repair render = %+v", rep.Changed)
	}
}
