package sync

import (
	"context"
	"errors"
	"fmt"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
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
	// Converge converges target and returns the effective state to send.
	Converge(ctx context.Context, target string) []*innerwallv1.EffectiveState
	// Observe reads the kernel back on the heartbeat's schedule, retrying
	// a convergence that failed on a kernel failure, and returns the
	// effective state of every target with something new to say.
	Observe(ctx context.Context) []*innerwallv1.EffectiveState
}

// errProtocol ends a stream whose control plane broke the stream's rules:
// an incremental piece of desired state before the stream's snapshot. The
// next stream starts from a snapshot.
var errProtocol = errors.New("sync: protocol violation")

// session is one stream's state.
type session struct {
	// snapshotted says a snapshot arrived on the stream, so incremental
	// pieces may follow it.
	snapshotted bool
}

// handleDesired handles one piece of desired state: it persists the piece,
// converges, and sends the effective state that results. Effective state
// follows every piece, refused ones included: it is the acknowledgement.
func (d *Daemon) handleDesired(ctx context.Context, out *sender, s *session, u *innerwallv1.DesiredUpdate) error {
	if _, isSnapshot := u.GetPiece().(*innerwallv1.DesiredUpdate_Snapshot); isSnapshot {
		s.snapshotted = true
	} else if !s.snapshotted {
		return fmt.Errorf("%w: a piece of desired state before the stream's snapshot", errProtocol)
	}
	if _, err := d.cfg.Desired.Accept(u); err != nil {
		return err
	}
	return d.sendEffective(out, d.cfg.Desired.Converge(ctx, u.GetTarget()))
}

// observeDesired is the heartbeat's read-back. Nothing is said before the
// stream's first snapshot: until then the control plane has not told this
// stream what it desires.
func (d *Daemon) observeDesired(ctx context.Context, out *sender, s *session) error {
	if !s.snapshotted {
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
