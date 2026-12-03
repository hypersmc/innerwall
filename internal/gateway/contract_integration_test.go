package gateway_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/innerwall-dev/innerwall/internal/contract"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/readmodel"
	"github.com/innerwall-dev/innerwall/internal/registry"
	"github.com/innerwall-dev/innerwall/internal/storetest"
)

// refusedBeforeAnything waits for a's stream to end and fails the test if
// anything at all was sent on it first.
func refusedBeforeAnything(t *testing.T, a *testAgent) error {
	t.Helper()
	select {
	case m := <-a.msgs:
		t.Fatalf("the control plane sent %v on a stream it must refuse", m)
		return nil
	case err := <-a.errs:
		return err
	case <-time.After(15 * time.Second):
		t.Fatal("the stream was not refused")
		return nil
	}
}

// TestContractVersionMismatchRefusedExplicitly: an agent that announces no
// contract version, or another one, is refused before anything is sent on
// its stream: no HelloAck and no PolicyUpdate, a FailedPrecondition whose
// message names both versions, the refusal on the workload read with its
// instant, and no snapshot recorded. A stream at the matching version is
// served and resolves the refusal. A retired workload still meets the
// opaque refusal, whatever version it announces (ADR-0024 decision 14,
// ADR-0023).
func TestContractVersionMismatchRefusedExplicitly(t *testing.T) {
	st := storetest.Open(t)
	h := newHarness(t, st)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	token, _, err := h.service.MintToken(ctx, "t", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	reads := &readmodel.Reader{Store: st, Flows: st.Flows()}

	for _, announced := range []uint32{contract.Unannounced, contract.Version + 1} {
		t.Run(fmt.Sprintf("announces %d", announced), func(t *testing.T) {
			a := enrollAgent(t, h, token, fmt.Sprintf("h-%d", announced), "10.0.0.10/24")
			before := time.Now()
			a.connectAt(announced, 0, facts(a.id.String(), "10.0.0.10/24"))
			err := refusedBeforeAnything(t, a)
			wantCode(t, err, codes.FailedPrecondition)
			msg := status.Convert(err).Message()
			want := fmt.Sprintf("the agent speaks contract version %d and the control plane speaks contract version %d", announced, contract.Version)
			if !strings.HasPrefix(msg, "contract version mismatch: ") || !strings.Contains(msg, want) {
				t.Fatalf("refusal = %q, want it to name both versions (%q)", msg, want)
			}

			w, err := reads.GetWorkload(ctx, a.id)
			if err != nil {
				t.Fatal(err)
			}
			r := w.Sync.Refusal
			if r == nil || r.Kind != registry.RefusalContractVersion || r.AgentContract != announced || r.ControlPlaneContract != contract.Version || r.At.Before(before.Add(-time.Minute)) || len(r.Features) != 0 {
				t.Fatalf("refusal on the workload read = %+v", r)
			}
			if w.Sync.State != innerwallv1.SyncState_SYNC_STATE_DEGRADED || w.Sync.Error != msg {
				t.Fatalf("sync = %+v, want degraded with the refusal's message", w.Sync)
			}
			if w.Sync.LastSnapshotSentAt != nil {
				t.Fatalf("a snapshot was recorded for a refused stream at %v", w.Sync.LastSnapshotSentAt)
			}

			// The same agent at the matching version is served, and the
			// stream's open resolves the refusal.
			a.connect(0, nil)
			if ack := a.recv().GetHelloAck(); ack == nil || ack.GetContractVersion() != contract.Version {
				t.Fatalf("HelloAck = %v, want contract version %d", ack, contract.Version)
			}
			a.expectSnapshot()
			waitFor(t, st, a.id, "refusal resolved by a matching stream", func(w *registry.Workload) bool {
				return w.Refusal == nil && w.SyncState == innerwallv1.SyncState_SYNC_STATE_PENDING
			})
			a.disconnect()
		})
	}

	t.Run("retired", func(t *testing.T) {
		a := enrollAgent(t, h, token, "h-retired", "10.0.0.11/24")
		if _, err := fleetOver(st, h, h.gw).Retire(operatorContext(ctx), a.id); err != nil {
			t.Fatal(err)
		}
		for _, announced := range []uint32{contract.Unannounced, contract.Version + 1, contract.Version} {
			a.connectAt(announced, 0, nil)
			wantOpaqueRefusal(t, fmt.Sprintf("a retired workload announcing %d", announced), refusedBeforeAnything(t, a))
		}
		w, err := st.LookupWorkload(ctx, a.id)
		if err != nil {
			t.Fatal(err)
		}
		if w.Refusal != nil {
			t.Fatalf("a retired workload's refusal was recorded as a contract refusal: %+v", w.Refusal)
		}
	})
}

// TestIncompatibleAckRecordedWithoutResend: an INCOMPATIBLE ack records the
// refusal with the unknown feature names, distinct from a failed apply, and
// is answered with nothing: no recovery snapshot, and no delta for a later
// render of the workload on that stream, so nothing loops; a FAILED ack for
// a delta pipelined behind it is not answered either. The stream's next
// open sends the snapshot once, and an APPLIED ack resolves the refusal
// (ADR-0024 decision 14).
func TestIncompatibleAckRecordedWithoutResend(t *testing.T) {
	st := storetest.Open(t)
	h := newHarness(t, st)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	token, _, err := h.service.MintToken(ctx, "t", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	a := enrollAgent(t, h, token, "h", "10.0.0.10/24")
	a.connect(0, nil)
	a.expectHelloAck()
	if snap := a.expectSnapshot(); snap.GetVersion() != 1 {
		t.Fatalf("snapshot = %v", snap)
	}
	a.ack(1, innerwallv1.AckStatus_ACK_STATUS_APPLIED, "")
	waitFor(t, st, a.id, "synced at 1", func(w *registry.Workload) bool { return w.SyncState == innerwallv1.SyncState_SYNC_STATE_SYNCED })

	setMode := func(mode innerwallv1.EnforcementMode) {
		t.Helper()
		if err := st.SetWorkloadMode(ctx, a.id, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := h.engine.Render(ctx); err != nil {
			t.Fatal(err)
		}
	}
	setMode(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED)
	if d := a.expectDelta(); d.GetToVersion() != 2 {
		t.Fatalf("delta = %v", d)
	}
	a.ack(2, innerwallv1.AckStatus_ACK_STATUS_INCOMPATIBLE, "future-a,future-b")
	w := waitFor(t, st, a.id, "incompatible recorded", func(w *registry.Workload) bool { return w.Refusal != nil })
	if r := w.Refusal; r.Kind != registry.RefusalIncompatible || !slices.Equal(r.Features, []string{"future-a", "future-b"}) || r.AgentContract != 0 || r.ControlPlaneContract != 0 {
		t.Fatalf("refusal = %+v", r)
	}
	if w.SyncState != innerwallv1.SyncState_SYNC_STATE_DEGRADED || !strings.Contains(w.SyncError, "future-a, future-b") || w.LastApplyFailedAt != nil || w.AppliedVersion != 1 {
		t.Fatalf("workload = %+v, want degraded with the names, no apply failure, still on 1", w)
	}
	detail := w.SyncError
	// No recovery snapshot.
	a.expectNothing(500 * time.Millisecond)

	// A later render of the workload is not pushed on this stream.
	setMode(innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION)
	if p, err := st.GetWorkloadPolicy(ctx, a.id); err != nil || p.GetVersion() != 3 {
		t.Fatalf("policy = %v err=%v, want version 3", p, err)
	}
	a.expectNothing(500 * time.Millisecond)
	// A delta that was pipelined behind the refused update fails on an
	// agent that kept its previous version; that is not answered or
	// recorded over the refusal either.
	a.ack(3, innerwallv1.AckStatus_ACK_STATUS_FAILED, "base version 1 does not match 2")
	a.expectNothing(500 * time.Millisecond)
	if w, err := st.LookupWorkload(ctx, a.id); err != nil || w.SyncError != detail || w.LastApplyFailedAt != nil || w.Refusal == nil {
		t.Fatalf("workload after a failed ack behind the refusal = %+v err=%v", w, err)
	}

	// The workload read shows it.
	rw, err := (&readmodel.Reader{Store: st, Flows: st.Flows()}).GetWorkload(ctx, a.id)
	if err != nil {
		t.Fatal(err)
	}
	if r := rw.Sync.Refusal; r == nil || r.Kind != registry.RefusalIncompatible || r.At.IsZero() || !slices.Equal(r.Features, []string{"future-a", "future-b"}) || rw.Sync.LastApplyFailedAt != nil {
		t.Fatalf("workload read sync = %+v", rw.Sync)
	}

	// The next stream is sent its snapshot once, at the current version.
	a.disconnect()
	waitFor(t, st, a.id, "offline", func(w *registry.Workload) bool { return w.SyncState == innerwallv1.SyncState_SYNC_STATE_OFFLINE })
	a.connect(1, nil)
	a.expectHelloAck()
	if snap := a.expectSnapshot(); snap.GetVersion() != 3 {
		t.Fatalf("snapshot on the next stream = %v", snap)
	}
	a.expectNothing(500 * time.Millisecond)
	if w, err := st.LookupWorkload(ctx, a.id); err != nil || w.Refusal == nil {
		t.Fatalf("refusal resolved before an applied ack: %+v err=%v", w, err)
	}
	a.ack(3, innerwallv1.AckStatus_ACK_STATUS_APPLIED, "")
	waitFor(t, st, a.id, "synced at 3, refusal resolved", func(w *registry.Workload) bool {
		return w.SyncState == innerwallv1.SyncState_SYNC_STATE_SYNCED && w.AppliedVersion == 3 && w.Refusal == nil && w.SyncError == ""
	})
	a.disconnect()
}
