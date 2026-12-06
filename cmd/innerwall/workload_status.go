package main

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/policy"
	"github.com/innerwall-dev/innerwall/internal/readmodel"
	"github.com/innerwall-dev/innerwall/internal/registry"
)

// printWorkloadStatus writes one workload as `innerwall workload status`
// shows it, from the read model's workload: the object the operator
// surface's workload read encodes. Every state word (the sync state, the
// activation state, a mode, a refusal's kind) is the read model's name,
// the one the surface sends and the console shows (ADR-0024 decision 16).
func printWorkloadStatus(out io.Writer, wl *readmodel.Workload, now time.Time) {
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(out, format, a...) }
	p("workload        %s\n", wl.ID)
	p("hostname        %s\n", wl.Hostname)
	p("labels          %s\n", labelString(wl.Labels))
	p("mode            %s\n", policy.ModeName(wl.Mode))
	if wl.Lifecycle == readmodel.LifecycleRetired && wl.RetiredAt != nil {
		p("lifecycle       RETIRED at %s: its credential is refused and it renders nothing; the record stays\n", wl.RetiredAt.UTC().Format(time.RFC3339))
	} else {
		p("lifecycle       active\n")
	}
	p("sync state      %s\n", readmodel.SyncStateName(wl.Sync.State))
	switch wl.Health.OwnedTable {
	case innerwallv1.OwnedTableState_OWNED_TABLE_STATE_ABSENT:
		p("owned table     ABSENT since %s: enforcement removed on the host, nothing is enforced or observed\n", ago(wl.Health.OwnedTableAbsentSince, now))
	case innerwallv1.OwnedTableState_OWNED_TABLE_STATE_PRESENT, innerwallv1.OwnedTableState_OWNED_TABLE_STATE_UNSPECIFIED:
		p("owned table     %s\n", readmodel.OwnedTableStateName(wl.Health.OwnedTable))
	default:
		p("owned table     %s\n", readmodel.OwnedTableStateName(wl.Health.OwnedTable))
	}
	if wl.Sync.Error != "" {
		p("sync error      %s\n", wl.Sync.Error)
	}
	if r := wl.Sync.Refusal; r != nil {
		p("refusal         %s since %s%s\n", readmodel.RefusalName(r.Kind), r.At.UTC().Format(time.RFC3339), refusalDetail(r))
	}
	printDirection(out, "inbound", &wl.Sync.Inbound, now)
	p("last seen       %s (control channel)\n", ago(wl.Health.LastSeenAt, now))
	p("last flow report %s\n", ago(wl.Health.LastFlowReportAt, now))
	p("last snapshot   %s\n", ago(wl.Sync.LastSnapshotSentAt, now))
	p("last report     %s (effective state)\n", ago(wl.Sync.LastAckedAt, now))
	p("apply failed    %s\n", ago(wl.Sync.LastApplyFailedAt, now))
	p("enrolled        %s\n", wl.EnrolledAt.UTC().Format(time.RFC3339))
	p("credential      expires %s\n", wl.Health.Credential.ExpiresAt.UTC().Format(time.RFC3339))
	if l := wl.Health.Credential.LastLateRenewal; l != nil {
		p("renewed late    %s, %s after the credential expired\n", ago(&l.RenewedAt, now), l.RenewedAt.Sub(l.ExpiredAt).Round(time.Second))
	}
	p("agent           %s\n", wl.Agent.Version)
	p("dropped flows   %d\n", wl.Health.DroppedFlowRecords)
	p("overruns        %d\n", wl.Health.SourceOverruns)
	if c := wl.Health.ClockSkew; c != nil {
		state := "current"
		if !c.Current {
			state = "since back within tolerance"
		}
		p("clock skew      %s, agent minus control plane, last skewed report %s; %s\n", c.Offset.Round(time.Second), ago(&c.ObservedAt, now), state)
	}
	if e := wl.Health.Credential.LastError; e != "" {
		p("renewal error   %s\n", e)
	}
	addrs := make([]string, 0, len(wl.Addresses))
	for _, a := range wl.Addresses {
		addrs = append(addrs, a.String())
	}
	p("addresses       %s\n", strings.Join(addrs, " "))
	if os := wl.Facts.GetOs(); os != nil {
		p("os              %s %s %s (%s, %s)\n", os.GetFamily(), os.GetName(), os.GetVersion(), os.GetKernelVersion(), os.GetArchitecture())
	}
	if len(wl.ListeningServices) > 0 {
		p("listening\n")
		for _, s := range wl.ListeningServices {
			p("  %s/%d  %s %s\n", policy.ProtocolName(s.Protocol), s.Port, s.ProcessName, s.ProcessPath)
		}
	}
}

// refusalDetail is what a refusal names: both contract versions for a
// contract version refusal, the unknown features for an incompatible
// policy.
func refusalDetail(r *registry.SyncRefusal) string {
	switch r.Kind {
	case registry.RefusalContractVersion:
		return fmt.Sprintf(": the agent speaks contract version %d, the control plane %d", r.AgentContract, r.ControlPlaneContract)
	case registry.RefusalIncompatible:
		return ": requires features the agent does not know (" + strings.Join(r.Features, ", ") + ")"
	default:
		return ""
	}
}

// printDirection writes one direction's desired state against its
// effective state, the sets it waits for named with what they hold.
func printDirection(out io.Writer, name string, d *readmodel.DirectionSync, now time.Time) {
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(out, format, a...) }
	label := fmt.Sprintf("%-16s", name)
	pad := strings.Repeat(" ", 16)
	if ds := d.Desired; ds != nil {
		at := ds.RenderedAt
		p("%sdesired    revision %d, %s, rendered %s\n", label, ds.Revision, policy.ModeName(ds.Mode), ago(&at, now))
	} else {
		p("%sdesired    none rendered\n", label)
	}
	printEstimate(out, pad, d.PromotionEstimate, now)
	e := d.Effective
	if e == nil {
		p("%seffective  none reported\n", pad)
		return
	}
	at := e.ReportedAt
	if e.Revision == 0 {
		p("%seffective  no revision enforced (reported %s)\n", pad, ago(&at, now))
	} else {
		p("%seffective  revision %d, %s, activated %s (reported %s)\n", pad, e.Revision, policy.ModeName(e.Mode), ago(e.ActivatedAt, now), ago(&at, now))
	}
	if e.Reason != "" {
		p("%sactivation %s: %s\n", pad, e.Activation, e.Reason)
	} else {
		p("%sactivation %s\n", pad, e.Activation)
	}
	p("%sagent holds revision %d\n", pad, e.HeldRevision)
	for _, b := range e.SetsBehindFloor {
		p("%swaiting for set %s (%s): needs generation %d, holds %d\n", pad, shortID(b.SetID), setPeersText(b.Peers), b.Floor, b.HeldGeneration)
	}
	for _, seg := range e.MissingSegmentIDs {
		p("%swaiting for segment %s\n", pad, shortID(seg))
	}
	printReconciliation(out, pad, d.Reconciliation, now)
}

// printReconciliation writes a direction's reconciliation pass in the
// read model's words: its state, the revision it ran against, when it
// ran and for how long, why it is incomplete, and its counts by name. The
// pass is reported apart from activation and never changes the sync
// state; it is best effort, so nothing here says that sessions ended
// (ADR-0024 decisions 11, 16).
func printReconciliation(out io.Writer, pad string, r *readmodel.Reconciliation, now time.Time) {
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(out, format, a...) }
	if r == nil {
		p("%sreconciliation none reported\n", pad)
		return
	}
	line := fmt.Sprintf("%sreconciliation %s against revision %d", pad, r.State, r.Revision)
	switch {
	case r.FinishedAt != nil:
		line += ", finished " + ago(r.FinishedAt, now)
		if d, ok := r.Duration(); ok {
			line += ", took " + durationText(d.Milliseconds())
		}
	case r.StartedAt != nil:
		line += ", started " + ago(r.StartedAt, now)
	}
	if r.Reason != "" {
		line += ": " + r.Reason
	}
	p("%s\n", line)
	switch r.State {
	case readmodel.ReconciliationPending:
		p("%s  connections already open continue until the pass runs\n", pad)
	case readmodel.ReconciliationComplete, readmodel.ReconciliationIncomplete:
		if r.FinishedAt != nil {
			p("%s  %s\n", pad, countsText(r.Counts))
			p("%s  best effort: matching connections were targeted, not confirmed ended\n", pad)
		}
	case readmodel.ReconciliationRunning, readmodel.ReconciliationUnknown:
	}
}

// countsText lists a pass's counts as the console does: each count's name
// with its underscores read as spaces, then the number the agent
// reported.
func countsText(counts []readmodel.ReconciliationCount) string {
	parts := make([]string, 0, len(counts))
	for _, c := range counts {
		parts = append(parts, fmt.Sprintf("%s %d", strings.ReplaceAll(c.Name, "_", " "), c.Value))
	}
	return strings.Join(parts, ", ")
}

// durationText is a pass's duration as the console prints it: whole
// milliseconds under a second, seconds with tenths, truncated, from there.
// Integer arithmetic keeps the two surfaces' digits identical.
func durationText(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%d ms", ms)
	}
	return fmt.Sprintf("%d.%d s", ms/1000, ms%1000/100)
}

// printEstimate writes a simulated direction's promotion estimate
// (ADR-0024 decision 12), when its agent reported one: live sessions that
// promotion would interrupt, as counted, never a guarantee.
func printEstimate(out io.Writer, pad string, pe *readmodel.PromotionEstimate, now time.Time) {
	if pe == nil {
		return
	}
	incomplete := ""
	if pe.Incomplete {
		incomplete = "; the scan was cut short, so there may be more"
	}
	sessions := "sessions"
	if pe.Revocations == 1 {
		sessions = "session"
	}
	at := pe.CountedAt
	_, _ = fmt.Fprintf(out, "%sestimate   enforcing would interrupt about %d open %s, counted %s against revision %d%s\n",
		pad, pe.Revocations, sessions, ago(&at, now), pe.Revision, incomplete)
}

// shortID is a set or segment id as the console shows it: its first 12
// hexadecimal characters.
func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// setPeersText is what a set stands for, in one phrase.
func setPeersText(p *readmodel.SetPeers) string {
	if p == nil {
		return "no longer persisted"
	}
	switch p.Kind {
	case readmodel.SetPeersAddressGroup:
		if p.AddressGroup == nil || p.AddressGroup.Name == "" {
			return "address group, since deleted"
		}
		return "address group " + p.AddressGroup.Name
	case readmodel.SetPeersPrefixes:
		return "prefixes " + strings.Join(p.Prefixes, " ")
	case readmodel.SetPeersSelector:
		return "workloads " + selectorText(p.Selector)
	default:
		return string(p.Kind)
	}
}

// selectorText writes a selector as key=value requirements, a key's
// values joined by |, in key order.
func selectorText(s policy.Selector) string {
	keys := make([]string, 0, len(s))
	for k := range s {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+strings.Join(s[k], "|"))
	}
	return strings.Join(parts, ",")
}
