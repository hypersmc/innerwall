package reconcile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/innerwall-dev/innerwall/internal/agent/collect/conntrack"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// The reconciliation pass over tracked connections (ADR-0024 decision 11).
//
// The chain accepts established traffic before any per-rule accept, so a
// change that takes a permission away refuses only new connections; the
// pass is what reaches connections that were already open. After a
// restrictive change is applied to an enforced direction, one worker for
// the target reads the target's tracked connections and judges each
// against the inbound state the applier installed, an immutable snapshot
// of it: it evaluates no selector, label or name. A connection a peer
// originated that policy no longer admits is marked with the revoked
// value and left in place, and the chain's revoked refusal drops its
// packets whichever end talks next; deleting the entry would not do, since
// the workload's next packet recreates it with the workload as originator
// and the peer's packets become replies. A revoked entry policy admits
// again is deleted by its connection id, as is every revoked entry when
// the direction leaves enforced mode, so the session's next packet is
// judged afresh.
//
// The pass never touches a connection carrying the management and system
// value, loopback, a connection with no local endpoint or with both, one
// whose addresses or ports the kernel rewrites, one another connection
// expected, or one whose protocol it does not model, and counts each. A connection the
// target originated is outside what the inbound direction judges and is
// left as it is: that is also what keeps the agent's own stream to the
// control plane out of reach.
//
// It is best effort. Restrictive rules are installed before the pass
// runs, and between the two existing sessions continue; the pass targets
// what its scan saw, a scan cut short by a resource limit is reported
// incomplete, and neither end of a cut session is told.

// Connections is the target's connection-tracking table as the pass uses
// it; conntrack.Table implements it.
type Connections interface {
	// List returns the tracked connections, every one when mask is 0 and
	// otherwise those whose mark under mask equals mark.
	List(ctx context.Context, mark, mask uint32) ([]conntrack.Conn, error)
	// SetMark writes value into the bits of c's mark that mask selects.
	SetMark(ctx context.Context, c conntrack.Conn, value, mask uint32) error
	// Delete deletes c by its tuple and id.
	Delete(ctx context.Context, c conntrack.Conn) error
	// Close releases what a pass held.
	Close() error
}

// Pool bounds how many targets run a pass at once: each target runs at
// most one worker, and a worker holds a slot of the pool while it scans.
type Pool struct{ slots chan struct{} }

// NewPool returns a pool of n slots, at least one.
func NewPool(n int) *Pool {
	if n < 1 {
		n = 1
	}
	return &Pool{slots: make(chan struct{}, n)}
}

func (p *Pool) acquire(ctx context.Context) bool {
	select {
	case p.slots <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (p *Pool) release() { <-p.slots }

// Defaults for the pass's bounds.
const (
	// DefaultPassBatch is how many connections one batch judges; the
	// worker checks for a newer installed state before each.
	DefaultPassBatch = 256
	// DefaultPassLimit is how many tracked connections one scan judges; a
	// table holding more is scanned that far and reported incomplete.
	DefaultPassLimit = 1 << 20
)

// passKind is what a pending pass must do, ordered: a full pass does what
// a revoked pass does and more.
type passKind uint8

const (
	passNone passKind = iota
	// passRevoked reviews only connections carrying the revoked value:
	// after a change that removed no permission from an enforced
	// direction, or one that moved it out of enforced mode.
	passRevoked
	// passFull reviews every tracked connection: after a restrictive
	// change to an enforced direction.
	passFull
)

func (k passKind) String() string {
	switch k {
	case passNone:
		return "none"
	case passRevoked:
		return "revoked"
	case passFull:
		return "full"
	default:
		return fmt.Sprintf("pass-%d", uint8(k))
	}
}

// passSnapshot is the installed inbound state one pass judges against:
// what the applier installed, never changed after it is taken.
type passSnapshot struct {
	// seq is the reconciler's count of transactions when it was taken; a
	// pass stops before its next batch once the count has moved.
	seq      uint64
	revision uint64
	model    *nft.Inbound
}

// passState is the reconciler's pass bookkeeping, under its lock.
type passState struct {
	// pending is the work recorded durably and not yet done.
	pending passKind
	// pendingGen advances whenever pending is raised, so a pass clears only
	// the work it ran for.
	pendingGen uint64
	// seq counts the transactions this process applied.
	seq uint64
	// snap is the state the last successful convergence left installed.
	snap *passSnapshot
	// status is the last pass's report, or PENDING.
	status *innerwallv1.Reconciliation
	// running says a pass is under way.
	running bool
}

// PendingPath returns where target's pending reconciliation is recorded
// in stateDir.
func PendingPath(stateDir, target string) string {
	return filepath.Join(stateDir, "reconcile-"+target+".bin")
}

var pendingMagic = []byte("innerwall-reconcile-v1\n")

type pendingRecord struct {
	Target string `json:"target"`
	Kind   string `json:"kind"`
}

// savePending records kind durably (enforce.WriteDurable): a magic line,
// the record's JSON and its SHA-256. Nothing when no path is configured.
func (r *Reconciler) savePending(kind passKind) error {
	if r.cfg.PendingPath == "" {
		return nil
	}
	body, err := json.Marshal(pendingRecord{Target: r.cfg.Target, Kind: kind.String()})
	if err != nil {
		return err
	}
	sum := sha256.Sum256(body)
	data := append(append(append([]byte{}, pendingMagic...), body...), sum[:]...)
	return enforce.WriteDurable(r.cfg.PendingPath, data)
}

func (r *Reconciler) removePending() error {
	if r.cfg.PendingPath == "" {
		return nil
	}
	err := os.Remove(r.cfg.PendingPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// loadPending reads the pending record. A record that does not verify is
// read as a full pass: a pass is idempotent, and running one that was not
// needed costs a scan where skipping one that was leaves sessions open.
func (r *Reconciler) loadPending() passKind {
	if r.cfg.PendingPath == "" {
		return passNone
	}
	data, err := os.ReadFile(r.cfg.PendingPath)
	if errors.Is(err, os.ErrNotExist) {
		return passNone
	}
	corrupt := func(why string) passKind {
		r.log.Warn("the pending reconciliation record does not verify; resuming a full pass", "path", r.cfg.PendingPath, "reason", why)
		return passFull
	}
	if err != nil {
		return corrupt(err.Error())
	}
	if len(data) < len(pendingMagic)+sha256.Size || !bytes.Equal(data[:len(pendingMagic)], pendingMagic) {
		return corrupt("no magic line")
	}
	body := data[len(pendingMagic) : len(data)-sha256.Size]
	if sum := sha256.Sum256(body); !bytes.Equal(sum[:], data[len(data)-sha256.Size:]) {
		return corrupt("checksum mismatch")
	}
	var rec pendingRecord
	if err := json.Unmarshal(body, &rec); err != nil {
		return corrupt(err.Error())
	}
	switch {
	case rec.Target != r.cfg.Target:
		return corrupt("it is for target " + rec.Target)
	case rec.Kind == passRevoked.String():
		return passRevoked
	case rec.Kind == passFull.String():
		return passFull
	default:
		return corrupt("kind " + rec.Kind)
	}
}

// passFor says what pass a transaction from old to next needs. old is nil
// when what the kernel enforces is not known.
func passFor(old, next *nft.Inbound) passKind {
	nextEnforced := next.Mode == innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED
	oldEnforced := old != nil && old.Mode == innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED
	switch {
	case nextEnforced && (!oldEnforced || restrictive(old, next)):
		return passFull
	case nextEnforced || oldEnforced:
		// A revoked connection policy now admits, or every revoked
		// connection once the direction leaves enforced mode, is deleted.
		return passRevoked
	default:
		return passNone
	}
}

// restrictive reports whether next may refuse a connection old admits: a
// rule is removed or changes protocol, loses ports, or loses a set or a
// member of one. It errs towards true; a pass that was not needed costs a
// scan and changes nothing.
func restrictive(old, next *nft.Inbound) bool {
	rules := map[string]nft.Rule{}
	for _, r := range next.Rules {
		rules[r.ID] = r
	}
	for _, o := range old.Rules {
		n, ok := rules[o.ID]
		if !ok || n.Protocol != o.Protocol || !portsCover(n.Ports, o.Ports) {
			return true
		}
		for _, sid := range o.Sets {
			if !slices.Contains(n.Sets, sid) {
				return true
			}
			was, now := old.Set(sid), next.Set(sid)
			if was == nil || now == nil {
				return true
			}
			have := map[string]bool{}
			for _, m := range now.Members {
				have[m] = true
			}
			for _, m := range was.Members {
				if !have[m] {
					return true
				}
			}
		}
	}
	return false
}

// portsCover reports whether every port of old is in a range of next; no
// ranges means every port.
func portsCover(next, old []nft.PortRange) bool {
	if len(next) == 0 {
		return true
	}
	if len(old) == 0 {
		return false
	}
	for _, o := range old {
		if !slices.ContainsFunc(next, func(n nft.PortRange) bool { return n.Start <= o.Start && o.End <= n.End }) {
			return false
		}
	}
	return true
}

// judge decides admission the way the installed chain does: a peer is
// admitted when a rule of its protocol, whose ports hold the connection's
// destination port, references a set holding the peer.
type judge struct {
	enforced bool
	rules    []judgeRule
}

type judgeRule struct {
	protocol innerwallv1.Protocol
	ports    []nft.PortRange
	hosts    map[netip.Addr]bool
	prefixes []netip.Prefix
}

func newJudge(in *nft.Inbound) *judge {
	j := &judge{enforced: in.Mode == innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED}
	for _, r := range in.Rules {
		jr := judgeRule{protocol: r.Protocol, ports: r.Ports, hosts: map[netip.Addr]bool{}}
		for _, id := range r.Sets {
			s := in.Set(id)
			if s == nil {
				continue
			}
			for _, m := range s.Members {
				if s.Type == nft.ElementPrefixes {
					if p, err := netip.ParsePrefix(m); err == nil {
						jr.prefixes = append(jr.prefixes, p)
					}
				} else if a, err := netip.ParseAddr(m); err == nil {
					jr.hosts[a] = true
				}
			}
		}
		j.rules = append(j.rules, jr)
	}
	return j
}

func (j *judge) admits(c conntrack.Conn) bool {
	for _, r := range j.rules {
		if r.protocol != c.Protocol {
			continue
		}
		if len(r.ports) > 0 && !slices.ContainsFunc(r.ports, func(p nft.PortRange) bool {
			return uint32(c.Port()) >= p.Start && uint32(c.Port()) <= p.End
		}) {
			continue
		}
		if r.hosts[c.Src] || slices.ContainsFunc(r.prefixes, func(p netip.Prefix) bool { return p.Contains(c.Src) }) {
			return true
		}
	}
	return false
}

// verdict is what the pass does with one connection.
type verdict uint8

const (
	// keep: policy admits it, or the inbound direction does not judge it.
	keep verdict = iota
	// skipSystem: it carries the management and system value.
	skipSystem
	// skipAmbiguous: its direction or peer cannot be established.
	skipAmbiguous
	// revoke: a peer originated it and policy no longer admits it.
	revoke
	// stayRevoked: it carries the revoked value and policy still does not
	// admit it.
	stayRevoked
	// unrevoke: it carries the revoked value and policy admits it again, or
	// the direction is no longer enforced: it is deleted.
	unrevoke
)

// classify judges one connection (ADR-0024 decision 11). kind says what
// the pass may write: a revoked pass never revokes.
func classify(c conntrack.Conn, isLocal func(netip.Addr) bool, j *judge, kind passKind) verdict {
	region := nft.RuleIndex(c.Mark)
	if region == nft.SystemIndex {
		return skipSystem
	}
	if !c.Src.IsValid() || !c.Dst.IsValid() || c.Loopback() {
		return skipAmbiguous
	}
	if c.Translated || c.Related {
		// A connection the kernel rewrites reaches the chain with other
		// addresses or ports than its original direction names, or is
		// forwarded past it; one another connection expected is accepted
		// as related. Neither can be judged from what the entry says, and
		// revoking on a guess would cut a session policy admits.
		return skipAmbiguous
	}
	srcLocal, dstLocal := isLocal(c.Src), isLocal(c.Dst)
	switch {
	case srcLocal && dstLocal:
		// Both ends on the target: it travels the loopback interface,
		// which the chain accepts before anything else.
		return skipAmbiguous
	case !srcLocal && !dstLocal:
		// No local endpoint: forwarded, or for an address the target no
		// longer holds.
		return skipAmbiguous
	case srcLocal:
		// The target originated it; the inbound direction does not judge
		// it, and its replies are established traffic.
		return keep
	}
	if c.Protocol == innerwallv1.Protocol_PROTOCOL_UNSPECIFIED {
		return skipAmbiguous
	}
	revoked := region == nft.RevokedIndex
	switch {
	case revoked && (!j.enforced || j.admits(c)):
		return unrevoke
	case revoked:
		return stayRevoked
	case !j.enforced || j.admits(c) || kind != passFull:
		return keep
	default:
		return revoke
	}
}

// passEnd is how a pass ended.
type passEnd uint8

const (
	passCompleted passEnd = iota
	// passLimited: the scan was cut short by its limit; running it again
	// would see no more.
	passLimited
	// passSuperseded: a newer installed state replaced the snapshot.
	passSuperseded
	// passFailed: the table could not be read, or the agent is stopping.
	passFailed
)

// RunPasses runs the target's pending passes, and then its scheduled
// count of the promotion estimate, one at a time, each holding a slot of
// the pool while it scans, until ctx ends. Policy distribution never waits
// for it: convergence records the work and wakes it.
func (r *Reconciler) RunPasses(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		}
		r.RunPending(ctx)
		r.RunEstimate(ctx)
	}
}

// RunPending runs passes until none is pending, or one fails, and returns
// the last report; nil when nothing was pending. Changes that arrive while
// a pass runs are coalesced into the next.
func (r *Reconciler) RunPending(ctx context.Context) *innerwallv1.Reconciliation {
	var last *innerwallv1.Reconciliation
	for {
		r.mu.Lock()
		kind, gen, snap := r.pass.pending, r.pass.pendingGen, r.pass.snap
		if kind == passNone || snap == nil || r.cfg.Connections == nil || r.pass.running {
			r.mu.Unlock()
			return last
		}
		r.pass.running = true
		r.mu.Unlock()

		if !r.pool.acquire(ctx) {
			r.mu.Lock()
			r.pass.running = false
			r.mu.Unlock()
			return last
		}
		rc, end := r.runPass(ctx, kind, snap, false)
		r.pool.release()

		r.mu.Lock()
		r.pass.running = false
		r.pass.status = rc
		last = rc
		cleared := false
		if (end == passCompleted || end == passLimited) && r.pass.seq == snap.seq && r.pass.pendingGen == gen {
			r.pass.pending = passNone
			cleared = true
			if err := r.removePending(); err != nil {
				r.log.Warn("removing the pending reconciliation record failed; the next start runs the pass again", "error", err)
			}
		}
		r.mu.Unlock()
		switch {
		case end == passFailed:
			return last
		case cleared:
			return last
		}
		// Superseded, or a newer change arrived while it ran: the next
		// pass judges against the newest installed state.
	}
}

// runPass runs one pass of kind against snap. A dry pass is the same
// scan with writes off (ADR-0024 decision 12): it judges snap as if it
// were enforced, counts what it would revoke and delete in Revoked and
// DeletionsAttempted, never calls SetMark or Delete, and leaves the pass
// report alone; its StartedAt is the instant it read the table.
func (r *Reconciler) runPass(ctx context.Context, kind passKind, snap *passSnapshot, dry bool) (*innerwallv1.Reconciliation, passEnd) {
	started := r.cfg.Now()
	rc := &innerwallv1.Reconciliation{
		State: innerwallv1.ReconciliationState_RECONCILIATION_STATE_RUNNING, Revision: snap.revision, StartedAt: timestamppb.New(started),
	}
	if !dry {
		r.mu.Lock()
		r.pass.status = proto.Clone(rc).(*innerwallv1.Reconciliation) //nolint:forcetypeassert // Clone returns its argument's type
		r.mu.Unlock()
	}
	finish := func(state innerwallv1.ReconciliationState, reason string, end passEnd) (*innerwallv1.Reconciliation, passEnd) {
		rc.State, rc.Reason, rc.FinishedAt = state, reason, timestamppb.New(r.cfg.Now())
		log, what := r.log.Info, "reconciliation pass ended"
		if dry {
			what = "promotion estimate counted with writes off"
		}
		if state != innerwallv1.ReconciliationState_RECONCILIATION_STATE_COMPLETE {
			log = r.log.Warn
		}
		log(what, "kind", kind, "state", state, "reason", reason, "revision", snap.revision,
			"duration", rc.GetFinishedAt().AsTime().Sub(started), "examined", rc.GetExamined(), "retained", rc.GetRetained(),
			"skipped_system", rc.GetSkippedSystem(), "skipped_ambiguous", rc.GetSkippedAmbiguous(), "revoked", rc.GetRevoked(),
			"revocations_failed", rc.GetRevocationsFailed(), "deletions_attempted", rc.GetDeletionsAttempted(),
			"deletions_succeeded", rc.GetDeletionsSucceeded(), "deletions_failed", rc.GetDeletionsFailed())
		return rc, end
	}
	defer func() { _ = r.cfg.Connections.Close() }()

	var mark, mask uint32
	if kind == passRevoked {
		mark, mask = nft.RevokedMark, nft.MarkMask
	}
	conns, err := r.cfg.Connections.List(ctx, mark, mask)
	if err != nil {
		return finish(innerwallv1.ReconciliationState_RECONCILIATION_STATE_INCOMPLETE, "reading the tracked connections: "+err.Error(), passFailed)
	}
	if dry {
		rc.StartedAt = timestamppb.New(r.cfg.Now())
	}
	end, reason := passCompleted, ""
	if len(conns) > r.cfg.PassLimit {
		end, reason = passLimited, fmt.Sprintf("the scan was cut short at its limit: %d of %d tracked connections judged", r.cfg.PassLimit, len(conns))
		conns = conns[:r.cfg.PassLimit]
	}
	local := map[netip.Addr]bool{}
	for _, a := range r.cfg.LocalAddresses() {
		local[a.Unmap()] = true
	}
	isLocal := func(a netip.Addr) bool { return local[a] }
	j := newJudge(snap.model)
	if dry {
		// The simulated state judged as if enforced: the same rules and
		// sets, which a promotion keeps.
		j.enforced = true
	}

	for start := 0; start < len(conns); start += r.cfg.PassBatch {
		if r.cfg.BeforeBatch != nil {
			r.cfg.BeforeBatch(ctx)
		}
		if ctx.Err() != nil {
			return finish(innerwallv1.ReconciliationState_RECONCILIATION_STATE_INCOMPLETE, "the agent is stopping", passFailed)
		}
		r.mu.Lock()
		superseded := r.pass.seq != snap.seq
		r.mu.Unlock()
		if superseded {
			return finish(innerwallv1.ReconciliationState_RECONCILIATION_STATE_INCOMPLETE,
				"a newer installed state superseded the one the pass judged against; a pass against it follows", passSuperseded)
		}
		for _, c := range conns[start:min(start+r.cfg.PassBatch, len(conns))] {
			rc.Examined++
			switch classify(c, isLocal, j, kind) {
			case keep:
				rc.Retained++
			case skipSystem:
				rc.SkippedSystem++
			case skipAmbiguous:
				rc.SkippedAmbiguous++
			case stayRevoked:
				rc.Revoked++
			case revoke:
				if dry {
					rc.Revoked++
					continue
				}
				if err := r.cfg.Connections.SetMark(ctx, c, nft.RevokedMark, nft.MarkMask); err != nil {
					rc.RevocationsFailed++
					r.log.Debug("revoking a connection failed; it has most likely ended", "src", c.Src, "dst", c.Dst, "port", c.Port(), "error", err)
					continue
				}
				rc.Revoked++
			case unrevoke:
				rc.DeletionsAttempted++
				if dry {
					continue
				}
				if err := r.cfg.Connections.Delete(ctx, c); err != nil {
					rc.DeletionsFailed++
					r.log.Debug("deleting a revoked connection failed; it has most likely ended", "src", c.Src, "dst", c.Dst, "port", c.Port(), "error", err)
					continue
				}
				rc.DeletionsSucceeded++
			}
		}
	}
	if end == passLimited {
		return finish(innerwallv1.ReconciliationState_RECONCILIATION_STATE_INCOMPLETE, reason, end)
	}
	return finish(innerwallv1.ReconciliationState_RECONCILIATION_STATE_COMPLETE, "", end)
}

// recordPass raises the pending work for a transaction about to be
// applied, durably, before the kernel sees it. The caller holds no lock.
func (r *Reconciler) recordPass(kind passKind) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if kind == passNone || r.cfg.Connections == nil {
		return nil
	}
	next := max(r.pass.pending, kind)
	if err := r.savePending(next); err != nil {
		return err
	}
	r.pass.pending = next
	r.pass.pendingGen++
	return nil
}

// installed records what a successful convergence left in the kernel:
// model, of revision, applied by a transaction when applied, which was an
// activation of the direction when activated; and wakes the worker when
// work is pending. A direction that is not simulated drops its promotion
// estimate, and an activation of a simulated one schedules a count.
func (r *Reconciler) installed(model *nft.Inbound, revision uint64, applied, activated bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if applied {
		r.pass.seq++
	}
	r.pass.snap = &passSnapshot{seq: r.pass.seq, revision: revision, model: model.Clone()}
	switch {
	case model.Mode != innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION:
		r.est = estimateState{}
	case activated && r.cfg.Connections != nil:
		r.est.due = true
		r.signal()
	}
	if r.pass.pending == passNone {
		return
	}
	if !r.pass.running {
		r.pass.status = &innerwallv1.Reconciliation{State: innerwallv1.ReconciliationState_RECONCILIATION_STATE_PENDING, Revision: revision}
	}
	r.signal()
}

// signal wakes the worker. The caller holds the lock.
func (r *Reconciler) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// reconciliation is the pass report effective state carries; nil when no
// pass has run or is pending. The caller holds the lock.
func (r *Reconciler) reconciliation() *innerwallv1.Reconciliation {
	if r.pass.status == nil {
		return nil
	}
	return proto.Clone(r.pass.status).(*innerwallv1.Reconciliation) //nolint:forcetypeassert // Clone returns its argument's type
}

// The promotion estimate (ADR-0024 decision 12).
//
// A simulation review shows which new connections enforcement would
// refuse; it says nothing about sessions already open, because the chain
// accepts established traffic before any rule. While the direction is
// simulated, the worker therefore runs the pass with writes off after
// each activation and at the inventory interval: the same scan, the same
// classification and the same judge, judging the installed state as if it
// were enforced, under the same pool, batches and scan limit. It writes
// nothing to the kernel and nothing to disk, and its count travels with
// effective state; nothing asks the agent for it. Policy distribution
// never waits for it: convergence only marks a count due and wakes the
// worker.

// estimateState is the reconciler's promotion estimate, under its lock.
type estimateState struct {
	// due says a count is scheduled and has not started.
	due bool
	// last is the last completed count; nil when none has completed since
	// the agent started or the direction entered simulation.
	last *innerwallv1.PromotionEstimate
}

// ScheduleEstimate schedules a count of the promotion estimate when the
// installed direction is simulated, and wakes the worker; the sync daemon
// calls it at the inventory interval. It does not block.
func (r *Reconciler) ScheduleEstimate() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if snap := r.pass.snap; snap == nil || snap.model.Mode != innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION || r.cfg.Connections == nil {
		return
	}
	r.est.due = true
	r.signal()
}

// RunEstimate runs the scheduled count, if one is due and the installed
// direction is simulated, and returns it; nil when none ran to its end. A
// count that a newer installed state superseded is run again against it;
// one that could not read the table waits for the next schedule.
func (r *Reconciler) RunEstimate(ctx context.Context) *innerwallv1.PromotionEstimate {
	for {
		r.mu.Lock()
		snap := r.pass.snap
		if !r.est.due || snap == nil || snap.model.Mode != innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION ||
			r.cfg.Connections == nil || r.pass.running {
			r.mu.Unlock()
			return nil
		}
		r.est.due = false
		r.pass.running = true
		r.mu.Unlock()

		if !r.pool.acquire(ctx) {
			r.mu.Lock()
			r.pass.running = false
			r.est.due = true
			r.mu.Unlock()
			return nil
		}
		rc, end := r.runPass(ctx, passFull, snap, true)
		r.pool.release()

		r.mu.Lock()
		r.pass.running = false
		switch {
		case end == passFailed:
			r.mu.Unlock()
			return nil
		case end == passSuperseded || r.pass.seq != snap.seq:
			// Run again against the newest installed state, if it is still
			// simulated (installed clears the estimate otherwise).
			r.est.due = true
			r.mu.Unlock()
			continue
		}
		est := &innerwallv1.PromotionEstimate{
			Revision: snap.revision, CountedAt: rc.GetStartedAt(), Revocations: rc.GetRevoked(), Incomplete: end == passLimited,
		}
		r.est.last = est
		r.mu.Unlock()
		return proto.Clone(est).(*innerwallv1.PromotionEstimate) //nolint:forcetypeassert // Clone returns its argument's type
	}
}

// promotionEstimate is the estimate effective state carries; nil when
// none. The caller holds the lock.
func (r *Reconciler) promotionEstimate() *innerwallv1.PromotionEstimate {
	if r.est.last == nil {
		return nil
	}
	return proto.Clone(r.est.last).(*innerwallv1.PromotionEstimate) //nolint:forcetypeassert // Clone returns its argument's type
}
