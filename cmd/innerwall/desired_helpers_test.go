package main

import (
	"testing"

	"github.com/innerwall-dev/innerwall/internal/agent/reconcile"
	"github.com/innerwall-dev/innerwall/internal/agent/reconcile/reconciletest"
)

// testDesiredPath is a real agent's desired-state path over a fake kernel.
func testDesiredPath(t *testing.T) *reconcile.Host {
	t.Helper()
	h, _ := reconciletest.NewHost(t.TempDir())
	return h
}
