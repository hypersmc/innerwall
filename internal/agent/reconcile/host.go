package reconcile

import (
	"context"
	"errors"
	"fmt"
	"sync"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// Host is the agent's desired-state path over every target it programs:
// it routes each piece of desired state to its target's Reconciler. This
// release has one target, the host's network namespace; a second target
// is a second Reconciler handed to NewHost, and nothing here assumes one
// target per stream.
type Host struct {
	targets map[string]*Reconciler
	order   []*Reconciler
	// pending holds the refusal of a piece for a target this agent does
	// not program, reported by the next Converge for it.
	pending map[string]*innerwallv1.EffectiveState
}

// NewHost returns the path over rs, one per target.
func NewHost(rs ...*Reconciler) *Host {
	h := &Host{targets: map[string]*Reconciler{}, pending: map[string]*innerwallv1.EffectiveState{}}
	for _, r := range rs {
		h.targets[r.Target()] = r
		h.order = append(h.order, r)
	}
	return h
}

// Target returns the reconciler of target, or nil.
func (h *Host) Target(target string) *Reconciler { return h.targets[target] }

// Expected reports whether any target expects an owned table.
func (h *Host) Expected() bool {
	for _, r := range h.order {
		if r.Expected() {
			return true
		}
	}
	return false
}

// Restore restores every target (Reconciler.Restore) and returns their
// errors joined.
func (h *Host) Restore(ctx context.Context) error {
	var errs []error
	for _, r := range h.order {
		if err := r.Restore(ctx); err != nil {
			errs = append(errs, fmt.Errorf("target %s: %w", r.Target(), err))
		}
	}
	return errors.Join(errs...)
}

// BeginStream starts a stream for every target.
func (h *Host) BeginStream() {
	clear(h.pending)
	for _, r := range h.order {
		r.BeginStream()
	}
}

// RunPasses runs every target's reconciliation worker (Reconciler.
// RunPasses) until ctx ends.
func (h *Host) RunPasses(ctx context.Context) {
	var wg sync.WaitGroup
	for _, r := range h.order {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.RunPasses(ctx)
		}()
	}
	wg.Wait()
}

// ScheduleEstimates schedules every simulated target's count of the
// promotion estimate (Reconciler.ScheduleEstimate). It does not block.
func (h *Host) ScheduleEstimates() {
	for _, r := range h.order {
		r.ScheduleEstimate()
	}
}

// Accept hands u to its target (Reconciler.Accept). A piece for a target
// this agent does not program is refused and reported.
func (h *Host) Accept(u *innerwallv1.DesiredUpdate) (bool, error) {
	r := h.targets[u.GetTarget()]
	if r == nil {
		h.pending[u.GetTarget()] = &innerwallv1.EffectiveState{
			Target: u.GetTarget(),
			Inbound: &innerwallv1.DirectionEffective{
				Direction:  innerwallv1.Direction_DIRECTION_INBOUND,
				Activation: innerwallv1.ActivationState_ACTIVATION_STATE_UNKNOWN,
				Reason:     "this agent programs no such target",
			},
			Refused: &innerwallv1.RefusedDesired{Reason: fmt.Sprintf("this agent programs no target %q", u.GetTarget())},
		}
		return false, nil
	}
	return r.Accept(u)
}

// Converge converges target and returns its effective state.
func (h *Host) Converge(ctx context.Context, target string) []*innerwallv1.EffectiveState {
	if r := h.targets[target]; r != nil {
		return []*innerwallv1.EffectiveState{r.Converge(ctx)}
	}
	if p := h.pending[target]; p != nil {
		delete(h.pending, target)
		return []*innerwallv1.EffectiveState{p}
	}
	return nil
}

// Observe is Reconciler.Observe for every target, returning what there is
// to say.
func (h *Host) Observe(ctx context.Context) []*innerwallv1.EffectiveState {
	var out []*innerwallv1.EffectiveState
	for _, r := range h.order {
		if eff, ok := r.Observe(ctx); ok {
			out = append(out, eff)
		}
	}
	return out
}
