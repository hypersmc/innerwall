package reconcile

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/innerwall-dev/innerwall/internal/agent/enforce"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft/nfttest"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// baseline activates revision 1: rule a admits set A to port 80.
func baseline(g *rig) *innerwallv1.EffectiveState {
	g.t.Helper()
	eff := g.send(snap(desired(1, enforced, []string{"seg1"}, map[string]uint64{"A": 3}),
		[]*innerwallv1.Segment{segment("seg1", tcpRule("a/tcp", 80, "A"))}, addrSet("A", 3, "10.0.0.1", "10.0.0.2")))
	if eff.GetInbound().GetActivation() != committed || eff.GetInbound().GetRevision() != 1 {
		g.t.Fatalf("baseline effective = %v", eff)
	}
	return eff
}

// TestActivationIsReadBackFromTheKernel activates a snapshot and checks
// that the effective state is the kernel's: the revision, mode and
// activation instant from the direction map, every set's generation from
// the generation map under its full id, the members in the kernel set
// named from the id, and the persisted state written before the kernel.
func TestActivationIsReadBackFromTheKernel(t *testing.T) {
	g := newRig(t)
	eff := baseline(g)
	tb := g.k.Snapshot()
	key := KernelKey(sid("A"))
	if tb.Dirs[uint32(inbound)].Revision != 1 || tb.Dirs[uint32(inbound)].Mode != enforced || tb.Gens[key] != 3 {
		t.Fatalf("kernel record %v gens %v", tb.Dirs, tb.Gens)
	}
	if got := tb.Members(key); !slices.Equal(got, []string{"10.0.0.1", "10.0.0.2"}) {
		t.Fatalf("kernel members = %v", got)
	}
	if !eff.GetInbound().GetActivatedAt().AsTime().Equal(time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)) ||
		eff.GetInbound().GetMode() != enforced || eff.GetInbound().GetDesiredRevision() != 1 || installed(eff)[sid("A")] != 3 {
		t.Fatalf("effective = %v", eff)
	}
	if _, err := os.Stat(g.path()); err != nil {
		t.Fatalf("desired state not persisted: %v", err)
	}
	if !strings.Contains(strings.Join(tb.Chains[nft.ChainName], "\n"), `"innerwall rule a/tcp mark 1"`) {
		t.Fatalf("chain = %v", tb.Chains[nft.ChainName])
	}
}

// TestMissingSetKeepsPreviousStateEnforcing sends a revision whose new rule
// references a set not yet held. The previous revision keeps enforcing,
// the effective state says why, a change of membership to the set the
// installed structure references is still installed, on its own, without
// the chain moving, and the revision activates when the set arrives.
func TestMissingSetKeepsPreviousStateEnforcing(t *testing.T) {
	g := newRig(t)
	baseline(g)
	chain := g.k.Snapshot().Chains[nft.ChainName]

	g.send(pieceSegment(segment("seg2", tcpRule("a/tcp", 80, "A"), tcpRule("b/tcp", 443, "B"))))
	eff := g.send(pieceDesired(desired(2, enforced, []string{"seg2"}, map[string]uint64{"A": 3, "B": 5})))
	in := eff.GetInbound()
	if in.GetActivation() != notActive || in.GetRevision() != 1 || in.GetDesiredRevision() != 2 ||
		!strings.Contains(in.GetReason(), sid("B")) || len(in.GetSetsBehindFloor()) != 1 || in.GetSetsBehindFloor()[0].GetFloor() != 5 {
		t.Fatalf("waiting effective = %v", eff)
	}
	if got := g.k.Snapshot().Chains[nft.ChainName]; !slices.Equal(got, chain) {
		t.Fatalf("the chain changed while waiting:\n%v", got)
	}

	// Membership of A moves: installed on its own, the chain untouched.
	before := len(g.k.Applied())
	eff = g.send(pieceChange("A", 3, 4, []string{"10.0.0.3"}, []string{"10.0.0.1"}))
	scripts := g.k.Applied()
	if len(scripts) != before+1 || strings.Contains(scripts[len(scripts)-1], "chain") || strings.Contains(scripts[len(scripts)-1], nft.DirectionMap) {
		t.Fatalf("membership change while waiting was not element updates alone:\n%s", scripts[len(scripts)-1])
	}
	tb := g.k.Snapshot()
	if !slices.Equal(tb.Members(KernelKey(sid("A"))), []string{"10.0.0.2", "10.0.0.3"}) || tb.Gens[KernelKey(sid("A"))] != 4 || installed(eff)[sid("A")] != 4 ||
		eff.GetInbound().GetRevision() != 1 || eff.GetInbound().GetActivation() != notActive {
		t.Fatalf("after the change: members %v, effective %v", tb.Members(KernelKey(sid("A"))), eff)
	}

	// B arrives below its floor: still waiting. At its floor: activated.
	eff = g.send(pieceSet(addrSet("B", 4, "10.0.0.9")))
	if eff.GetInbound().GetActivation() != notActive || !strings.Contains(eff.GetInbound().GetReason(), "below its floor") {
		t.Fatalf("set below floor: %v", eff)
	}
	eff = g.send(pieceSet(addrSet("B", 5, "10.0.0.9")))
	if eff.GetInbound().GetActivation() != committed || eff.GetInbound().GetRevision() != 2 || installed(eff)[sid("B")] != 5 {
		t.Fatalf("after B arrived: %v", eff)
	}
}

// TestSetChangeWithoutBaseIsRefused sends set changes whose base the
// agent does not hold on the stream: one from another generation, one for
// a set never sent, and one sent on an earlier stream. None is applied,
// each is reported once with the generation held, and the set sent whole
// is accepted.
func TestSetChangeWithoutBaseIsRefused(t *testing.T) {
	g := newRig(t)
	baseline(g)
	before := len(g.k.Applied())
	eff := g.send(pieceChange("A", 2, 4, []string{"10.0.0.7"}, nil))
	if rs := eff.GetRefusedSetChanges(); len(rs) != 1 || rs[0].GetSetId() != sid("A") || rs[0].GetHeldGeneration() != 3 || rs[0].GetFromGeneration() != 2 {
		t.Fatalf("refusals = %v", rs)
	}
	if len(g.k.Applied()) != before || g.r.Held().Sets[sid("A")].Generation != 3 {
		t.Fatal("a refused change was applied")
	}
	eff = g.send(pieceChange("Z", 1, 2, []string{"10.0.0.7"}, nil))
	if rs := eff.GetRefusedSetChanges(); len(rs) != 1 || rs[0].GetHeldGeneration() != 0 {
		t.Fatalf("refusal of an unheld set = %v", rs)
	}
	if eff = g.r.Converge(context.Background()); len(eff.GetRefusedSetChanges()) != 0 {
		t.Fatal("a refusal was reported twice")
	}

	// A new stream: the set held from the earlier one is not a base.
	g.r.BeginStream()
	eff = g.send(pieceChange("A", 3, 4, []string{"10.0.0.7"}, nil))
	if rs := eff.GetRefusedSetChanges(); len(rs) != 1 || rs[0].GetHeldGeneration() != 0 {
		t.Fatalf("refusal across streams = %v", rs)
	}
	eff = g.send(pieceSet(addrSet("A", 4, "10.0.0.7")))
	if installed(eff)[sid("A")] != 4 || len(eff.GetRefusedSetChanges()) != 0 {
		t.Fatalf("whole set after the refusal: %v", eff)
	}
}

// TestUnknownRequiredFeatureChangesNothing sends a snapshot and a desired
// state naming a feature this agent does not know: neither the persisted
// state nor the kernel changes, the effective state is the one kept, and
// the refusal names the features.
func TestUnknownRequiredFeatureChangesNothing(t *testing.T) {
	g := newRig(t)
	baseline(g)
	file, _ := os.ReadFile(g.path())
	before := len(g.k.Applied())
	for _, u := range []*innerwallv1.DesiredUpdate{
		snap(desired(9, simulation, []string{"seg1"}, nil, "known-feature", "warp-drive"), []*innerwallv1.Segment{segment("seg1", tcpRule("a/tcp", 80, "A"))}, addrSet("A", 3)),
		pieceDesired(desired(9, simulation, []string{"seg1"}, nil, "warp-drive")),
	} {
		took, err := g.r.Accept(u)
		if err != nil || took {
			t.Fatalf("accept = %v, %v", took, err)
		}
		eff := g.r.Converge(context.Background())
		if got := eff.GetRefused().GetUnknownFeatures(); !slices.Equal(got, []string{"warp-drive"}) || eff.GetRefused().GetRevision() != 9 {
			t.Fatalf("refusal = %v", eff.GetRefused())
		}
		if eff.GetInbound().GetActivation() != committed || eff.GetInbound().GetRevision() != 1 || eff.GetInbound().GetDesiredRevision() != 1 {
			t.Fatalf("effective after the refusal = %v", eff)
		}
	}
	after, _ := os.ReadFile(g.path())
	if string(after) != string(file) || len(g.k.Applied()) != before {
		t.Fatal("an incompatible desired state changed the persisted state or the kernel")
	}
}

// TestTransientKernelFailureRetriesBoundedly fails the kernel's next
// transactions: two failures are absorbed by the bounded retry; five
// exhaust it, the installed state keeps enforcing, the effective state
// says why, and the next heartbeat's observation retries and converges.
func TestTransientKernelFailureRetriesBoundedly(t *testing.T) {
	g := newRig(t)
	baseline(g)
	g.k.Fail(2)
	eff := g.send(pieceChange("A", 3, 4, []string{"10.0.0.5"}, nil))
	if installed(eff)[sid("A")] != 4 {
		t.Fatalf("two failures were not retried through: %v", eff)
	}
	g.k.Fail(5)
	eff = g.send(pieceDesired(desired(2, simulation, []string{"seg1"}, nil)))
	if eff.GetInbound().GetActivation() != notActive || eff.GetInbound().GetRevision() != 1 || !strings.Contains(eff.GetInbound().GetReason(), nfttest.ErrInjected.Error()) {
		t.Fatalf("after exhausted retries: %v", eff)
	}
	eff, ok := g.r.Observe(context.Background())
	if !ok || eff.GetInbound().GetActivation() != committed || eff.GetInbound().GetMode() != simulation {
		t.Fatalf("the heartbeat's retry: %v %v", ok, eff)
	}
	if _, ok := g.r.Observe(context.Background()); ok {
		t.Fatal("an unchanged read-back was reported again")
	}
	// A table removed behind the agent is a change of the read-back.
	g.k.Drop()
	if eff, ok := g.r.Observe(context.Background()); !ok || eff.GetInbound().GetRevision() != 0 || eff.GetInbound().GetActivation() != notActive {
		t.Fatalf("after the table was dropped: %v %v", ok, eff)
	}
}

// TestPersistedStateRefusedLoadsNothing writes, in the desired state's
// place, a file with a bad checksum, one of a newer format, one of the
// earlier desired-state format and one of the per-workload policy file's
// format. Each loads nothing, leaves the kernel exactly as it is, is
// returned as its error, and is reported UNKNOWN with the reason; a good
// file restores before anything else, building an absent table whole.
func TestPersistedStateRefusedLoadsNothing(t *testing.T) {
	g := newRig(t)
	baseline(g)
	good, err := os.ReadFile(g.path())
	if err != nil {
		t.Fatal(err)
	}
	body := good[len(currentLine):]
	tampered := append([]byte{}, good...)
	tampered[len(currentLine)+3] ^= 0x20
	for name, c := range map[string]struct {
		data []byte
		want error
	}{
		"checksum": {tampered, ErrCorrupt},
		"newer":    {append([]byte("innerwall-desired-v3\n"), body...), ErrNewerFormat},
		"earlier":  {append([]byte("innerwall-desired-v1\n"), body...), ErrEarlierFormat},
		"policy":   {append([]byte("innerwall-policy-v1\n"), body...), ErrEarlierFormat},
		"foreign":  {[]byte("not a state file"), ErrCorrupt},
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(g.path(), c.data, 0o600); err != nil {
				t.Fatal(err)
			}
			before, applies := g.k.Snapshot(), len(g.k.Applied())
			r := g.reconciler()
			if err := r.Restore(context.Background()); !errors.Is(err, c.want) {
				t.Fatalf("restore = %v, want %v", err, c.want)
			}
			if len(g.k.Applied()) != applies || !tablesEqual(g.k.Snapshot(), before) {
				t.Fatal("a refused persisted state touched the kernel")
			}
			eff := r.Effective(context.Background())
			if eff.GetInbound().GetActivation() != unknown || !strings.Contains(eff.GetInbound().GetReason(), "not loaded") || eff.GetInbound().GetRevision() != 1 {
				t.Fatalf("effective = %v", eff)
			}
			if !r.Expected() {
				t.Fatal("a refused persisted state does not expect a table")
			}
		})
	}

	// The good file, after a reboot: the table is gone, and the restore
	// rebuilds it before anything is dialed.
	if err := os.WriteFile(g.path(), good, 0o600); err != nil {
		t.Fatal(err)
	}
	g.k.Drop()
	r := g.reconciler()
	if err := r.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	eff := r.Effective(context.Background())
	if eff.GetInbound().GetActivation() != committed || eff.GetInbound().GetRevision() != 1 || installed(eff)[sid("A")] != 3 {
		t.Fatalf("restored effective = %v", eff)
	}
}

func tablesEqual(a, b *nfttest.Table) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	if a == nil {
		return true
	}
	if a.Comment != b.Comment || len(a.Gens) != len(b.Gens) || len(a.Chains) != len(b.Chains) || len(a.Sets) != len(b.Sets) || len(a.Dirs) != len(b.Dirs) {
		return false
	}
	for k, v := range a.Gens {
		if b.Gens[k] != v {
			return false
		}
	}
	for k, v := range a.Chains {
		if !slices.Equal(b.Chains[k], v) {
			return false
		}
	}
	for k, v := range a.Dirs {
		if b.Dirs[k] != v {
			return false
		}
	}
	return true
}

// TestRestoreFailureWithNoTableReportsAbsent is a host rebooted onto a
// persisted state it cannot read: no table is installed in its place, and
// the heartbeat's presence check reports the owned table absent.
func TestRestoreFailureWithNoTableReportsAbsent(t *testing.T) {
	g := newRig(t)
	if err := os.WriteFile(g.path(), []byte("innerwall-desired-v9\nwhatever"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := g.r.Restore(context.Background()); !errors.Is(err, ErrNewerFormat) {
		t.Fatalf("restore = %v", err)
	}
	if len(g.k.Applied()) != 0 || g.k.Snapshot() != nil {
		t.Fatal("something was installed in place of the unreadable state")
	}
	p := &enforce.Presence{
		Probe: func(ctx context.Context) (bool, error) {
			names, err := g.k.Tables(ctx)
			return slices.Contains(names, nft.DefaultTable), err
		},
		Installed: g.r.Expected,
		Log:       quiet,
	}
	if st := p.Check(context.Background()); st != innerwallv1.OwnedTableState_OWNED_TABLE_STATE_ABSENT {
		t.Fatalf("presence = %v, want absent", st)
	}
}

// TestRestartReadsBackWithoutApplying is a daemon restart: a new
// reconciler loads the persisted state and reports the kernel's revision,
// mode and generations before it applies anything.
func TestRestartReadsBackWithoutApplying(t *testing.T) {
	g := newRig(t)
	baseline(g)
	applies := len(g.k.Applied())
	r := g.reconciler()
	if ok, err := r.Load(); !ok || err != nil {
		t.Fatalf("load = %v, %v", ok, err)
	}
	eff := r.Effective(context.Background())
	if len(g.k.Applied()) != applies || eff.GetInbound().GetActivation() != committed || eff.GetInbound().GetRevision() != 1 ||
		eff.GetInbound().GetMode() != enforced || installed(eff)[sid("A")] != 3 {
		t.Fatalf("read back after a restart: %v", eff)
	}
	// Attribution survives the restart through the persisted allocation.
	if d, id := r.Classify(nft.RuleMark(1)); d != innerwallv1.PolicyDecision_POLICY_DECISION_ALLOWED || id != "a/tcp" {
		t.Fatalf("classify = %v %s", d, id)
	}
}

// TestVisibilityHoldsDesiredStateAndInstallsOnlyObservation persists a
// visibility desired state whose segment references a set, and checks the
// kernel holds the observation chain and no set.
func TestVisibilityHoldsDesiredStateAndInstallsOnlyObservation(t *testing.T) {
	g := newRig(t)
	eff := g.send(snap(desired(1, visibility, []string{"seg1"}, nil),
		[]*innerwallv1.Segment{segment("seg1", tcpRule("a/tcp", 80, "A"))}, addrSet("A", 1, "10.0.0.1")))
	tb := g.k.Snapshot()
	if eff.GetInbound().GetActivation() != committed || len(tb.Sets) != 0 || len(tb.Chains[nft.ObserveChainName]) != 1 || len(tb.Chains) != 1 {
		t.Fatalf("visibility kernel: %+v effective %v", tb, eff)
	}
	if g.r.Held().Sets[sid("A")] == nil {
		t.Fatal("visibility does not hold the desired state's sets")
	}
}

// TestMalformedPiecesAreRefused checks the validation a piece passes
// before it is persisted.
func TestMalformedPiecesAreRefused(t *testing.T) {
	g := newRig(t)
	baseline(g)
	file, _ := os.ReadFile(g.path())
	bad := addrSet("A", 4, "not-an-address")
	for name, u := range map[string]*innerwallv1.DesiredUpdate{
		"member":     pieceSet(bad),
		"set id":     pieceSet(&innerwallv1.PeerSet{SetId: "short", ElementType: innerwallv1.SetElementType_SET_ELEMENT_TYPE_ADDRESS, Reach: innerwallv1.Reach_REACH_EXACT, Generation: 1}),
		"no mode":    pieceDesired(desired(5, innerwallv1.EnforcementMode_ENFORCEMENT_MODE_UNSPECIFIED, []string{"seg1"}, nil)),
		"rule quote": pieceSegment(segment("seg9", tcpRule(`a"/tcp`, 80, "A"))),
	} {
		if took, err := g.r.Accept(u); took || err != nil {
			t.Fatalf("%s: accept = %v %v", name, took, err)
		}
		if eff := g.r.Converge(context.Background()); eff.GetRefused().GetReason() == "" {
			t.Fatalf("%s: no refusal reported: %v", name, eff)
		}
	}
	if after, _ := os.ReadFile(g.path()); string(after) != string(file) {
		t.Fatal("a malformed piece changed the persisted state")
	}
}

// TestRestoreOntoMatchingKernelAppliesNothing is a start onto a kernel
// whose direction map records the persisted desired revision: the restore
// reads it back and applies nothing. A set persisted ahead of the kernel
// (a crash between the durable write and the transaction) is refilled on
// its own, the chain untouched.
func TestRestoreOntoMatchingKernelAppliesNothing(t *testing.T) {
	g := newRig(t)
	baseline(g)
	applies := len(g.k.Applied())
	r := g.reconciler()
	if err := r.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(g.k.Applied()) != applies {
		t.Fatalf("a restore onto the same revision applied:\n%s", g.k.Applied()[applies:])
	}

	// The set moves on disk only, as if the agent died before the kernel.
	h := r.Held().clone()
	h.Sets[sid("A")] = &Set{ID: sid("A"), Element: innerwallv1.SetElementType_SET_ELEMENT_TYPE_ADDRESS, Reach: innerwallv1.Reach_REACH_EXACT, Generation: 4, Members: []string{"10.0.0.4"}}
	if err := (File{Path: g.path()}).Save(h); err != nil {
		t.Fatal(err)
	}
	r = g.reconciler()
	if err := r.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	scripts := g.k.Applied()
	if len(scripts) != applies+1 || strings.Contains(scripts[applies], "chain") {
		t.Fatalf("restore with a set ahead of the kernel applied:\n%s", strings.Join(scripts[applies:], "\n---\n"))
	}
	tb := g.k.Snapshot()
	if !slices.Equal(tb.Members(KernelKey(sid("A"))), []string{"10.0.0.4"}) || tb.Gens[KernelKey(sid("A"))] != 4 {
		t.Fatalf("kernel after restore: %v gens %v", tb.Members(KernelKey(sid("A"))), tb.Gens)
	}
}
