package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/innerwall-dev/innerwall/internal/agent/collect"
	"github.com/innerwall-dev/innerwall/internal/agent/collect/conntrack"
	"github.com/innerwall-dev/innerwall/internal/agent/collect/nflog"
	"github.com/innerwall-dev/innerwall/internal/agent/credential"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	"github.com/innerwall-dev/innerwall/internal/agent/inventory"
	"github.com/innerwall-dev/innerwall/internal/agent/reconcile"
	agentsync "github.com/innerwall-dev/innerwall/internal/agent/sync"
	"github.com/innerwall-dev/innerwall/internal/cli"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// runDaemon runs the agent: the sync stream with its apply loop into the
// owned nftables table, periodic inventory and heartbeats, the credential
// renewal timer, and the flow collection loop with its reporter. Before
// dialing the control plane it restores what it persisted, from disk: the
// desired state it holds, or the policy it last acknowledged, so a
// restart or reboot changes nothing on the host (ADR-0011). An expired credential is never a reason to exit, at
// start or later: the daemon keeps enforcing from disk and keeps retrying
// renewal, which the control plane accepts within its renewal grace, and
// everything else resumes on the fresh credential (ADR-0016 as amended).
// It exits when the control plane directs re-enrollment, or when the host
// was enrolled again underneath it; it never enrolls itself. Exiting
// leaves the kernel rules in place; only `innerwall-agent down` removes
// them.
func runDaemon(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("innerwall-agent daemon", flag.ContinueOnError)
	server := fs.String("server", "", "control-plane address, host:port")
	stateDir := fs.String("state-dir", stateDirDefault(), "directory holding the key, credential, bundle, and last applied policy")
	bufferRecords := fs.Int("flow-buffer-records", collect.DefaultBufferRecords, "flow records held in memory while the control plane is unreachable; the oldest are dropped beyond this")
	windowKeys := fs.Int("flow-window-keys", collect.DefaultWindowKeys, "distinct flow keys one open aggregation window holds; observations for new keys past it are dropped until the window closes, and the loss is recorded as an evidence gap")
	netlinkBuffer := fs.Int("flow-netlink-buffer", collect.DefaultNetlinkBuffer, "receive buffer, in bytes, of each flow source's netlink socket; a larger buffer rides out longer bursts before the kernel drops events, and every drop is recorded as an evidence gap. 0 keeps the kernel default")
	dumpMax := fs.Int("flow-dump-max", collect.DefaultBufferRecords, "connection-table entries processed from the dump at each conntrack subscribe, and connections tracked to count each once; entries past it are skipped and recorded as an evidence gap. Bounds processing, not the dump's peak memory")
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
		netlinkBuffer: *netlinkBuffer, dumpMax: *dumpMax, table: *table, nflogGroup: uint16(*nflogGroup), log: log,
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
	// runner executes nft; the nft binary when nil.
	runner nft.Runner
	// sources replaces the flow sources (the connection tracker and the
	// terminal rule's log) when non-nil.
	sources collect.Source
}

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
		log.Warn("the stored credential has expired; enforcing from the persisted policy and retrying renewal until it succeeds", "expired_at", leaf.NotAfter)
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
			&conntrack.Source{Log: log.With("loop", "collect"), Classify: enf.classify, Gaps: gaps, ReadBuffer: o.netlinkBuffer, DumpMax: o.dumpMax},
			&nflog.Source{Group: o.nflogGroup, Decide: enf.terminalDecision, Log: log.With("loop", "collect"), Gaps: gaps, ReadBuffer: o.netlinkBuffer},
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
		Dial: func(ctx context.Context) (innerwallv1.AgentServiceClient, io.Closer, error) {
			return agentsync.DialGRPC(ctx, o.server, holder)
		},
		Log: log.With("loop", "report"),
	}

	daemon := agentsync.New(agentsync.Config{
		Server:             o.server,
		Holder:             holder,
		Store:              enforce.Watched{PolicyStore: enf.store, Presence: enf.presence},
		Desired:            enf.host,
		Gate:               enf.gate,
		ReleasePolicy:      enforce.PolicyFile{Path: enforce.PolicyPath(o.stateDir)}.Remove,
		TakePolicy:         enf.store.Load,
		AgentVersion:       version,
		Facts:              inventory.Facts,
		ListeningServices:  inventory.ListeningServices,
		DroppedFlowRecords: buffer.Dropped,
		SourceOverruns:     gaps.Overruns,
		RenewalError:       renewer.LastError,
		CheckRenewal:       renewer.Check,
		OwnedTable:         enf.presence.Check,
		OnSyncConfig: func(cfg *innerwallv1.SyncConfig) {
			collector.SetConfig(cfg)
			reporter.SetConfig(cfg)
		},
		Log: log.With("loop", "sync"),
	})

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errc := make(chan error, 2)
	go func() { errc <- daemon.Run(ctx) }()
	go func() { errc <- renewer.Run(ctx) }()
	// The collection loops return only when ctx ends; a failing source
	// is restarted inside them and reported, never fatal.
	go func() { _ = collector.Run(ctx) }()
	go func() { _ = reporter.Run(ctx) }()
	select {
	case <-ctx.Done():
		log.Info("agent stopping; the kernel rules stay in place (innerwall-agent down removes them)")
		return nil
	case err := <-errc:
		return err
	}
}

// enforcement is the agent's two paths into the owned table and what
// decides between them: the per-workload policy store, the desired-state
// path with its one reconciler for the host's network namespace, the gate
// that lets exactly one of them write the kernel, and the presence check
// every heartbeat carries.
type enforcement struct {
	store    *nft.Store
	host     *reconcile.Host
	rec      *reconcile.Reconciler
	gate     *enforce.Gate
	presence *enforce.Presence
}

// restoreEnforcement builds both paths and restores the one whose state
// is persisted, before anything is dialed (ADR-0011): persisted desired
// state when a desired-state file is on disk, the persisted policy
// otherwise. That path takes the gate. Desired state that cannot be
// loaded (corrupt, of a newer format or of an earlier one) loads nothing,
// leaves the kernel as it is and is reported; with no table in the kernel
// the heartbeat then reports the owned table absent, and nothing is
// installed in its place (ADR-0024 decision 8). A corrupt policy file is
// handled as before: nothing applied from it, the kernel keeps its rules
// until the next snapshot.
func restoreEnforcement(ctx context.Context, o daemonOptions, gaps *collect.Gaps) *enforcement {
	log := o.log
	runner := o.runner
	if runner == nil {
		runner = nft.ExecRunner{}
	}
	e := &enforcement{gate: &enforce.Gate{}}
	e.store = nft.New(nft.Config{Runner: nft.GatedRunner{Runner: runner, Gate: e.gate, Writer: enforce.WriterPolicy},
		StateDir: o.stateDir, Table: o.table, NflogGroup: o.nflogGroup, Log: log.With("loop", "reconcile")})
	e.rec = reconcile.New(reconcile.Config{
		Target: reconcile.HostTarget, Runner: nft.GatedRunner{Runner: runner, Gate: e.gate, Writer: enforce.WriterDesired},
		File: reconcile.File{Path: reconcile.FilePath(o.stateDir, reconcile.HostTarget)}, MarksPath: nft.MarksPath(o.stateDir),
		Table: o.table, NflogGroup: o.nflogGroup, Log: log.With("loop", "reconcile"),
	})
	e.host = reconcile.NewHost(e.rec)
	// What the sources, the open window, and the buffer know they lost is
	// recorded as evidence gaps and shipped with the windows; so is the
	// time the owned table is gone from the kernel, which every heartbeat
	// reads and reports (issue #64).
	e.presence = &enforce.Presence{
		Probe:     e.store.TablePresent,
		Installed: func() bool { return e.store.Current() != nil || e.host.Expected() },
		Removed:   func(since time.Time) { gaps.Open(collect.GapNoSource, collect.GapTableRemoved, since) },
		Restored:  func(at time.Time) { gaps.Close(collect.GapNoSource, at) },
		Log:       log.With("loop", "sync"),
	}

	if e.host.Persisted() {
		e.gate.Hand(enforce.WriterDesired)
		if err := e.host.Restore(ctx); err != nil {
			log.Error("PERSISTED DESIRED STATE NOT RESTORED; loading nothing from it, the kernel keeps whatever it holds until the control plane sends a snapshot", "error", err)
		} else {
			e.presence.MarkInstalled(time.Now())
		}
		return e
	}

	// The per-workload policy: re-applied before anything is dialed. A
	// failed re-apply is reported and the daemon carries on: the next
	// snapshot from the control plane is the retry, and it is acknowledged
	// FAILED if the kernel still refuses.
	if err := e.store.Load(); err != nil {
		if errors.Is(err, enforce.ErrCorruptPolicyFile) {
			log.Error("PERSISTED POLICY IS CORRUPT; applying nothing from it, the kernel keeps its current rules until the control plane sends a snapshot", "error", err)
		} else {
			log.Error("reading persisted policy", "error", err)
		}
	} else if cur := e.store.Current(); cur != nil {
		e.gate.Hand(enforce.WriterPolicy)
		if err := e.store.Restore(ctx); err != nil {
			log.Error("re-applying persisted policy failed; the kernel keeps its current rules", "version", cur.GetVersion(), "error", err)
		} else {
			e.presence.MarkInstalled(time.Now())
		}
	} else {
		log.Info("no persisted policy; the host stays as it is until the first snapshot")
	}
	return e
}

// classify attributes a connection mark through the allocation of the
// path that holds the kernel.
func (e *enforcement) classify(mark uint32) (innerwallv1.PolicyDecision, string) {
	if e.gate.Holder() == enforce.WriterDesired {
		return e.rec.Classify(mark)
	}
	return e.store.Classify(mark)
}

// terminalDecision is what a logged packet means under the mode the path
// holding the kernel installed.
func (e *enforcement) terminalDecision() innerwallv1.PolicyDecision {
	if e.gate.Holder() == enforce.WriterDesired {
		return e.rec.TerminalDecision()
	}
	return e.store.TerminalDecision()
}
