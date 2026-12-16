package collect

import (
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

// GapKind says how evidence was lost.
type GapKind string

// The ways a source or the buffer can lose evidence. Each is an interval
// in which the flow map is known to be incomplete; what was lost inside
// it cannot be recovered, only bounded in time.
const (
	// GapSourceOverrun: the kernel dropped events because the source's
	// socket receive buffer was full. How many is unknown.
	GapSourceOverrun GapKind = "source_overrun"
	// GapSourceRestart: the source was down between a failure and its
	// next successful subscribe. How many events is unknown.
	GapSourceRestart GapKind = "source_restart"
	// GapBufferOverflow: closed windows were dropped because the buffer
	// was full. The record count is known.
	GapBufferOverflow GapKind = "buffer_overflow"
	// GapDumpTruncated: the table dump at subscribe held more entries than
	// the source processes; the count of skipped entries is known.
	GapDumpTruncated GapKind = "dump_truncated"
	// GapWindowOverflow: the open aggregation window held as many distinct
	// keys as it may, and observations for new keys were dropped until it
	// closed. The count of dropped observations is known.
	GapWindowOverflow GapKind = "window_overflow"
	// GapWindowRejected: the control plane refused a closed window as
	// malformed, and it was dropped rather than retried. The record count
	// is known.
	GapWindowRejected GapKind = "window_rejected"
	// GapTableRemoved: the owned table was gone from the kernel, and with
	// it the observation and classification that depend on it. It stays
	// open until the table is installed again, and is cut and shipped with
	// every window that closes meanwhile, so a removal that lasts is never
	// read as a quiet host (issue #64). No count.
	GapTableRemoved GapKind = "table_removed"
)

// cutWhileOpen are the kinds whose open interval can last indefinitely,
// so CutOpen ships it in pieces rather than holding it until it ends. A
// source's restart interval ends at its next subscribe, within the
// restart backoff, and is shipped whole.
var cutWhileOpen = map[GapKind]bool{GapTableRemoved: true}

// GapSource names the source that lost the evidence.
type GapSource string

// The flow sources that record gaps. A loss that is not one source's (a
// buffer or window overflow, or a rejected window, drops records of every
// source) names none.
const (
	GapNoSource  GapSource = ""
	GapConntrack GapSource = "conntrack"
	GapNflog     GapSource = "nflog"
	// Windows audit uses the existing unspecified wire source for compatibility.
	GapWindowsAudit GapSource = "windows_audit"
	// ETW uses unspecified on the current controller wire contract.
	GapWindowsETW GapSource = "windows_etw"
)

// Gap is one interval of known evidence loss, [From, To). Count is the
// number of records or entries lost when HasCount is set; a kernel-side
// loss has no count.
type Gap struct {
	Kind     GapKind
	Source   GapSource
	From, To time.Time
	Count    uint64
	HasCount bool
}

// DefaultGapCapacity bounds the gaps held until they are shipped. Past it,
// gaps of the same kind and source are merged into wider intervals, so the
// bound costs precision, never the fact of a loss (ADR-0011).
const DefaultGapCapacity = 1024

// Gaps records evidence gaps for the agent: closed intervals, and at most
// one open interval per source between a failure and the subscribe that
// ends it. It also counts kernel-side overruns per source. Gaps are
// logged as they are recorded and held, bounded, until they are taken.
type Gaps struct {
	Log *slog.Logger
	// Capacity bounds the held gaps; DefaultGapCapacity when zero.
	Capacity int

	mu       sync.Mutex
	pending  []Gap
	open     map[GapSource]Gap
	overruns atomic.Uint64
}

func (g *Gaps) log() *slog.Logger {
	if g.Log != nil {
		return g.Log
	}
	return slog.Default()
}

func (g *Gaps) capacity() int {
	if g.Capacity > 0 {
		return g.Capacity
	}
	return DefaultGapCapacity
}

// Overrun counts one kernel-side overrun. A nil Gaps counts nothing.
func (g *Gaps) Overrun() {
	if g == nil {
		return
	}
	g.overruns.Add(1)
}

// Overruns returns the overruns counted since the agent started.
func (g *Gaps) Overruns() uint64 {
	if g == nil {
		return 0
	}
	return g.overruns.Load()
}

// Open starts an interval of loss for source at from, unless one is
// already open: the earlier start stands, because nothing was observed
// since. An open interval of another kind is closed at from and the new
// kind takes over, so each recorded gap names what happened. A nil Gaps
// records nothing.
func (g *Gaps) Open(source GapSource, kind GapKind, from time.Time) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.open == nil {
		g.open = map[GapSource]Gap{}
	}
	if cur, ok := g.open[source]; ok {
		if cur.Kind == kind {
			return
		}
		cur.To = from
		g.add(cur)
	}
	g.open[source] = Gap{Kind: kind, Source: source, From: from}
}

// Close ends the open interval for source at to, the instant the source
// is observing again, and records it. Nothing happens when none is open.
func (g *Gaps) Close(source GapSource, to time.Time) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	cur, ok := g.open[source]
	if !ok {
		return
	}
	delete(g.open, source)
	cur.To = to
	g.add(cur)
}

// CutOpen records the part up to to of every open interval of a kind that
// can last indefinitely, and keeps it open from to. The collector calls it
// as each window closes, so the window carries the loss so far. A nil Gaps
// records nothing.
func (g *Gaps) CutOpen(to time.Time) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for source, cur := range g.open {
		if !(cutWhileOpen[cur.Kind] || ((source == GapWindowsAudit || source == GapWindowsETW) && cur.Kind == GapSourceRestart)) || !to.After(cur.From) {
			continue
		}
		part := cur
		part.To = to
		g.add(part)
		cur.From = to
		g.open[source] = cur
	}
}

// Record records a closed interval.
func (g *Gaps) Record(gap Gap) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.add(gap)
}

// add records gap, merging it into the newest held gap of the same kind
// and source when the intervals touch. The caller holds the lock.
func (g *Gaps) add(gap Gap) {
	if gap.To.Before(gap.From) {
		gap.To = gap.From
	}
	for i := len(g.pending) - 1; i >= 0; i-- {
		p := &g.pending[i]
		if p.Kind != gap.Kind || p.Source != gap.Source {
			continue
		}
		if !gap.From.After(p.To) && !gap.To.Before(p.From) {
			merge(p, gap)
			g.log().Debug("flow evidence gap extended", "kind", p.Kind, "source", p.Source, "from", p.From, "to", p.To)
			return
		}
		break
	}
	attrs := []any{"kind", gap.Kind, "source", gap.Source, "from", gap.From, "to", gap.To}
	if gap.HasCount {
		attrs = append(attrs, "count", gap.Count)
	}
	g.log().Warn("flow evidence gap: the flow map is incomplete in this interval", attrs...)
	g.pending = append(g.pending, gap)
	g.shrink()
}

// shrink makes the held gaps fit the capacity by merging rather than
// dropping: the two oldest gaps sharing a kind and source become one
// wider gap, so precision is lost on the oldest evidence first and the
// fact of a loss never. With a capacity below the number of kinds and
// sources, the oldest gap is dropped. The caller holds the lock.
func (g *Gaps) shrink() {
	for len(g.pending) > g.capacity() {
		first := map[[2]string]int{}
		merged := false
		for i, p := range g.pending {
			k := [2]string{string(p.Kind), string(p.Source)}
			j, ok := first[k]
			if !ok {
				first[k] = i
				continue
			}
			merge(&g.pending[j], p)
			g.pending = append(g.pending[:i], g.pending[i+1:]...)
			merged = true
			break
		}
		if !merged {
			g.pending = g.pending[1:]
		}
	}
}

// merge widens p to cover gap and sums the counts; the sum is known only
// when both were.
func merge(p *Gap, gap Gap) {
	if gap.From.Before(p.From) {
		p.From = gap.From
	}
	if gap.To.After(p.To) {
		p.To = gap.To
	}
	p.HasCount = p.HasCount && gap.HasCount
	if p.HasCount {
		p.Count += gap.Count
	} else {
		p.Count = 0
	}
}

// Take removes and returns the held gaps, oldest first, for shipping.
func (g *Gaps) Take() []Gap {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	out := g.pending
	g.pending = nil
	return out
}

// Restore puts back gaps that were taken but not delivered, ahead of any
// recorded since and unmerged, so a delivery that partly landed repeats
// them exactly and the receiver can recognize the repeat.
func (g *Gaps) Restore(gaps []Gap) {
	if g == nil || len(gaps) == 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pending = append(append([]Gap(nil), gaps...), g.pending...)
	g.shrink()
}

// Held returns the number of gaps waiting to be shipped.
func (g *Gaps) Held() int {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.pending)
}

// Pending returns the held gaps, oldest first, without taking them.
func (g *Gaps) Pending() []Gap {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]Gap(nil), g.pending...)
}

var wireKinds = map[GapKind]nolateralv1.EvidenceGapKind{
	GapSourceOverrun:  nolateralv1.EvidenceGapKind_EVIDENCE_GAP_KIND_SOURCE_OVERRUN,
	GapSourceRestart:  nolateralv1.EvidenceGapKind_EVIDENCE_GAP_KIND_SOURCE_RESTART,
	GapBufferOverflow: nolateralv1.EvidenceGapKind_EVIDENCE_GAP_KIND_BUFFER_OVERFLOW,
	GapDumpTruncated:  nolateralv1.EvidenceGapKind_EVIDENCE_GAP_KIND_DUMP_TRUNCATED,
	GapWindowOverflow: nolateralv1.EvidenceGapKind_EVIDENCE_GAP_KIND_WINDOW_OVERFLOW,
	GapWindowRejected: nolateralv1.EvidenceGapKind_EVIDENCE_GAP_KIND_WINDOW_REJECTED,
	GapTableRemoved:   nolateralv1.EvidenceGapKind_EVIDENCE_GAP_KIND_TABLE_REMOVED,
}

var wireSources = map[GapSource]nolateralv1.EvidenceSource{
	GapNoSource:  nolateralv1.EvidenceSource_EVIDENCE_SOURCE_UNSPECIFIED,
	GapConntrack: nolateralv1.EvidenceSource_EVIDENCE_SOURCE_CONNTRACK,
	GapNflog:     nolateralv1.EvidenceSource_EVIDENCE_SOURCE_NFLOG,
	GapWindowsAudit: nolateralv1.EvidenceSource_EVIDENCE_SOURCE_UNSPECIFIED,
	GapWindowsETW: nolateralv1.EvidenceSource_EVIDENCE_SOURCE_UNSPECIFIED,
}

// Wire returns the gap as ReportFlows carries it.
func (gap Gap) Wire() *nolateralv1.EvidenceGap {
	out := &nolateralv1.EvidenceGap{
		Kind:   wireKinds[gap.Kind],
		Source: wireSources[gap.Source],
		From:   timestamppb.New(gap.From),
		To:     timestamppb.New(gap.To),
	}
	if gap.HasCount {
		out.Count = proto.Uint64(gap.Count)
	}
	return out
}
