//go:build netns

package nft_test

// The suite drives the agent's reconciler over real nftables as a control
// plane would drive it over the sync stream: each step states the rules
// wanted, and the driver sends the pieces of desired state that reach the
// agent, a set whole when only membership moved and otherwise a snapshot of
// a new revision, accepting and converging each one as the daemon does.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	"github.com/innerwall-dev/innerwall/internal/agent/reconcile"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// wantRule is one rule a step wants: its id, protocol and ports, and the
// peers it admits, host addresses bare and prefixes with their length.
type wantRule struct {
	id    string
	proto innerwallv1.Protocol
	ports []uint32
	peers []string
}

func tcpRule(id string, port uint32, peers ...string) wantRule {
	return wantRule{id: id, proto: innerwallv1.Protocol_PROTOCOL_TCP, ports: []uint32{port}, peers: peers}
}

// peerSetID is the id of the set holding one rule's host addresses.
func peerSetID(ruleID string) string {
	sum := sha256.Sum256([]byte("netns peers " + ruleID))
	return hex.EncodeToString(sum[:])
}

// prefixSetID is the id of the set holding one rule's prefixes.
func prefixSetID(ruleID string) string {
	sum := sha256.Sum256([]byte("netns prefixes " + ruleID))
	return hex.EncodeToString(sum[:])
}

// peerSetName is the kernel name of a rule's peer set, IPv4 family.
func peerSetName(ruleID string) string {
	return nft.SetName(reconcile.KernelKey(peerSetID(ruleID)), false)
}

type heldSet struct {
	gen     uint64
	element innerwallv1.SetElementType
	members []string
}

// agentDriver is a target's reconciler and what the control plane has
// sent it.
type agentDriver struct {
	rec  *reconcile.Reconciler
	rev  uint64
	mode innerwallv1.EnforcementMode
	seg  string
	sets map[string]heldSet
}

// newAgentDriver builds the host target's reconciler over runner (real
// nft when nil), persisting to the state directory, as the agent does.
func newAgentDriver(runner nft.Runner) *agentDriver {
	if runner == nil {
		runner = nft.ExecRunner{}
	}
	dir := os.Getenv(envStateDir)
	return &agentDriver{
		rec: reconcile.New(reconcile.Config{
			Target: reconcile.HostTarget, Runner: runner,
			File:    reconcile.File{Path: reconcile.FilePath(dir, reconcile.HostTarget)},
			Earlier: reconcile.EarlierPolicyPath(dir), MarksPath: nft.MarksPath(dir),
			Table: tableName, NflogGroup: nflogGroup,
		}),
		sets: map[string]heldSet{},
	}
}

// apply sends what moves the target to rules in mode and converges after
// each piece. It fails unless the target ends with the revision committed.
func (d *agentDriver) apply(ctx context.Context, mode innerwallv1.EnforcementMode, rules ...wantRule) error {
	seg := &innerwallv1.Segment{}
	var changed []*innerwallv1.PeerSet
	all := map[string]*innerwallv1.PeerSet{}
	for _, r := range rules {
		var hosts, prefixes []string
		for _, p := range r.peers {
			if strings.Contains(p, "/") {
				prefixes = append(prefixes, p)
			} else {
				hosts = append(hosts, p)
			}
		}
		sr := &innerwallv1.SegmentRule{RuleId: r.id, Protocol: r.proto}
		for _, p := range r.ports {
			sr.Ports = append(sr.Ports, &innerwallv1.PortRange{Start: p, End: p})
		}
		for _, g := range []struct {
			id      string
			element innerwallv1.SetElementType
			members []string
		}{
			{peerSetID(r.id), innerwallv1.SetElementType_SET_ELEMENT_TYPE_ADDRESS, hosts},
			{prefixSetID(r.id), innerwallv1.SetElementType_SET_ELEMENT_TYPE_PREFIX, prefixes},
		} {
			if len(g.members) == 0 && (g.element == innerwallv1.SetElementType_SET_ELEMENT_TYPE_PREFIX || len(prefixes) > 0) {
				continue
			}
			sr.SetIds = append(sr.SetIds, g.id)
			members := slices.Sorted(slices.Values(g.members))
			held := d.sets[g.id]
			if held.gen == 0 || !slices.Equal(held.members, members) {
				held = heldSet{gen: held.gen + 1, element: g.element, members: members}
				d.sets[g.id] = held
				changed = append(changed, peerSet(g.id, held))
			}
			all[g.id] = peerSet(g.id, held)
		}
		seg.Rules = append(seg.Rules, sr)
	}
	var key strings.Builder
	for _, r := range seg.GetRules() {
		fmt.Fprintf(&key, "%s|%v|%v|%v\n", r.GetRuleId(), r.GetProtocol(), r.GetPorts(), r.GetSetIds())
	}
	sum := sha256.Sum256([]byte(key.String()))
	seg.Id = hex.EncodeToString(sum[:])

	var eff *innerwallv1.EffectiveState
	if d.rev == 0 || seg.GetId() != d.seg || mode != d.mode {
		d.rev++
		d.seg, d.mode = seg.GetId(), mode
		barrier := map[string]uint64{}
		snap := &innerwallv1.DesiredSnapshot{Segments: []*innerwallv1.Segment{seg}}
		for id, s := range all {
			barrier[id] = s.GetGeneration()
			snap.Sets = append(snap.Sets, s)
		}
		snap.Desired = &innerwallv1.TargetDesiredState{Target: reconcile.HostTarget, Inbound: &innerwallv1.DirectionDesired{
			Direction: innerwallv1.Direction_DIRECTION_INBOUND, Revision: d.rev, SegmentIds: []string{seg.GetId()}, Mode: mode, Barrier: barrier,
		}}
		var err error
		if eff, err = d.send(ctx, &innerwallv1.DesiredUpdate{Target: reconcile.HostTarget, Piece: &innerwallv1.DesiredUpdate_Snapshot{Snapshot: snap}}); err != nil {
			return err
		}
	} else {
		for _, s := range changed {
			var err error
			if eff, err = d.send(ctx, &innerwallv1.DesiredUpdate{Target: reconcile.HostTarget, Piece: &innerwallv1.DesiredUpdate_Set{Set: s}}); err != nil {
				return err
			}
		}
		if eff == nil {
			eff = d.rec.Converge(ctx)
		}
	}
	if in := eff.GetInbound(); in.GetActivation() != innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED || in.GetRevision() != d.rev {
		return fmt.Errorf("revision %d not committed: %v", d.rev, eff)
	}
	return nil
}

func (d *agentDriver) send(ctx context.Context, u *innerwallv1.DesiredUpdate) (*innerwallv1.EffectiveState, error) {
	if _, err := d.rec.Accept(u); err != nil {
		return nil, err
	}
	return d.rec.Converge(ctx), nil
}

func peerSet(id string, s heldSet) *innerwallv1.PeerSet {
	return &innerwallv1.PeerSet{SetId: id, ElementType: s.element, Reach: innerwallv1.Reach_REACH_EXACT,
		Generation: s.gen, Members: slices.Clone(s.members)}
}

// writeEarlierPolicyFile writes a policy file as the earlier release wrote
// it: its magic line, a serialized policy, and a SHA-256 of the
// serialization.
func writeEarlierPolicyFile(dir string) error {
	body := []byte("\x08\x01\x10\x03")
	sum := sha256.Sum256(body)
	return os.WriteFile(reconcile.EarlierPolicyPath(dir), append(append([]byte("innerwall-policy-v1\n"), body...), sum[:]...), 0o600)
}
