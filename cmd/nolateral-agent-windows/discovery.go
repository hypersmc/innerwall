package main

import (
	"context"

	agentsync "github.com/nolateral/nolateral/internal/agent/sync"
	v1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

const unsupported = "Windows preview has no enforcement backend; policy not installed"

// discoveryOnly never persists or applies a policy and never acknowledges an
// installed revision. It uses the actual protocol rather than inventing a
// parallel API or impersonating the Linux enforcement implementation.
type discoveryOnly struct {
	refused map[string]*v1.RefusedDesired
}

var _ agentsync.DesiredPath = (*discoveryOnly)(nil)

func (d *discoveryOnly) BeginStream() {
	d.refused = make(map[string]*v1.RefusedDesired)
}

func (d *discoveryOnly) Accept(u *v1.DesiredUpdate) (bool, error) {
	if d.refused == nil {
		d.BeginStream()
	}
	state := u.GetDesired()
	if snap := u.GetSnapshot(); snap != nil {
		state = snap.GetDesired()
	}
	if state != nil {
		d.refused[u.GetTarget()] = &v1.RefusedDesired{
			Revision: state.GetInbound().GetRevision(),
			Reason: unsupported,
		}
	}
	return false, nil
}

func (d *discoveryOnly) Converge(_ context.Context, target string) []*v1.EffectiveState {
	return []*v1.EffectiveState{{
		Target: target,
		Inbound: &v1.DirectionEffective{
			Direction: v1.Direction_DIRECTION_INBOUND,
			Activation: v1.ActivationState_ACTIVATION_STATE_NOT_ACTIVATED,
			Reason: unsupported,
		},
		Refused: d.refused[target],
	}}
}

func (d *discoveryOnly) Observe(context.Context) []*v1.EffectiveState { return nil }
