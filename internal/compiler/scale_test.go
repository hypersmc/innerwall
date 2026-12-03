package compiler_test

import (
	"context"
	"fmt"
	"net/netip"
	"testing"

	"github.com/google/uuid"

	"github.com/innerwall-dev/innerwall/internal/compiler"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/policy"
	"github.com/innerwall-dev/innerwall/internal/registry"
)

// largeEstate is 5,000 workloads and 301 rulesets: 100 applications of 16
// web, 16 api and 16 db workloads each, with one ruleset per tier (the
// world to web on 443, the application's web tier to its api on 8080, its
// api tier to its db on 5432), plus 100 monitoring and 100 bastion hosts
// and one estate-wide ruleset admitting them to everything.
type largeEstate struct {
	in         *compiler.Inputs
	api, mon   int // indexes into in.Workloads
	apiSet     string
	monSet     string
	addressSeq int
}

func newLargeEstate(t testing.TB) *largeEstate {
	t.Helper()
	le := &largeEstate{in: &compiler.Inputs{}}
	add := func(labels ...string) int {
		id, err := identity.NewWorkloadID()
		if err != nil {
			t.Fatal(err)
		}
		w := registry.Workload{ID: id, Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED, Addresses: []netip.Addr{le.nextAddress()}}
		for i := 0; i < len(labels); i += 2 {
			w.Labels = append(w.Labels, registry.Label{Key: labels[i], Value: labels[i+1]})
		}
		le.in.Workloads = append(le.in.Workloads, w)
		return len(le.in.Workloads) - 1
	}
	tcp := func(port uint32) []policy.ServiceEntry {
		return []policy.ServiceEntry{{Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []policy.PortRange{{Start: port, End: port}}}}
	}
	inbound := func(peers []policy.Peer, entries []policy.ServiceEntry) policy.Rule {
		return policy.Rule{ID: uuid.New(), Direction: innerwallv1.Direction_DIRECTION_INBOUND, Enabled: true, Peers: peers, Entries: entries}
	}
	sel := func(s policy.Selector) []policy.Peer {
		return []policy.Peer{{Kind: policy.PeerWorkloads, Workloads: s}}
	}
	for a := range 100 {
		app := fmt.Sprintf("app%03d", a)
		for _, tier := range []string{"web", "api", "db"} {
			for range 16 {
				i := add("app", app, "tier", tier, "env", "prod")
				if a == 42 && tier == "api" && le.api == 0 {
					le.api = i
				}
			}
		}
		le.in.Rulesets = append(le.in.Rulesets,
			policy.Ruleset{ID: uuid.New(), Name: app + "-web", Enabled: true, Scope: policy.Selector{"app": {app}, "tier": {"web"}},
				Rules: []policy.Rule{inbound([]policy.Peer{{Kind: policy.PeerCIDR, CIDR: "0.0.0.0/0"}}, tcp(443))}},
			policy.Ruleset{ID: uuid.New(), Name: app + "-api", Enabled: true, Scope: policy.Selector{"app": {app}, "tier": {"api"}},
				Rules: []policy.Rule{inbound(sel(policy.Selector{"app": {app}, "tier": {"web"}}), tcp(8080))}},
			policy.Ruleset{ID: uuid.New(), Name: app + "-db", Enabled: true, Scope: policy.Selector{"app": {app}, "tier": {"db"}},
				Rules: []policy.Rule{inbound(sel(policy.Selector{"app": {app}, "tier": {"api"}}), tcp(5432))}},
		)
	}
	for range 100 {
		i := add("role", "monitoring", "env", "prod")
		if le.mon == 0 {
			le.mon = i
		}
	}
	for range 100 {
		add("role", "bastion", "env", "prod")
	}
	le.in.Rulesets = append(le.in.Rulesets, policy.Ruleset{ID: uuid.New(), Name: "estate-access", Enabled: true, Scope: policy.Selector{"env": {"prod"}},
		Rules: []policy.Rule{
			inbound(sel(policy.Selector{"role": {"monitoring"}}), tcp(9100)),
			inbound(sel(policy.Selector{"role": {"bastion"}}), tcp(22)),
		}})
	apiSet := compiler.SelectorSet(policy.Selector{"app": {"app042"}, "tier": {"api"}})
	monSet := compiler.SelectorSet(policy.Selector{"role": {"monitoring"}})
	le.apiSet, le.monSet = apiSet.ID(), monSet.ID()
	if len(le.in.Workloads) != 5000 || len(le.in.Rulesets) != 301 {
		t.Fatalf("estate is %d workloads and %d rulesets", len(le.in.Workloads), len(le.in.Rulesets))
	}
	return le
}

func (le *largeEstate) nextAddress() netip.Addr {
	le.addressSeq++
	n := le.addressSeq
	return netip.MustParseAddr(fmt.Sprintf("10.%d.%d.%d", n>>16&0xff, n>>8&0xff, n&0xff))
}

// move gives workload i a fresh address.
func (le *largeEstate) move(i int) {
	le.in.Workloads[i].Addresses = []netip.Addr{le.nextAddress()}
}

// TestAddressChangeAtScale: on the 5,000-workload estate, one api
// workload or one monitoring workload changing its address advances the
// generation of exactly the sets that hold it, rewrites no segment and no
// desired state, and advances the version of exactly the workloads whose
// joined policy names it.
func TestAddressChangeAtScale(t *testing.T) {
	ctx := context.Background()
	le := newLargeEstate(t)
	ms := newMemStore(le.in)
	engine := &compiler.Engine{Store: ms, Log: quiet}
	if _, err := engine.Render(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(ms.effective.Segments); n != 301 {
		t.Fatalf("estate holds %d segments, want 301 (three per application and one for monitoring and bastion hosts)", n)
	}
	for _, c := range []struct {
		name     string
		workload int
		set      string
		versions int
	}{
		{"api workload", le.api, le.apiSet, 16},          // the application's db tier
		{"monitoring workload", le.mon, le.monSet, 5000}, // every workload admits monitoring
	} {
		t.Run(c.name, func(t *testing.T) {
			before := ms.effective
			le.move(c.workload)
			rep, err := engine.Render(ctx)
			if err != nil {
				t.Fatal(err)
			}
			ch := ms.last
			if ch == nil {
				t.Fatal("no structural change saved")
			}
			if len(ch.SegmentsInserted)+len(ch.SegmentsDeleted) != 0 {
				t.Fatalf("segments rewritten: +%d -%d", len(ch.SegmentsInserted), len(ch.SegmentsDeleted))
			}
			if len(ch.TargetsUpserted)+len(ch.TargetsDeleted) != 0 {
				t.Fatalf("desired states rewritten: %d upserted, %d deleted", len(ch.TargetsUpserted), len(ch.TargetsDeleted))
			}
			if len(ch.SetsUpserted) != 1 || ch.SetsUpserted[0] != c.set || len(ch.SetsDeleted) != 0 {
				t.Fatalf("sets changed %v, deleted %v; want exactly %s", ch.SetsUpserted, ch.SetsDeleted, c.set)
			}
			for id, s := range ms.effective.Sets {
				was := before.Sets[id].Generation
				if (id == c.set) != (s.Generation > was) {
					t.Fatalf("set %s went generation %d -> %d", id, was, s.Generation)
				}
			}
			if len(rep.Changed) != c.versions {
				t.Fatalf("%d versions advanced, want %d", len(rep.Changed), c.versions)
			}
		})
	}
}

// BenchmarkRenderAddressChange measures render and plan compute on the
// 5,000-workload, 301-ruleset estate for one api workload and one
// monitoring workload changing address, through the engine (the
// incremental render, its structural change, and the adapter's join and
// plan of the workloads whose policy can have changed), beside the render
// of everything with its plan over every workload for the same change.
func BenchmarkRenderAddressChange(b *testing.B) {
	ctx := context.Background()
	for _, c := range []struct {
		name string
		pick func(*largeEstate) int
	}{
		{"api", func(le *largeEstate) int { return le.api }},
		{"monitoring", func(le *largeEstate) int { return le.mon }},
	} {
		b.Run("incremental/"+c.name, func(b *testing.B) {
			le := newLargeEstate(b)
			ms := newMemStore(le.in)
			engine := &compiler.Engine{Store: ms, Log: quiet}
			if _, err := engine.Render(ctx); err != nil {
				b.Fatal(err)
			}
			i := c.pick(le)
			b.ResetTimer()
			for range b.N {
				le.move(i)
				if _, err := engine.Render(ctx); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("whole-estate/"+c.name, func(b *testing.B) {
			le := newLargeEstate(b)
			previous := map[identity.WorkloadID]*innerwallv1.WorkloadPolicy{}
			for _, o := range compiler.Plan(previous, compiler.Render(le.in)) {
				previous[o.ID] = o.Policy
			}
			i := c.pick(le)
			b.ResetTimer()
			for range b.N {
				le.move(i)
				for _, o := range compiler.Plan(previous, compiler.Render(le.in)) {
					if o.Changed {
						previous[o.ID] = o.Policy
					}
				}
			}
		})
	}
}
