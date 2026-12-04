package main

import (
	"context"
	"crypto/sha256"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/innerwall-dev/innerwall/internal/agent/collect"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft/nfttest"
	"github.com/innerwall-dev/innerwall/internal/agent/reconcile"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

const restoreSetID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// persistDesired writes revision 4 of the host target's desired state to
// stateDir the way the agent does, through a reconciler over a kernel
// the test then throws away.
func persistDesired(t *testing.T, stateDir string) {
	t.Helper()
	r := reconcile.New(reconcile.Config{
		Target: reconcile.HostTarget, Runner: &nfttest.Kernel{}, File: reconcile.File{Path: reconcile.FilePath(stateDir, reconcile.HostTarget)},
		MarksPath: nft.MarksPath(stateDir), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	_, err := r.Accept(&innerwallv1.DesiredUpdate{Target: reconcile.HostTarget, Piece: &innerwallv1.DesiredUpdate_Snapshot{Snapshot: &innerwallv1.DesiredSnapshot{
		Desired: &innerwallv1.TargetDesiredState{Target: reconcile.HostTarget, Inbound: &innerwallv1.DirectionDesired{
			Direction: innerwallv1.Direction_DIRECTION_INBOUND, Revision: 4, SegmentIds: []string{"seg"}, Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED,
		}},
		Segments: []*innerwallv1.Segment{{Id: "seg", Rules: []*innerwallv1.SegmentRule{{RuleId: "a/tcp", Protocol: innerwallv1.Protocol_PROTOCOL_TCP, SetIds: []string{restoreSetID}}}}},
		Sets:     []*innerwallv1.PeerSet{{SetId: restoreSetID, ElementType: innerwallv1.SetElementType_SET_ELEMENT_TYPE_ADDRESS, Reach: innerwallv1.Reach_REACH_EXACT, Generation: 2, Members: []string{"10.0.0.1"}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
}

func restoreOptions(stateDir string, k nft.Runner) daemonOptions {
	return daemonOptions{stateDir: stateDir, table: nft.DefaultTable, nflogGroup: nft.DefaultNflogGroup, log: slog.New(slog.NewTextHandler(io.Discard, nil)), runner: k}
}

// TestStartRestoresPersistedDesiredState is a start after a reboot with
// persisted desired state: before anything is dialed the owned table is
// rebuilt from it, and effective state and presence read it back.
func TestStartRestoresPersistedDesiredState(t *testing.T) {
	dir := t.TempDir()
	persistDesired(t, dir)
	k := &nfttest.Kernel{}
	e := restoreEnforcement(context.Background(), restoreOptions(dir, k), &collect.Gaps{})
	tb := k.Snapshot()
	if tb == nil || tb.Dirs[uint32(innerwallv1.Direction_DIRECTION_INBOUND)].Revision != 4 || tb.Gens[restoreSetID[:32]] != 2 {
		t.Fatalf("restored kernel = %+v", tb)
	}
	if eff := e.rec.Effective(context.Background()); eff.GetInbound().GetActivation() != innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED {
		t.Fatalf("effective state = %v", eff)
	}
	if st := e.presence.Check(context.Background()); st != innerwallv1.OwnedTableState_OWNED_TABLE_STATE_PRESENT {
		t.Fatalf("presence = %v", st)
	}
}

// TestStartWithUnreadableDesiredStateInstallsNothing is a start onto
// persisted desired state of a newer format with no table in the kernel:
// nothing is installed in its place, effective state is UNKNOWN with the
// reason, and the heartbeat reports the owned table absent (ADR-0024
// decision 8).
func TestStartWithUnreadableDesiredStateInstallsNothing(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(reconcile.FilePath(dir, reconcile.HostTarget), []byte("innerwall-desired-v99\n{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	k := &nfttest.Kernel{}
	e := restoreEnforcement(context.Background(), restoreOptions(dir, k), &collect.Gaps{})
	if len(k.Applied()) != 0 || k.Snapshot() != nil {
		t.Fatal("something was installed in place of the unreadable desired state")
	}
	if eff := e.rec.Effective(context.Background()); eff.GetInbound().GetActivation() != innerwallv1.ActivationState_ACTIVATION_STATE_UNKNOWN || eff.GetInbound().GetReason() == "" {
		t.Fatalf("effective state = %v", eff)
	}
	if st := e.presence.Check(context.Background()); st != innerwallv1.OwnedTableState_OWNED_TABLE_STATE_ABSENT {
		t.Fatalf("presence = %v, want absent", st)
	}
}

// earlierPolicyFile is a policy file as the earlier release wrote it: its
// magic line, a serialized policy, and a SHA-256 of the serialization.
func earlierPolicyFile(t *testing.T, stateDir string) {
	t.Helper()
	body := []byte("\x08\x05\x10\x03")
	sum := sha256.Sum256(body)
	data := append(append([]byte("innerwall-policy-v1\n"), body...), sum[:]...)
	if err := os.WriteFile(reconcile.EarlierPolicyPath(stateDir), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestStartWithOnlyAnEarlierPolicyFileInstallsNothing is a host rebooted
// after the agent was upgraded and before its first synchronization: no
// table in the kernel and only the earlier release's policy file on disk.
// Nothing is loaded from the file or installed in its place, effective
// state is UNKNOWN with the reason, the heartbeat reports enforcement
// absent, and the file stays until a desired state is installed (ADR-0024
// decision 17).
func TestStartWithOnlyAnEarlierPolicyFileInstallsNothing(t *testing.T) {
	dir := t.TempDir()
	earlierPolicyFile(t, dir)
	k := &nfttest.Kernel{}
	e := restoreEnforcement(context.Background(), restoreOptions(dir, k), &collect.Gaps{})
	if len(k.Applied()) != 0 || k.Snapshot() != nil {
		t.Fatal("something was installed from the earlier policy file")
	}
	eff := e.rec.Effective(context.Background())
	if eff.GetInbound().GetActivation() != innerwallv1.ActivationState_ACTIVATION_STATE_UNKNOWN || !strings.Contains(eff.GetInbound().GetReason(), "earlier") {
		t.Fatalf("effective state = %v", eff)
	}
	if st := e.presence.Check(context.Background()); st != innerwallv1.OwnedTableState_OWNED_TABLE_STATE_ABSENT {
		t.Fatalf("presence = %v, want absent", st)
	}
	if _, err := os.Stat(reconcile.EarlierPolicyPath(dir)); err != nil {
		t.Fatalf("the earlier policy file was removed before any desired state was installed: %v", err)
	}
}
