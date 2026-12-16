package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/nolateral/nolateral/internal/compiler"
	"github.com/nolateral/nolateral/internal/contract"
	"github.com/nolateral/nolateral/internal/enroll"
	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
	"github.com/nolateral/nolateral/internal/identity"
	"github.com/nolateral/nolateral/internal/registry"
)

// DefaultSyncConfig is what the control plane hands every agent unless the
// operator configures otherwise. Centralizing these means fleet-wide tuning
// without an agent redeployment.
func DefaultSyncConfig() *nolateralv1.SyncConfig {
	return &nolateralv1.SyncConfig{
		HeartbeatIntervalSeconds:       30,
		InventoryReportIntervalSeconds: 300,
		FlowAggregationWindowSeconds:   60,
		FlowBatchMaxRecords:            1000,
	}
}

// sendQueueDepth bounds the pipelined updates queued to one stream. Policy
// traffic is low volume; the bound exists so an agent that stops reading
// cannot make the control plane retain unbounded state on its behalf.
const sendQueueDepth = 64

// directiveQueueTimeout bounds how long a directive waits for room in a
// stream's send queue. The writer drains the queue as fast as the agent
// reads, so a queue that stays full this long belongs to a stream that
// has stopped moving; the directive is given up, with a warning, rather
// than left waiting where nothing would ever report it.
var directiveQueueTimeout = 10 * time.Second

// credentialEndLead is how long before the credential a stream opened on
// expires that the session directs its agent to reconnect. An agent that
// renewed on schedule holds a fresh credential by then and presents it on
// the new stream, so the swap costs one snapshot and no error. It is far
// longer than a redial, which is a handshake, a Hello, and a snapshot, and
// takes seconds even after a backoff step; and far shorter than the
// renewal margin, at least a third of the lifetime (eight hours of the
// default day), so a stream is never sent away before its agent has had
// every chance to renew.
var credentialEndLead = 5 * time.Minute

// offlineWriteTimeout bounds a status write that may run after a stream's
// own context has already ended: the snapshot instant of a snapshot
// already sent, and the offline mark. A handler's exit writes both, when
// both are due, within this one bound.
const offlineWriteTimeout = 5 * time.Second

// writerExitTimeout bounds how long a handler's exit waits for its
// writer. Once the session ends the writer sends nothing more, so it
// returns at once unless it is inside a send. A send blocks while the
// transport has no flow-control credit for it, and gRPC releases it only
// when the stream is done: when its agent goes away, when the server
// stops, or when the handler returns, which is after this wait. A send
// still blocked at the bound is left to fail when the handler returns;
// the writer touches no store, so nothing it does outlasts the handler.
const writerExitTimeout = 5 * time.Second

// session is one live sync stream: the in-process record that lets a
// render's announcement find the stream to push to. It holds only stream
// state: what was last sent on this stream. Everything durable is in the
// registry (ADR-0017).
type session struct {
	id identity.WorkloadID
	// stream is the random id this replica gave the stream when it
	// registered it, the name the workload's record carries while this
	// is the stream it describes (ADR-0018 as amended). A replica
	// remembers only the ids of the streams it serves.
	stream uuid.UUID
	ctx    context.Context
	cancel context.CancelCauseFunc
	send   chan *nolateralv1.SyncResponse

	mu sync.Mutex
	// opened is set once the snapshot is queued; nothing else is sent
	// before it.
	opened bool
	// sent is what has been sent on this stream (sender.go).
	sent sentState
	// incompatible is set once the agent refuses desired state on this
	// stream as incompatible, naming the revision it refused. Sending
	// again would be refused again (ADR-0024 decisions 8, 14), so nothing
	// more is sent on this stream; its next open sends the snapshot once,
	// as every open does. A report that carries no refusal says the agent
	// holds desired state it took, and clears it.
	incompatible         bool
	incompatibleRevision uint64
}

// enqueue queues one message for the writer, preserving order under the
// session lock, and gives up when the session ends.
func (s *session) enqueue(msg *nolateralv1.SyncResponse) bool {
	select {
	case s.send <- msg:
		return true
	case <-s.ctx.Done():
		return false
	}
}

// errQueueFull is why offer gave up on a stream that is still open.
var errQueueFull = errors.New("the stream's send queue stayed full")

// offer queues msg like enqueue, but waits at most d for room. It returns
// nil once msg is queued, and otherwise why it was not: the cause the
// stream ended with, or errQueueFull.
func (s *session) offer(msg *nolateralv1.SyncResponse, d time.Duration) error {
	if err := context.Cause(s.ctx); err != nil {
		// A queue with room would otherwise take it, and the writer
		// never send it.
		return err
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case s.send <- msg:
		return nil
	case <-s.ctx.Done():
		return context.Cause(s.ctx)
	case <-timer.C:
		return errQueueFull
	}
}

// errSuperseded ends a stream when the same workload opens a newer one.
var errSuperseded = errors.New("superseded by a newer stream from the same workload")

// sessions is the in-process connection registry: workload to live stream.
type sessions struct {
	mu   sync.Mutex
	live map[identity.WorkloadID]*session
	// held holds, per workload, a stream whose sync-state write is in
	// flight: the open of a stream that has just registered, or the
	// offline mark of one that has just left the registry. The channel
	// closes when the write returns. Another stream of the workload
	// registers only after that, so on one replica the writes that name a
	// workload's stream land in the order its streams registered, and the
	// mark can never land on top of a newer stream's own state.
	held map[identity.WorkloadID]chan struct{}
	// watching holds, per workload whose retirement this process is
	// making, one watch per retirement call in flight, each recording
	// whether a stream of the workload has left the registry since the
	// call began (Server.WatchRetiring).
	watching map[identity.WorkloadID][]*watch
}

// watch is one retirement call's record of whether a stream of its
// workload left the registry while the call ran.
type watch struct{ left bool }

func newSessions() *sessions {
	return &sessions{
		live:     map[identity.WorkloadID]*session{},
		held:     map[identity.WorkloadID]chan struct{}{},
		watching: map[identity.WorkloadID][]*watch{},
	}
}

// add registers sess, ending any earlier stream of the same workload. Two
// live streams for one identity would each believe they hold the tip; the
// newer wins because it is the one whose Hello the control plane just
// answered. It first waits out the sync-state write of another stream of
// the workload (held), and returns the context's error, registering
// nothing, if sess ends before that. Once registered, the workload is
// held for the open of sess: the caller writes it and then calls
// recorded, and no other stream registers in between.
func (r *sessions) add(sess *session) (recorded func(), err error) {
	for {
		r.mu.Lock()
		busy, ok := r.held[sess.id]
		if !ok {
			if old, ok := r.live[sess.id]; ok {
				old.cancel(errSuperseded)
			}
			r.live[sess.id] = sess
			release := r.hold(sess.id)
			r.mu.Unlock()
			return release, nil
		}
		r.mu.Unlock()
		select {
		case <-busy:
		case <-sess.ctx.Done():
			return nil, context.Cause(sess.ctx)
		}
	}
}

// remove drops sess if it is still the registered stream for its workload.
// It reports whether it was, so a superseded stream does not mark a
// workload offline while its replacement is live. When it was, the
// workload is held for the offline mark: the caller writes it and then
// calls marked, and no newer stream registers in between.
func (r *sessions) remove(sess *session) (marked func(), ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.live[sess.id] != sess {
		return nil, false
	}
	delete(r.live, sess.id)
	for _, w := range r.watching[sess.id] {
		w.left = true
	}
	return r.hold(sess.id), true
}

// withdraw drops sess, whose open could not be recorded, from the
// registry. The workload is still held for that open: withdraw takes no
// hold of its own, and the caller writes what the stream's end needs and
// then calls the release add returned, so no other stream registers in
// between. A retirement watching the workload sees a stream leave, as it
// does for any stream that ends.
func (r *sessions) withdraw(sess *session) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.live[sess.id] != sess {
		return
	}
	delete(r.live, sess.id)
	for _, w := range r.watching[sess.id] {
		w.left = true
	}
}

// hold holds workload for one sync-state write and returns the release.
// The caller holds r.mu, and nothing holds the workload already.
func (r *sessions) hold(workload identity.WorkloadID) func() {
	done := make(chan struct{})
	r.held[workload] = done
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.held, workload)
		close(done)
	}
}

// watch begins recording whether a stream of id leaves the registry.
func (r *sessions) watch(id identity.WorkloadID) *watch {
	r.mu.Lock()
	defer r.mu.Unlock()
	w := &watch{}
	r.watching[id] = append(r.watching[id], w)
	return w
}

// unwatch ends w and reports whether a stream of id left the registry
// while it was in place.
func (r *sessions) unwatch(id identity.WorkloadID, w *watch) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	rest := slices.DeleteFunc(r.watching[id], func(x *watch) bool { return x == w })
	if len(rest) == 0 {
		delete(r.watching, id)
	} else {
		r.watching[id] = rest
	}
	return w.left
}

func (r *sessions) get(id identity.WorkloadID) *session {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.live[id]
}

func (r *sessions) all() []*session {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*session, 0, len(r.live))
	for _, s := range r.live {
		out = append(out, s)
	}
	return out
}

// Sync implements the desired-state stream (ADR-0002, ADR-0015, ADR-0024):
// Hello, then HelloAck, then an unconditional snapshot of the target's
// desired state, segments and sets, then changes pushed as renders
// announce them, with effective state, inventory, and heartbeats flowing
// up on the same stream.
func (s *Server) Sync(stream nolateralv1.AgentService_SyncServer) error {
	ctx := stream.Context()
	id, ok := IdentityFromContext(ctx)
	if !ok {
		return status.Error(codes.Unauthenticated, "workload credential required")
	}
	if s.registry == nil || s.policies == nil || s.engine == nil {
		return status.Error(codes.FailedPrecondition, "this control plane serves enrollment only")
	}
	log := s.log.With("workload_id", id)

	first, err := stream.Recv()
	if err != nil {
		return err
	}
	hello := first.GetHello()
	if hello == nil {
		return status.Error(codes.InvalidArgument, "the first message on a sync stream must be Hello")
	}
	now := s.now()
	agent := registry.AgentInfo{Version: hello.GetAgent().GetVersion(), Capabilities: hello.GetAgent().GetCapabilities()}
	// The credential this stream opened on is recorded with the Hello: a
	// renewal replaces the issued credential while this stream keeps the
	// one it opened with, and the record says which is in use.
	presented := presentedCredential(ctx)
	if err := s.registry.RecordAgent(ctx, id, agent, presented, now); err != nil {
		if isRetired(err) {
			return refuseRetired(log, err, "sync stream open")
		}
		if errors.Is(err, registry.ErrWorkloadUnknown) {
			// A valid credential for a workload the registry does not
			// hold: the identity was granted but its record is gone.
			return status.Error(codes.PermissionDenied, registry.ErrWorkloadUnknown.Error())
		}
		log.Error("recording agent", "error", err)
		return status.Error(codes.Internal, "recording agent")
	}
	// The contract version is checked after the Hello is recorded, which
	// is where a retired workload meets its opaque refusal first, and
	// before anything else happens on the stream: no policy is ever sent
	// at another version (ADR-0024 decision 14).
	if announced := hello.GetContractVersion(); announced != contract.Version {
		return s.refuseContract(ctx, log, id, announced, now)
	}
	factsChanged := false
	if hello.GetFacts() != nil {
		changed, err := s.registry.RecordFacts(ctx, id, hello.GetFacts(), now)
		if err != nil {
			if !isRetired(err) {
				log.Error("recording facts", "error", err)
			}
			return s.writeFailed(log, err, "recording facts")
		}
		factsChanged = changed
	}

	sctx, cancel := context.WithCancelCause(ctx)
	sess := &session{id: id, stream: uuid.New(), ctx: sctx, cancel: cancel, send: make(chan *nolateralv1.SyncResponse, sendQueueDepth), sent: newSentState()}
	log = log.With("stream_id", sess.stream)
	recorded, err := s.sessions.add(sess)
	if err != nil {
		cancel(nil)
		return status.FromContextError(err).Err()
	}
	// The stream open is recorded while the workload is held, so on this
	// replica no other stream of it registers until the record names this
	// one; across replicas the name alone orders what is written last. A
	// stream the record does not name is never served (#264).
	if err := s.registry.RecordStreamOpen(ctx, id, sess.stream, now); err != nil {
		return s.openFailed(log, sess, recorded, err)
	}
	recorded()

	// Writer: the only goroutine that calls Send, and so the one place
	// that knows a snapshot is on the stream. It touches no store: each
	// snapshot it sends is reported on sent with the instant it went out,
	// and the handler stamps that instant (ADR-0018 as amended), so every
	// write the stream makes is the handler's own and returns before it
	// does (#260). Reports coalesce: the pending report carries the
	// latest instant, and the stamp only moves forward (#263).
	writeErr := make(chan error, 1)
	sent := make(chan time.Time, 1)
	written := make(chan struct{})
	defer func() {
		cancel(nil)
		s.awaitWriter(log, written)
		sess.mu.Lock()
		s.sets.dropSession(sess)
		sess.mu.Unlock()
		wctx, wcancel := context.WithTimeout(context.Background(), offlineWriteTimeout)
		defer wcancel()
		// A snapshot sent before the stream ended is stamped before the
		// stream's end is recorded, never after it.
		select {
		case at := <-sent:
			s.recordSnapshotSent(wctx, log, id, at)
		default:
		}
		if marked, ok := s.sessions.remove(sess); ok {
			defer marked()
			s.markOffline(wctx, log, sess)
		}
	}()
	go func() {
		defer close(written)
		for {
			select {
			case <-sctx.Done():
				writeErr <- nil
				return
			case msg := <-sess.send:
				if sctx.Err() != nil {
					// An ended session sends nothing more, so the wait
					// for this goroutine covers at most one send.
					writeErr <- nil
					return
				}
				if err := stream.Send(msg); err != nil {
					cancel(err)
					writeErr <- err
					return
				}
				if msg.GetDesiredUpdate().GetSnapshot() != nil {
					report(sent, s.now())
				}
			}
		}
	}()

	// Advertise additive flow support only when ingestion is enabled.
	// Failure to advertise must not interfere with management sync.
	if s.ingest != nil && s.ingest.AllowOutbound {
		if err := stream.SetHeader(metadata.Pairs(contract.OutboundObservationHeader, "1")); err != nil {
			log.Warn("could not advertise outbound visibility", "error", err)
		}
	}
	sess.enqueue(&nolateralv1.SyncResponse{Msg: &nolateralv1.SyncResponse_HelloAck{HelloAck: &nolateralv1.HelloAck{Config: s.syncConfig, ContractVersion: contract.Version}}})

	// Facts that changed the workload's addresses are a render trigger:
	// the sets it belongs to resolve to those addresses. Rendering before
	// the snapshot means the snapshot already reflects them.
	if factsChanged {
		if _, err := s.engine.Render(ctx); err != nil {
			log.Error("rendering after facts change", "error", err)
		}
	}
	// An announcement this replica receives while the snapshot is read,
	// before the stream is opened and subscribed to its sets, reaches
	// nothing: the stream is brought to the persisted state once more
	// after its snapshot when one arrived meanwhile.
	announced := s.announced.Load()
	t, err := s.currentTarget(ctx, log, id)
	if err != nil {
		log.Error("loading desired state for snapshot", "error", err)
		return status.Error(codes.Internal, "loading desired state")
	}
	sess.mu.Lock()
	snap := s.snapshot(sess, t)
	sess.opened = true
	sess.enqueue(snap)
	sess.mu.Unlock()
	if s.announced.Load() != announced {
		go s.syncTarget(sess)
	}
	opened := []any{"agent_version", agent.Version, "snapshot_revision", t.Desired.Revision, "segments", len(t.Segments), "sets", len(t.Sets)}
	if presented != nil {
		opened = append(opened, "credential_serial", presented.Serial, "credential_expires_at", presented.ExpiresAt)
	}
	log.Info("sync stream opened", opened...)
	if _, notAfter := credentialValidity(ctx); !notAfter.IsZero() {
		go s.boundByCredential(sess, log, notAfter, credentialEndLead)
	}

	// Reader loop.
	recvErr := make(chan error, 1)
	go func() {
		for {
			msg, err := stream.Recv()
			if err != nil {
				recvErr <- err
				return
			}
			if err := s.handleMessage(sctx, log, sess, msg); err != nil {
				recvErr <- err
				return
			}
		}
	}()

	for {
		select {
		case at := <-sent:
			// The snapshot is on the stream, so its instant is written
			// even if the stream ends meanwhile.
			wctx, wcancel := context.WithTimeout(context.WithoutCancel(sctx), offlineWriteTimeout)
			s.recordSnapshotSent(wctx, log, id, at)
			wcancel()
		case err := <-recvErr:
			if errors.Is(err, context.Canceled) || status.Code(err) == codes.Canceled {
				return nil
			}
			if err != nil && !isEOF(err) {
				log.Info("sync stream closed", "error", err)
				return err
			}
			log.Info("sync stream closed")
			return nil
		case err := <-writeErr:
			if end := endedWith(sctx); end != nil {
				return end
			}
			if cause := context.Cause(sctx); errors.Is(cause, errSuperseded) {
				log.Info("sync stream superseded")
				return status.Error(codes.Aborted, errSuperseded.Error())
			}
			return err
		case <-sctx.Done():
			if end := endedWith(sctx); end != nil {
				return end
			}
			if cause := context.Cause(sctx); errors.Is(cause, errSuperseded) {
				log.Info("sync stream superseded")
				return status.Error(codes.Aborted, errSuperseded.Error())
			}
			return nil
		}
	}
}

// contractRefusal is the refusal a stream ends with when its agent
// announces a contract version other than the control plane's. Unlike a
// retired identity's refusal it names its reason and both versions: it is
// for the party operating the agent, and what to do next, bring both ends
// to one release, follows from it.
func contractRefusal(announced uint32) string {
	return fmt.Sprintf("contract version mismatch: the agent speaks contract version %d and the control plane speaks contract version %d; "+
		"they synchronize only at the same version, so upgrade both to one release; the agent keeps enforcing the state it holds", announced, contract.Version)
}

// refuseContract ends a stream whose Hello announced another contract
// version, before it is registered and before anything is sent on it. The
// refusal is recorded on the workload with both versions, so the operator
// surface shows it, and logged. A write that finds the workload retired
// ends the stream with the opaque refusal instead (ADR-0023).
func (s *Server) refuseContract(ctx context.Context, log *slog.Logger, id identity.WorkloadID, announced uint32, now time.Time) error {
	msg := contractRefusal(announced)
	if err := s.registry.RecordContractRefused(ctx, id, announced, contract.Version, msg, now); err != nil {
		if isRetired(err) {
			return refuseRetired(log, err, "sync stream open")
		}
		log.Error("recording contract version refusal", "error", err)
	}
	log.Warn("sync stream refused: the agent speaks another contract version", "agent_contract_version", announced, "control_plane_contract_version", contract.Version)
	return status.Error(codes.FailedPrecondition, msg)
}

// openFailed ends a stream whose open could not be recorded, before
// anything is sent on it (#264). Served, the stream's own writes would
// land while the record went on naming another stream, or none, and its
// offline mark, which needs the record to name it, would be skipped when
// it ended: the workload would read as connected with no stream. The
// session leaves the registry while the workload is still held for its
// open, so no other stream of it registers in between; the stream's end
// is written as any stream's is, by the mark conditioned on the record
// naming it or naming none, and the hold is released. Where the record
// names another stream, that stream's state stands and its own mark
// records its end; where it names none, no stream is served, and offline
// is what is true; where the open landed though its write reported
// failure, the record names this stream, and the mark undoes it. A
// workload the registry does not hold has no record to mark.
//
// The status is the Hello's for the same finding: the opaque refusal for
// a retired workload (ADR-0023), PermissionDenied for one the registry
// does not hold, and otherwise Unavailable, naming nothing of the store's
// error, so the agent redials with its ordinary backoff, onto a stream
// the record names.
func (s *Server) openFailed(log *slog.Logger, sess *session, recorded func(), err error) error {
	unknown := errors.Is(err, registry.ErrWorkloadUnknown)
	if !unknown && !isRetired(err) {
		log.Error("recording stream open; ending the stream so its agent redials", "error", err)
	}
	s.sessions.withdraw(sess)
	sess.cancel(nil)
	if !unknown {
		wctx, wcancel := context.WithTimeout(context.Background(), offlineWriteTimeout)
		s.markOffline(wctx, log, sess)
		wcancel()
	}
	recorded()
	if end := endedWith(sess.ctx); end != nil {
		// Ended meanwhile through EndStream, as a retirement ends it.
		return end
	}
	switch {
	case isRetired(err):
		return refuseRetired(log, err, "sync stream open")
	case unknown:
		return status.Error(codes.PermissionDenied, registry.ErrWorkloadUnknown.Error())
	default:
		return status.Error(codes.Unavailable, "recording stream open")
	}
}

// markOffline writes the offline mark of a stream that has ended. The mark
// is written only while the record still names the stream, or names
// none: a stream opened since, here or on another replica, holds the
// record, and its state stands (ADR-0018 as amended).
func (s *Server) markOffline(ctx context.Context, log *slog.Logger, sess *session) {
	written, err := s.registry.MarkStreamOffline(ctx, sess.id, sess.stream, s.now())
	switch {
	case err != nil:
		log.Error("marking workload offline", "error", err)
	case !written:
		log.Info("offline mark not written: a newer sync stream of the workload has opened since this one")
	}
}

// awaitWriter waits, at most writerExitTimeout, for a stream's writer to
// return once its session has ended (written closes when it does). The
// writer then holds nothing the store or the shutdown waits on, so a
// writer still inside a send at the bound is left to fail as the handler
// returns, with a warning.
func (s *Server) awaitWriter(log *slog.Logger, written <-chan struct{}) {
	timer := time.NewTimer(writerExitTimeout)
	defer timer.Stop()
	select {
	case <-written:
	case <-timer.C:
		log.Warn("sync stream writer still in a send at the handler's exit; it ends with the stream", "waited", writerExitTimeout.String())
	}
}

func isEOF(err error) bool {
	return err != nil && err.Error() == "EOF"
}

// writeFailed is the error a failed registry write ends a stream with.
// A write that found the workload retired ends it with the opaque
// refusal, logged: whatever reached the stream meanwhile, its next such
// write is the bound on how long it lasts (ADR-0023). Anything else is
// internal, named by what failed.
func (s *Server) writeFailed(log *slog.Logger, err error, what string) error {
	if isRetired(err) {
		return refuseRetired(log, err, what)
	}
	return status.Error(codes.Internal, what)
}

// handleMessage dispatches one agent message after Hello. The registry
// writes it makes are conditioned on the workload not being retired.
func (s *Server) handleMessage(ctx context.Context, log *slog.Logger, sess *session, msg *nolateralv1.SyncRequest) error {
	now := s.now()
	switch m := msg.GetMsg().(type) {
	case *nolateralv1.SyncRequest_EffectiveState:
		return s.handleEffective(ctx, log, sess, m.EffectiveState, now)
	case *nolateralv1.SyncRequest_Inventory:
		changed, err := s.registry.RecordFacts(ctx, sess.id, m.Inventory.GetFacts(), now)
		if err != nil {
			return s.writeFailed(log, err, "recording facts")
		}
		services := make([]registry.ListeningService, 0, len(m.Inventory.GetListeningServices()))
		for _, ls := range m.Inventory.GetListeningServices() {
			services = append(services, registry.ListeningService{Protocol: ls.GetProtocol(), Port: ls.GetPort(), ProcessName: ls.GetProcessName(), ProcessPath: ls.GetProcessPath()})
		}
		if err := s.registry.RecordListeningServices(ctx, sess.id, services, now); err != nil {
			return s.writeFailed(log, err, "recording listening services")
		}
		if changed {
			log.Info("workload addresses changed; rendering")
			if _, err := s.engine.Render(ctx); err != nil {
				log.Error("rendering after inventory change", "error", err)
			}
		}
		return nil
	case *nolateralv1.SyncRequest_Heartbeat:
		hb := m.Heartbeat
		if err := s.registry.RecordHeartbeat(ctx, sess.id, registry.Heartbeat{
			DroppedFlowRecords: hb.GetDroppedFlowRecords(), SourceOverruns: hb.GetSourceOverruns(),
			RenewalError: hb.GetCredentialRenewalError(), OwnedTable: hb.GetOwnedTable(),
			Uptime: heartbeatUptime(hb.GetUptimeSeconds()),
		}, now); err != nil {
			return s.writeFailed(log, err, "recording heartbeat")
		}
		if hb.GetOwnedTable() == nolateralv1.OwnedTableState_OWNED_TABLE_STATE_ABSENT {
			// Logged on every heartbeat that says so: the condition is the
			// operator's to end, and until then the log keeps saying it.
			log.Warn("agent reports its owned table gone from the kernel: nothing on this host is enforced or observed")
		}
		return nil
	case *nolateralv1.SyncRequest_Hello:
		return status.Error(codes.InvalidArgument, "Hello is only valid as the first message of a stream")
	default:
		return status.Error(codes.InvalidArgument, "empty sync message")
	}
}

// heartbeatUptime is a heartbeat's agent uptime as a duration, held to
// the longest one representable: an uptime past it is nonsense, and
// overflowing would place the process start after the heartbeat instead.
func heartbeatUptime(seconds uint64) time.Duration {
	const most = uint64(math.MaxInt64 / int64(time.Second))
	return time.Duration(min(seconds, most)) * time.Second //nolint:gosec // bounded above
}

// handleEffective records an effective state the agent reported, with the
// sync state derived from it, only while the workload's record names this
// stream (ADR-0024 decisions 7, 16; issue #263). A report written nowhere
// because the record names a newer stream ends this stream as superseded;
// a retired workload's ends it with the opaque refusal (ADR-0023). A
// refusal for unknown features withholds everything more on this stream
// and is never answered with a snapshot (decisions 8, 14); a refused set
// change is answered with the set whole, once.
func (s *Server) handleEffective(ctx context.Context, log *slog.Logger, sess *session, es *nolateralv1.EffectiveState, now time.Time) error {
	if es.GetTarget() != hostTarget {
		log.Warn("effective state for a target this control plane does not send; ignoring", "target", es.GetTarget(), "reason", es.GetRefused().GetReason())
		return nil
	}
	refused := es.GetRefused()
	resume := false
	sess.mu.Lock()
	switch {
	case len(refused.GetUnknownFeatures()) > 0:
		if !sess.incompatible {
			log.Error("desired state refused by agent as incompatible: it names required features the agent does not know; sending nothing more on this stream",
				"revision", refused.GetRevision(), "unknown_features", refused.GetUnknownFeatures())
		}
		sess.incompatible, sess.incompatibleRevision = true, refused.GetRevision()
	case refused == nil && sess.incompatible:
		sess.incompatible, resume = false, true
	}
	state, detail, applyFailed, committed := deriveSync(sess, es)
	sess.mu.Unlock()
	if refused != nil && len(refused.GetUnknownFeatures()) == 0 {
		log.Error("desired state refused by agent", "revision", refused.GetRevision(), "reason", refused.GetReason())
	}
	report := registry.EffectiveReport{State: state, Detail: detail, ApplyFailed: applyFailed, Committed: committed, Effective: es}
	if len(refused.GetUnknownFeatures()) > 0 {
		report.IncompatibleFeatures = refused.GetUnknownFeatures()
	}
	written, err := s.registry.RecordEffective(ctx, sess.id, sess.stream, report, now)
	if err != nil {
		return s.writeFailed(log, err, "recording effective state")
	}
	if !written {
		// A stream that has ended released the record with its own
		// offline mark; only a live one was superseded.
		if ctx.Err() != nil {
			return status.Error(codes.Canceled, "sync stream ended")
		}
		log.Info("effective state not recorded: a newer sync stream of the workload holds the record; ending this one")
		return status.Error(codes.Aborted, errSuperseded.Error())
	}
	in := es.GetInbound()
	log.Info("effective state reported", "revision", in.GetRevision(), "desired_revision", in.GetDesiredRevision(),
		"activation", in.GetActivation(), "reason", in.GetReason(), "installed_sets", len(es.GetInstalledSets()), "state", state)
	for _, rc := range es.GetRefusedSetChanges() {
		go s.answerRefusedChange(log, sess, rc)
	}
	if resume {
		go s.syncTarget(sess)
	}
	return nil
}

// currentTarget returns the persisted desired state of id with its
// segments and sets. Connecting is not a render trigger (ADR-0018): every
// workload is rendered at enrollment and the control plane renders once
// at startup. The one exception is repair: a workload with no persisted
// desired state at all, which only a render that failed at enrollment
// leaves behind, is rendered here once rather than refused until an
// operator intervenes.
func (s *Server) currentTarget(ctx context.Context, log *slog.Logger, id identity.WorkloadID) (*compiler.Target, error) {
	t, err := s.policies.GetTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	if t != nil {
		return t, nil
	}
	log.Warn("workload has no persisted desired state; rendering once to repair")
	if _, err := s.engine.Render(ctx); err != nil {
		return nil, err
	}
	t, err = s.policies.GetTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	if t == nil {
		return nil, fmt.Errorf("gateway: no desired state for %s after rendering", id)
	}
	return t, nil
}

// report offers at on ch, a channel of one, replacing an instant not yet
// taken: the pending report always carries the latest. Only the writer
// sends on ch.
func report(ch chan time.Time, at time.Time) {
	for {
		select {
		case ch <- at:
			return
		default:
		}
		select {
		case <-ch:
		default:
		}
	}
}

// recordSnapshotSent stamps at, the instant a snapshot went onto the
// stream of id, within ctx, which the caller bounds and does not end with the
// stream: the snapshot is sent by the time this runs, so the record is
// written even when the stream ends meanwhile. Only the stream's handler
// calls it. A failure to write it is logged and costs only the record,
// never the stream.
func (s *Server) recordSnapshotSent(ctx context.Context, log *slog.Logger, id identity.WorkloadID, at time.Time) {
	if err := s.registry.RecordSnapshotSent(ctx, id, at); err != nil {
		log.Error("recording snapshot sent", "error", err)
	}
}

// boundByCredential holds sess to the credential it opened on (ADR-0016 as
// amended): a stream is authorized by the credential presented when it
// opened, and that authorization ends at the credential's expiry. lead
// before notAfter the agent is directed to reconnect, which an agent that
// has renewed does with its fresh credential; a stream still open at
// notAfter is ended with a refusal naming the expiry. A stream that opened
// within lead of notAfter is not directed: its agent has just dialed with
// the credential it holds, and directing it again would hand back the
// same one.
func (s *Server) boundByCredential(sess *session, log *slog.Logger, notAfter time.Time, lead time.Duration) {
	if remaining := notAfter.Sub(s.now()); remaining > lead {
		if !wait(sess.ctx, remaining-lead) {
			return
		}
		log.Info("the credential this stream opened on expires soon; directing a reconnect", "expires_at", notAfter)
		go s.sendReconnect(sess)
	}
	if !wait(sess.ctx, notAfter.Sub(s.now())) {
		return
	}
	log.Info("sync stream ended: the credential it opened on expired", "expired_at", notAfter)
	sess.end(credentialExpired(notAfter))
}

// credentialExpired is the refusal a stream ends with when the credential
// it opened on expires. Unlike a retired identity's refusal it names its
// reason, as every validity refusal does (ADR-0016 decision 5): the agent
// that receives it holds the key, and what it should do next, renew and
// reconnect, follows from the reason.
func credentialExpired(notAfter time.Time) error {
	return status.Error(codes.Unauthenticated, fmt.Sprintf("%s: it expired at %s, and a sync stream ends with the credential it opened on; reconnect with a renewed credential",
		enroll.ErrCredentialExpired, notAfter.UTC().Format(time.RFC3339)))
}

// wait waits d, and reports false instead if ctx ends first.
func wait(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// directReconnect routes one reconnect directive to the stream of id. A
// replica that does not hold the stream says so, naming the workload:
// with one replica that is the whole answer to why nothing was sent, and
// with several, the replica holding it logs that it directed the
// reconnect.
func (s *Server) directReconnect(id identity.WorkloadID) {
	sess := s.sessions.get(id)
	if sess == nil {
		s.log.Warn("reconnect directive not sent: this replica holds no stream for the workload", "workload_id", id)
		return
	}
	go s.sendReconnect(sess)
}

// sendReconnect sends sess a Reconnect directive. The agent ends the
// stream and opens a new one, which begins with a snapshot by the stream
// lifecycle (ADR-0015). Nothing waits for that: the directive is a
// request, and its outcome is the workload's snapshot instant advancing.
// A directive that cannot be queued is given up with a warning naming the
// workload and why.
func (s *Server) sendReconnect(sess *session) {
	msg := &nolateralv1.SyncResponse{Msg: &nolateralv1.SyncResponse_Directive{Directive: &nolateralv1.Directive{Directive: &nolateralv1.Directive_Reconnect{Reconnect: &nolateralv1.Reconnect{}}}}}
	if err := sess.offer(msg, directiveQueueTimeout); err != nil {
		s.log.Warn("reconnect directive not sent", "workload_id", sess.id, "reason", err)
		return
	}
	s.log.Info("reconnect directed", "workload_id", sess.id)
}

// Run listens for render announcements and directives until ctx ends. It
// must run for pushes and directives to happen; without it, agents
// receive desired state only at connect. An announced set is sent to
// those of this replica's streams that reference it, and an announced
// target to its stream here, if any (ADR-0024 decision 7). Whenever the
// listener (re)connects, every live stream is reconciled against
// persisted state, its workload's retirement included. A reconnect
// directive naming a workload whose stream this replica does not hold is
// dropped here, with a warning naming the workload: another replica holds
// it, or none does, and no replica can tell which.
func (s *Server) Run(ctx context.Context) error {
	if s.events == nil {
		<-ctx.Done()
		return nil
	}
	return s.events.ListenPolicyChanges(ctx, s.log, func() {
		for _, sess := range s.sessions.all() {
			go s.reconcile(sess)
		}
	}, func(a compiler.Announcement) {
		// Counted before it is dispatched: a stream whose snapshot read
		// may have missed it sees the count move, and a stream opened
		// before the count moved is reached by the dispatch (Sync).
		s.announced.Add(1)
		switch a.Kind {
		case compiler.AnnounceSet:
			go s.pushSet(ctx, a.SetID, a.Generation)
		case compiler.AnnounceTarget:
			if sess := s.sessions.get(a.ID); sess != nil {
				go s.syncTarget(sess)
			}
		}
	}, s.direct)
}
