package reconcile

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/innerwall-dev/innerwall/internal/agent/collect/conntrack"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// Config configures one target's Reconciler.
type Config struct {
	// Target is the target's id; HostTarget in this release.
	Target string
	// Runner reads and writes the target's owned table.
	Runner nft.Runner
	// File is where the target's desired state persists.
	File File
	// Earlier is the policy file an agent of the earlier release persisted
	// for the target, recognized and never read (ADR-0024 decision 17):
	// while it is on disk and no desired state is, the target loads
	// nothing, leaves the kernel as it is, so the earlier table keeps
	// enforcing, and reports why; it is removed once a desired state has
	// been activated. Empty for a target that has none.
	Earlier string
	// MarksPath is the target's mark allocation. The earlier release wrote
	// the same allocation in the same format, so connections admitted
	// before an upgrade keep their attribution (ADR-0024 decision 17).
	MarksPath string
	// Table and NflogGroup parameterize the rendering.
	Table      string
	NflogGroup uint16
	// Features are the required features this agent implements.
	Features []string
	// Attempts bounds the tries one convergence makes against a kernel
	// failure, and RetryBase is the wait before the second, doubling
	// after; 3 and 100ms when zero.
	Attempts  int
	RetryBase time.Duration
	// Sleep waits between tries; a timer that ctx cuts short when nil.
	Sleep func(ctx context.Context, d time.Duration)
	// Now is the clock that stamps activations; time.Now when nil.
	Now func() time.Time
	// OnApplied is called with the instant after every transaction the
	// kernel accepted, which installed the owned table whatever the kernel
	// held before. Nothing when nil.
	OnApplied func(at time.Time)
	Log       *slog.Logger

	// Connections is the target's connection-tracking table, which the
	// reconciliation pass reads and writes (ADR-0024 decision 11); no pass
	// is recorded or run when nil.
	Connections Connections
	// PendingPath is where pending reconciliation work is recorded,
	// durably, before the restrictive change it follows is applied, so a
	// restart resumes it (PendingPath). Recorded in memory only when
	// empty.
	PendingPath string
	// Pool bounds the targets running a pass at once; a pool of one of
	// its own when nil.
	Pool *Pool
	// LocalAddresses returns the target's own addresses, which tell a
	// connection's local endpoint; conntrack.InterfaceAddresses when nil.
	LocalAddresses func() []netip.Addr
	// PassBatch and PassLimit bound a pass: connections judged per batch,
	// and per scan; DefaultPassBatch and DefaultPassLimit when zero.
	PassBatch, PassLimit int
	// BeforeBatch is called before each batch of a pass, before the check
	// for a newer installed state. Nothing when nil.
	BeforeBatch func(ctx context.Context)
}

// Reconciler converges one target's owned table to the target's persisted
// desired state (ADR-0024 decision 8). It does not replay what it
// received: every attempt reads the kernel back, decides from what the
// kernel holds and what is persisted, and runs at most one transaction.
// Effective state is composed from a second read-back, so it describes
// the kernel, never the reconciler's memory of what it meant to do.
//
// A Reconciler is one target; a second target is a second Reconciler
// with its own runner, file and allocation.
type Reconciler struct {
	cfg  Config
	opts nft.Options
	log  *slog.Logger

	mu sync.Mutex
	// held is the persisted desired state, nil when there is none or it
	// could not be loaded.
	held *Held
	// loadErr is why the persisted state at start was not loaded.
	loadErr error
	// expected says the target has, or had at start, persisted desired
	// state, so an owned table is expected in the kernel.
	expected bool
	alloc    *nft.Allocator
	// prev is the model the last successful transaction of this process
	// installed, for element-level updates (nft.Plan); nil before one.
	prev *nft.Inbound
	// base holds the sets whose generation this stream sent, by a
	// snapshot, a whole set or an applied change.
	base map[string]bool
	// refused are set changes refused since the last effective state.
	refused []*innerwallv1.RefusedSetChange
	// refusedDesired is the last desired state refused on this stream.
	refusedDesired *innerwallv1.RefusedDesired
	// failure is why the last convergence did not complete; transient
	// says a later attempt may succeed.
	failure   string
	transient bool
	// earlier says the earlier release's policy file was on disk at
	// Load and has not yet been removed.
	earlier bool
	// kind is how the last successful attempt reached the kernel.
	kind nft.ApplyKind
	// last is the effective state last returned, without its refusals.
	last *innerwallv1.EffectiveState
	// pass is the reconciliation pass's bookkeeping, and wake rouses its
	// worker; pool bounds the workers.
	pass passState
	wake chan struct{}
	pool *Pool
	// est is the promotion estimate's bookkeeping (ADR-0024 decision 12).
	est estimateState
	// restored says Load restored persisted desired state and nothing has
	// been applied since: the first transaction is a start's.
	restored bool
}

// New returns a reconciler holding nothing. Restore loads the persisted
// state.
func New(cfg Config) *Reconciler {
	if cfg.Attempts <= 0 {
		cfg.Attempts = 3
	}
	if cfg.RetryBase <= 0 {
		cfg.RetryBase = 100 * time.Millisecond
	}
	if cfg.Sleep == nil {
		cfg.Sleep = func(ctx context.Context, d time.Duration) {
			select {
			case <-ctx.Done():
			case <-time.After(d):
			}
		}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.LocalAddresses == nil {
		cfg.LocalAddresses = conntrack.InterfaceAddresses
	}
	if cfg.PassBatch <= 0 {
		cfg.PassBatch = DefaultPassBatch
	}
	if cfg.PassLimit <= 0 {
		cfg.PassLimit = DefaultPassLimit
	}
	pool := cfg.Pool
	if pool == nil {
		pool = NewPool(1)
	}
	return &Reconciler{
		cfg:   cfg,
		opts:  nft.Options{Table: cfg.Table, NflogGroup: cfg.NflogGroup},
		log:   cfg.Log.With("target", cfg.Target),
		alloc: nft.NewAllocator(),
		base:  map[string]bool{},
		wake:  make(chan struct{}, 1),
		pool:  pool,
	}
}

// Target returns the target's id.
func (r *Reconciler) Target() string { return r.cfg.Target }

// Expected reports whether an owned table is expected in the kernel: the
// target holds desired state, or had a persisted file at start that could
// not be loaded, the earlier release's policy file included. A heartbeat
// reports a missing table as absent only then, so a host rebooted between
// an upgrade and its first synchronization reports enforcement absent
// (ADR-0024 decisions 8, 17).
func (r *Reconciler) Expected() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.expected || r.held != nil
}

// Restore loads the persisted desired state (Load) and converges the
// kernel to it; the agent calls it before it dials anything, so a reboot
// restores the last persisted state before the control plane is
// reachable (ADR-0011). State that Load refuses leaves the kernel exactly
// as it is: no substitute ruleset is installed, and the error is returned
// to be reported.
func (r *Reconciler) Restore(ctx context.Context) error {
	loaded, err := r.Load()
	if err != nil || !loaded {
		return err
	}
	eff := r.Converge(ctx)
	r.log.Info("persisted desired state restored", "desired_revision", eff.GetInbound().GetDesiredRevision(),
		"installed_revision", eff.GetInbound().GetRevision(), "activation", eff.GetInbound().GetActivation(), "reason", eff.GetInbound().GetReason())
	return nil
}

// Load reads the mark allocation and the persisted desired state into the
// reconciler without touching the kernel, and reports whether desired
// state was loaded. State that is corrupt, of a newer format or of an
// earlier one loads nothing, and neither does state naming a required
// feature this agent does not know (ADR-0024 decisions 8, 14): the error
// is returned, and effective state says UNKNOWN with the reason until a
// snapshot arrives. With no desired state on disk, the earlier release's
// policy file is recognized and loads nothing the same way: the table the
// earlier agent installed keeps enforcing until the first snapshot
// rebuilds it (ADR-0024 decision 17).
func (r *Reconciler) Load() (bool, error) {
	r.loadMarks()
	if r.cfg.Connections != nil {
		if kind := r.loadPending(); kind != passNone {
			// An interrupted pass resumes once a convergence has said what
			// the kernel holds (ADR-0024 decision 11).
			r.mu.Lock()
			r.pass.pending = max(r.pass.pending, kind)
			r.pass.pendingGen++
			r.mu.Unlock()
			r.log.Info("a reconciliation pass is pending from before the restart; it resumes", "kind", kind)
		}
	}
	earlier := r.cfg.Earlier != "" && (File{Path: r.cfg.Earlier}).Exists()
	r.mu.Lock()
	r.earlier = earlier
	r.mu.Unlock()
	if !r.cfg.File.Exists() {
		if !earlier {
			return false, nil
		}
		_, err := File{Path: r.cfg.Earlier}.Load()
		if err == nil || errors.Is(err, ErrNewerFormat) {
			err = fmt.Errorf("%w: %s", ErrCorrupt, r.cfg.Earlier)
		}
		err = fmt.Errorf("the policy file of an earlier release is loaded by no agent of this one; the table it installed keeps enforcing until the first snapshot: %w", err)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.expected, r.loadErr = true, err
		return false, err
	}
	h, err := r.cfg.File.Load()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.expected = true
	if err == nil && h.Target != r.cfg.Target {
		err = fmt.Errorf("%w: it is for target %q", ErrCorrupt, h.Target)
	}
	if err == nil {
		if unknown := r.unknownFeatures(h.Features); len(unknown) > 0 {
			err = fmt.Errorf("reconcile: persisted desired state requires features this agent does not know: %s", strings.Join(unknown, ","))
			r.refusedDesired = &innerwallv1.RefusedDesired{Revision: h.Desired.Revision, UnknownFeatures: unknown}
		}
	}
	if err != nil {
		r.loadErr = err
		return false, err
	}
	r.held = h
	r.restored = true
	return true, nil
}

func (r *Reconciler) loadMarks() {
	alloc, err := nft.LoadAllocator(r.cfg.MarksPath)
	switch {
	case errors.Is(err, nft.ErrReservedMark):
		r.log.Error("mark allocation refused: it gives a rule a reserved value; starting a new one, and connections marked before may be misattributed", "error", err)
	case err != nil:
		r.log.Error("mark allocation unreadable; starting a new one, and connections marked before may be misattributed", "error", err)
	}
	if alloc == nil {
		alloc = nft.NewAllocator()
	}
	r.mu.Lock()
	r.alloc = alloc
	r.mu.Unlock()
}

// BeginStream starts a new stream: nothing sent on an earlier one counts
// as a base for a set change, and the refusals reported on it are
// forgotten (ADR-0024 decision 7).
func (r *Reconciler) BeginStream() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.base = map[string]bool{}
	r.refused = nil
	r.refusedDesired = nil
	r.last = nil
}

// Accept validates one piece of desired state and persists the state it
// produces, durably, before anything acts on it. It reports whether the
// piece was a snapshot that was accepted, which is what hands the kernel
// to this path. A piece that is malformed, names a required feature this
// agent does not know, or changes a set whose base is not held on this
// stream is refused: nothing durable or in the kernel changes, and the
// refusal is carried by the next effective state. An error means the
// state could not be persisted; nothing changed and the caller ends the
// stream.
func (r *Reconciler) Accept(u *innerwallv1.DesiredUpdate) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var (
		next     *Held
		snapshot bool
		bases    []string
	)
	switch p := u.GetPiece().(type) {
	case *innerwallv1.DesiredUpdate_Snapshot:
		h, refusal := r.fromSnapshot(u.GetTarget(), p.Snapshot)
		if refusal != nil {
			r.refuseDesired(refusal)
			return false, nil
		}
		next, snapshot = h, true
		for _, s := range p.Snapshot.GetSets() {
			bases = append(bases, s.GetSetId())
		}
	case *innerwallv1.DesiredUpdate_Desired:
		if r.held == nil {
			r.refuseDesired(&innerwallv1.RefusedDesired{Revision: p.Desired.GetInbound().GetRevision(), Reason: "a desired state arrived before any snapshot"})
			return false, nil
		}
		d, refusal := r.fromDesired(u.GetTarget(), p.Desired)
		if refusal != nil {
			r.refuseDesired(refusal)
			return false, nil
		}
		next = r.held.clone()
		next.Desired, next.Features = d, slices.Clone(p.Desired.GetRequiredFeatures())
	case *innerwallv1.DesiredUpdate_Segment:
		if r.held == nil {
			return false, nil
		}
		seg, err := segmentFrom(p.Segment)
		if err != nil {
			r.refuseDesired(&innerwallv1.RefusedDesired{Revision: r.held.Desired.Revision, Reason: err.Error()})
			return false, nil
		}
		next = r.held.clone()
		next.Segments[seg.ID] = seg
	case *innerwallv1.DesiredUpdate_Set:
		if r.held == nil {
			return false, nil
		}
		s, err := setFrom(p.Set)
		if err != nil {
			r.refuseDesired(&innerwallv1.RefusedDesired{Revision: r.held.Desired.Revision, Reason: err.Error()})
			return false, nil
		}
		next = r.held.clone()
		next.Sets[s.ID] = s
		bases = append(bases, s.ID)
	case *innerwallv1.DesiredUpdate_SetChange:
		c := p.SetChange
		var held *Set
		if r.held != nil {
			held = r.held.Sets[c.GetSetId()]
		}
		if held == nil || !r.base[c.GetSetId()] || held.Generation != c.GetFromGeneration() {
			var gen uint64
			if held != nil && r.base[c.GetSetId()] {
				gen = held.Generation
			}
			r.refused = append(r.refused, &innerwallv1.RefusedSetChange{SetId: c.GetSetId(), FromGeneration: c.GetFromGeneration(), ToGeneration: c.GetToGeneration(), HeldGeneration: gen})
			r.log.Warn("set change refused: its base is not held on this stream; the control plane resends the set whole",
				"set", c.GetSetId(), "from_generation", c.GetFromGeneration(), "held_generation", gen)
			return false, nil
		}
		s, err := applyChange(held, c)
		if err != nil {
			r.refused = append(r.refused, &innerwallv1.RefusedSetChange{SetId: c.GetSetId(), FromGeneration: c.GetFromGeneration(), ToGeneration: c.GetToGeneration(), HeldGeneration: held.Generation})
			r.log.Warn("set change refused as malformed", "set", c.GetSetId(), "error", err)
			return false, nil
		}
		next = r.held.clone()
		next.Sets[s.ID] = s
		bases = append(bases, s.ID)
	default:
		return false, nil
	}
	if err := r.cfg.File.Save(next); err != nil {
		return false, fmt.Errorf("persisting desired state; nothing was acted on: %w", err)
	}
	r.held = next
	r.loadErr = nil
	r.expected = true
	if snapshot {
		r.base = map[string]bool{}
		r.refusedDesired = nil
	}
	for _, id := range bases {
		r.base[id] = true
	}
	if _, ok := u.GetPiece().(*innerwallv1.DesiredUpdate_Desired); ok {
		r.refusedDesired = nil
	}
	return snapshot, nil
}

func (r *Reconciler) refuseDesired(ref *innerwallv1.RefusedDesired) {
	r.refusedDesired = ref
	if len(ref.GetUnknownFeatures()) > 0 {
		r.log.Error("desired state refused as incompatible: it requires features this agent does not know; nothing changed, effective state kept",
			"revision", ref.GetRevision(), "unknown_features", ref.GetUnknownFeatures())
		return
	}
	r.log.Error("desired state refused; nothing changed, effective state kept", "revision", ref.GetRevision(), "reason", ref.GetReason())
}

// fromDesired validates a target desired state, the guard first.
func (r *Reconciler) fromDesired(target string, d *innerwallv1.TargetDesiredState) (*Direction, *innerwallv1.RefusedDesired) {
	rev := d.GetInbound().GetRevision()
	if unknown := r.unknownFeatures(d.GetRequiredFeatures()); len(unknown) > 0 {
		return nil, &innerwallv1.RefusedDesired{Revision: rev, UnknownFeatures: unknown}
	}
	if d.GetTarget() != target || target != r.cfg.Target {
		return nil, &innerwallv1.RefusedDesired{Revision: rev, Reason: fmt.Sprintf("the desired state is for target %q on a piece for %q", d.GetTarget(), target)}
	}
	dir, err := directionFrom(d.GetInbound())
	if err != nil {
		return nil, &innerwallv1.RefusedDesired{Revision: rev, Reason: err.Error()}
	}
	return dir, nil
}

// fromSnapshot builds the held state a snapshot produces. It replaces
// everything held, except what the structure the kernel enforces needs:
// the active direction, and the segments and sets it names that the
// snapshot does not carry, so that structure keeps enforcing, and keeps
// taking changes of membership, while the snapshot's revision waits.
func (r *Reconciler) fromSnapshot(target string, s *innerwallv1.DesiredSnapshot) (*Held, *innerwallv1.RefusedDesired) {
	d, refusal := r.fromDesired(target, s.GetDesired())
	if refusal != nil {
		return nil, refusal
	}
	h := &Held{Target: r.cfg.Target, Features: slices.Clone(s.GetDesired().GetRequiredFeatures()), Desired: d, Segments: map[string]*Segment{}, Sets: map[string]*Set{}}
	for _, seg := range s.GetSegments() {
		v, err := segmentFrom(seg)
		if err != nil {
			return nil, &innerwallv1.RefusedDesired{Revision: d.Revision, Reason: err.Error()}
		}
		h.Segments[v.ID] = v
	}
	for _, set := range s.GetSets() {
		v, err := setFrom(set)
		if err != nil {
			return nil, &innerwallv1.RefusedDesired{Revision: d.Revision, Reason: err.Error()}
		}
		h.Sets[v.ID] = v
	}
	if old := r.held; old != nil && old.Active != nil {
		h.Active = old.Active
		segs, sets := old.referenced(old.Active)
		for id := range segs {
			if h.Segments[id] == nil && old.Segments[id] != nil {
				h.Segments[id] = old.Segments[id]
			}
		}
		for id := range sets {
			if h.Sets[id] == nil && old.Sets[id] != nil {
				h.Sets[id] = old.Sets[id]
			}
		}
	}
	return h, nil
}

func (r *Reconciler) unknownFeatures(required []string) []string {
	var unknown []string
	for _, f := range required {
		if !slices.Contains(r.cfg.Features, f) && !slices.Contains(unknown, f) {
			unknown = append(unknown, f)
		}
	}
	return unknown
}

// errPermanent marks a convergence failure that retrying cannot cure: a
// model the applier refuses.
type errPermanent struct{ error }

func (e errPermanent) Unwrap() error { return e.error }

func permanent(err error) bool {
	var p errPermanent
	return errors.As(err, &p) || errors.Is(err, nft.ErrInvalidModel) ||
		errors.Is(err, nft.ErrTooManyRules) || errors.Is(err, nft.ErrUnallocatedRule) || errors.Is(err, nft.ErrMarksExhausted)
}

// Converge makes one convergence of the kernel to the persisted desired
// state, retrying a kernel failure a bounded number of times with
// backoff, and returns the effective state read back afterwards. It
// always returns an effective state: the acknowledgement of this contract
// follows every attempt.
func (r *Reconciler) Converge(ctx context.Context) *innerwallv1.EffectiveState {
	var err error
	for i := range r.cfg.Attempts {
		if i > 0 {
			r.cfg.Sleep(ctx, r.cfg.RetryBase<<(i-1))
		}
		if err = r.attempt(ctx); err == nil || permanent(err) || ctx.Err() != nil {
			break
		}
		r.log.Warn("convergence failed; retrying", "attempt", i+1, "error", err)
	}
	r.mu.Lock()
	if err == nil {
		r.failure, r.transient = "", false
	} else {
		r.failure, r.transient = err.Error(), !permanent(err)
		r.log.Error("convergence failed; the installed state keeps enforcing", "error", err, "retried_later", r.transient)
	}
	r.mu.Unlock()
	return r.report(ctx)
}

// Observe is called on the heartbeat's schedule. It retries a convergence
// that last failed on a kernel failure, and otherwise reads the kernel
// back; it returns an effective state when there is something to say,
// which is after a retry, or when the read-back differs from the last
// effective state returned.
func (r *Reconciler) Observe(ctx context.Context) (*innerwallv1.EffectiveState, bool) {
	r.mu.Lock()
	retry := r.transient && r.held != nil
	if r.pass.pending != passNone && r.pass.snap != nil && !r.pass.running {
		// A pass that failed to read the table is tried again on this
		// schedule.
		r.signal()
	}
	r.mu.Unlock()
	if retry {
		return r.Converge(ctx), true
	}
	r.mu.Lock()
	last := r.last
	r.mu.Unlock()
	eff := r.compose(ctx)
	if last != nil && proto.Equal(withoutRefusals(eff), last) {
		return nil, false
	}
	return r.report(ctx), true
}

// Effective reads the kernel back and returns the effective state,
// changing nothing.
func (r *Reconciler) Effective(ctx context.Context) *innerwallv1.EffectiveState {
	return r.compose(ctx)
}

// report composes the effective state, hands over the refusals it
// carries, and remembers it.
func (r *Reconciler) report(ctx context.Context) *innerwallv1.EffectiveState {
	eff := r.compose(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	eff.RefusedSetChanges = r.refused
	r.refused = nil
	r.last = withoutRefusals(eff)
	return eff
}

func withoutRefusals(e *innerwallv1.EffectiveState) *innerwallv1.EffectiveState {
	c := proto.Clone(e).(*innerwallv1.EffectiveState) //nolint:forcetypeassert // Clone returns its argument's type
	c.RefusedSetChanges = nil
	return c
}

// attempt reads the kernel back and runs at most one transaction.
//
// When the desired direction is not waiting, it is activated: its chain,
// the sets it references, their generation entries and its direction
// entry in one transaction (nft.PlanActivation). When it waits, the
// structure last activated keeps enforcing, and a change of membership to
// a set it references is installed on its own, element updates and
// generation entries, the chain untouched: the barrier is a floor, not a
// snapshot. The active structure is installed again whole only when the
// table is gone (an apply after the local kill switch reinstalls it, as
// the kill switch says) or the kernel records its revision; anything else
// the kernel holds is left as it is.
func (r *Reconciler) attempt(ctx context.Context) error {
	r.mu.Lock()
	held, prev, alloc := r.held, r.prev, r.alloc.Clone()
	r.mu.Unlock()
	if held == nil {
		return nil
	}
	inst, err := r.cfg.Runner.Inspect(ctx, r.opts.Table)
	if err != nil {
		return fmt.Errorf("reading the owned table back from the kernel: %w", err)
	}
	if !inst.Present {
		inst.Generations = nil
	}
	rec, hasRec := installedRecord(inst)

	desired := held.Desired
	missing, behind := held.waiting(desired)
	target, activating := desired, len(missing) == 0 && len(behind) == 0
	if !activating {
		target = nil
		if a := held.Active; a != nil {
			am, ab := held.waiting(a)
			ab = slices.DeleteFunc(ab, func(b *innerwallv1.SetBehindFloor) bool { return b.GetHeldGeneration() > 0 })
			if len(am) == 0 && len(ab) == 0 && (!inst.Present || (hasRec && rec.Revision == a.Revision)) {
				target = a
			}
		}
		if target == nil {
			return nil
		}
	}

	var installedRules []string
	if prev != nil {
		for _, rule := range prev.Rules {
			installedRules = append(installedRules, rule.ID)
		}
	}
	var marks map[string]uint32
	if target.Mode == innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED || target.Mode == innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION {
		if marks, err = alloc.AllocateIDs(held.ruleIDs(target), installedRules); err != nil {
			return errPermanent{err}
		}
	}
	model, err := held.model(target, marks)
	if err != nil {
		return errPermanent{err}
	}
	installedModel := prev
	if prev == nil && hasRec && rec.Revision == target.Revision && rec.Mode == target.Mode {
		// A start onto a kernel whose direction map records
		// this very revision: the chain the kernel holds is this revision's,
		// read back from the kernel, so it is not refilled. Sets are still
		// compared by the generation the kernel records, and a set whose
		// generation differs is refilled whole, never diffed from memory.
		prev = model.Clone()
		for i := range prev.Sets {
			prev.Sets[i].Generation = 0
		}
	}
	stamp := DirectionStamp(target, r.cfg.Now())
	kind, script, err := nft.PlanActivation(model, innerwallv1.Direction_DIRECTION_INBOUND, stamp, inst, prev, r.opts)
	if err != nil {
		return errPermanent{err}
	}
	if script != "" {
		// The pass this change needs is recorded durably before the kernel
		// sees the change, so a restart in between resumes it.
		r.mu.Lock()
		restored := r.restored
		r.mu.Unlock()
		if err := r.recordPass(passNeeded(installedModel, model, inst, restored)); err != nil {
			return fmt.Errorf("recording the pending reconciliation pass; nothing was applied: %w", err)
		}
	}
	if script != "" {
		if marks != nil {
			if err := alloc.Save(r.cfg.MarksPath); err != nil {
				return fmt.Errorf("persisting the mark allocation; nothing was applied: %w", err)
			}
			r.mu.Lock()
			r.alloc = alloc
			r.mu.Unlock()
		}
		if err := r.cfg.Runner.Apply(ctx, script); err != nil {
			return err
		}
		if r.cfg.OnApplied != nil {
			r.cfg.OnApplied(r.cfg.Now())
		}
	}
	// An activation refills the direction's chain, or builds the table
	// whole; a change of membership alone does not activate anything.
	r.installed(model, target.Revision, script != "", script != "" && (kind == nft.ApplyInPlace || kind == nft.ApplyFull))
	r.mu.Lock()
	if script != "" {
		r.restored = false
	}
	r.prev = model
	r.kind = kind
	removeEarlier := activating && r.earlier
	becameActive := activating && (held.Active == nil || held.Active.Revision != desired.Revision || held.Active.Mode != desired.Mode)
	var save *Held
	if becameActive && r.held == held {
		save = held.clone()
		save.Active = desired
		r.held = save
	}
	r.mu.Unlock()
	if save != nil {
		// Recording which structure is active is a note for the next start,
		// written after the kernel: if it is lost, the next start finds the
		// desired revision in the kernel's direction map and knows anyway.
		if err := r.cfg.File.Save(save); err != nil {
			r.log.Warn("recording the activated revision on disk failed; the kernel records it", "error", err)
		}
	}
	if removeEarlier {
		// The earlier release's policy file goes only once a desired state
		// is installed, so a crash before that still finds it and reports
		// why nothing was loaded (ADR-0024 decision 17).
		if err := (File{Path: r.cfg.Earlier}).Remove(); err != nil {
			r.log.Warn("removing the earlier release's policy file failed; it is retried at the next activation", "error", err)
		} else {
			r.mu.Lock()
			r.earlier = false
			r.mu.Unlock()
			r.log.Info("the earlier release's policy file is removed: a desired state is installed", "revision", target.Revision)
		}
	}
	if kind != nft.ApplyUnchanged {
		r.log.Info("converged", "kind", kind, "revision", target.Revision, "mode", target.Mode, "activated", activating,
			"rules", len(model.Rules), "sets", len(model.Sets))
	}
	return nil
}

// passNeeded says what reconciliation pass a transaction installing model
// needs, from installed, the model this process last installed. restored
// says the process restored persisted state at start and has applied
// nothing since.
//
// A start runs no pass for what it restores: a table absent at start was
// removed by a reboot, and one of another layout is the upgrade's one
// rebuild (ADR-0024 decisions 11, 17). Any other first transaction of a
// process changes what the kernel enforced without saying member for
// member what that was: onto a table of this layout it is a change the
// process found pending (a revision to activate, a set whose generation
// the kernel does not record), and onto an absent table with nothing
// restored it is the first desired state the host enforces. Enforcing
// either is followed by a full pass. So is the reinstall of a table the
// local kill switch removed under a running process: nothing was enforced
// while it was gone.
func passNeeded(installed, model *nft.Inbound, inst nft.Installed, restored bool) passKind {
	switch {
	case installed != nil && !inst.Present:
		return passFor(nil, model)
	case installed != nil:
		return passFor(installed, model)
	case restored && !inst.Current():
		return passNone
	case inst.Present && !inst.Current():
		return passNone
	default:
		return passFor(nil, model)
	}
}

// DirectionStamp is the direction map entry an activation of d at now
// writes.
func DirectionStamp(d *Direction, now time.Time) nft.DirectionRecord {
	return nft.DirectionRecord{Revision: d.Revision, Mode: d.Mode, ActivatedAt: now}
}

func installedRecord(inst nft.Installed) (nft.DirectionRecord, bool) {
	if !inst.Current() || !inst.HasDirections {
		return nft.DirectionRecord{}, false
	}
	rec, ok := inst.Directions[uint32(innerwallv1.Direction_DIRECTION_INBOUND)]
	return rec, ok
}

// compose reads the kernel back and describes it, beside what is held.
func (r *Reconciler) compose(ctx context.Context) *innerwallv1.EffectiveState {
	inst, readErr := r.cfg.Runner.Inspect(ctx, r.opts.Table)
	r.mu.Lock()
	defer r.mu.Unlock()
	in := &innerwallv1.DirectionEffective{Direction: innerwallv1.Direction_DIRECTION_INBOUND, Reconciliation: r.reconciliation(),
		PromotionEstimate: r.promotionEstimate()}
	eff := &innerwallv1.EffectiveState{Target: r.cfg.Target, Inbound: in}
	if r.refusedDesired != nil {
		eff.Refused = proto.Clone(r.refusedDesired).(*innerwallv1.RefusedDesired) //nolint:forcetypeassert // Clone returns its argument's type
	}
	if readErr == nil {
		if rec, ok := installedRecord(inst); ok {
			in.Revision, in.Mode = rec.Revision, rec.Mode
			in.ActivatedAt = timestamppb.New(rec.ActivatedAt)
		}
		if inst.Current() {
			names := r.keyNames()
			for key, gen := range inst.Generations {
				id := key
				if full, ok := names[key]; ok {
					id = full
				}
				eff.InstalledSets = append(eff.InstalledSets, &innerwallv1.InstalledSet{SetId: id, Generation: gen})
			}
			slices.SortFunc(eff.InstalledSets, func(a, b *innerwallv1.InstalledSet) int { return strings.Compare(a.GetSetId(), b.GetSetId()) })
		}
	}
	switch {
	case r.held == nil && r.loadErr != nil:
		in.Activation, in.Reason = innerwallv1.ActivationState_ACTIVATION_STATE_UNKNOWN, "the persisted desired state was not loaded: "+r.loadErr.Error()
		return eff
	case r.held == nil:
		in.Activation, in.Reason = innerwallv1.ActivationState_ACTIVATION_STATE_UNKNOWN, "no desired state is held"
		return eff
	case readErr != nil:
		in.DesiredRevision = r.held.Desired.Revision
		in.Activation, in.Reason = innerwallv1.ActivationState_ACTIVATION_STATE_UNKNOWN, "reading the owned table back from the kernel: "+readErr.Error()
		return eff
	}
	d := r.held.Desired
	in.DesiredRevision = d.Revision
	if in.GetRevision() == d.Revision && in.GetMode() == d.Mode {
		in.Activation = innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED
		return eff
	}
	in.Activation = innerwallv1.ActivationState_ACTIVATION_STATE_NOT_ACTIVATED
	missing, behind := r.held.waiting(d)
	in.MissingSegmentIds, in.SetsBehindFloor = missing, behind
	var why []string
	if len(missing) > 0 {
		why = append(why, "segments not held: "+strings.Join(missing, ", "))
	}
	for _, b := range behind {
		if b.GetHeldGeneration() == 0 {
			why = append(why, fmt.Sprintf("set %s not held (floor %d)", b.GetSetId(), b.GetFloor()))
		} else {
			why = append(why, fmt.Sprintf("set %s held at generation %d, below its floor %d", b.GetSetId(), b.GetHeldGeneration(), b.GetFloor()))
		}
	}
	switch {
	case len(why) > 0:
		in.Reason = "waiting: " + strings.Join(why, "; ")
	case r.failure != "":
		in.Reason = r.failure
	case !inst.Present:
		in.Reason = "the owned table is not in the kernel"
	default:
		in.Reason = "not yet activated"
	}
	return eff
}

// keyNames maps every held set's kernel key to its id. The caller holds
// the lock.
func (r *Reconciler) keyNames() map[string]string {
	out := map[string]string{}
	if r.held != nil {
		for id := range r.held.Sets {
			out[KernelKey(id)] = id
		}
	}
	return out
}

// Classify maps a connection mark to the decision and rule that admitted
// the connection, reading only the agent's region of the mark and
// resolving it through the stable allocation, never through the installed
// rules' order: a rule's value is ALLOWED by that rule, whichever revision
// installed it, the earlier release's included; the would-block value is
// WOULD_BLOCK; the revoked value is BLOCKED, since the chain drops what it
// carries; anything else was not evaluated (visibility mode, or a
// connection older than any ruleset) and is OBSERVED. A connection whose
// rule has since been removed is ALLOWED by the removed rule, named by its
// own id: a freed value is not reused until the region is exhausted.
func (r *Reconciler) Classify(mark uint32) (innerwallv1.PolicyDecision, string) {
	index := nft.RuleIndex(mark)
	switch index {
	case nft.WouldBlockIndex:
		return innerwallv1.PolicyDecision_POLICY_DECISION_WOULD_BLOCK, ""
	case nft.RevokedIndex:
		// Revoked by the reconciliation pass: the chain drops its packets,
		// and the log path counts each as a blocked attempt.
		return innerwallv1.PolicyDecision_POLICY_DECISION_BLOCKED, ""
	case nft.SystemIndex:
		return innerwallv1.PolicyDecision_POLICY_DECISION_OBSERVED, ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if id, ok := r.alloc.Rule(index); ok {
		return innerwallv1.PolicyDecision_POLICY_DECISION_ALLOWED, id
	}
	return innerwallv1.PolicyDecision_POLICY_DECISION_OBSERVED, ""
}

// TerminalDecision is what a packet logged by the terminal rule means
// under the mode installed: BLOCKED when enforced, WOULD_BLOCK when
// simulated, unevaluated otherwise.
func (r *Reconciler) TerminalDecision() innerwallv1.PolicyDecision {
	r.mu.Lock()
	mode := innerwallv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY
	switch {
	case r.prev != nil:
		mode = r.prev.Mode
	case r.held != nil && r.held.Active != nil:
		mode = r.held.Active.Mode
	}
	r.mu.Unlock()
	switch mode {
	case innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED:
		return innerwallv1.PolicyDecision_POLICY_DECISION_BLOCKED
	case innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION:
		return innerwallv1.PolicyDecision_POLICY_DECISION_WOULD_BLOCK
	case innerwallv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY, innerwallv1.EnforcementMode_ENFORCEMENT_MODE_UNSPECIFIED:
		return innerwallv1.PolicyDecision_POLICY_DECISION_OBSERVED
	default:
		return innerwallv1.PolicyDecision_POLICY_DECISION_OBSERVED
	}
}

// Held returns the held desired state, for diagnostics and tests; nil
// when none is held. The value must not be changed.
func (r *Reconciler) Held() *Held {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.held
}

// Mark returns the connection-mark value, in place, that the allocation
// gives ruleID, for diagnostics and tests.
func (r *Reconciler) Mark(ruleID string) (uint32, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	index, ok := r.alloc.Mark(ruleID)
	if !ok {
		return 0, false
	}
	return nft.RuleMark(index), true
}

// LastApply reports how the last successful convergence reached the
// kernel; ApplyNone before one.
func (r *Reconciler) LastApply() nft.ApplyKind {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.kind
}

// Model returns a copy of the model the last successful transaction of
// this process installed, or nil.
func (r *Reconciler) Model() *nft.Inbound {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.prev.Clone()
}
