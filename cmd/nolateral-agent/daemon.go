package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/nolateral/nolateral/internal/agent/collect"
	"github.com/nolateral/nolateral/internal/agent/collect/conntrack"
	"github.com/nolateral/nolateral/internal/agent/collect/nflog"
	"github.com/nolateral/nolateral/internal/agent/credential"
	"github.com/nolateral/nolateral/internal/agent/enforce"
	"github.com/nolateral/nolateral/internal/agent/enforce/nft"
	"github.com/nolateral/nolateral/internal/agent/inventory"
	"github.com/nolateral/nolateral/internal/agent/reconcile"
	agentsync "github.com/nolateral/nolateral/internal/agent/sync"
	"github.com/nolateral/nolateral/internal/cli"
	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

// runDaemon runs the agent: the sync stream with its apply loop into the
// owned nftables table, periodic inventory and heartbeats, the credential
// renewal timer, and the flow collection loop with its reporter. Before
// dialing the control plane it restores the desired state it persisted,
// from disk, so a restart or reboot changes nothing on the host (ADR-0011).
// An expired credential is never a reason to exit, at
// start or later: the daemon keeps enforcing from disk and keeps retrying
// renewal, which the control plane accepts within its renewal grace, and
// everything else resumes on the fresh credential (ADR-0016 as amended).
// It exits when the control plane directs re-enrollment, or when the host
// was enrolled again underneath it; it never enrolls itself. Exiting
// leaves the kernel rules in place; only `nolateral-agent down` removes
// them.
func runDaemon(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("nolateral-agent daemon", flag.ContinueOnError)
	server := fs.String("server", "", "control-plane address, host:port")
	stateDir := fs.String("state-dir", stateDirDefault(), "directory holding the key, credential, bundle, mark allocation, and persisted desired state")
	bufferRecords := fs.Int("flow-buffer-records", collect.DefaultBufferRecords, "flow records held in memory while the control plane is unreachable; the oldest are dropped beyond this")
	windowKeys := fs.Int("flow-window-keys", collect.DefaultWindowKeys, "distinct flow keys one open aggregation window holds; observations for new keys past it are dropped until the window closes, and the loss is recorded as an evidence gap")
	netlinkBuffer := fs.Int("flow-netlink-buffer", collect.DefaultNetlinkBuffer, "receive buffer, in bytes, of each flow source's netlink socket; a larger buffer rides out longer bursts before the kernel drops events, and every drop is recorded as an evidence gap. 0 keeps the kernel default")
	dumpMax := fs.Int("flow-dump-max", collect.DefaultBufferRecords, "connection-table entries processed from the dump at each conntrack subscribe, and connections tracked to count each once; entries past it are skipped and recorded as an evidence gap. Bounds processing, not the dump's peak memory")
	flowOutbound := fs.Bool("flow-outbound", false, "opt in to locally initiated conntrack visibility (requires controller support to report)")
	table := fs.String("nft-table", nft.DefaultTable, "name of the owned nftables table")
	nflogGroup := fs.Uint("nflog-group", uint(nft.DefaultNflogGroup), "netlink log group the terminal rule logs to")
	if err := cli.Parse(fs, args, 0); err != nil {
		return err
	}
	if *server == "" {
		return errors.New("--server is required")
	}
	if *netlinkBuffer < 0 {
		return errors.New("--flow-netlink-buffer must not be negative")
	}
	if *dumpMax <= 0 {
		return errors.New("--flow-dump-max must be positive")
	}
	if *windowKeys <= 0 {
		return errors.New("--flow-window-keys must be positive")
	}
	if *nflogGroup > 65535 {
		return errors.New("--nflog-group must be at most 65535")
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(log)
	return daemon(ctx, daemonOptions{
		server: *server, stateDir: *stateDir, bufferRecords: *bufferRecords, windowKeys: *windowKeys,
		netlinkBuffer: *netlinkBuffer, dumpMax: *dumpMax, table: *table, nflogGroup: uint16(*nflogGroup), log: log, outbound: *flowOutbound,
	})
}

// daemonOptions are the daemon's validated flags, and the seams a test
// substitutes for the host: the nft runner and the flow sources.
type daemonOptions struct {
	server, stateDir                                  string
	bufferRecords, windowKeys, netlinkBuffer, dumpMax int
	table                                             string
	nflogGroup                                        uint16
	log                                               *slog.Logger
	outbound bool
	// runner executes nft; the nft binary when nil.
	runner nft.Runner
	// sources replaces the flow sources (the connection tracker and the
	// terminal rule's log) when non-nil.
	sources collect.Source
	// connections is the connection-tracking table the reconciliation
	// pass reads and writes; the kernel's when nil.
	connections reconcile.Connections
}

// passWorkers bounds the targets running a reconciliation pass at once.
// This release programs one target.
const passWorkers = 2

// daemon runs the agent as runDaemon describes, from validated options.
func daemon(ctx context.Context, o daemonOptions) error {
	log := o.log

	holder, err := credential.LoadHolder(credential.Store{Dir: o.stateDir})
	if err != nil {
		return err
	}
	leaf := holder.Leaf()
	log.Info("agent starting", "version", version, "server", o.server, "credential_expires", leaf.NotAfter)
	if !time.Now().Before(leaf.NotAfter) {
		log.Warn("the stored credential has expired; enforcing from the persisted desired state and retrying renewal until it succeeds", "expired_at", leaf.NotAfter)
	}

	gaps := &collect.Gaps{Log: log.With("loop", "collect")}
	enf := restoreEnforcement(ctx, o, gaps)

	renewer := &credential.Renewer{Holder: holder, Server: o.server, Log: log.With("loop", "renew")}

	// Collection: conntrack events classified by connection mark, log
	// events from the terminal rule, aggregated per window, buffered,
	// reported on a connection of their own so telemetry never shares the
	// sync stream's fate (ADR-0015).
	buffer := collect.NewBuffer(o.bufferRecords)
	buffer.Gaps = gaps
	sources := o.sources
	if sources == nil {
		sources = collect.Sources{
			&conntrack.Source{Log: log.With("loop", "collect"), Classify: enf.rec.Classify, Gaps: gaps, ReadBuffer: o.netlinkBuffer, DumpMax: o.dumpMax, Outbound: o.outbound},
			&nflog.Source{Group: o.nflogGroup, Decide: enf.rec.TerminalDecision, Log: log.With("loop", "collect"), Gaps: gaps, ReadBuffer: o.netlinkBuffer},
		}
	}
	collector := &collect.Collector{
		Source:     sources,
		Buffer:     buffer,
		Gaps:       gaps,
		WindowKeys: o.windowKeys,
		Log:        log.With("loop", "collect"),
	}
	reporter := &collect.Reporter{
		Buffer: buffer,
		Gaps:   gaps,
		Dial: func(ctx context.Context) (nolateralv1.AgentServiceClient, io.Closer, error) {
			return agentsync.DialGRPC(ctx, o.server, holder)
		},
		Log: log.With("loop", "report"),
	}

	daemon := agentsync.New(agentsync.Config{
		Server:             o.server,
		Holder:             holder,
		Desired:            enf.host,
		AgentVersion:       version,
		Facts:              inventory.Facts,
		ListeningServices:  inventory.ListeningServices,
		DroppedFlowRecords: buffer.Dropped,
		SourceOverruns:     gaps.Overruns,
		RenewalError:       renewer.LastError,
		CheckRenewal:       renewer.Check,
		OwnedTable:         enf.presence.Check,
		// The promotion estimate is counted at the inventory interval
		// while a direction is simulated (ADR-0024 decision 12).
		OnInventoryInterval: enf.host.ScheduleEstimates,
		OnSyncConfig: func(cfg *nolateralv1.SyncConfig) {
			collector.SetConfig(cfg)
			reporter.SetConfig(cfg)
		},
		Log: log.With("loop", "sync"),
	})

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errc := make(chan error, 2)
	go func() { errc <- daemon.Run(ctx) }()
	go enf.host.RunPasses(ctx)
	go func() { errc <- renewer.Run(ctx) }()
	// The collection loops return only when ctx ends; a failing source
	// is restarted inside them and reported, never fatal.
	go func() { _ = collector.Run(ctx) }()
	go func() { _ = reporter.Run(ctx) }()
	select {
	case <-ctx.Done():
		log.Info("agent stopping; the kernel rules stay in place (nolateral-agent down removes them)")
		return nil
	case err := <-errc:
		return err
	}
}

// features are the required features this agent implements, by name: the
// one list the agent knows, which the reconciler checks every desired
// state against, persisted state included (ADR-0024 decision 14). This
// release implements none.
var features []string

// enforcement is the agent's desired-state path into the owned table, its
// one reconciler for the host's network namespace, and the presence check
// every heartbeat carries.
type enforcement struct {
	host     *reconcile.Host
	rec      *reconcile.Reconciler
	presence *enforce.Presence
}

// restoreEnforcement builds the desired-state path and restores the
// persisted desired state before anything is dialed (ADR-0011). Desired
// state that cannot be loaded (corrupt, of a newer format or of an
// earlier one) loads nothing, leaves the kernel as it is and is reported;
// with no table in the kernel the heartbeat then reports the owned table
// absent, and nothing is installed in its place (ADR-0024 decision 8).
// Nothing of an earlier release is read (ADR-0025 decision 2).
func restoreEnforcement(ctx context.Context, o daemonOptions, gaps *collect.Gaps) *enforcement {
	log := o.log
	runner := o.runner
	if runner == nil {
		runner = nft.ExecRunner{}
	}
	if o.connections == nil {
		o.connections = &conntrack.Table{}
	}
	e := &enforcement{}
	// What the sources, the open window, and the buffer know they lost is
	// recorded as evidence gaps and shipped with the windows; so is the
	// time the owned table is gone from the kernel, which every heartbeat
	// reads and reports (issue #64).
	e.presence = &enforce.Presence{
		Probe:     func(ctx context.Context) (bool, error) { return nft.TablePresent(ctx, runner, o.table) },
		Installed: func() bool { return e.host.Expected() },
		Removed:   func(since time.Time) { gaps.Open(collect.GapNoSource, collect.GapTableRemoved, since) },
		Restored:  func(at time.Time) { gaps.Close(collect.GapNoSource, at) },
		Log:       log.With("loop", "sync"),
	}
	e.rec = reconcile.New(reconcile.Config{
		Target: reconcile.HostTarget, Runner: runner,
		File:      reconcile.File{Path: reconcile.FilePath(o.stateDir, reconcile.HostTarget)},
		MarksPath: nft.MarksPath(o.stateDir),
		Table:     o.table, NflogGroup: o.nflogGroup, Features: features,
		// The earlier release's table goes once the owned table is
		// installed, never before, and only when it is recognized as
		// that release's own; another table of its name stays.
		EarlierTable: nft.EarlierTable,
		OnApplied:    e.presence.MarkInstalled,
		Log:          log.With("loop", "reconcile"),
		// The reconciliation pass over tracked connections after a
		// restrictive change (ADR-0024 decision 11): one worker per target
		// from a bounded pool, its pending work recorded beside the
		// desired state.
		Connections: o.connections,
		PendingPath: reconcile.PendingPath(o.stateDir, reconcile.HostTarget),
		Pool:        reconcile.NewPool(passWorkers),
	})
	e.host = reconcile.NewHost(e.rec)

	if err := e.host.Restore(ctx); err != nil {
		log.Error("PERSISTED DESIRED STATE NOT RESTORED; loading nothing from it, the kernel keeps whatever it holds until the control plane sends a snapshot", "error", err)
	} else if e.host.Expected() {
		e.presence.MarkInstalled(time.Now())
	} else {
		log.Info("no persisted desired state; the host stays as it is until the first snapshot")
	}
	return e
}
