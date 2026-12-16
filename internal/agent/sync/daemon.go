package sync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	stdsync "sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/nolateral/nolateral/internal/agent/credential"
	"github.com/nolateral/nolateral/internal/contract"
	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

// ErrReenrollRequired is returned by Run when the control plane directs
// the workload to re-enroll. The daemon cannot do that itself: enrollment
// needs a provisioning token delivered out of band (ADR-0016).
var ErrReenrollRequired = errors.New("sync: control plane directed re-enrollment; enroll again with a new provisioning token")

// ErrReconnectDirected is returned when the control plane directs the
// agent to reconnect immediately.
var ErrReconnectDirected = errors.New("sync: reconnect directed")

// ErrContractVersion ends a stream whose HelloAck announces a contract
// version other than this agent's, or none. Nothing from such a stream is
// applied: the agent keeps enforcing what it holds (ADR-0011) and redials
// with its ordinary backoff, which the refusal does not reset, until both
// ends speak the same version (ADR-0024 decision 14).
var ErrContractVersion = errors.New("sync: the control plane speaks another contract version")

// Dialer opens a connection to the control plane. The default dials gRPC
// over the holder's TLS configuration; tests substitute a loopback.
type Dialer func(ctx context.Context, server string, holder *credential.Holder) (nolateralv1.AgentServiceClient, io.Closer, error)

// Config configures a Daemon.
type Config struct {
	// Server is the control-plane address, host:port.
	Server string
	// Holder presents the workload credential.
	Holder *credential.Holder
	// Desired is the desired-state path (ADR-0024): every piece of desired
	// state the stream carries is handed to it, and what it returns is sent
	// back as effective state. reconcile.Host implements it. The required
	// features the agent implements are the path's: it refuses a desired
	// state naming another before anything changes.
	Desired DesiredPath
	// AgentVersion and Capabilities are reported in Hello. Capabilities
	// are informational and gate nothing (ADR-0024 decision 14).
	AgentVersion string
	Capabilities []string
	// Facts is collected for Hello and every inventory report.
	// ListeningServices is collected for inventory reports only.
	Facts             func() *nolateralv1.HostFacts
	ListeningServices func() []*nolateralv1.ListeningService
	// InitialInventory sends a report after HelloAck when inventory is
	// enabled by the control plane. It does not change the periodic interval.
	// The zero value preserves the existing agent behavior.
	InitialInventory bool
	// LogInventory reports successful local stream sends at info level.
	// A send is not an acknowledgement of server-side persistence.
	LogInventory bool
	Log *slog.Logger
	// BackoffBase and BackoffCap bound the reconnect wait: one second and
	// five minutes when zero.
	BackoffBase time.Duration
	BackoffCap  time.Duration
	// HelloTimeout bounds the wait for HelloAck; 30 seconds when zero.
	HelloTimeout time.Duration
	// Dial replaces the default dialer.
	Dial Dialer
	// Uptime reports the daemon's uptime for heartbeats; measured from
	// New when nil.
	Uptime func() time.Duration
	// DroppedFlowRecords reports the flow records the collection loop has
	// dropped to buffer pressure, carried on every heartbeat. Zero when nil.
	DroppedFlowRecords func() uint64
	// SourceOverruns reports the kernel-side overruns of the flow sources
	// since the agent started, carried on every heartbeat. Zero when nil.
	SourceOverruns func() uint64
	// RenewalError reports the reason the last automatic credential
	// renewal failed, or empty, carried on every heartbeat. Empty when nil.
	RenewalError func() string
	// CheckRenewal is called when the stream is established and on each
	// heartbeat tick, moments the daemon has demonstrably reached the
	// control plane, so the renewer compares the wall clock with its
	// schedule then and acts on a renewal point that passed while the host
	// was suspended. It must not block. Nothing when nil.
	CheckRenewal func()
	// OwnedTable reads whether the owned firewall table is in the kernel,
	// carried on every heartbeat, so a table removed behind the daemon's
	// back (the local kill switch) is reported within one heartbeat.
	// Unspecified when nil.
	OwnedTable func(ctx context.Context) nolateralv1.OwnedTableState
	// OnInventoryInterval is called at every inventory interval while the
	// stream is up, beside the inventory report; the desired-state path
	// schedules its promotion estimate there (ADR-0024 decision 12). It
	// must not block. Nothing when nil.
	OnInventoryInterval func()
	// OnSyncConfig is called with the configuration in every HelloAck, so
	// the other loops adopt the control plane's parameters.
	OnSyncConfig func(*nolateralv1.SyncConfig)
	// OnOutboundVisibility receives negotiated source-side telemetry support.
	// It is reset when the authenticated sync stream ends. Never blocks sync.
	OnOutboundVisibility func(bool)
	// OnReconnect reports reconnect attempts and their scheduled wait; nil
	// when unused.
	OnReconnect func(attempt int, wait time.Duration)
}

// Daemon is the agent's sync loop.
type Daemon struct {
	cfg     Config
	log     *slog.Logger
	rng     *rand.Rand
	started time.Time
}

// New builds a daemon.
func New(cfg Config) *Daemon {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.BackoffBase <= 0 {
		cfg.BackoffBase = time.Second
	}
	if cfg.BackoffCap <= 0 {
		cfg.BackoffCap = 5 * time.Minute
	}
	if cfg.HelloTimeout <= 0 {
		cfg.HelloTimeout = 30 * time.Second
	}
	if cfg.Dial == nil {
		cfg.Dial = DialGRPC
	}
	return &Daemon{
		cfg:     cfg,
		log:     cfg.Log,
		rng:     rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 1)), //nolint:gosec // jitter, not secrecy
		started: time.Now(),
	}
}

// DialGRPC is the production dialer: mutual TLS with the holder's
// current credential, refreshed at each handshake. The flow reporter dials
// with it too, on its own connection.
func DialGRPC(_ context.Context, server string, holder *credential.Holder) (nolateralv1.AgentServiceClient, io.Closer, error) {
	tlsCfg, err := holder.TLSConfig()
	if err != nil {
		return nil, nil, err
	}
	conn, err := grpc.NewClient(server, grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)))
	if err != nil {
		return nil, nil, fmt.Errorf("sync: dialing %s: %w", server, err)
	}
	return nolateralv1.NewAgentServiceClient(conn), conn, nil
}

// Backoff returns the wait before reconnect attempt number attempt (1 for
// the first retry): a random duration in [0, min(cap, base × 2^attempt)],
// so that a control-plane restart produces a smooth trickle of handshakes
// rather than a synchronized wave (ADR-0002).
func Backoff(attempt int, base, limit time.Duration, rng *rand.Rand) time.Duration {
	ceiling := base << uint(min(attempt, 20)) //nolint:gosec // bounded
	if ceiling > limit || ceiling <= 0 {
		ceiling = limit
	}
	return time.Duration(rng.Int64N(int64(ceiling)))
}

// Run maintains the stream until ctx ends, reconnecting with backoff after
// failures, and immediately upon directed reconnects. Every reconnect is a
// fresh Hello and snapshot. It returns ErrReenrollRequired when the control
// plane says so; every other stream error is a reason to reconnect, not to stop.
func (d *Daemon) Run(ctx context.Context) error {
	attempt := 0
	for {
		if ctx.Err() != nil {
			return nil
		}
		err := d.runSession(ctx, func() {
			attempt = 0
		})
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, ErrReenrollRequired) {
			return err
		}
		if errors.Is(err, ErrReconnectDirected) {
			attempt = 0
			d.log.Info("sync: reconnect directed; redialing immediately")
			if d.cfg.OnReconnect != nil {
				d.cfg.OnReconnect(0, 0)
			}
			continue
		}
		attempt++
		wait := Backoff(attempt, d.cfg.BackoffBase, d.cfg.BackoffCap, d.rng)
		if d.cfg.OnReconnect != nil {
			d.cfg.OnReconnect(attempt, wait)
		}
		if err != nil {
			d.log.Warn("sync stream ended; reconnecting", "error", err, "attempt", attempt, "wait", wait)
		} else {
			d.log.Info("sync stream closed by control plane; reconnecting", "attempt", attempt, "wait", wait)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

// send serializes writes to the stream, which are otherwise not safe from
// more than one goroutine.
type sender struct {
	mu     stdsync.Mutex
	stream nolateralv1.AgentService_SyncClient
}

func (s *sender) send(msg *nolateralv1.SyncRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stream.Send(msg)
}

// runSession runs one stream from dial to close.
func (d *Daemon) runSession(ctx context.Context, onEstablished func()) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	client, closer, err := d.cfg.Dial(ctx, d.cfg.Server, d.cfg.Holder)
	if err != nil {
		return err
	}
	defer func() { _ = closer.Close() }()

	stream, err := client.Sync(ctx)
	if err != nil {
		return fmt.Errorf("sync: opening stream: %w", err)
	}
	out := &sender{stream: stream}

	var facts *nolateralv1.HostFacts
	if d.cfg.Facts != nil {
		facts = d.cfg.Facts()
	}
	if err := out.send(&nolateralv1.SyncRequest{Msg: &nolateralv1.SyncRequest_Hello{Hello: &nolateralv1.Hello{
		Agent:           &nolateralv1.AgentInfo{Version: d.cfg.AgentVersion, Capabilities: d.cfg.Capabilities},
		Facts:           facts,
		ContractVersion: contract.Version,
	}}}); err != nil {
		return fmt.Errorf("sync: sending hello: %w", err)
	}

	// The reader goroutine owns Recv and applies updates inline, so
	// application is strictly in stream order.
	type inbound struct {
		msg *nolateralv1.SyncResponse
		err error
	}
	msgs := make(chan inbound, 1)
	go func() {
		for {
			m, err := stream.Recv()
			msgs <- inbound{m, err}
			if err != nil {
				return
			}
		}
	}()

	// HelloAck first, within the timeout.
	var cfg *nolateralv1.SyncConfig
	select {
	case <-ctx.Done():
		return nil
	case <-time.After(d.cfg.HelloTimeout):
		return errors.New("sync: no HelloAck within the timeout")
	case in := <-msgs:
		if in.err != nil {
			return fmt.Errorf("sync: waiting for HelloAck: %w", in.err)
		}
		ack := in.msg.GetHelloAck()
		if ack == nil {
			return fmt.Errorf("sync: expected HelloAck, got %T", in.msg.GetMsg())
		}
		if got := ack.GetContractVersion(); got != contract.Version {
			// Returned before the stream counts as established, so the
			// backoff that follows is not reset.
			d.log.Error("sync: the control plane speaks another contract version; applying nothing from this stream, keeping the effective state, and redialing with backoff",
				"control_plane_contract_version", got, "agent_contract_version", contract.Version)
			return fmt.Errorf("%w: it announced version %d and this agent speaks version %d", ErrContractVersion, got, contract.Version)
		}
		cfg = ack.GetConfig()
	}
	if d.cfg.OnOutboundVisibility != nil {
		h, err := stream.Header() // HelloAck already arrived, so this cannot wait for the first header.
		values := h.Get(contract.OutboundObservationHeader)
		d.cfg.OnOutboundVisibility(err == nil && len(values) == 1 && values[0] == "1")
		defer d.cfg.OnOutboundVisibility(false)
	}
	d.log.Info("sync stream established", "server", d.cfg.Server, "heartbeat_interval", cfg.GetHeartbeatIntervalSeconds(), "inventory_interval", cfg.GetInventoryReportIntervalSeconds(), "flow_window", cfg.GetFlowAggregationWindowSeconds(), "flow_batch_max", cfg.GetFlowBatchMaxRecords())
	if onEstablished != nil {
		onEstablished()
	}
	d.checkRenewal()
	if d.cfg.OnSyncConfig != nil {
		d.cfg.OnSyncConfig(cfg)
	}
	sess := &session{}
	d.cfg.Desired.BeginStream()

	if d.cfg.InitialInventory && cfg.GetInventoryReportIntervalSeconds() != 0 {
		if err := d.sendInventory(out, "initial"); err != nil {
			return err
		}
	}

	heartbeat := newTicker(cfg.GetHeartbeatIntervalSeconds())
	defer heartbeat.Stop()
	inventory := newTicker(cfg.GetInventoryReportIntervalSeconds())
	defer inventory.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case in := <-msgs:
			if in.err != nil {
				return in.err
			}
			if err := d.handle(ctx, out, sess, in.msg); err != nil {
				return err
			}
		case <-heartbeat.C:
			d.checkRenewal()
			if err := out.send(&nolateralv1.SyncRequest{Msg: &nolateralv1.SyncRequest_Heartbeat{Heartbeat: &nolateralv1.Heartbeat{
				UptimeSeconds:          uint64(d.uptime().Seconds()),
				DroppedFlowRecords:     d.dropped(),
				CredentialRenewalError: d.renewalError(),
				SourceOverruns:         d.overruns(),
				OwnedTable:             d.ownedTable(ctx),
			}}}); err != nil {
				return fmt.Errorf("sync: sending heartbeat: %w", err)
			}
			if err := d.observeDesired(ctx, out, sess); err != nil {
				return err
			}
		case <-inventory.C:
			if err := d.sendInventory(out, "periodic"); err != nil {
				return err
			}
			if d.cfg.OnInventoryInterval != nil {
				d.cfg.OnInventoryInterval()
			}
		}
	}
}

// sendInventory collects and sends a fresh inventory snapshot.
func (d *Daemon) sendInventory(out *sender, trigger string) error {
	report := &nolateralv1.InventoryReport{}
	if d.cfg.Facts != nil {
		report.Facts = d.cfg.Facts()
	}
	if d.cfg.ListeningServices != nil {
		report.ListeningServices = d.cfg.ListeningServices()
	}
	if err := out.send(&nolateralv1.SyncRequest{Msg: &nolateralv1.SyncRequest_Inventory{Inventory: report}}); err != nil {
		return fmt.Errorf("sync: sending inventory: %w", err)
	}
	if d.cfg.LogInventory {
		d.log.Info("inventory report sent", "trigger", trigger, "listening_services", len(report.GetListeningServices()), "interfaces", len(report.GetFacts().GetInterfaces()))
	}
	return nil
}

func (d *Daemon) dropped() uint64 {
	if d.cfg.DroppedFlowRecords != nil {
		return d.cfg.DroppedFlowRecords()
	}
	return 0
}

func (d *Daemon) overruns() uint64 {
	if d.cfg.SourceOverruns != nil {
		return d.cfg.SourceOverruns()
	}
	return 0
}

func (d *Daemon) ownedTable(ctx context.Context) nolateralv1.OwnedTableState {
	if d.cfg.OwnedTable != nil {
		return d.cfg.OwnedTable(ctx)
	}
	return nolateralv1.OwnedTableState_OWNED_TABLE_STATE_UNSPECIFIED
}

func (d *Daemon) renewalError() string {
	if d.cfg.RenewalError != nil {
		return d.cfg.RenewalError()
	}
	return ""
}

func (d *Daemon) checkRenewal() {
	if d.cfg.CheckRenewal != nil {
		d.cfg.CheckRenewal()
	}
}

func (d *Daemon) uptime() time.Duration {
	if d.cfg.Uptime != nil {
		return d.cfg.Uptime()
	}
	return time.Since(d.started)
}

// newTicker returns a ticker for an interval in seconds; zero disables it
// (a ticker that never fires).
func newTicker(seconds uint32) *time.Ticker {
	if seconds == 0 {
		t := time.NewTicker(time.Hour)
		t.Stop()
		return t
	}
	return time.NewTicker(time.Duration(seconds) * time.Second)
}

// handle processes one server message.
func (d *Daemon) handle(ctx context.Context, out *sender, sess *session, msg *nolateralv1.SyncResponse) error {
	switch m := msg.GetMsg().(type) {
	case *nolateralv1.SyncResponse_DesiredUpdate:
		return d.handleDesired(ctx, out, sess, m.DesiredUpdate)
	case *nolateralv1.SyncResponse_Directive:
		switch m.Directive.GetDirective().(type) {
		case *nolateralv1.Directive_Reconnect:
			d.log.Info("control plane directed a reconnect")
			return ErrReconnectDirected
		case *nolateralv1.Directive_Reenroll:
			d.log.Error("control plane directed re-enrollment; this daemon cannot enroll itself")
			return ErrReenrollRequired
		default:
			d.log.Warn("ignoring unknown directive")
			return nil
		}
	case *nolateralv1.SyncResponse_HelloAck:
		return errors.New("sync: unexpected second HelloAck")
	default:
		d.log.Warn("ignoring empty sync message")
		return nil
	}
}
