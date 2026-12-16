package gateway

import (
	"errors"
	"io"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/nolateral/nolateral/internal/contract"
	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
	"github.com/nolateral/nolateral/internal/ingest"
	"github.com/nolateral/nolateral/internal/registry"
)

// ReportFlows implements the flow telemetry stream (ADR-0015): one
// request per aggregation window, ingested as it arrives, and the
// cumulative accepted count returned when the agent closes the stream. The
// reporting workload is the identity the interceptor derived from the
// connection credential; the payload names nobody.
func (s *Server) ReportFlows(stream nolateralv1.AgentService_ReportFlowsServer) error {
	ctx := stream.Context()
	id, ok := IdentityFromContext(ctx)
	if !ok {
		return status.Error(codes.Unauthenticated, "workload credential required")
	}
	if s.ingest == nil {
		return status.Error(codes.FailedPrecondition, "this control plane does not ingest flows")
	}
	// An upgraded reporter can negotiate support on this exact RPC before
	// sending records. Old reporters need no extra round trip.
	if md, ok := metadata.FromIncomingContext(ctx); ok && len(md.Get(contract.OutboundObservationHeader)) > 0 {
		value := "0"
		if s.ingest.AllowOutbound {
			value = "1"
		}
		if err := stream.SendHeader(metadata.Pairs(contract.OutboundObservationHeader, value)); err != nil {
			return err
		}
	}
	log := s.log.With("workload_id", id)
	var accepted uint64
	for {
		req, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return stream.SendAndClose(&nolateralv1.ReportFlowsResponse{AcceptedRecords: accepted})
		}
		if err != nil {
			return err
		}
		res, err := s.ingest.Ingest(ctx, id, req)
		switch {
		case isRetired(err):
			return refuseRetired(log, err, "flow report")
		case errors.Is(err, ingest.ErrInvalidWindow):
			return status.Error(codes.InvalidArgument, err.Error())
		case errors.Is(err, registry.ErrWorkloadUnknown):
			return status.Error(codes.PermissionDenied, err.Error())
		case err != nil:
			if ctx.Err() != nil {
				return nil
			}
			log.Error("ingesting flow window", "error", err)
			return status.Error(codes.Internal, "ingesting flow window")
		}
		accepted += uint64(res.Accepted) //nolint:gosec // non-negative
		log.Debug("flow window ingested", "window_start", req.GetWindowStart().AsTime(), "records", res.Accepted, "rejected", res.Rejected, "gaps", res.Gaps, "gaps_rejected", res.GapsRejected)
	}
}
