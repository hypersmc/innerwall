//go:build windows

// Experimental discovery-only Windows agent. It deliberately refuses all
// policy updates until a native Windows enforcement backend exists.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/nolateral/nolateral/internal/agent/collect"

	"github.com/nolateral/nolateral/internal/agent/credential"
	agentsync "github.com/nolateral/nolateral/internal/agent/sync"
	"github.com/nolateral/nolateral/internal/buildinfo"
	"github.com/nolateral/nolateral/internal/cli"
	v1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
	"golang.org/x/sys/windows/svc/eventlog"
)

var version = buildinfo.Version() + "-windows-preview"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "nolateral-agent-windows:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: nolateral-agent-windows <enroll|renew|daemon|service|register-event-source|inventory|version> [flags]; discovery only")
	}
	switch args[0] {
	case "enroll":
		return runEnroll(ctx, args[1:])
	case "renew":
		return runRenew(ctx, args[1:])
	case "daemon":
		return runDaemon(ctx, args[1:])
	case "service":
		return runService(args[1:])
	case "register-event-source":
		if len(args) != 1 {
			return errors.New("register-event-source takes no arguments")
		}
		return eventlog.InstallAsEventCreate(serviceName, eventlog.Error|eventlog.Warning|eventlog.Info)
	case "inventory":
		if len(args) != 1 {
			return errors.New("inventory takes no arguments")
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			Facts *v1.HostFacts `json:"facts"`
			ListeningServices []*v1.ListeningService `json:"listening_services"`
		}{windowsFacts(), windowsListeningServices(slog.Default())})
	case "version":
		fmt.Println(version)
		return nil
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

// A lab administrator must provision a private directory before enrollment.
// Do not silently use the working directory or a Unix-style default path.
func requireStateDir(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("state-dir must be an absolute, administrator-provisioned private directory")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("state-dir must exist before starting: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("state-dir must be a real directory, not a symbolic link")
	}
	return nil
}

func runDaemon(ctx context.Context, args []string) error {
	return runDaemonWithLogger(ctx, args, slog.New(slog.NewTextHandler(os.Stderr, nil)), nil)
}

func runDaemonWithLogger(ctx context.Context, args []string, log *slog.Logger, ready func()) error {
	fs := flag.NewFlagSet("nolateral-agent-windows daemon", flag.ContinueOnError)
	server := fs.String("server", "", "control-plane address, host:port")
	stateDir := fs.String("state-dir", stateDirDefault(), "pre-provisioned private credential directory")
	flowETW := fs.Bool("windows-flow-etw", false, "opt in to experimental native ETW TCP visibility")
	flowOutbound := fs.Bool("windows-flow-outbound", false, "opt in to outbound ETW TCP observations when controller supports them")
	flowUDP := fs.Bool("windows-flow-udp", false, "opt in to experimental first-observed UDP conversation visibility")
	udpPorts := fs.String("windows-udp-inbound-ports", "", "comma-separated approved local UDP service ports for inbound inference")
	legacyAudit := fs.Bool("windows-flow-audit", false, "removed; use --windows-flow-etw instead")
	if err := cli.Parse(fs, args, 0); err != nil {
		return err
	}
	if *flowOutbound && !*flowETW {
		return errors.New("--windows-flow-outbound requires --windows-flow-etw")
	}
	if *flowUDP && !*flowETW {
		return errors.New("--windows-flow-udp requires --windows-flow-etw")
	}
	if *udpPorts != "" && !*flowUDP {
		return errors.New("--windows-udp-inbound-ports requires --windows-flow-udp")
	}
	inboundPorts, err := parseUDPPorts(*udpPorts)
	if err != nil { return err }
	if *legacyAudit {
		return errors.New("Windows audit collection is retired; use --windows-flow-etw instead")
	}
	if *server == "" {
		return errors.New("--server is required")
	}
	if err := requireStateDir(*stateDir); err != nil {
		return err
	}
	holder, err := credential.LoadHolder(credential.Store{Dir: *stateDir})
	if err != nil {
		return err
	}

	log.Warn("experimental Windows discovery agent: no policy enforcement", "flow_etw", *flowETW)
	renewer := &credential.Renewer{Holder: holder, Server: *server, Log: log}
	var outboundEnabled atomic.Bool
	var collector *collect.Collector
	var reporter *collect.Reporter
	capabilities := []string{"windows-discovery-preview", "windows-listening-services"}
	var dropped, overruns func() uint64
	if *flowETW {
		gaps := &collect.Gaps{Log: log}
		gaps.Open(collect.GapWindowsETW, collect.GapSourceRestart, time.Now())
		buffer := collect.NewBuffer(collect.DefaultBufferRecords)
		buffer.Gaps = gaps
		collector = &collect.Collector{Source: &windowsETWSource{log: log, gaps: gaps, outboundEnabled: &outboundEnabled, udpEnabled:*flowUDP, udpInboundPorts:inboundPorts}, Buffer: buffer, Gaps: gaps, Log: log, WaitForSourceOnShutdown: true}
		reporter = &collect.Reporter{Buffer: buffer, Gaps: gaps, Log: log, Dial: func(ctx context.Context) (v1.AgentServiceClient, io.Closer, error) {
			return agentsync.DialGRPC(ctx, *server, holder)
		}}
		dropped, overruns = buffer.Dropped, gaps.Overruns
		capabilities = append(capabilities, "windows-etw-tcp-preview")
		if *flowOutbound { capabilities = append(capabilities, "windows-etw-outbound-preview") }
		if *flowUDP { capabilities = append(capabilities, "windows-etw-udp-preview") }
	}
	d := agentsync.New(agentsync.Config{
		Server: *server, Holder: holder, Desired: &discoveryOnly{},
		AgentVersion: version,
		Capabilities: capabilities,
		DroppedFlowRecords: dropped,
		SourceOverruns: overruns,
		OnOutboundVisibility: func(supported bool) {
			enabled := supported && *flowOutbound
			if outboundEnabled.Swap(enabled) != enabled || *flowOutbound {
				log.Info("Windows outbound visibility negotiation", "controller_support", supported, "enabled", enabled)
			}
		},
		OnSyncConfig: func(cfg *v1.SyncConfig) {
			if collector != nil {
				collector.SetConfig(cfg)
				reporter.SetConfig(cfg)
			}
		},
		Facts: windowsFacts,
		InitialInventory: true,
		LogInventory: true,
		ListeningServices: func() []*v1.ListeningService {
			return windowsListeningServices(log)
		},
		OwnedTable: func(context.Context) v1.OwnedTableState {
			return v1.OwnedTableState_OWNED_TABLE_STATE_ABSENT
		},
		RenewalError: renewer.LastError,
		CheckRenewal: renewer.Check,
		Log: log,
	})
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errCount := 2
	if collector != nil {
		errCount += 2
	}
	errc := make(chan error, errCount)
	go func() { errc <- d.Run(ctx) }()
	go func() { errc <- renewer.Run(ctx) }()
	if collector != nil {
		go func() { errc <- collector.Run(ctx) }()
		go func() { errc <- reporter.Run(ctx) }()
	}
	if ready != nil {
		ready()
	}
	var result error
	select {
	case <-ctx.Done():
	case result = <-errc:
		errCount--
	}
	cancel()
	for i := 0; i < errCount; i++ {
		<-errc
	}
	return result
}
