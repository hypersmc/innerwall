//go:build !linux

// Package conntrack observes inbound connections through the kernel's
// connection tracking events. Only Linux is supported in v1; on any other
// host the source reports that it cannot observe.
package conntrack

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"

	"github.com/nolateral/nolateral/internal/agent/collect"
	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

// Source is the conntrack event source; unsupported on this host.
type Source struct {
	Log            *slog.Logger
	Classify       func(mark uint32) (nolateralv1.PolicyDecision, string)
	LocalAddresses func() []netip.Addr
	Gaps           *collect.Gaps
	ReadBuffer     int
	DumpMax        int
	Outbound       bool
}

var _ collect.Source = (*Source)(nil)

// Run implements collect.Source.
func (s *Source) Run(context.Context, func(collect.Observation)) error {
	return errors.New("conntrack: flow observation is supported on Linux only")
}

// Table is the connection-tracking table; unsupported on this host.
type Table struct{}

var errUnsupported = errors.New("conntrack: connection tracking is supported on Linux only")

// List is unsupported on this host.
func (*Table) List(context.Context, uint32, uint32) ([]Conn, error) { return nil, errUnsupported }

// SetMark is unsupported on this host.
func (*Table) SetMark(context.Context, Conn, uint32, uint32) error { return errUnsupported }

// Delete is unsupported on this host.
func (*Table) Delete(context.Context, Conn) error { return errUnsupported }

// Close does nothing on this host.
func (*Table) Close() error { return nil }
