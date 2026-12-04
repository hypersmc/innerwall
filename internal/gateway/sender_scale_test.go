package gateway

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/innerwall-dev/innerwall/internal/compiler"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/registry"
)

// countingSets serves one set and counts how often it is read.
type countingSets struct {
	set   atomic.Pointer[compiler.PeerSet]
	reads atomic.Int32
}

func (c *countingSets) GetTarget(context.Context, identity.WorkloadID) (*compiler.Target, error) {
	return nil, nil
}

func (c *countingSets) GetPeerSets(context.Context, []string) (map[string]*compiler.PeerSet, error) {
	c.reads.Add(1)
	s := c.set.Load()
	return map[string]*compiler.PeerSet{s.ID: s}, nil
}

// pendingRegistry accepts every pending mark and counts them.
type pendingRegistry struct {
	registry.Store
	marks *atomic.Int32
}

func (r pendingRegistry) MarkStreamPending(context.Context, identity.WorkloadID, uuid.UUID, time.Time) (bool, error) {
	r.marks.Add(1)
	return true, nil
}

// TestSetChangeAtScale: on an estate of 5,000 workloads every one of which
// references the monitoring workloads' set (each admits monitoring), one
// monitoring workload changing its address is one announcement of that
// set. The replica reads the set once and sends each subscribed stream
// exactly one piece, a change from the generation it was last sent, and
// nothing else. The render side of the same change, no desired state and
// no segment written and exactly one set's generation advanced, is
// compiler.TestAddressChangeAtScale.
func TestSetChangeAtScale(t *testing.T) {
	const workloads, monitors = 5000, 8
	members := make([]string, monitors)
	for i := range members {
		members[i] = fmt.Sprintf("10.9.0.%d", i+1)
	}
	set := &compiler.PeerSet{ID: "6d6f6e69746f72696e67000000000000000000000000000000000000000000ff", Generation: 7, Members: members,
		Identity: compiler.SetIdentity{Kind: compiler.SetSelector, Element: compiler.ElementAddress, Reach: compiler.ReachExact, ObserverDomain: compiler.ObserverEstate}}
	sets := &countingSets{}
	sets.set.Store(set)
	var marks atomic.Int32
	s := New(Deps{Registry: pendingRegistry{marks: &marks}, Policies: sets, Engine: &compiler.Engine{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})

	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	streams := make([]*session, workloads)
	for i := range streams {
		id, err := identity.NewWorkloadID()
		if err != nil {
			t.Fatal(err)
		}
		sess := &session{id: id, stream: uuid.New(), ctx: ctx, cancel: cancel, send: make(chan *innerwallv1.SyncResponse, sendQueueDepth), sent: newSentState(), opened: true}
		sess.mu.Lock()
		s.sets.sent(sess, set, 0)
		sess.sent.sets[set.ID] = set.Generation
		sess.mu.Unlock()
		streams[i] = sess
	}
	// A stream that references another set hears nothing.
	bystander := &session{id: streams[0].id, stream: uuid.New(), ctx: ctx, cancel: cancel, send: make(chan *innerwallv1.SyncResponse, sendQueueDepth), sent: newSentState(), opened: true}

	moved := append(append([]string{}, members[1:]...), "10.9.1.1")
	next := *set
	next.Members, next.Generation = moved, 8
	sets.set.Store(&next)
	start := time.Now()
	s.pushSet(context.Background(), set.ID, next.Generation)
	elapsed := time.Since(start)

	if n := sets.reads.Load(); n != 1 {
		t.Fatalf("the set was read %d times, want once", n)
	}
	for i, sess := range streams {
		if len(sess.send) != 1 {
			t.Fatalf("stream %d was sent %d messages, want one", i, len(sess.send))
		}
		c := (<-sess.send).GetDesiredUpdate().GetSetChange()
		if c == nil || c.GetFromGeneration() != 7 || c.GetToGeneration() != 8 || len(c.GetAdded()) != 1 || len(c.GetRemoved()) != 1 {
			t.Fatalf("stream %d was sent %v, want one set change 7 to 8", i, c)
		}
	}
	if len(bystander.send) != 0 {
		t.Fatalf("a stream that does not reference the set was sent %d messages", len(bystander.send))
	}
	if n := marks.Load(); n != workloads {
		t.Fatalf("%d pending marks, want one per subscribed stream", n)
	}
	if sets, gens := s.sets.counts(); sets != 1 || gens != 1 {
		t.Fatalf("index holds %d sets and %d generations, want the one set at its one generation", sets, gens)
	}
	t.Logf("one set change sent to %d streams in %v", workloads, elapsed)
}
