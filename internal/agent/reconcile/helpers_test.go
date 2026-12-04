package reconcile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft/nfttest"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

const (
	enforced   = innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED
	simulation = innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION
	visibility = innerwallv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY
	inbound    = innerwallv1.Direction_DIRECTION_INBOUND
	committed  = innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED
	notActive  = innerwallv1.ActivationState_ACTIVATION_STATE_NOT_ACTIVATED
	unknown    = innerwallv1.ActivationState_ACTIVATION_STATE_UNKNOWN
)

// sid is the set id of name: 64 hexadecimal characters, as the control
// plane's ids are.
func sid(name string) string {
	sum := sha256.Sum256([]byte("set " + name))
	return hex.EncodeToString(sum[:])
}

func addrSet(name string, gen uint64, members ...string) *innerwallv1.PeerSet {
	return &innerwallv1.PeerSet{SetId: sid(name), ElementType: innerwallv1.SetElementType_SET_ELEMENT_TYPE_ADDRESS, Reach: innerwallv1.Reach_REACH_EXACT, Generation: gen, Members: members}
}

func tcpRule(id string, port uint32, sets ...string) *innerwallv1.SegmentRule {
	r := &innerwallv1.SegmentRule{RuleId: id, Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []*innerwallv1.PortRange{{Start: port, End: port}}}
	for _, s := range sets {
		r.SetIds = append(r.SetIds, sid(s))
	}
	return r
}

func segment(id string, rules ...*innerwallv1.SegmentRule) *innerwallv1.Segment {
	return &innerwallv1.Segment{Id: id, Rules: rules}
}

func desired(rev uint64, mode innerwallv1.EnforcementMode, segs []string, barrier map[string]uint64, features ...string) *innerwallv1.TargetDesiredState {
	b := map[string]uint64{}
	for name, floor := range barrier {
		b[sid(name)] = floor
	}
	return &innerwallv1.TargetDesiredState{Target: HostTarget, RequiredFeatures: features, Inbound: &innerwallv1.DirectionDesired{
		Direction: inbound, Revision: rev, SegmentIds: segs, Mode: mode, Barrier: b,
	}}
}

func snap(d *innerwallv1.TargetDesiredState, segs []*innerwallv1.Segment, sets ...*innerwallv1.PeerSet) *innerwallv1.DesiredUpdate {
	return &innerwallv1.DesiredUpdate{Target: HostTarget, Piece: &innerwallv1.DesiredUpdate_Snapshot{Snapshot: &innerwallv1.DesiredSnapshot{Desired: d, Segments: segs, Sets: sets}}}
}

func pieceDesired(d *innerwallv1.TargetDesiredState) *innerwallv1.DesiredUpdate {
	return &innerwallv1.DesiredUpdate{Target: HostTarget, Piece: &innerwallv1.DesiredUpdate_Desired{Desired: d}}
}

func pieceSegment(s *innerwallv1.Segment) *innerwallv1.DesiredUpdate {
	return &innerwallv1.DesiredUpdate{Target: HostTarget, Piece: &innerwallv1.DesiredUpdate_Segment{Segment: s}}
}

func pieceSet(s *innerwallv1.PeerSet) *innerwallv1.DesiredUpdate {
	return &innerwallv1.DesiredUpdate{Target: HostTarget, Piece: &innerwallv1.DesiredUpdate_Set{Set: s}}
}

func pieceChange(name string, from, to uint64, added, removed []string) *innerwallv1.DesiredUpdate {
	return &innerwallv1.DesiredUpdate{Target: HostTarget, Piece: &innerwallv1.DesiredUpdate_SetChange{SetChange: &innerwallv1.PeerSetChange{
		SetId: sid(name), FromGeneration: from, ToGeneration: to, Added: added, Removed: removed,
	}}}
}

// rig is one reconciler over a fake kernel and a state directory.
type rig struct {
	t   *testing.T
	dir string
	k   *nfttest.Kernel
	r   *Reconciler
}

func newRig(t *testing.T) *rig {
	t.Helper()
	g := &rig{t: t, dir: t.TempDir(), k: &nfttest.Kernel{}}
	g.r = g.reconciler()
	return g
}

// reconciler returns a new reconciler over the rig's kernel and
// directory: the same agent after a restart.
func (g *rig) reconciler() *Reconciler {
	return New(Config{
		Target: HostTarget, Runner: g.k, File: File{Path: FilePath(g.dir, HostTarget)}, MarksPath: nft.MarksPath(g.dir),
		Features: []string{"known-feature"}, Sleep: func(context.Context, time.Duration) {},
		Now: func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }, Log: quiet,
	})
}

func (g *rig) path() string { return filepath.Join(g.dir, "desired-host.bin") }

// send accepts u and converges, failing the test on a persistence error.
func (g *rig) send(u *innerwallv1.DesiredUpdate) *innerwallv1.EffectiveState {
	g.t.Helper()
	if _, err := g.r.Accept(u); err != nil {
		g.t.Fatal(err)
	}
	return g.r.Converge(context.Background())
}

// installed returns the effective state's installed sets by set id.
func installed(e *innerwallv1.EffectiveState) map[string]uint64 {
	out := map[string]uint64{}
	for _, s := range e.GetInstalledSets() {
		out[s.GetSetId()] = s.GetGeneration()
	}
	return out
}

func sortedCopy(s []string) []string {
	c := append([]string(nil), s...)
	sort.Strings(c)
	return c
}
