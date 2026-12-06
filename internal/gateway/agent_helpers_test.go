package gateway_test

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/innerwall-dev/innerwall/internal/agent/credential"
	"github.com/innerwall-dev/innerwall/internal/agent/reconcile"
	"github.com/innerwall-dev/innerwall/internal/agent/reconcile/reconciletest"
	"github.com/innerwall-dev/innerwall/internal/contract"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/rendered"
)

// testAgent is a minimal sync client: it enrolls, opens the stream, sends
// Hello, and exposes typed receives with deadlines. It keeps a model of
// the desired state it has been sent on the current stream, as an agent
// holds it, and reports effective state from that model.
type testAgent struct {
	t      *testing.T
	id     identity.WorkloadID
	cred   *credential.Store
	stream innerwallv1.AgentService_SyncClient
	msgs   chan *innerwallv1.SyncResponse
	errs   chan error
	cancel context.CancelFunc
	h      *harness

	// held is the desired state sent on this stream.
	held heldState
	// active is the revision last reported committed.
	active uint64
}

// heldState is what one stream has sent of the target's desired state.
type heldState struct {
	desired  *innerwallv1.TargetDesiredState
	segments map[string]*innerwallv1.Segment
	sets     map[string]*innerwallv1.PeerSet
	pieces   []*innerwallv1.DesiredUpdate
}

func enrollAgent(t *testing.T, h *harness, token, hostname string, addrs ...string) *testAgent {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dir := t.TempDir()
	st := &credential.Store{Dir: dir}
	key, err := credential.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	res, err := credential.Enroll(ctx, key, credential.EnrollOptions{Server: h.addr, Token: token, BootstrapCA: h.bundle, Facts: facts(hostname, addrs...)})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save(key, res.CertificatePEM, res.BundlePEM); err != nil {
		t.Fatal(err)
	}
	return &testAgent{t: t, id: res.WorkloadID, cred: st, h: h}
}

func facts(hostname string, addrs ...string) *innerwallv1.HostFacts {
	return &innerwallv1.HostFacts{Hostname: hostname, Interfaces: []*innerwallv1.NetworkInterface{{Name: "eth0", Addresses: addrs}}}
}

// connect opens a stream and sends Hello announcing this release's
// contract version.
func (a *testAgent) connect(f *innerwallv1.HostFacts) {
	a.t.Helper()
	a.connectAt(contract.Version, f)
}

// connectAt opens a stream and sends Hello announcing contract version v;
// zero is the Hello of an agent that announces none. Nothing sent on an
// earlier stream counts as held.
func (a *testAgent) connectAt(v uint32, f *innerwallv1.HostFacts) {
	a.t.Helper()
	cred, _, err := a.cred.Load()
	if err != nil {
		a.t.Fatal(err)
	}
	conn := a.h.dial(a.t, &cred)
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	stream, err := innerwallv1.NewAgentServiceClient(conn).Sync(ctx)
	if err != nil {
		a.t.Fatal(err)
	}
	a.stream = stream
	a.held = heldState{}
	// One reader per stream; every expectation reads from its channel.
	a.msgs = make(chan *innerwallv1.SyncResponse, 256)
	a.errs = make(chan error, 1)
	go func(msgs chan<- *innerwallv1.SyncResponse, errs chan<- error) {
		for {
			m, err := stream.Recv()
			if err != nil {
				errs <- err
				return
			}
			msgs <- m
		}
	}(a.msgs, a.errs)
	if err := stream.Send(&innerwallv1.SyncRequest{Msg: &innerwallv1.SyncRequest_Hello{Hello: &innerwallv1.Hello{
		Agent: &innerwallv1.AgentInfo{Version: "test"}, Facts: f, ContractVersion: v,
	}}}); err != nil && !errors.Is(err, io.EOF) {
		// A stream the control plane refuses at its open (a retired
		// workload's) may have ended before the Hello is sent: the send
		// then reports io.EOF, and the refusal's status is what the
		// reader receives.
		a.t.Fatal(err)
	}
}

func (a *testAgent) disconnect() {
	a.cancel()
}

// recv returns the next message, applying any desired state it carries
// to the model.
func (a *testAgent) recv() *innerwallv1.SyncResponse {
	a.t.Helper()
	select {
	case m := <-a.msgs:
		a.apply(m.GetDesiredUpdate())
		return m
	case err := <-a.errs:
		a.t.Fatalf("recv: %v", err)
		return nil
	case <-time.After(15 * time.Second):
		a.t.Fatal("timed out waiting for a stream message")
		return nil
	}
}

func (a *testAgent) apply(u *innerwallv1.DesiredUpdate) {
	if u == nil {
		return
	}
	h := &a.held
	if snap := u.GetSnapshot(); snap != nil {
		*h = heldState{desired: snap.GetDesired(), segments: map[string]*innerwallv1.Segment{}, sets: map[string]*innerwallv1.PeerSet{}}
		for _, seg := range snap.GetSegments() {
			h.segments[seg.GetId()] = seg
		}
		for _, set := range snap.GetSets() {
			h.sets[set.GetSetId()] = set
		}
		return
	}
	h.pieces = append(h.pieces, u)
	switch p := u.GetPiece().(type) {
	case *innerwallv1.DesiredUpdate_Segment:
		h.segments[p.Segment.GetId()] = p.Segment
	case *innerwallv1.DesiredUpdate_Set:
		h.sets[p.Set.GetSetId()] = p.Set
	case *innerwallv1.DesiredUpdate_SetChange:
		c := p.SetChange
		old := h.sets[c.GetSetId()]
		if old == nil || old.GetGeneration() != c.GetFromGeneration() {
			a.t.Fatalf("set change %v without its base %v", c, old)
		}
		members := slices.DeleteFunc(slices.Clone(old.GetMembers()), func(m string) bool { return slices.Contains(c.GetRemoved(), m) })
		members = append(members, c.GetAdded()...)
		slices.Sort(members)
		h.sets[c.GetSetId()] = &innerwallv1.PeerSet{SetId: old.GetSetId(), ElementType: old.GetElementType(), Reach: old.GetReach(), Generation: c.GetToGeneration(), Members: members}
	case *innerwallv1.DesiredUpdate_Desired:
		h.desired = p.Desired
	}
}

// joined is the held desired state as a policy: every rule with its sets'
// members as prefixes, at a version equal to the desired revision.
func (a *testAgent) joined() *innerwallv1.WorkloadPolicy {
	d := a.held.desired.GetInbound()
	p := &innerwallv1.WorkloadPolicy{Version: d.GetRevision(), Mode: d.GetMode()}
	for _, sid := range d.GetSegmentIds() {
		for _, r := range a.held.segments[sid].GetRules() {
			rr := &innerwallv1.ResolvedRule{RuleId: r.GetRuleId(), Protocol: r.GetProtocol(), Ports: r.GetPorts()}
			for _, set := range r.GetSetIds() {
				s := a.held.sets[set]
				for _, m := range s.GetMembers() {
					if s.GetElementType() == innerwallv1.SetElementType_SET_ELEMENT_TYPE_ADDRESS {
						if addr, err := netip.ParseAddr(m); err == nil {
							m = rendered.HostRoute(addr)
						}
					}
					rr.PeerCidrs = append(rr.PeerCidrs, m)
				}
			}
			p.InboundRules = append(p.InboundRules, rr)
		}
	}
	return rendered.Canonical(p)
}

func (a *testAgent) expectHelloAck() *innerwallv1.SyncConfig {
	a.t.Helper()
	m := a.recv()
	if m.GetHelloAck() == nil {
		a.t.Fatalf("expected HelloAck, got %v", m)
	}
	return m.GetHelloAck().GetConfig()
}

// expectSnapshot reads the stream's snapshot and returns the desired state
// it carries as a policy.
func (a *testAgent) expectSnapshot() *innerwallv1.WorkloadPolicy {
	a.t.Helper()
	m := a.recv()
	if m.GetDesiredUpdate().GetSnapshot() == nil {
		a.t.Fatalf("expected snapshot, got %v", m)
	}
	return a.joined()
}

// expectUpdate reads the pieces of desired state that arrive until the
// stream is quiet, at least one, and returns the held desired state as a
// policy.
func (a *testAgent) expectUpdate() *innerwallv1.WorkloadPolicy {
	a.t.Helper()
	a.held.pieces = nil
	m := a.recv()
	if u := m.GetDesiredUpdate(); u == nil || u.GetSnapshot() != nil {
		a.t.Fatalf("expected a piece of desired state, got %v", m)
	}
	for {
		select {
		case m := <-a.msgs:
			if u := m.GetDesiredUpdate(); u == nil || u.GetSnapshot() != nil {
				a.t.Fatalf("expected a piece of desired state, got %v", m)
			}
			a.apply(m.GetDesiredUpdate())
		case <-time.After(300 * time.Millisecond):
			return a.joined()
		}
	}
}

func (a *testAgent) expectNothing(d time.Duration) {
	a.t.Helper()
	select {
	case m := <-a.msgs:
		a.t.Fatalf("unexpected message %v", m)
	case <-time.After(d):
	}
}

// effective is the effective state of an agent whose kernel enforces
// revision with activation, holding the desired state it was sent.
func (a *testAgent) effective(revision uint64, activation innerwallv1.ActivationState, reason string) *innerwallv1.EffectiveState {
	d := a.held.desired.GetInbound()
	es := &innerwallv1.EffectiveState{Target: "host", Inbound: &innerwallv1.DirectionEffective{
		Direction: innerwallv1.Direction_DIRECTION_INBOUND, Revision: revision, Mode: d.GetMode(),
		Activation: activation, Reason: reason, DesiredRevision: d.GetRevision(),
	}}
	for id, set := range a.held.sets {
		es.InstalledSets = append(es.InstalledSets, &innerwallv1.InstalledSet{SetId: id, Generation: set.GetGeneration()})
	}
	return es
}

func (a *testAgent) report(es *innerwallv1.EffectiveState) {
	a.t.Helper()
	a.send(&innerwallv1.SyncRequest{Msg: &innerwallv1.SyncRequest_EffectiveState{EffectiveState: es}})
}

// applied reports the held desired state committed, every held set
// installed.
func (a *testAgent) applied() {
	a.t.Helper()
	a.active = a.held.desired.GetInbound().GetRevision()
	a.report(a.effective(a.active, innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED, ""))
}

// failed reports that activating the held desired state failed on the
// kernel with reason: the revision last committed keeps enforcing.
func (a *testAgent) failed(reason string) {
	a.t.Helper()
	a.report(a.effective(a.active, innerwallv1.ActivationState_ACTIVATION_STATE_NOT_ACTIVATED, reason))
}

// refuse reports the held desired state refused for the named required
// features, which the agent does not know: nothing changed.
func (a *testAgent) refuse(features string) {
	a.t.Helper()
	es := a.effective(a.active, innerwallv1.ActivationState_ACTIVATION_STATE_COMMITTED, "")
	if a.active == 0 {
		es.Inbound.Activation, es.Inbound.Reason = innerwallv1.ActivationState_ACTIVATION_STATE_UNKNOWN, "no desired state held"
	}
	es.Refused = &innerwallv1.RefusedDesired{Revision: a.held.desired.GetInbound().GetRevision(), UnknownFeatures: strings.Split(features, ",")}
	a.report(es)
}

func (a *testAgent) send(msg *innerwallv1.SyncRequest) {
	a.t.Helper()
	if err := a.stream.Send(msg); err != nil {
		a.t.Fatal(err)
	}
}

// pieceKinds names each piece, in order.
func pieceKinds(pieces []*innerwallv1.DesiredUpdate) []string {
	out := make([]string, 0, len(pieces))
	for _, u := range pieces {
		switch u.GetPiece().(type) {
		case *innerwallv1.DesiredUpdate_Segment:
			out = append(out, "segment")
		case *innerwallv1.DesiredUpdate_Set:
			out = append(out, "set")
		case *innerwallv1.DesiredUpdate_SetChange:
			out = append(out, "set_change")
		case *innerwallv1.DesiredUpdate_Desired:
			out = append(out, "desired")
		default:
			out = append(out, "other")
		}
	}
	return out
}

// desiredPath is a real agent's desired-state path over a fake kernel.
func desiredPath(t *testing.T) *reconcile.Host {
	t.Helper()
	h, _ := reconciletest.NewHost(t.TempDir())
	return h
}
