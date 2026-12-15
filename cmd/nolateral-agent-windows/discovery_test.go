package main

import (
	"context"
	"testing"

	v1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

func TestDiscoveryNeverAcknowledgesPolicy(t *testing.T) {
	d := &discoveryOnly{}
	d.BeginStream()
	u := &v1.DesiredUpdate{
		Target: "host",
		Piece: &v1.DesiredUpdate_Snapshot{Snapshot: &v1.DesiredSnapshot{
			Desired: &v1.TargetDesiredState{
				Target: "host",
				Inbound: &v1.DirectionDesired{Revision: 42},
			},
		}},
	}
	if accepted, err := d.Accept(u); accepted || err != nil {
		t.Fatalf("unexpected acceptance: %v %v", accepted, err)
	}
	got := d.Converge(context.Background(), "host")[0]
	if got.GetInbound().GetRevision() != 0 ||
		got.GetInbound().GetDesiredRevision() != 0 ||
		got.GetInbound().GetActivation() != v1.ActivationState_ACTIVATION_STATE_NOT_ACTIVATED ||
		got.GetRefused().GetRevision() != 42 ||
		got.GetRefused().GetReason() == "" {
		t.Fatalf("incorrect effective state: %v", got)
	}
	d.BeginStream()
	if got := d.Converge(context.Background(), "host")[0]; got.GetRefused() != nil {
		t.Fatal("refusal leaked across streams")
	}
}
