package reconcile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft/nfttest"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// The property test drives one reconciler with a simulated control plane
// and a sender as the contract describes it: per live stream it remembers
// the last generation sent of each set and sends a change from there, or
// the set whole when it holds none or when the agent refused a change.
// The stream delivers in order, but may lag: what is sent waits in a queue
// until the sequence delivers it, and the sender may send a desired state
// before the sets it needs, which is how a revision comes to wait for its
// sets. Between them the sequence reconnects, changes
// membership, adds and removes rules, raises floors, changes mode, removes
// the table as the kill switch does, and injects transient kernel
// failures.
//
// Three properties are checked against the fake kernel, which models the
// table:
//
//	(a) after every committed transaction, no direction the kernel
//	    records as active references a set below the floor of the revision
//	    it records;
//	(b) once the sequence quiesces with no failure injected, effective
//	    state equals desired state: the revision and mode committed, and
//	    every referenced set installed at the control plane's generation
//	    with its members;
//	(c) every effective state matches the fake kernel's content at the
//	    moment it was returned.

const (
	propSeeds = 120
	propSteps = 60
	poolSets  = 6
)

type cpSet struct {
	gen     uint64
	members []string
}

type cpRule struct {
	id   string
	port uint32
	sets []string // names
}

type sim struct {
	t   *testing.T
	rng *rand.Rand
	g   *rig
	ctx context.Context

	gen     uint64 // the estate-wide generation counter
	sets    map[string]*cpSet
	rules   []cpRule
	nextID  int
	mode    innerwallv1.EnforcementMode
	rev     uint64
	barrier map[uint64]map[string]uint64 // by revision, by set id

	sent    map[string]uint64 // this stream: last generation sent, by set name
	pending []*innerwallv1.DesiredUpdate
}

func setName(i int) string { return fmt.Sprintf("S%d", i) }

func keyName() map[string]string {
	out := map[string]string{}
	for i := range poolSets {
		out[KernelKey(sid(setName(i)))] = setName(i)
	}
	return out
}

func (s *sim) segmentWire() *innerwallv1.Segment {
	var rules []*innerwallv1.SegmentRule
	for _, r := range s.rules {
		rules = append(rules, tcpRule(r.id, r.port, r.sets...))
	}
	b, _ := json.Marshal(rules)
	sum := sha256.Sum256(b)
	return segment(hex.EncodeToString(sum[:8]), rules...)
}

func (s *sim) referenced() []string {
	var out []string
	for _, r := range s.rules {
		for _, n := range r.sets {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	slices.Sort(out)
	return out
}

// bump advances the desired revision, recording its barrier: each
// referenced set's generation now.
func (s *sim) bump() {
	s.rev++
	b := map[string]uint64{}
	for _, n := range s.referenced() {
		b[sid(n)] = s.sets[n].gen
	}
	s.barrier[s.rev] = b
}

func (s *sim) desiredWire() *innerwallv1.TargetDesiredState {
	b := map[string]uint64{}
	for _, n := range s.referenced() {
		b[n] = s.barrier[s.rev][sid(n)]
	}
	return desired(s.rev, s.mode, []string{s.segmentWire().GetId()}, b)
}

func (s *sim) setWire(n string) *innerwallv1.PeerSet {
	return addrSet(n, s.sets[n].gen, s.sets[n].members...)
}

func (s *sim) member() string { return fmt.Sprintf("10.0.%d.%d", s.rng.IntN(2), 1+s.rng.IntN(12)) }

// deliver hands one piece to the agent, converges, and checks (c); a
// refused set change is answered with the set whole, as the sender does.
func (s *sim) deliver(u *innerwallv1.DesiredUpdate) {
	if _, err := s.g.r.Accept(u); err != nil {
		s.t.Fatal(err)
	}
	s.check(s.g.r.Converge(s.ctx))
}

func (s *sim) check(eff *innerwallv1.EffectiveState) {
	s.t.Helper()
	tb := s.g.k.Snapshot()
	in := eff.GetInbound()
	var rec struct {
		rev  uint64
		mode innerwallv1.EnforcementMode
	}
	gens := map[string]uint64{}
	if tb != nil {
		if r, ok := tb.Dirs[uint32(inbound)]; ok {
			rec.rev, rec.mode = r.Revision, r.Mode
		}
		gens = tb.Gens
	}
	got := map[string]uint64{}
	for id, g := range installed(eff) {
		got[KernelKey(id)] = g
	}
	if in.GetRevision() != rec.rev || in.GetMode() != rec.mode || len(got) != len(gens) {
		s.t.Fatalf("(c) effective %v does not match the kernel: record %+v generations %v", eff, rec, gens)
	}
	for k, g := range gens {
		if got[k] != g {
			s.t.Fatalf("(c) effective reports set %s at %d, the kernel holds %d", k, got[k], g)
		}
	}
	for _, rc := range eff.GetRefusedSetChanges() {
		for n := range s.sets {
			if sid(n) == rc.GetSetId() && slices.Contains(s.referenced(), n) {
				s.sent[n] = s.sets[n].gen
				s.pending = append(s.pending, pieceSet(s.setWire(n)))
			}
		}
	}
}

// sendSet sends set n's current generation on the stream: a change from
// the last generation sent, or the set whole.
func (s *sim) sendSet(n string, from uint64, added, removed []string, later bool) {
	var u *innerwallv1.DesiredUpdate
	if last, ok := s.sent[n]; ok && last == from && s.rng.IntN(4) > 0 {
		u = pieceChange(n, from, s.sets[n].gen, added, removed)
	} else {
		u = pieceSet(s.setWire(n))
	}
	s.sent[n] = s.sets[n].gen
	s.emit(u, later)
}

// emit sends u: it is delivered now, unless later asks for the stream to
// lag or something sent earlier is still in flight, since a stream
// delivers in order.
func (s *sim) emit(u *innerwallv1.DesiredUpdate, later bool) {
	if later || len(s.pending) > 0 {
		s.pending = append(s.pending, u)
		return
	}
	s.deliver(u)
}

// flush delivers up to n pieces in flight, in order; every one when n < 0.
func (s *sim) flush(n int) {
	for len(s.pending) > 0 && n != 0 {
		u := s.pending[0]
		s.pending = s.pending[1:]
		s.deliver(u)
		n--
	}
}

func (s *sim) reconnect() {
	s.pending = nil
	s.sent = map[string]uint64{}
	s.g.r.BeginStream()
	var sets []*innerwallv1.PeerSet
	var withheld []string
	for _, n := range s.referenced() {
		if s.rng.IntN(5) == 0 {
			withheld = append(withheld, n)
			continue
		}
		sets = append(sets, s.setWire(n))
		s.sent[n] = s.sets[n].gen
	}
	s.emit(snap(s.desiredWire(), []*innerwallv1.Segment{s.segmentWire()}, sets...), false)
	for _, n := range withheld {
		s.sent[n] = s.sets[n].gen
		s.emit(pieceSet(s.setWire(n)), true)
	}
}

func (s *sim) changeMembers(n string, later bool) {
	set := s.sets[n]
	from := set.gen
	var added, removed []string
	members := slices.Clone(set.members)
	if len(members) > 0 && s.rng.IntN(2) == 0 {
		m := members[s.rng.IntN(len(members))]
		removed = []string{m}
		members = slices.DeleteFunc(members, func(x string) bool { return x == m })
	}
	if m := s.member(); !slices.Contains(members, m) {
		added = []string{m}
		members = append(members, m)
	}
	slices.Sort(members)
	s.gen++
	set.gen, set.members = s.gen, members
	if slices.Contains(s.referenced(), n) {
		s.sendSet(n, from, added, removed, later)
	}
}

// changeStructure applies edit to the rules or mode, advances the
// revision, and sends what the agent needs: the segment, every referenced
// set whose current generation was not sent on this stream, and the
// desired state, before the sets or after them.
func (s *sim) changeStructure(edit func()) {
	edit()
	s.bump()
	desiredFirst := s.rng.IntN(2) == 0
	s.emit(pieceSegment(s.segmentWire()), false)
	if desiredFirst {
		s.emit(pieceDesired(s.desiredWire()), false)
	}
	for _, n := range s.referenced() {
		// A set referenced again after a time unreferenced may have moved
		// meanwhile without being sent: what was sent last decides.
		if last, ok := s.sent[n]; !ok || last != s.sets[n].gen {
			s.sent[n] = s.sets[n].gen
			s.emit(pieceSet(s.setWire(n)), desiredFirst)
		}
	}
	if !desiredFirst {
		s.emit(pieceDesired(s.desiredWire()), false)
	}
}

func (s *sim) step() {
	switch op := s.rng.IntN(20); {
	case op < 2:
		s.reconnect()
	case op < 7:
		s.changeMembers(setName(s.rng.IntN(poolSets)), s.rng.IntN(3) == 0)
	case op < 9:
		s.changeStructure(func() {
			s.nextID++
			r := cpRule{id: fmt.Sprintf("r%d/tcp", s.nextID), port: uint32(1000 + s.nextID)} //nolint:gosec // small
			for range 1 + s.rng.IntN(2) {
				if n := setName(s.rng.IntN(poolSets)); !slices.Contains(r.sets, n) {
					r.sets = append(r.sets, n)
				}
			}
			s.rules = append(s.rules, r)
		})
	case op < 10:
		if len(s.rules) > 0 {
			s.changeStructure(func() { s.rules = slices.Delete(s.rules, 0, 1) })
		}
	case op < 11:
		modes := []innerwallv1.EnforcementMode{enforced, simulation, visibility}
		s.changeStructure(func() { s.mode = modes[s.rng.IntN(3)] })
	case op < 13:
		// Raise a floor: a referenced set moves, the revision that requires
		// the new generation goes first, and the set change is held back.
		if refs := s.referenced(); len(refs) > 0 {
			n := refs[s.rng.IntN(len(refs))]
			set := s.sets[n]
			from := set.gen
			s.gen++
			set.gen = s.gen
			m := s.member()
			added := []string{}
			if !slices.Contains(set.members, m) {
				set.members = append(slices.Clone(set.members), m)
				slices.Sort(set.members)
				added = append(added, m)
			}
			s.bump()
			s.emit(pieceDesired(s.desiredWire()), false)
			s.sendSet(n, from, added, nil, true)
		}
	case op < 15:
		s.flush(s.rng.IntN(4) - 1)
	case op < 16:
		s.g.k.Fail(1 + s.rng.IntN(5))
	case op < 17:
		s.g.k.Drop()
	case op < 18:
		// A change on a base the agent does not hold.
		if refs := s.referenced(); len(refs) > 0 {
			n := refs[s.rng.IntN(len(refs))]
			s.emit(pieceChange(n, s.sets[n].gen+7, s.sets[n].gen+8, []string{"10.9.9.9"}, nil), false)
		}
	default:
		if eff, ok := s.g.r.Observe(s.ctx); ok {
			s.check(eff)
		}
	}
}

// quiesce delivers everything held back, with no failure injected, until
// the agent has nothing more to say.
func (s *sim) quiesce() *innerwallv1.EffectiveState {
	s.g.k.Fail(0)
	var eff *innerwallv1.EffectiveState
	for range 10 {
		s.flush(-1)
		eff = s.g.r.Converge(s.ctx)
		s.check(eff)
		if len(s.pending) == 0 {
			return eff
		}
	}
	s.t.Fatal("the sequence did not quiesce")
	return nil
}

func TestReconcilerConvergesProperty(t *testing.T) {
	names := keyName()
	for seed := range uint64(propSeeds) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			s := &sim{t: t, rng: rand.New(rand.NewPCG(seed, 0x1e1e)), g: newRig(t), ctx: context.Background(), //nolint:gosec // test sequence
				sets: map[string]*cpSet{}, mode: enforced, barrier: map[uint64]map[string]uint64{}}
			for i := range poolSets {
				s.gen++
				s.sets[setName(i)] = &cpSet{gen: s.gen, members: []string{s.member()}}
			}
			s.rules = []cpRule{{id: "r0/tcp", port: 1000, sets: []string{setName(0)}}}
			s.bump()
			// (a), after every committed transaction.
			s.g.k.OnCommit = func(tb *nfttest.Table) {
				rec, ok := tb.Dirs[uint32(inbound)]
				if !ok {
					return
				}
				floors := s.barrier[rec.Revision]
				for _, key := range tb.ReferencedKeys() {
					id := sid(names[key])
					if gen := tb.Gens[key]; gen < max(floors[id], 1) {
						t.Fatalf("(a) revision %d active with set %s at %d, below its floor %d", rec.Revision, names[key], gen, floors[id])
					}
				}
			}
			s.reconnect()
			for range propSteps {
				s.step()
			}
			eff := s.quiesce()

			// (b)
			in := eff.GetInbound()
			if in.GetActivation() != committed || in.GetRevision() != s.rev || in.GetMode() != s.mode || in.GetDesiredRevision() != s.rev {
				t.Fatalf("(b) after quiescing: %v; desired revision %d mode %v", eff, s.rev, s.mode)
			}
			tb := s.g.k.Snapshot()
			want := map[string]uint64{}
			if s.mode != visibility {
				for _, n := range s.referenced() {
					want[sid(n)] = s.sets[n].gen
					if got := tb.Members(KernelKey(sid(n))); !slices.Equal(got, s.sets[n].members) {
						t.Fatalf("(b) set %s holds %v in the kernel, desired %v", n, got, s.sets[n].members)
					}
				}
			}
			got := installed(eff)
			if len(got) != len(want) {
				t.Fatalf("(b) installed sets %v, desired %v", got, want)
			}
			for id, g := range want {
				if got[id] != g {
					t.Fatalf("(b) set %s installed at %d, desired %d", id, got[id], g)
				}
			}
		})
	}
}
