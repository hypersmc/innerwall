package gateway

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/innerwall-dev/innerwall/internal/compiler"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// The sender (ADR-0024 decision 7). Every stream starts from a full
// snapshot of its target: the desired state, every segment it names and
// every set those segments reference. Afterwards the session remembers
// what it has sent on this stream, and nothing else: the desired revision,
// the segments, and the generation of each set it references. On a change
// it sends the smallest correct thing, always read from Postgres: a set's
// change from the generation last sent when that generation's members
// are known here and the change is smaller than the set, else the set
// whole; a new segment and every set the barrier needs before the desired
// state that names them. All of it lives only as long as the stream does
// (ADR-0017).

// hostTarget is the one target an agent programs in this release: the
// host's own network namespace (ADR-0024 decision 1).
const hostTarget = "host"

// sentState is what one stream has been sent. The session's lock guards
// it.
type sentState struct {
	// revision is the inbound desired revision last sent, zero before the
	// snapshot.
	revision uint64
	// segments are the segment ids sent.
	segments map[string]struct{}
	// sets is, for each set the target references, the generation last
	// sent. A set no longer referenced is forgotten.
	sets map[string]uint64
	// answered is, for each set sent whole in answer to a refused change,
	// the generation sent, so a refusal is answered once.
	answered map[string]uint64
}

func newSentState() sentState {
	return sentState{segments: map[string]struct{}{}, sets: map[string]uint64{}, answered: map[string]uint64{}}
}

// setIndex is the replica's index of its live streams by the sets they
// reference, so an announced set reaches exactly the streams that need
// it, and the members of each generation some live stream was last sent,
// so a change can be computed from it. Entries exist only while a live
// stream holds them.
type setIndex struct {
	mu sync.Mutex
	// subscribers is, per set, the streams that reference it.
	subscribers map[string]map[*session]struct{}
	// members is, per set and generation, the members sent and how many
	// streams were last sent that generation.
	members map[string]map[uint64]*sentMembers
}

type sentMembers struct {
	members []string
	refs    int
}

func newSetIndex() *setIndex {
	return &setIndex{subscribers: map[string]map[*session]struct{}{}, members: map[string]map[uint64]*sentMembers{}}
}

// sent records that sess was sent set at its generation, having last been
// sent prev (zero when it held none).
func (x *setIndex) sent(sess *session, set *compiler.PeerSet, prev uint64) {
	x.mu.Lock()
	defer x.mu.Unlock()
	subs := x.subscribers[set.ID]
	if subs == nil {
		subs = map[*session]struct{}{}
		x.subscribers[set.ID] = subs
	}
	subs[sess] = struct{}{}
	x.release(set.ID, prev)
	gens := x.members[set.ID]
	if gens == nil {
		gens = map[uint64]*sentMembers{}
		x.members[set.ID] = gens
	}
	m := gens[set.Generation]
	if m == nil {
		m = &sentMembers{members: set.Members}
		gens[set.Generation] = m
	}
	m.refs++
}

// forget records that sess no longer references set, last sent at gen.
func (x *setIndex) forget(sess *session, set string, gen uint64) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if subs := x.subscribers[set]; subs != nil {
		delete(subs, sess)
		if len(subs) == 0 {
			delete(x.subscribers, set)
		}
	}
	x.release(set, gen)
}

// release drops one stream's hold on a generation's members. The caller
// holds x.mu.
func (x *setIndex) release(set string, gen uint64) {
	if gen == 0 {
		return
	}
	gens := x.members[set]
	if m := gens[gen]; m != nil {
		if m.refs--; m.refs <= 0 {
			delete(gens, gen)
		}
	}
	if len(gens) == 0 {
		delete(x.members, set)
	}
}

// membersOf returns the members of set at gen, if a live stream holds
// them.
func (x *setIndex) membersOf(set string, gen uint64) ([]string, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	m := x.members[set][gen]
	if m == nil {
		return nil, false
	}
	return m.members, true
}

// streamsOf returns the streams that reference set.
func (x *setIndex) streamsOf(set string) []*session {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := make([]*session, 0, len(x.subscribers[set]))
	for sess := range x.subscribers[set] {
		out = append(out, sess)
	}
	return out
}

// counts returns how many sets the index holds subscribers for and how
// many generations' members it keeps.
func (x *setIndex) counts() (sets, generations int) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, gens := range x.members {
		generations += len(gens)
	}
	return len(x.subscribers), generations
}

// dropSession forgets everything sess was sent. The caller holds sess.mu.
func (x *setIndex) dropSession(sess *session) {
	for set, gen := range sess.sent.sets {
		x.forget(sess, set, gen)
	}
	sess.sent.sets = map[string]uint64{}
}

// --- wire forms ---------------------------------------------------------------

func desiredMsg(update *innerwallv1.DesiredUpdate) *innerwallv1.SyncResponse {
	update.Target = hostTarget
	return &innerwallv1.SyncResponse{Msg: &innerwallv1.SyncResponse_DesiredUpdate{DesiredUpdate: update}}
}

func targetDesiredWire(d *compiler.Desired) *innerwallv1.TargetDesiredState {
	barrier := make(map[string]uint64, len(d.Barrier))
	for k, v := range d.Barrier {
		barrier[k] = v
	}
	return &innerwallv1.TargetDesiredState{
		Target: hostTarget,
		Inbound: &innerwallv1.DirectionDesired{
			Direction: innerwallv1.Direction_DIRECTION_INBOUND, Revision: d.Revision,
			SegmentIds: slices.Clone(d.Segments), Mode: d.Mode, Barrier: barrier,
		},
	}
}

func segmentWire(seg *compiler.Segment) *innerwallv1.Segment {
	out := &innerwallv1.Segment{Id: seg.ID}
	for _, r := range seg.Rules {
		rule := &innerwallv1.SegmentRule{RuleId: r.ID, Protocol: r.Protocol, SetIds: slices.Clone(r.Sets)}
		for _, p := range r.Ports {
			rule.Ports = append(rule.Ports, &innerwallv1.PortRange{Start: p.Start, End: p.End})
		}
		out.Rules = append(out.Rules, rule)
	}
	return out
}

func setWire(set *compiler.PeerSet) *innerwallv1.PeerSet {
	el := innerwallv1.SetElementType_SET_ELEMENT_TYPE_ADDRESS
	if set.Identity.Element == compiler.ElementPrefix {
		el = innerwallv1.SetElementType_SET_ELEMENT_TYPE_PREFIX
	}
	return &innerwallv1.PeerSet{
		SetId: set.ID, ElementType: el, Reach: innerwallv1.Reach(set.Identity.Reach),
		Generation: set.Generation, Members: slices.Clone(set.Members),
	}
}

// changeBetween is the members to add and remove to go from old to cur,
// both sorted.
func changeBetween(old, cur []string) (added, removed []string) {
	i, j := 0, 0
	for i < len(old) || j < len(cur) {
		switch {
		case j == len(cur) || (i < len(old) && old[i] < cur[j]):
			removed = append(removed, old[i])
			i++
		case i == len(old) || cur[j] < old[i]:
			added = append(added, cur[j])
			j++
		default:
			i++
			j++
		}
	}
	return added, removed
}

// --- sending ------------------------------------------------------------------

// snapshot builds the stream's opening snapshot of t and records it as
// sent. Nothing sent on an earlier stream counts as held. The caller
// holds sess.mu.
func (s *Server) snapshot(sess *session, t *compiler.Target) *innerwallv1.SyncResponse {
	snap := &innerwallv1.DesiredSnapshot{Desired: targetDesiredWire(t.Desired)}
	sess.sent.revision = t.Desired.Revision
	for _, sid := range t.Desired.Segments {
		seg := t.Segments[sid]
		if seg == nil {
			continue
		}
		snap.Segments = append(snap.Segments, segmentWire(seg))
		sess.sent.segments[sid] = struct{}{}
	}
	for _, id := range compiler.SetsOf(t.Segments) {
		set := t.Sets[id]
		if set == nil {
			continue
		}
		snap.Sets = append(snap.Sets, setWire(set))
		s.sets.sent(sess, set, sess.sent.sets[id])
		sess.sent.sets[id] = set.Generation
	}
	return desiredMsg(&innerwallv1.DesiredUpdate{Piece: &innerwallv1.DesiredUpdate_Snapshot{Snapshot: snap}})
}

// setPiece is what brings sess from the generation of set it was last
// sent to set's: nil when it holds that generation or a newer one; the
// change from the generation last sent when those members are known here
// and the change is smaller than the set; otherwise the set whole. It
// records the piece as sent. The caller holds sess.mu.
func (s *Server) setPiece(sess *session, set *compiler.PeerSet) *innerwallv1.SyncResponse {
	prev, held := sess.sent.sets[set.ID]
	if held && prev >= set.Generation {
		return nil
	}
	var msg *innerwallv1.SyncResponse
	if held {
		if old, ok := s.sets.membersOf(set.ID, prev); ok {
			added, removed := changeBetween(old, set.Members)
			if len(added)+len(removed) < len(set.Members) {
				msg = desiredMsg(&innerwallv1.DesiredUpdate{Piece: &innerwallv1.DesiredUpdate_SetChange{SetChange: &innerwallv1.PeerSetChange{
					SetId: set.ID, FromGeneration: prev, ToGeneration: set.Generation, Added: added, Removed: removed,
				}}})
			}
		}
	}
	if msg == nil {
		msg = desiredMsg(&innerwallv1.DesiredUpdate{Piece: &innerwallv1.DesiredUpdate_Set{Set: setWire(set)}})
	}
	s.sets.sent(sess, set, prev)
	sess.sent.sets[set.ID] = set.Generation
	return msg
}

// sendTarget brings sess to t, the target's persisted state: every
// segment it has not been sent, every referenced set it holds at an older
// generation or not at all, and then the desired state when its revision
// is newer, so a segment and the sets a barrier requires always precede
// the desired state that names them. Sets the target no longer references
// are forgotten for this stream. It reports how many pieces were queued.
// The caller holds sess.mu.
func (s *Server) sendTarget(sess *session, t *compiler.Target) int {
	queued := 0
	for _, sid := range t.Desired.Segments {
		if _, ok := sess.sent.segments[sid]; ok {
			continue
		}
		seg := t.Segments[sid]
		if seg == nil {
			continue
		}
		if !sess.enqueue(desiredMsg(&innerwallv1.DesiredUpdate{Piece: &innerwallv1.DesiredUpdate_Segment{Segment: segmentWire(seg)}})) {
			return queued
		}
		sess.sent.segments[sid] = struct{}{}
		queued++
	}
	referenced := compiler.SetsOf(t.Segments)
	for _, id := range referenced {
		set := t.Sets[id]
		if set == nil {
			continue
		}
		if msg := s.setPiece(sess, set); msg != nil {
			if !sess.enqueue(msg) {
				return queued
			}
			queued++
		}
	}
	for id, gen := range sess.sent.sets {
		if !slices.Contains(referenced, id) {
			s.sets.forget(sess, id, gen)
			delete(sess.sent.sets, id)
			delete(sess.sent.answered, id)
		}
	}
	if t.Desired.Revision > sess.sent.revision {
		if !sess.enqueue(desiredMsg(&innerwallv1.DesiredUpdate{Piece: &innerwallv1.DesiredUpdate_Desired{Desired: targetDesiredWire(t.Desired)}})) {
			return queued
		}
		sess.sent.revision = t.Desired.Revision
		queued++
	}
	return queued
}

// syncTarget brings sess to its target's persisted state. It runs when a
// render announces the target changed and whenever the announcement
// channel (re)connects, so a lost announcement costs at most one
// reconciliation against Postgres.
func (s *Server) syncTarget(sess *session) {
	log := s.log.With("workload_id", sess.id, "stream_id", sess.stream)
	t, err := s.policies.GetTarget(sess.ctx, sess.id)
	if err != nil {
		if sess.ctx.Err() == nil {
			log.Error("loading desired state for push", "error", err)
		}
		return
	}
	if t == nil {
		return
	}
	sess.mu.Lock()
	if !sess.opened || s.withheld(log, sess) {
		sess.mu.Unlock()
		return
	}
	queued := s.sendTarget(sess, t)
	sess.mu.Unlock()
	if queued > 0 {
		log.Info("desired state pushed", "revision", t.Desired.Revision, "pieces", queued)
		s.markPending(log, sess)
	}
}

// pushSet sends set's change to every live stream on this replica that
// references it and was sent an older generation. The set is read once,
// however many streams it reaches.
func (s *Server) pushSet(ctx context.Context, id string, generation uint64) {
	var behind []*session
	for _, sess := range s.sets.streamsOf(id) {
		sess.mu.Lock()
		if gen, ok := sess.sent.sets[id]; ok && gen < generation {
			behind = append(behind, sess)
		}
		sess.mu.Unlock()
	}
	if len(behind) == 0 {
		return
	}
	sets, err := s.policies.GetPeerSets(ctx, []string{id})
	if err != nil {
		if ctx.Err() == nil {
			s.log.Error("loading set for push", "set_id", id, "error", err)
		}
		return
	}
	set := sets[id]
	if set == nil {
		return
	}
	for _, sess := range behind {
		log := s.log.With("workload_id", sess.id, "stream_id", sess.stream)
		sess.mu.Lock()
		var msg *innerwallv1.SyncResponse
		if _, ok := sess.sent.sets[id]; ok && !s.withheld(log, sess) {
			msg = s.setPiece(sess, set)
		}
		queued := msg != nil && sess.enqueue(msg)
		sess.mu.Unlock()
		if queued {
			s.markPending(log, sess)
		}
	}
}

// answerRefusedChange answers a set change the agent refused, because it
// did not hold the change's base, with the set whole, once for each
// generation sent whole.
func (s *Server) answerRefusedChange(log *slog.Logger, sess *session, rc *innerwallv1.RefusedSetChange) {
	id := rc.GetSetId()
	sess.mu.Lock()
	_, referenced := sess.sent.sets[id]
	done := sess.sent.answered[id] >= rc.GetToGeneration()
	sess.mu.Unlock()
	if !referenced || done {
		return
	}
	sets, err := s.policies.GetPeerSets(sess.ctx, []string{id})
	if err != nil {
		if sess.ctx.Err() == nil {
			log.Error("loading set to answer a refused change", "set_id", id, "error", err)
		}
		return
	}
	set := sets[id]
	if set == nil {
		return
	}
	sess.mu.Lock()
	queued := false
	if prev, ok := sess.sent.sets[id]; ok && sess.sent.answered[id] < rc.GetToGeneration() && !s.withheld(log, sess) {
		s.sets.sent(sess, set, prev)
		sess.sent.sets[id] = set.Generation
		sess.sent.answered[id] = set.Generation
		queued = sess.enqueue(desiredMsg(&innerwallv1.DesiredUpdate{Piece: &innerwallv1.DesiredUpdate_Set{Set: setWire(set)}}))
	}
	sess.mu.Unlock()
	if queued {
		log.Info("refused set change answered with the set whole", "set_id", id, "refused_to_generation", rc.GetToGeneration(), "held_generation", rc.GetHeldGeneration(), "generation", set.Generation)
		s.markPending(log, sess)
	}
}

// withheld says nothing more is sent on sess: its agent refused desired
// state on it as incompatible, and sending again would be refused again
// (ADR-0024 decisions 8, 14). The caller holds sess.mu.
func (s *Server) withheld(log *slog.Logger, sess *session) bool {
	if sess.incompatible {
		log.Info("desired state push withheld: the agent refused desired state on this stream as incompatible", "refused_revision", sess.incompatibleRevision)
		return true
	}
	return false
}

// markPending records the workload PENDING after something was sent on
// sess, only while the record names sess's stream (issue #263). A record
// naming another stream means a newer stream of the workload has opened
// since, on this replica or another; sess is then ended as superseded, as
// a newer stream on this replica would end it. A retired workload's
// stream is ended with the refusal every door gives it (ADR-0023).
func (s *Server) markPending(log *slog.Logger, sess *session) {
	written, err := s.registry.MarkStreamPending(sess.ctx, sess.id, sess.stream, s.now())
	switch {
	case err != nil && isRetired(err):
		_ = refuseRetired(log, err, "sync push")
		sess.end(errRefused)
	case err != nil:
		if sess.ctx.Err() == nil {
			log.Error("recording sync state", "error", err)
		}
	case !written:
		// A stream that has ended released the record with its own
		// offline mark; only a live one was superseded.
		if sess.ctx.Err() == nil {
			log.Info("pending mark not written: a newer sync stream of the workload holds the record; ending this one")
		}
		sess.cancel(errSuperseded)
	}
}

// --- what the agent reports ------------------------------------------------

// deriveSync is the sync state an effective state stands for on sess
// (ADR-0024 decision 16): synced when the kernel enforces the desired
// revision last sent, committed, with no set behind its floor and every
// set at or past the generation last sent; pending while something sent
// is not yet reported effective or a set the barrier needs has not
// arrived; degraded for a refusal, an unknown state, or an activation
// that failed. The caller holds sess.mu.
func deriveSync(sess *session, es *innerwallv1.EffectiveState) (state innerwallv1.SyncState, detail string, applyFailed, committed bool) {
	in := es.GetInbound()
	if r := es.GetRefused(); r != nil {
		if len(r.GetUnknownFeatures()) > 0 {
			return innerwallv1.SyncState_SYNC_STATE_DEGRADED, incompatibleDetail(r.GetRevision(), r.GetUnknownFeatures()), false, in.GetActivation() == innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED
		}
		return innerwallv1.SyncState_SYNC_STATE_DEGRADED, "desired state refused by the agent: " + r.GetReason(), false, false
	}
	switch in.GetActivation() {
	case innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED:
		synced := in.GetRevision() == sess.sent.revision && in.GetDesiredRevision() == sess.sent.revision && len(in.GetSetsBehindFloor()) == 0
		if synced && in.GetMode() != innerwallv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY {
			synced = setsCaughtUp(sess.sent.sets, es.GetInstalledSets())
		}
		if synced {
			return innerwallv1.SyncState_SYNC_STATE_SYNCED, "", false, true
		}
		return innerwallv1.SyncState_SYNC_STATE_PENDING, "", false, true
	case innerwallv1.ActivationState_ACTIVATION_STATE_NOT_ACTIVATED:
		if len(in.GetSetsBehindFloor()) > 0 || len(in.GetMissingSegmentIds()) > 0 {
			return innerwallv1.SyncState_SYNC_STATE_PENDING, in.GetReason(), false, false
		}
		return innerwallv1.SyncState_SYNC_STATE_DEGRADED, in.GetReason(), true, false
	case innerwallv1.ActivationState_ACTIVATION_STATE_UNKNOWN, innerwallv1.ActivationState_ACTIVATION_STATE_VALIDATING, innerwallv1.ActivationState_ACTIVATION_STATE_UNSPECIFIED:
	}
	// Unknown, and anything this release never reports: the agent cannot
	// say what its kernel enforces.
	reason := in.GetReason()
	if reason == "" {
		reason = "the agent reports its effective state unknown"
	}
	return innerwallv1.SyncState_SYNC_STATE_DEGRADED, reason, false, false
}

// setsCaughtUp says every set sent is installed at or past the generation
// sent. An installed set is named by its full id when the agent holds it
// and by its kernel key, the first 32 hexadecimal characters, otherwise.
func setsCaughtUp(sent map[string]uint64, installed []*innerwallv1.InstalledSet) bool {
	have := make(map[string]uint64, len(installed))
	for _, s := range installed {
		have[s.GetSetId()] = s.GetGeneration()
	}
	for id, gen := range sent {
		got, ok := have[id]
		if !ok && len(id) >= 32 {
			got, ok = have[id[:32]]
		}
		if !ok || got < gen {
			return false
		}
	}
	return true
}

// incompatibleDetail is the sync detail recorded for desired state the
// agent refused as incompatible.
func incompatibleDetail(revision uint64, features []string) string {
	return fmt.Sprintf("desired revision %d refused by the agent as incompatible: it requires features the agent does not know (%s); "+
		"the agent keeps enforcing the state it holds, and nothing more is sent until its stream reopens", revision, strings.Join(features, ", "))
}
