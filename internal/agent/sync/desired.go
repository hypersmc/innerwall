package sync

import (
	"context"
	"errors"
	"fmt"

	"github.com/innerwall-dev/innerwall/internal/agent/enforce"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/rendered"
)

// DesiredPath is the agent's desired-state path (ADR-0024): desired state
// per target, persisted before anything acts on it, converged by one
// reconciler per target, and acknowledged with effective state read back
// from the kernel. reconcile.Host implements it.
type DesiredPath interface {
	// BeginStream starts a stream: nothing sent on an earlier one counts as
	// held.
	BeginStream()
	// Accept validates and persists one piece, and reports whether it was
	// an accepted snapshot. A refused piece changes nothing and is
	// reported by the next Converge; an error means the piece could not be
	// persisted, and the stream ends.
	Accept(u *innerwallv1.DesiredUpdate) (bool, error)
	// Takeover is called when this path takes the kernel from from.
	Takeover(from enforce.Writer)
	// Release is called when the per-workload policy path takes the
	// kernel: the persisted desired state is removed.
	Release() error
	// Converge converges target and returns the effective state to send.
	Converge(ctx context.Context, target string) []*innerwallv1.EffectiveState
	// Observe reads the kernel back on the heartbeat's schedule, retrying
	// a convergence that failed on a kernel failure, and returns the
	// effective state of every target with something new to say.
	Observe(ctx context.Context) []*innerwallv1.EffectiveState
}

// streamPath is which of the two paths a stream carries. It is decided by
// the first snapshot the control plane sends on the stream, and a message
// of the other path afterwards ends the stream.
type streamPath uint8

const (
	pathUndecided streamPath = iota
	pathPolicy
	pathDesired
)

// errProtocol ends a stream whose control plane broke the stream's rules:
// a piece of one path on a stream of the other, or an incremental piece of
// desired state before its snapshot. The next stream starts from a
// snapshot.
var errProtocol = errors.New("sync: protocol violation")

// session is one stream's state.
type session struct {
	path streamPath
}

// routePolicy decides a PolicyUpdate's stream, and hands the kernel to the
// policy path when a snapshot it will apply arrives while another path
// holds it. The policy path reloads what it persisted (the mark
// allocation the other path may have grown) before it applies. The
// persisted desired state is removed only once a policy snapshot is
// installed (afterPolicy), so a crash before that restores the desired
// state the kernel still holds. A snapshot naming an unknown required
// feature is refused by applyUpdate before anything changes, and hands
// nothing over.
func (d *Daemon) routePolicy(s *session, u *innerwallv1.PolicyUpdate) error {
	if s.path == pathDesired {
		return fmt.Errorf("%w: a policy update on a stream that carries desired state", errProtocol)
	}
	if u.GetSnapshot() == nil {
		return nil
	}
	s.path = pathPolicy
	if d.cfg.Desired == nil || len(d.unknownFeatures(u.GetRequiredFeatures())) > 0 || d.cfg.Gate.Holder() == enforce.WriterPolicy {
		return nil
	}
	from := d.cfg.Gate.Hand(enforce.WriterPolicy)
	d.log.Info("a policy snapshot hands the kernel to the per-workload policy path", "from", from)
	d.releaseDesired = from == enforce.WriterDesired
	if d.cfg.TakePolicy != nil {
		if err := d.cfg.TakePolicy(); err != nil {
			d.log.Error("reloading the persisted policy state failed", "error", err)
		}
	}
	return nil
}

// afterPolicy removes the persisted desired state once the policy path,
// which took the kernel from the desired-state path, has installed a
// snapshot, so the next start restores the policy.
func (d *Daemon) afterPolicy(u *innerwallv1.PolicyUpdate) {
	if !d.releaseDesired || u.GetSnapshot() == nil || !rendered.Equal(d.cfg.Store.Current(), rendered.Canonical(u.GetSnapshot().GetPolicy())) {
		return
	}
	d.releaseDesired = false
	if err := d.cfg.Desired.Release(); err != nil {
		d.log.Error("removing the persisted desired state failed; a restart may restore it instead of the policy", "error", err)
	}
}

// handleDesired handles one piece of desired state: it decides the
// stream, persists the piece, hands the kernel to this path when the piece
// is an accepted snapshot and the policy path held it, converges, and
// sends the effective state that results. Effective state follows every
// piece, refused ones included: it is the acknowledgement.
func (d *Daemon) handleDesired(ctx context.Context, out *sender, s *session, u *innerwallv1.DesiredUpdate) error {
	if d.cfg.Desired == nil {
		return fmt.Errorf("%w: desired state sent to an agent without the desired-state path", errProtocol)
	}
	_, isSnapshot := u.GetPiece().(*innerwallv1.DesiredUpdate_Snapshot)
	switch {
	case s.path == pathPolicy:
		return fmt.Errorf("%w: desired state on a stream that carries policy updates", errProtocol)
	case isSnapshot:
		s.path = pathDesired
	case s.path != pathDesired:
		return fmt.Errorf("%w: a piece of desired state before the stream's snapshot", errProtocol)
	}
	took, err := d.cfg.Desired.Accept(u)
	if err != nil {
		return err
	}
	if took && d.cfg.Gate.Holder() != enforce.WriterDesired {
		from := d.cfg.Gate.Hand(enforce.WriterDesired)
		d.releaseDesired = false
		d.log.Info("a desired-state snapshot hands the kernel to the desired-state path", "from", from)
		if from == enforce.WriterPolicy && d.cfg.ReleasePolicy != nil {
			if err := d.cfg.ReleasePolicy(); err != nil {
				d.log.Error("removing the persisted policy failed; the persisted desired state is restored first at the next start", "error", err)
			}
		}
		d.cfg.Desired.Takeover(from)
	}
	return d.sendEffective(out, d.cfg.Desired.Converge(ctx, u.GetTarget()))
}

// observeDesired is the heartbeat's read-back on a stream that carries
// desired state.
func (d *Daemon) observeDesired(ctx context.Context, out *sender, s *session) error {
	if s.path != pathDesired || d.cfg.Desired == nil {
		return nil
	}
	return d.sendEffective(out, d.cfg.Desired.Observe(ctx))
}

func (d *Daemon) sendEffective(out *sender, effs []*innerwallv1.EffectiveState) error {
	for _, e := range effs {
		in := e.GetInbound()
		d.log.Info("effective state", "target", e.GetTarget(), "revision", in.GetRevision(), "desired_revision", in.GetDesiredRevision(),
			"mode", in.GetMode(), "activation", in.GetActivation(), "reason", in.GetReason(), "sets", len(e.GetInstalledSets()),
			"refused_set_changes", len(e.GetRefusedSetChanges()))
		if err := out.send(&innerwallv1.SyncRequest{Msg: &innerwallv1.SyncRequest_EffectiveState{EffectiveState: e}}); err != nil {
			return fmt.Errorf("sync: sending effective state: %w", err)
		}
	}
	return nil
}
