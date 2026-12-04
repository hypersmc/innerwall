package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	"github.com/innerwall-dev/innerwall/internal/agent/reconcile"
	"github.com/innerwall-dev/innerwall/internal/cli"
)

// runDown is the local kill switch (ADR-0011): it deletes the owned
// nftables table and nothing else, without the control plane. Root on the
// host outranks the platform, and the command says exactly what it did
// and what happens next.
func runDown(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("innerwall-agent down", flag.ContinueOnError)
	stateDir := fs.String("state-dir", stateDirDefault(), "directory holding the persisted desired state")
	table := fs.String("nft-table", nft.DefaultTable, "name of the owned nftables table")
	if err := cli.Parse(fs, args, 0); err != nil {
		return err
	}
	if err := nft.Teardown(ctx, nil, nft.Options{Table: *table}); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "ENFORCEMENT REMOVED FROM THIS HOST.\n")
	fmt.Fprintf(os.Stderr, "The owned nftables table %q was deleted. This agent no longer evaluates or drops any inbound connection; every other firewall table on the host is untouched.\n", *table)
	held, err := reconcile.File{Path: reconcile.FilePath(*stateDir, reconcile.HostTarget)}.Load()
	switch {
	case err != nil:
		fmt.Fprintf(os.Stderr, "The persisted desired state could not be read (%v); a running or restarted daemon installs the next snapshot it receives.\n", err)
	case held == nil:
		fmt.Fprintf(os.Stderr, "No persisted desired state is on disk; a running or restarted daemon installs the next snapshot it receives.\n")
	default:
		fmt.Fprintf(os.Stderr, "The persisted desired state (%s mode) stays on disk: the next daemon start installs it again, and a daemon that is still running reinstalls it at its next convergence. Until then a running daemon reports the table gone on its next heartbeat, and the control plane shows enforcement removed on this host. To keep enforcement off, stop the daemon too.\n",
			strings.ToLower(strings.TrimPrefix(held.Desired.Mode.String(), "ENFORCEMENT_MODE_")))
	}
	return nil
}
