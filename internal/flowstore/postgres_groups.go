package flowstore

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"

	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
	"github.com/nolateral/nolateral/internal/identity"
	"github.com/nolateral/nolateral/internal/store/db"
)

// RollupGroups implements FlowStore. Each grouping is its own statement;
// the query's grouping chooses which one runs and nothing is assembled.
func (p *Postgres) RollupGroups(ctx context.Context, q GroupQuery) (*GroupResult, error) {
	// Never mix endpoint perspectives in one aggregate. Legacy readers
	// have always consumed inbound evidence.
	if q.Direction == nolateralv1.Direction_DIRECTION_UNSPECIFIED {
		q.Direction = nolateralv1.Direction_DIRECTION_INBOUND
	}
	if q.Direction == nolateralv1.Direction_DIRECTION_OUTBOUND && (q.GroupBy == GroupBySrcDst || q.GroupBy == GroupByDstService) {
		return nil, fmt.Errorf("outbound observations cannot use inbound source/destination groupings; use reporter,peer or peer,service")
	}
	ids := make([]uuid.UUID, 0, len(q.WorkloadIDs))
	for _, id := range q.WorkloadIDs {
		ids = append(ids, id.UUID())
	}
	order := string(q.Order)
	if q.Order == "" {
		order = string(OrderByConnections)
	}
	limit := int32(boundedGroupLimit(q.Limit)) //nolint:gosec // bounded above
	f := struct {
		either              bool
		since, until        time.Time
		decision, direction int32
		protocol, port      int32
	}{q.Endpoint == EndpointEither, q.Since, q.Until, int32(q.Decision), int32(q.Direction), int32(q.Protocol), int32(q.DstPort)}

	out := &GroupResult{Groups: []Group{}}
	switch q.GroupBy {
	case GroupByRule:
		rows, err := p.q.RollupFlowsByRule(ctx, db.RollupFlowsByRuleParams{WorkloadIds: ids, EitherEndpoint: f.either, Since: f.since, Until: f.until, Decision: f.decision, Direction: f.direction, Protocol: f.protocol, DstPort: f.port, OrderBy: order, GroupLimit: limit})
		if err != nil {
			return nil, fmt.Errorf("flowstore: rolling up by rule: %w", err)
		}
		for i := range rows {
			r := &rows[i]
			out.Groups = append(out.Groups, Group{RuleID: r.MatchedRuleID, WorkloadCount: r.WorkloadCount, FlowCount: r.FlowCount, ConnectionCount: unsigned(r.ConnectionCount), ByteCount: unsigned(r.ByteCount), FirstSeen: r.FirstSeen, LastSeen: r.LastSeen})
			if i == 0 {
				out.EffectiveFrom, out.EffectiveTo, out.GroupCount, out.FlowCount, out.ConnectionCount, out.ByteCount = r.EffectiveFrom, r.EffectiveTo, r.GroupCount, r.TotalFlowCount, unsigned(r.TotalConnectionCount), unsigned(r.TotalByteCount)
			}
		}
	case GroupByRulePeer:
		rows, err := p.q.RollupFlowsByRulePeer(ctx, db.RollupFlowsByRulePeerParams{WorkloadIds: ids, EitherEndpoint: f.either, Since: f.since, Until: f.until, Decision: f.decision, Direction: f.direction, Protocol: f.protocol, DstPort: f.port, OrderBy: order, GroupLimit: limit})
		if err != nil {
			return nil, fmt.Errorf("flowstore: rolling up by rule and peer: %w", err)
		}
		for i := range rows {
			r := &rows[i]
			out.Groups = append(out.Groups, Group{RuleID: r.MatchedRuleID, Peer: Peer{Kind: PeerKind(r.PeerKind), Key: r.PeerKey, Labels: decodeLabels(r.PeerLabels)}, FlowCount: r.FlowCount, ConnectionCount: unsigned(r.ConnectionCount), ByteCount: unsigned(r.ByteCount), FirstSeen: r.FirstSeen, LastSeen: r.LastSeen})
			if i == 0 {
				out.EffectiveFrom, out.EffectiveTo, out.GroupCount, out.FlowCount, out.ConnectionCount, out.ByteCount = r.EffectiveFrom, r.EffectiveTo, r.GroupCount, r.TotalFlowCount, unsigned(r.TotalConnectionCount), unsigned(r.TotalByteCount)
			}
		}
	case GroupBySrcDst, GroupByReporterPeer:
		rows, err := p.q.RollupFlowsBySrcDst(ctx, db.RollupFlowsBySrcDstParams{WorkloadIds: ids, EitherEndpoint: f.either, Since: f.since, Until: f.until, Decision: f.decision, Direction: f.direction, Protocol: f.protocol, DstPort: f.port, OrderBy: order, GroupLimit: limit})
		if err != nil {
			return nil, fmt.Errorf("flowstore: rolling up by source and destination: %w", err)
		}
		for i := range rows {
			r := &rows[i]
			out.Groups = append(out.Groups, Group{Peer: Peer{Kind: PeerKind(r.PeerKind), Key: r.PeerKey, Labels: decodeLabels(r.PeerLabels)}, WorkloadID: identity.FromUUID(r.WorkloadID), FlowCount: r.FlowCount, ConnectionCount: unsigned(r.ConnectionCount), ByteCount: unsigned(r.ByteCount), FirstSeen: r.FirstSeen, LastSeen: r.LastSeen})
			if i == 0 {
				out.EffectiveFrom, out.EffectiveTo, out.GroupCount, out.FlowCount, out.ConnectionCount, out.ByteCount = r.EffectiveFrom, r.EffectiveTo, r.GroupCount, r.TotalFlowCount, unsigned(r.TotalConnectionCount), unsigned(r.TotalByteCount)
			}
		}
	case GroupByDstService:
		rows, err := p.q.RollupFlowsByDstService(ctx, db.RollupFlowsByDstServiceParams{WorkloadIds: ids, EitherEndpoint: f.either, Since: f.since, Until: f.until, Decision: f.decision, Direction: f.direction, Protocol: f.protocol, DstPort: f.port, OrderBy: order, GroupLimit: limit})
		if err != nil {
			return nil, fmt.Errorf("flowstore: rolling up by destination and service: %w", err)
		}
		for i := range rows {
			r := &rows[i]
			out.Groups = append(out.Groups, Group{WorkloadID: identity.FromUUID(r.WorkloadID), DstPort: uint16(r.DstPort), Protocol: nolateralv1.Protocol(r.Protocol), FlowCount: r.FlowCount, ConnectionCount: unsigned(r.ConnectionCount), ByteCount: unsigned(r.ByteCount), FirstSeen: r.FirstSeen, LastSeen: r.LastSeen}) //nolint:gosec // checked by the schema
			if i == 0 {
				out.EffectiveFrom, out.EffectiveTo, out.GroupCount, out.FlowCount, out.ConnectionCount, out.ByteCount = r.EffectiveFrom, r.EffectiveTo, r.GroupCount, r.TotalFlowCount, unsigned(r.TotalConnectionCount), unsigned(r.TotalByteCount)
			}
		}
	case GroupByPeerService:
		rows, err := p.q.RollupFlowsByPeerService(ctx, db.RollupFlowsByPeerServiceParams{WorkloadIds: ids, EitherEndpoint: f.either, Since: f.since, Until: f.until, Decision: f.decision, Direction: f.direction, Protocol: f.protocol, DstPort: f.port, OrderBy: order, GroupLimit: limit})
		if err != nil {
			return nil, fmt.Errorf("flowstore: rolling up by peer and service: %w", err)
		}
		for i := range rows {
			r := &rows[i]
			out.Groups = append(out.Groups, Group{Peer: Peer{Kind: PeerKind(r.PeerKind), Key: r.PeerKey, Labels: decodeLabels(r.PeerLabels)}, DstPort: uint16(r.DstPort), Protocol: nolateralv1.Protocol(r.Protocol), WorkloadCount: r.WorkloadCount, FlowCount: r.FlowCount, ConnectionCount: unsigned(r.ConnectionCount), ByteCount: unsigned(r.ByteCount), FirstSeen: r.FirstSeen, LastSeen: r.LastSeen}) //nolint:gosec // checked by the schema
			if i == 0 {
				out.EffectiveFrom, out.EffectiveTo, out.GroupCount, out.FlowCount, out.ConnectionCount, out.ByteCount = r.EffectiveFrom, r.EffectiveTo, r.GroupCount, r.TotalFlowCount, unsigned(r.TotalConnectionCount), unsigned(r.TotalByteCount)
			}
		}
	default:
		return nil, fmt.Errorf("%w %q", ErrUnknownGroupBy, q.GroupBy)
	}
	return out, nil
}

// ListWindowPage implements FlowStore.
func (p *Postgres) ListWindowPage(ctx context.Context, q WindowPageQuery) ([]WindowRow, error) {
	// The first page continues after a position beyond any row.
	cursorStart, cursorID := time.Unix(math.MaxInt32, 0).UTC(), int64(math.MaxInt64)
	if q.Before != nil {
		cursorStart, cursorID = q.Before.WindowStart, q.Before.ID
	}
	rows, err := p.q.ListFlowWindowPage(ctx, db.ListFlowWindowPageParams{
		WorkloadID: q.WorkloadID.UUID(), Since: q.Since, Until: q.Until,
		Decision: int32(q.Decision), Direction: int32(q.Direction), PeerKey: q.PeerKey, RemoteAddress:q.RemoteAddress,
		Protocol: int32(q.Protocol), DstPort: int32(q.DstPort),
		CursorStart: cursorStart, CursorID: cursorID,
		RowLimit: int32(boundedPageLimit(q.Limit)), //nolint:gosec // bounded above
	})
	if err != nil {
		return nil, fmt.Errorf("flowstore: listing window page: %w", err)
	}
	out := make([]WindowRow, 0, len(rows))
	for i := range rows {
		out = append(out, windowRowFromDB(&rows[i]))
	}
	return out, nil
}

// unsigned converts a stored counter, which is non-negative by
// construction.
func unsigned(n int64) uint64 {
	if n < 0 {
		return 0
	}
	return uint64(n)
}
