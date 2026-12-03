package store_test

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/innerwall-dev/innerwall/internal/compiler"
	"github.com/innerwall-dev/innerwall/internal/enroll"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/policy"
	"github.com/innerwall-dev/innerwall/internal/store"
	"github.com/innerwall-dev/innerwall/internal/storetest"
)

// loadEffective reads the persisted structure and the inputs under the
// render lock.
func loadEffective(t *testing.T, s *store.Store) (*compiler.Effective, *compiler.Inputs) {
	t.Helper()
	var e *compiler.Effective
	var in *compiler.Inputs
	err := s.RenderTx(context.Background(), func(ctx context.Context, tx compiler.Tx) error {
		var err error
		if in, err = tx.LoadInputs(ctx); err != nil {
			return err
		}
		e, err = tx.LoadEffective(ctx)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return e, in
}

// sameStructure compares two structures row for row, generations,
// revisions, barriers and the basis included.
func sameStructure(t *testing.T, got, want *compiler.Effective) {
	t.Helper()
	if len(got.Sets) != len(want.Sets) || len(got.Segments) != len(want.Segments) || len(got.Targets) != len(want.Targets) {
		t.Fatalf("persisted %d sets, %d segments, %d targets; want %d, %d, %d", len(got.Sets), len(got.Segments), len(got.Targets), len(want.Sets), len(want.Segments), len(want.Targets))
	}
	for id, w := range want.Sets {
		g := got.Sets[id]
		if g == nil || g.Generation != w.Generation || !slices.Equal(g.Members, w.Members) || g.Identity.ID() != id {
			t.Fatalf("set %s persisted as %+v, want %+v", id, g, w)
		}
	}
	for id, w := range want.Segments {
		g := got.Segments[id]
		if g == nil || compiler.NewSegment(g.Rules).ID != id || string(g.Content()) != string(w.Content()) {
			t.Fatalf("segment %s persisted as %+v", id, g)
		}
	}
	for id, w := range want.Targets {
		g := got.Targets[id]
		if g == nil || g.Revision != w.Revision || g.Mode != w.Mode || !slices.Equal(g.Segments, w.Segments) || !maps.Equal(g.Barrier, w.Barrier) {
			t.Fatalf("target %s persisted as %+v, want %+v", id, g, w)
		}
	}
	if !slices.Equal(got.IndexEntries(), want.IndexEntries()) {
		t.Fatalf("label index persisted as %v, want %v", got.IndexEntries(), want.IndexEntries())
	}
	if got.GenerationHigh != want.GenerationHigh || len(got.Workloads) != len(want.Workloads) || len(got.Authored) != len(want.Authored) {
		t.Fatalf("counter or basis differ: %d/%d, %d/%d, %d/%d", got.GenerationHigh, want.GenerationHigh, len(got.Workloads), len(want.Workloads), len(got.Authored), len(want.Authored))
	}
	for id, w := range want.Workloads {
		g := got.Workloads[id]
		if g == nil || !maps.Equal(g.Labels, w.Labels) || !slices.Equal(g.Addresses, w.Addresses) || g.Mode != w.Mode {
			t.Fatalf("workload basis of %s persisted as %+v, want %+v", id, g, w)
		}
	}
	for k, w := range want.Authored {
		g := got.Authored[k]
		if g == nil || g.Digest != w.Digest || !maps.EqualFunc(g.Scope, w.Scope, slices.Equal[[]string]) {
			t.Fatalf("authored basis of %v persisted as %+v, want %+v", k, g, w)
		}
	}
}

// TestEffectiveStateRoundTrip: what a render persists in Postgres reads
// back as exactly the structure it computed, the label index and basis
// included, so the next render starts from it; and an address change
// persists one set's new generation and members and no segment or desired
// state.
func TestEffectiveStateRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := storetest.Open(t)
	now := time.Now()
	engine := &compiler.Engine{Store: s}

	db := enrollWorkload(t, s, enroll.Label{Key: "role", Value: "db"}, enroll.Label{Key: "env", Value: "prod"})
	web := enrollWorkload(t, s, enroll.Label{Key: "role", Value: "web"}, enroll.Label{Key: "env", Value: "prod"})
	enrollWorkload(t, s, enroll.Label{Key: "role", Value: "web"}, enroll.Label{Key: "env", Value: "staging"})
	facts := func(addrs ...string) *innerwallv1.HostFacts {
		return &innerwallv1.HostFacts{Interfaces: []*innerwallv1.NetworkInterface{{Name: "eth0", Addresses: addrs}}}
	}
	if _, err := s.RecordFacts(ctx, db, facts("10.0.0.10/24"), now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordFacts(ctx, web, facts("10.0.0.20/24", "fd00::20/64"), now); err != nil {
		t.Fatal(err)
	}
	grp := &policy.AddressGroup{ID: uuid.New(), Name: "corp", CIDRs: []string{"192.168.0.0/16"}, CreatedAt: now, UpdatedAt: now}
	if err := s.CreateAddressGroup(ctx, grp); err != nil {
		t.Fatal(err)
	}
	rs := &policy.Ruleset{
		ID: uuid.New(), Name: "to-db", Enabled: true, CreatedAt: now, UpdatedAt: now,
		Scope: policy.Selector{"role": {"db"}},
		Rules: []policy.Rule{{
			ID: uuid.New(), Direction: innerwallv1.Direction_DIRECTION_INBOUND, Enabled: true,
			Peers: []policy.Peer{
				{Kind: policy.PeerWorkloads, Workloads: policy.Selector{"role": {"web"}, "env": {"prod"}}},
				{Kind: policy.PeerAddressGroup, AddressGroupID: grp.ID},
				{Kind: policy.PeerCIDR, CIDR: "203.0.113.0/24"},
			},
			Entries: []policy.ServiceEntry{{Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []policy.PortRange{{Start: 5432, End: 5432}}}},
		}},
	}
	if err := s.CreateRuleset(ctx, rs); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Render(ctx); err != nil {
		t.Fatal(err)
	}

	first, in := loadEffective(t, s)
	built, err := compiler.Advance(compiler.NewEffective(), in)
	if err != nil {
		t.Fatal(err)
	}
	sameStructure(t, first, built.Next)
	if len(first.Sets) != 3 || len(first.Targets) != 3 {
		t.Fatalf("persisted %d sets and %d targets", len(first.Sets), len(first.Targets))
	}
	// Nothing changed: the next render writes no row.
	again, err := compiler.Advance(first, in)
	if err != nil || !again.Empty() {
		t.Fatalf("a render of unchanged inputs would change %+v (%v)", again, err)
	}

	if _, err := s.RecordFacts(ctx, web, facts("10.0.0.21/24", "fd00::20/64"), now); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Render(ctx); err != nil {
		t.Fatal(err)
	}
	second, in := loadEffective(t, s)
	moved, err := compiler.Advance(first, in)
	if err != nil {
		t.Fatal(err)
	}
	sameStructure(t, second, moved.Next)
	webSet := compiler.SelectorSet(policy.Selector{"role": {"web"}, "env": {"prod"}})
	if !slices.Equal(moved.SetsUpserted, []string{webSet.ID()}) || len(moved.SegmentsInserted)+len(moved.TargetsUpserted) != 0 {
		t.Fatalf("address change moved sets %v, segments %v, targets %v", moved.SetsUpserted, moved.SegmentsInserted, moved.TargetsUpserted)
	}
	if got := second.Sets[webSet.ID()]; got.Generation <= first.Sets[webSet.ID()].Generation || !slices.Equal(got.Members, []string{"10.0.0.21", "fd00::20"}) {
		t.Fatalf("web set persisted as %+v", got)
	}
}
