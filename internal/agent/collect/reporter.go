package collect

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/nolateral/nolateral/internal/contract"
	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

// DefaultBatchMax caps the records in one ReportFlowsRequest before the
// control plane has said otherwise in HelloAck.
const DefaultBatchMax = 1000

// Dialer opens a connection to the control plane with the workload
// credential. The reporter dials for itself so that telemetry never shares
// a connection's fate with the sync stream, and reconnects with its own
// backoff (ADR-0015).
type Dialer func(ctx context.Context) (nolateralv1.AgentServiceClient, io.Closer, error)

// Reporter ships closed windows over ReportFlows: one stream per window,
// one request per batch of at most the configured records, each stamped
// with the agent's clock as it is sent, closed for the accepted count,
// with the evidence gaps recorded since the last delivery on the first
// request. A window whose stream fails is requeued, its gaps
// put back, and both retried after a jittered backoff; the buffer's bound
// decides what is dropped if the control plane stays away, and what it
// drops becomes a gap of its own. A window the control plane refuses as
// malformed is the exception: resending it can only be refused again,
// and as the oldest window it would hold every later one behind it, so it
// is dropped, its loss recorded as a window_rejected gap, and its gaps
// put back to ride the next window.
type Reporter struct {
	Buffer *Buffer
	// Gaps are taken and shipped with each window, and put back when its
	// stream fails; nil ships none.
	Gaps *Gaps
	Dial Dialer
	Log  *slog.Logger
	// BackoffBase and BackoffCap bound the wait after a failed report:
	// one second and five minutes when zero.
	BackoffBase time.Duration
	BackoffCap  time.Duration
	// SendTimeout bounds one window's stream; 30 seconds when zero.
	SendTimeout time.Duration
	// Now is the clock; time.Now if nil.
	Now func() time.Time

	batchMax atomic.Int64
}

func (r *Reporter) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Reporter) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

// SetConfig adopts the control plane's batch cap.
func (r *Reporter) SetConfig(cfg *nolateralv1.SyncConfig) {
	if n := cfg.GetFlowBatchMaxRecords(); n > 0 {
		r.batchMax.Store(int64(n))
	}
}

// BatchMax returns the current batch cap.
func (r *Reporter) BatchMax() int {
	if n := r.batchMax.Load(); n > 0 {
		return int(n)
	}
	return DefaultBatchMax
}

// Run reports until ctx ends.
func (r *Reporter) Run(ctx context.Context) error {
	base, limit := r.BackoffBase, r.BackoffCap
	if base <= 0 {
		base = time.Second
	}
	if limit <= 0 {
		limit = 5 * time.Minute
	}
	rng := rand.New(rand.NewPCG(uint64(r.now().UnixNano()), 3)) //nolint:gosec // jitter, not secrecy
	attempt := 0
	for {
		w, ok := r.Buffer.Pop(ctx)
		if !ok {
			return nil
		}
		gaps := r.Gaps.Take()
		accepted, err := r.report(ctx, w, gaps)
		if err == nil {
			attempt = 0
			r.log().Info("flow window reported", "start", w.Start, "end", w.End, "records", w.Len(), "accepted", accepted, "gaps", len(gaps))
			continue
		}
		r.Gaps.Restore(gaps)
		if ctx.Err() != nil {
			r.Buffer.Requeue(w)
			return nil
		}
		if status.Code(err) == codes.InvalidArgument {
			// The control plane answered, so it is reachable: the next
			// window goes at once.
			attempt = 0
			r.reject(w, err)
			continue
		}
		attempt++
		wait := backoff(attempt, base, limit, rng)
		r.log().Warn("flow report failed; will retry", "error", err, "records", w.Len(), "attempt", attempt, "wait", wait, "buffered_windows", r.Buffer.Len())
		r.Buffer.Requeue(w)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

// reject drops a window the control plane refused as malformed and
// records its records as lost over its bounds. Every request of a window
// carries the window's bounds, so a refusal of the bounds comes on the
// first request, before any record of the window is stored.
func (r *Reporter) reject(w *Window, err error) {
	// Ordered on the wall clock: the bounds of a malformed window may be
	// inverted there and in order on the monotonic clock.
	from, to := w.Start.Round(0), w.End.Round(0)
	if to.Before(from) {
		from, to = to, from
	}
	if w.Len() > 0 {
		r.Gaps.Record(Gap{Kind: GapWindowRejected, Source: GapNoSource, From: from, To: to, Count: uint64(w.Len()), HasCount: true}) //nolint:gosec // a length, non-negative
	}
	r.log().Warn("flow window refused by the control plane as malformed; dropped, not retried",
		"error", err, "start", w.Start, "end", w.End, "records", w.Len(), "buffered_windows", r.Buffer.Len())
}

// report ships one window and gaps, and returns the control plane's
// accepted count.
func (r *Reporter) report(ctx context.Context, w *Window, gaps []Gap) (uint64, error) {
	timeout := r.SendTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client, closer, err := r.Dial(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = closer.Close() }()
	stream, wireWindow, withheld, cleanup, err := r.openReportStream(ctx, client, w)
	if err != nil {
		return 0, err
	}
	defer cleanup()
	reqs := Batches(wireWindow, r.BatchMax())
	if withheld > 0 {
		// The unsupported records are not sent to an older controller.
		// On transport failure the original window is requeued by Run.
		gaps = append(append([]Gap(nil), gaps...), Gap{Kind: GapWindowRejected, Source: GapNoSource,
			From:w.Start, To:w.End, Count:uint64(withheld), HasCount:true})
		r.log().Warn("outbound observations withheld: telemetry peer did not negotiate support", "records", withheld)
	}
	for _, g := range gaps {
		reqs[0].Gaps = append(reqs[0].Gaps, g.Wire())
	}
	for _, req := range reqs {
		// The agent's clock at the moment of sending, never the window's
		// bounds: a window retried from the buffer is sent late, and the
		// control plane must be able to tell lateness from skew.
		req.SentAt = timestamppb.New(r.now())
		if err := stream.Send(req); err != nil {
			// The control plane ended the stream; its status, not the
			// end of the stream, says why, and a refusal is final.
			if errors.Is(err, io.EOF) {
				if _, closed := stream.CloseAndRecv(); closed != nil {
					err = closed
				}
			}
			return 0, fmt.Errorf("collect: sending window: %w", err)
		}
	}
	res, err := stream.CloseAndRecv()
	if err != nil {
		return 0, fmt.Errorf("collect: closing report stream: %w", err)
	}
	return res.GetAcceptedRecords(), nil
}

// openReportStream requires a positive capability on the exact stream
// carrying outbound observations. Older gateways wait for the first
// request instead of sending a header; the bounded probe is canceled,
// and only inbound evidence is delivered via a legacy stream.
func (r *Reporter) openReportStream(ctx context.Context, client nolateralv1.AgentServiceClient, w *Window) (nolateralv1.AgentService_ReportFlowsClient, *Window, int, func(), error) {
	outbound := 0
	for _, rec := range w.Records {
		if rec.GetDirection() == nolateralv1.Direction_DIRECTION_OUTBOUND {
			outbound++
		}
	}
	if outbound == 0 {
		stream, err := client.ReportFlows(ctx)
		return stream, w, 0, func(){}, err
	}
	probeCtx, cancel := context.WithCancel(metadata.AppendToOutgoingContext(ctx, contract.OutboundObservationHeader, "1"))
	stream, err := client.ReportFlows(probeCtx)
	if err != nil {
		cancel()
		return nil, nil, 0, func(){}, err
	}
	type answer struct { supported bool; err error }
	result := make(chan answer, 1)
	go func() {
		md, err := stream.Header()
		vals := md.Get(contract.OutboundObservationHeader)
		result <- answer{err:err, supported:len(vals)==1 && vals[0]=="1"}
	}()
	timer := time.NewTimer(2*time.Second)
	defer timer.Stop()
	select {
	case a := <-result:
		if a.err != nil {
			cancel()
			return nil, nil, 0, func(){}, a.err
		}
		if a.supported {
			// Parent ctx is canceled by report on every return.
			return stream, w, 0, cancel, nil
		}
	case <-ctx.Done():
		cancel()
		return nil, nil, 0, func(){}, ctx.Err()
	case <-timer.C:
	}
	cancel()
	copyWindow := &Window{Start:w.Start, End:w.End, Records:make([]*nolateralv1.FlowRecord, 0, w.Len()-outbound)}
	for _, rec := range w.Records {
		if rec.GetDirection() != nolateralv1.Direction_DIRECTION_OUTBOUND {
			copyWindow.Records = append(copyWindow.Records, rec)
		}
	}
	legacy, err := client.ReportFlows(ctx)
	return legacy, copyWindow, outbound, func(){}, err
}

// Batches splits a window into requests of at most batchMax records, each
// carrying the window's bounds; an empty window is one request with none.
func Batches(w *Window, batchMax int) []*nolateralv1.ReportFlowsRequest {
	if batchMax <= 0 {
		batchMax = DefaultBatchMax
	}
	if len(w.Records) == 0 {
		return []*nolateralv1.ReportFlowsRequest{{WindowStart: timestamppb.New(w.Start), WindowEnd: timestamppb.New(w.End)}}
	}
	var out []*nolateralv1.ReportFlowsRequest
	for i := 0; i < len(w.Records); i += batchMax {
		end := min(i+batchMax, len(w.Records))
		out = append(out, &nolateralv1.ReportFlowsRequest{
			WindowStart: timestamppb.New(w.Start),
			WindowEnd:   timestamppb.New(w.End),
			Records:     w.Records[i:end],
		})
	}
	return out
}
