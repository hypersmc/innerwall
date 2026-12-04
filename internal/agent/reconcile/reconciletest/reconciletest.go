// Package reconciletest builds the agent's desired-state path over a fake
// kernel, for tests that run a real agent daemon against a control plane
// without touching the host's firewall.
package reconciletest

import (
	"io"
	"log/slog"

	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft/nfttest"
	"github.com/innerwall-dev/innerwall/internal/agent/reconcile"
)

// NewHost returns the desired-state path for the host target, persisting
// to dir and writing the fake kernel it returns.
func NewHost(dir string) (*reconcile.Host, *nfttest.Kernel) {
	k := &nfttest.Kernel{}
	r := reconcile.New(reconcile.Config{
		Target: reconcile.HostTarget, Runner: k,
		File:      reconcile.File{Path: reconcile.FilePath(dir, reconcile.HostTarget)},
		MarksPath: nft.MarksPath(dir),
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return reconcile.NewHost(r), k
}
