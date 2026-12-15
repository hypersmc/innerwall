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
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"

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
	if err := cli.Parse(fs, args, 0); err != nil {
		return err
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

	log.Warn("experimental Windows discovery agent: no policy enforcement or flow collection")
	renewer := &credential.Renewer{Holder: holder, Server: *server, Log: log}
	d := agentsync.New(agentsync.Config{
		Server: *server, Holder: holder, Desired: &discoveryOnly{},
		AgentVersion: version,
		Capabilities: []string{"windows-discovery-preview", "windows-listening-services"},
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
	errc := make(chan error, 2)
	go func() { errc <- d.Run(ctx) }()
	go func() { errc <- renewer.Run(ctx) }()
	if ready != nil {
		ready()
	}
	var result error
	select {
	case <-ctx.Done():
		cancel()
		<-errc
		<-errc
	case result = <-errc:
		cancel()
		<-errc
	}
	return result
}
