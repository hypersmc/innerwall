package gateway_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	"github.com/innerwall-dev/innerwall/internal/agent/credential"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft/nfttest"
	"github.com/innerwall-dev/innerwall/internal/agent/reconcile"
	agentsync "github.com/innerwall-dev/innerwall/internal/agent/sync"
	"github.com/innerwall-dev/innerwall/internal/compiler"
	"github.com/innerwall-dev/innerwall/internal/enroll"
	"github.com/innerwall-dev/innerwall/internal/fleet"
	"github.com/innerwall-dev/innerwall/internal/gateway"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/policy"
	"github.com/innerwall-dev/innerwall/internal/registry"
	"github.com/innerwall-dev/innerwall/internal/store"
	"github.com/innerwall-dev/innerwall/internal/storetest"
)

// The end-to-end convergence property (ADR-0024 decision 10): the real
// incremental compiler and the real gateway sender on two control-plane
// replicas over one Postgres, and real agent daemons and reconcilers over
// the model of the owned table, joined by real gRPC streams. A seeded
// random sequence of authored edits, enrollments, label, address and mode
// changes and retirements is driven, interleaved with stream reconnects, a
// replica's notification listener lost and recovered, refused set changes
// and injected kernel failures. After each step the estate is let quiesce,
// and then:
//
//   - every live agent's effective state, read back from its kernel,
//     equals the control plane's desired state for it: the revision and
//     mode committed, and every referenced set installed at the persisted
//     generation with the persisted members;
//   - the effective state stored for it equals what the agent last
//     reported;
//   - no direction was ever active with a referenced set below its floor,
//     checked after every committed kernel transaction.
//
// The sequence of operations is reproducible from its seed; the
// interleaving of the streams with it is not, which is what the property
// is about. INNERWALL_CONVERGENCE_SEEDS and INNERWALL_CONVERGENCE_STEPS
// run it longer.

const (
	convergenceSeeds = 6
	convergenceSteps = 20
	quiesceTimeout   = 30 * time.Second
)

func envInt(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return v
	}
	return def
}

// lossyEvents is a replica's notification listener that the test can
// lose and recover: while lost, announcements and directives on the
// channel never reach the replica, and recovering it is a listener
// (re)connect, after which the replica reconciles every live stream.
type lossyEvents struct {
	st      *store.Store
	mu      sync.Mutex
	cancel  context.CancelFunc
	down    chan struct{}
	restore chan struct{}
	ready   chan struct{}
}

func newLossyEvents(st *store.Store) *lossyEvents {
	return &lossyEvents{st: st, down: make(chan struct{}, 1), restore: make(chan struct{}), ready: make(chan struct{}, 1)}
}

func (l *lossyEvents) ListenPolicyChanges(ctx context.Context, log *slog.Logger, onReady func(), fn func(compiler.Announcement), directed func(compiler.Directive)) error {
	for {
		lctx, cancel := context.WithCancel(ctx)
		l.mu.Lock()
		l.cancel = cancel
		l.mu.Unlock()
		_ = l.st.ListenPolicyChanges(lctx, log, func() {
			onReady()
			select {
			case l.ready <- struct{}{}:
			default:
			}
		}, fn, directed)
		cancel()
		if ctx.Err() != nil {
			return nil
		}
		l.down <- struct{}{}
		select {
		case <-ctx.Done():
			return nil
		case <-l.restore:
		}
	}
}

func (l *lossyEvents) awaitReady(t *testing.T) {
	t.Helper()
	select {
	case <-l.ready:
	case <-time.After(10 * time.Second):
		t.Fatal("the replica's listener never became ready")
	}
}

// lose ends the listener and waits until it is down.
func (l *lossyEvents) lose(t *testing.T) {
	t.Helper()
	l.mu.Lock()
	cancel := l.cancel
	l.mu.Unlock()
	cancel()
	select {
	case <-l.down:
	case <-time.After(10 * time.Second):
		t.Fatal("the replica's listener did not go down")
	}
}

// recover restarts the listener and waits until it is ready again.
func (l *lossyEvents) recover(t *testing.T) {
	t.Helper()
	l.restore <- struct{}{}
	l.awaitReady(t)
}

// watchedPath is the agent's desired-state path as the daemon sees it,
// with the test's hands on it: it records each revision's barrier as it
// arrives, the effective state last handed to the daemon to send, and can
// corrupt the base of the next set change so the agent refuses it.
type watchedPath struct {
	inner *reconcile.Host

	mu          sync.Mutex
	barriers    map[uint64]map[string]uint64 // revision -> kernel key -> floor
	last        *innerwallv1.EffectiveState
	corruptNext bool
}

func (w *watchedPath) BeginStream() { w.inner.BeginStream() }

func (w *watchedPath) Accept(u *innerwallv1.DesiredUpdate) (bool, error) {
	var d *innerwallv1.DirectionDesired
	switch p := u.GetPiece().(type) {
	case *innerwallv1.DesiredUpdate_Snapshot:
		d = p.Snapshot.GetDesired().GetInbound()
	case *innerwallv1.DesiredUpdate_Desired:
		d = p.Desired.GetInbound()
	case *innerwallv1.DesiredUpdate_SetChange:
		w.mu.Lock()
		corrupt := w.corruptNext
		w.corruptNext = false
		w.mu.Unlock()
		if corrupt {
			c := proto.Clone(p.SetChange).(*innerwallv1.PeerSetChange) //nolint:forcetypeassert // Clone returns its argument's type
			c.FromGeneration += 1000
			c.ToGeneration += 1000
			u = &innerwallv1.DesiredUpdate{Target: u.GetTarget(), Piece: &innerwallv1.DesiredUpdate_SetChange{SetChange: c}}
		}
	}
	if d != nil {
		floors := map[string]uint64{}
		for id, g := range d.GetBarrier() {
			floors[reconcile.KernelKey(id)] = g
		}
		w.mu.Lock()
		w.barriers[d.GetRevision()] = floors
		w.mu.Unlock()
	}
	return w.inner.Accept(u)
}

func (w *watchedPath) note(effs []*innerwallv1.EffectiveState) []*innerwallv1.EffectiveState {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, e := range effs {
		if e.GetTarget() == reconcile.HostTarget {
			w.last = proto.Clone(e).(*innerwallv1.EffectiveState) //nolint:forcetypeassert // Clone returns its argument's type
		}
	}
	return effs
}

func (w *watchedPath) Converge(ctx context.Context, target string) []*innerwallv1.EffectiveState {
	return w.note(w.inner.Converge(ctx, target))
}

func (w *watchedPath) Observe(ctx context.Context) []*innerwallv1.EffectiveState {
	return w.note(w.inner.Observe(ctx))
}

func (w *watchedPath) lastReported() *innerwallv1.EffectiveState {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.last
}

// e2eAgent is one enrolled host: a real daemon over a real reconciler and
// the model of its owned table.
type e2eAgent struct {
	name   string
	id     identity.WorkloadID
	labels []registry.Label
	facts  atomic.Pointer[innerwallv1.HostFacts]
	k      *nfttest.Kernel
	rec    *reconcile.Reconciler
	path   *watchedPath
	cancel context.CancelFunc
	done   chan error

	connMu sync.Mutex
	conn   io.Closer

	violMu     sync.Mutex
	violations []string
}

// drop closes the agent's current connection: the stream ends and the
// daemon redials with its backoff.
func (a *e2eAgent) drop() {
	a.connMu.Lock()
	defer a.connMu.Unlock()
	if a.conn != nil {
		_ = a.conn.Close()
		a.conn = nil
	}
}

func (a *e2eAgent) stop() {
	a.cancel()
	<-a.done
}

// convergence is one run of the property.
type convergence struct {
	t        *testing.T
	ctx      context.Context
	rng      *rand.Rand
	st       *store.Store
	replicas []*harness
	events   []*lossyEvents
	fleet    *fleet.Service
	authors  *policy.Authoring
	tokens   map[string]string
	agents   []*e2eAgent
	rulesets []uuid.UUID
	enrolled int
	quiet    *slog.Logger
	log      []string
}

var convergenceRoles = []string{"db", "web", "cache"}

func TestEndToEndConvergenceProperty(t *testing.T) {
	seeds := envInt("INNERWALL_CONVERGENCE_SEEDS", convergenceSeeds)
	steps := envInt("INNERWALL_CONVERGENCE_STEPS", convergenceSteps)
	for seed := range uint64(seeds) { //nolint:gosec // small
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			start := time.Now()
			c := newConvergence(t, seed)
			for i := range steps {
				op := c.step()
				c.log = append(c.log, op)
				c.quiesce(fmt.Sprintf("step %d (%s)", i, op))
			}
			t.Logf("seed %d: %d steps in %v: %s", seed, steps, time.Since(start).Round(time.Millisecond), strings.Join(c.log, ", "))
			for _, a := range c.agents {
				a.stop()
			}
		})
	}
}

func newConvergence(t *testing.T, seed uint64) *convergence {
	t.Helper()
	st := storetest.Open(t)
	ctx, cancel := context.WithCancel(operatorContext(context.Background()))
	t.Cleanup(cancel)
	c := &convergence{
		t: t, ctx: ctx, st: st, rng: rand.New(rand.NewPCG(seed, 0xc0a1e5ce)), //nolint:gosec // test sequence
		tokens: map[string]string{}, quiet: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	syncCfg := &innerwallv1.SyncConfig{HeartbeatIntervalSeconds: 1, InventoryReportIntervalSeconds: 1, FlowAggregationWindowSeconds: 60, FlowBatchMaxRecords: 100}
	for i := range 2 {
		ev := newLossyEvents(st)
		opt := func(d *gateway.Deps) { d.Events, d.SyncConfig, d.Log = ev, syncCfg, c.quiet }
		var h *harness
		if i == 0 {
			h = newHarness(t, st, opt)
		} else {
			h = newHarnessWith(t, st, c.replicas[0].authority, opt)
		}
		ev.awaitReady(t)
		c.replicas = append(c.replicas, h)
		c.events = append(c.events, ev)
	}
	c.fleet = fleetOver(st, c.replicas[0], nil)
	c.authors = &policy.Authoring{Store: st, Renderer: renderer{c.replicas[0].engine}}
	for _, role := range convergenceRoles {
		token, _, err := c.replicas[0].service.MintToken(ctx, role, []enroll.Label{{Key: "role", Value: role}}, 0)
		if err != nil {
			t.Fatal(err)
		}
		c.tokens[role] = token
	}
	c.createRuleset("db", "web", 5432)
	c.createRuleset("web", "cache", 443)
	for _, role := range []string{"db", "web", "web", "cache"} {
		c.enroll(role)
	}
	c.quiesce("start")
	return c
}

// --- operations ---------------------------------------------------------

func (c *convergence) pick(n int) int { return c.rng.IntN(n) }

func (c *convergence) role() string { return convergenceRoles[c.pick(len(convergenceRoles))] }

func (c *convergence) agent() *e2eAgent { return c.agents[c.pick(len(c.agents))] }

func (c *convergence) address() string {
	return fmt.Sprintf("10.7.%d.%d/24", c.enrolled%250, 1+c.pick(250))
}

func (c *convergence) createRuleset(scope, peer string, port uint32) {
	c.t.Helper()
	rs := &policy.Ruleset{Name: fmt.Sprintf("rs-%d", len(c.rulesets)+c.pick(1_000_000)), Enabled: true, Scope: policy.Selector{"role": {scope}}, Rules: []policy.Rule{c.rule(peer, port)}}
	if err := c.authors.CreateRuleset(c.ctx, rs); err != nil {
		c.t.Fatal(err)
	}
	c.rulesets = append(c.rulesets, rs.ID)
}

// rule admits peers of a role, or, one time in four, a literal prefix.
func (c *convergence) rule(peer string, port uint32) policy.Rule {
	p := policy.Peer{Kind: policy.PeerWorkloads, Workloads: policy.Selector{"role": {peer}}}
	if c.pick(4) == 0 {
		p = policy.Peer{Kind: policy.PeerCIDR, CIDR: fmt.Sprintf("192.0.2.%d/32", c.pick(250))}
	}
	return policy.Rule{Direction: innerwallv1.Direction_DIRECTION_INBOUND, Enabled: true, Peers: []policy.Peer{p},
		Entries: []policy.ServiceEntry{{Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []policy.PortRange{{Start: port, End: port}}}}}
}

func (c *convergence) edit() string {
	c.t.Helper()
	switch {
	case len(c.rulesets) < 3 && c.pick(3) == 0:
		c.createRuleset(c.role(), c.role(), uint32(1000+c.pick(50))) //nolint:gosec // small
		return "edit:create"
	case len(c.rulesets) > 1 && c.pick(4) == 0:
		i := c.pick(len(c.rulesets))
		if err := c.authors.DeleteRuleset(c.ctx, c.rulesets[i], ""); err != nil {
			c.t.Fatal(err)
		}
		c.rulesets = slices.Delete(c.rulesets, i, i+1)
		return "edit:delete"
	default:
		rs, err := c.st.GetRuleset(c.ctx, c.rulesets[c.pick(len(c.rulesets))])
		if err != nil {
			c.t.Fatal(err)
		}
		if c.pick(2) == 0 {
			rs.Rules = append(rs.Rules, c.rule(c.role(), uint32(2000+c.pick(50)))) //nolint:gosec // small
		} else {
			rs.Rules = []policy.Rule{c.rule(c.role(), uint32(3000+c.pick(50)))} //nolint:gosec // small
		}
		if err := c.authors.UpdateRuleset(c.ctx, rs, ""); err != nil {
			c.t.Fatal(err)
		}
		return "edit:update"
	}
}

// enroll enrolls a host of role and starts its daemon.
func (c *convergence) enroll(role string) *e2eAgent {
	c.t.Helper()
	c.enrolled++
	a := &e2eAgent{name: fmt.Sprintf("%s-%d", role, c.enrolled), labels: []registry.Label{{Key: "role", Value: role}}, k: &nfttest.Kernel{}}
	addr := c.address()
	a.facts.Store(facts(a.name, addr))
	ta := enrollAgent(c.t, c.replicas[0], c.tokens[role], a.name, addr)
	a.id = ta.id
	dir := c.t.TempDir()
	a.rec = reconcile.New(reconcile.Config{
		Target: reconcile.HostTarget, Runner: a.k,
		File:    reconcile.File{Path: reconcile.FilePath(dir, reconcile.HostTarget)},
		Earlier: reconcile.EarlierPolicyPath(dir), MarksPath: nft.MarksPath(dir),
		Sleep: func(context.Context, time.Duration) {}, Log: c.quiet,
	})
	a.path = &watchedPath{inner: reconcile.NewHost(a.rec), barriers: map[uint64]map[string]uint64{}}
	// No direction is ever active with a referenced set below its floor:
	// checked after every committed transaction, in the kernel's own
	// record of what it enforces.
	a.k.OnCommit = func(tb *nfttest.Table) {
		rec, ok := tb.Dirs[uint32(innerwallv1.Direction_DIRECTION_INBOUND)]
		if !ok {
			return
		}
		a.path.mu.Lock()
		floors, known := a.path.barriers[rec.Revision]
		a.path.mu.Unlock()
		for _, key := range tb.ReferencedKeys() {
			if gen := tb.Gens[key]; !known || gen < max(floors[key], 1) {
				a.violMu.Lock()
				a.violations = append(a.violations, fmt.Sprintf("revision %d active with set %s at generation %d, floor %d (barrier known %v)", rec.Revision, key, gen, floors[key], known))
				a.violMu.Unlock()
			}
		}
	}
	holder, err := credential.LoadHolder(*ta.cred)
	if err != nil {
		c.t.Fatal(err)
	}
	dialRng := rand.New(rand.NewPCG(uint64(c.enrolled), 0xd1a1)) //nolint:gosec // which replica, not secrecy
	replicas := c.replicas
	daemon := agentsync.New(agentsync.Config{
		Server: "replica", Holder: holder, Desired: a.path, AgentVersion: "test", Log: c.quiet,
		Facts:       func() *innerwallv1.HostFacts { return a.facts.Load() },
		BackoffBase: 5 * time.Millisecond, BackoffCap: 40 * time.Millisecond, HelloTimeout: 5 * time.Second,
		Dial: func(ctx context.Context, _ string, holder *credential.Holder) (innerwallv1.AgentServiceClient, io.Closer, error) {
			client, closer, err := agentsync.DialGRPC(ctx, replicas[dialRng.IntN(len(replicas))].addr, holder)
			if err == nil {
				a.connMu.Lock()
				a.conn = closer
				a.connMu.Unlock()
			}
			return client, closer, err
		},
	})
	dctx, cancel := context.WithCancel(c.ctx)
	a.cancel, a.done = cancel, make(chan error, 1)
	go func() { a.done <- daemon.Run(dctx) }()
	c.agents = append(c.agents, a)
	return a
}

func (c *convergence) labels() string {
	c.t.Helper()
	a := c.agent()
	a.labels = []registry.Label{{Key: "role", Value: c.role()}}
	if err := c.fleet.SetLabels(c.ctx, a.id, a.labels, ""); err != nil {
		c.t.Fatal(err)
	}
	return "labels"
}

// moveAddress changes a host's address; the agent reports it with its
// next inventory, or at once in the Hello of a new stream.
func (c *convergence) moveAddress() string {
	c.t.Helper()
	a := c.agent()
	addr := c.address()
	a.facts.Store(facts(a.name, addr))
	op := "address"
	if c.pick(2) == 0 {
		a.drop()
		op = "address+reconnect"
	}
	// The change is the control plane's once the registry holds it; only
	// then is there something to converge to.
	want := netip.MustParsePrefix(addr).Addr()
	deadline := time.Now().Add(quiesceTimeout)
	for {
		w, err := c.st.LookupWorkload(c.ctx, a.id)
		if err != nil {
			c.t.Fatal(err)
		}
		if slices.Contains(w.Addresses, want) {
			return op
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("%s: the address %s never reached the registry", a.name, addr)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (c *convergence) mode() string {
	c.t.Helper()
	modes := []innerwallv1.EnforcementMode{
		innerwallv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY, innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION, innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED,
	}
	a := c.agent()
	if _, err := c.fleet.ChangeMode(c.ctx, fleet.ModeChangeRequest{WorkloadIDs: []identity.WorkloadID{a.id}, TargetMode: modes[c.pick(len(modes))], ExpectedMatchCount: 1}, true); err != nil {
		c.t.Fatal(err)
	}
	return "mode"
}

func (c *convergence) retire() string {
	c.t.Helper()
	i := c.pick(len(c.agents))
	a := c.agents[i]
	if _, err := c.fleet.Retire(c.ctx, a.id); err != nil {
		c.t.Fatal(err)
	}
	a.stop()
	c.checkViolations(a)
	c.agents = slices.Delete(c.agents, i, i+1)
	return "retire"
}

// change is one change of the estate the faults are interleaved with.
func (c *convergence) change() string {
	switch c.pick(4) {
	case 0:
		return c.edit()
	case 1:
		return c.labels()
	case 2:
		return c.moveAddress()
	default:
		return c.mode()
	}
}

// step runs one randomly chosen operation and names it.
func (c *convergence) step() string {
	switch r := c.pick(20); {
	case r < 4:
		return c.edit()
	case r < 5 && len(c.agents) < 7:
		c.enroll(c.role())
		return "enroll"
	case r < 7:
		return c.labels()
	case r < 9:
		return c.moveAddress()
	case r < 11:
		return c.mode()
	case r < 12 && len(c.agents) > 3:
		return c.retire()
	case r < 14:
		n := 1 + c.pick(len(c.agents))
		for range n {
			c.agent().drop()
		}
		return fmt.Sprintf("reconnect x%d", n)
	case r < 16:
		// A replica's listener is lost while the estate changes, then
		// recovers: what it missed reaches its streams by the
		// reconciliation every listener (re)connect makes.
		ev := c.events[c.pick(len(c.events))]
		ev.lose(c.t)
		op := c.change()
		time.Sleep(50 * time.Millisecond)
		ev.recover(c.t)
		return "listener-loss(" + op + ")"
	case r < 18:
		// The agent's next set change arrives with a base it does not
		// hold, as after a lost piece: it is refused and answered with the
		// set whole.
		for _, a := range c.agents {
			a.path.mu.Lock()
			a.path.corruptNext = c.pick(2) == 0
			a.path.mu.Unlock()
		}
		return "refused-set-change(" + c.change() + ")"
	default:
		// Kernel failures: within a convergence's bounded retry, or past
		// it, retried at the heartbeat.
		n := 1 + c.pick(4)
		c.agent().k.Fail(n)
		return fmt.Sprintf("kernel-failure x%d(%s)", n, c.change())
	}
}

// --- the property -------------------------------------------------------

func (c *convergence) checkViolations(a *e2eAgent) {
	c.t.Helper()
	a.violMu.Lock()
	defer a.violMu.Unlock()
	if len(a.violations) > 0 {
		c.t.Fatalf("%s: %s", a.name, strings.Join(a.violations, "; "))
	}
}

// quiesce waits until every live agent's effective state equals the
// control plane's desired state for it and the stored effective state
// equals what it last reported, then checks the floors.
func (c *convergence) quiesce(what string) {
	c.t.Helper()
	deadline := time.Now().Add(quiesceTimeout)
	for {
		var why []string
		for _, a := range c.agents {
			if d := c.diverges(a); d != "" {
				why = append(why, a.name+": "+d)
			}
		}
		if len(why) == 0 {
			break
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("no quiescence after %s within %v (ops so far: %s):\n%s", what, quiesceTimeout, strings.Join(c.log, ", "), strings.Join(why, "\n"))
		}
		time.Sleep(25 * time.Millisecond)
	}
	for _, a := range c.agents {
		c.checkViolations(a)
	}
}

// diverges says how a's state differs from the property, or "".
func (c *convergence) diverges(a *e2eAgent) string {
	target, err := c.st.GetTarget(c.ctx, a.id)
	if err != nil {
		return err.Error()
	}
	if target == nil {
		return "no persisted desired state yet"
	}
	d := target.Desired
	eff := a.rec.Effective(c.ctx)
	in := eff.GetInbound()
	if in.GetActivation() != innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED || in.GetRevision() != d.Revision || in.GetMode() != d.Mode {
		return fmt.Sprintf("effective %v, desired revision %d mode %v", in, d.Revision, d.Mode)
	}
	tb := a.k.Snapshot()
	want := map[string]*compiler.PeerSet{}
	if d.Mode == innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED || d.Mode == innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION {
		for id, s := range target.Sets {
			want[reconcile.KernelKey(id)] = s
		}
	}
	if got := tb.ReferencedKeys(); len(got) != len(want) {
		return fmt.Sprintf("the chain references %d sets, desired %d", len(got), len(want))
	}
	for key, s := range want {
		if tb.Gens[key] != s.Generation {
			return fmt.Sprintf("set %s installed at generation %d, desired %d", s.ID, tb.Gens[key], s.Generation)
		}
		if got := tb.Members(key); !slices.Equal(got, s.Members) && (len(got) > 0 || len(s.Members) > 0) {
			return fmt.Sprintf("set %s holds %v, desired %v", s.ID, got, s.Members)
		}
	}
	last := a.path.lastReported()
	if last == nil || !sameEffective(last, eff) {
		return fmt.Sprintf("last reported %v, kernel reads %v", last, eff)
	}
	stored, err := c.st.GetEffectiveState(c.ctx, a.id, reconcile.HostTarget)
	if err != nil {
		return err.Error()
	}
	if stored == nil || !sameEffective(stored.Effective, last) {
		return fmt.Sprintf("stored %v, last reported %v", stored, last)
	}
	return ""
}

// sameEffective compares what effective state says of the kernel: the
// direction's revision, desired revision, mode, activation, reason and
// activation instant (to the microsecond Postgres keeps), and every
// installed set's generation. Refusals are reports of one moment, not
// state, and are left out.
func sameEffective(a, b *innerwallv1.EffectiveState) bool {
	x, y := a.GetInbound(), b.GetInbound()
	if x.GetRevision() != y.GetRevision() || x.GetDesiredRevision() != y.GetDesiredRevision() || x.GetMode() != y.GetMode() ||
		x.GetActivation() != y.GetActivation() || x.GetReason() != y.GetReason() ||
		!x.GetActivatedAt().AsTime().Truncate(time.Microsecond).Equal(y.GetActivatedAt().AsTime().Truncate(time.Microsecond)) {
		return false
	}
	sets := func(e *innerwallv1.EffectiveState) map[string]uint64 {
		out := map[string]uint64{}
		for _, s := range e.GetInstalledSets() {
			out[s.GetSetId()] = s.GetGeneration()
		}
		return out
	}
	sa, sb := sets(a), sets(b)
	if len(sa) != len(sb) {
		return false
	}
	for id, g := range sa {
		if sb[id] != g {
			return false
		}
	}
	return true
}
