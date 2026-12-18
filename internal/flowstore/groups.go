package flowstore

import (
	"errors"
	"fmt"
	"strings"
	"time"

	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
	"github.com/nolateral/nolateral/internal/identity"
)

// GroupBy names one grouping of the windows the store serves. The set is
// closed: each member maps to one named statement in the store, chosen by
// the caller, and there is no free-form grouping (ADR-0007 as amended,
// ADR-0019). The names are the ones the operator surface accepts.
type GroupBy string

// The legacy groupings describe inbound evidence
// (ADR-0010), so the source of a flow is its resolved peer and the
// destination is the reporting workload; "peer" and "src" name that same
// resolved-peer dimension, each under the name the screen that uses it
// speaks.
const (
	// GroupByRule groups by the resolved rule that admitted the traffic;
	// records with no matched rule form one group with the empty rule id.
	// Rule hit counters, with the distinct workloads that reported each.
	GroupByRule GroupBy = "rule"
	// GroupByRulePeer groups by rule and the resolved peer that hit it.
	GroupByRulePeer GroupBy = "rule,peer"
	// GroupBySrcDst groups by resolved peer and reporting workload: the
	// edges of the dependency map, and the rows of a would-block review.
	GroupBySrcDst GroupBy = "src,dst"
	// GroupByReporterPeer is direction-neutral: the authenticated reporter
	// and the resolved remote endpoint. A query selects one perspective.
	GroupByReporterPeer GroupBy = "reporter,peer"
	// GroupByDstService groups by reporting workload and the service
	// (destination port and protocol) reached on it: the matrix cells.
	GroupByDstService GroupBy = "dst,service"
	// GroupByPeerService groups by resolved peer and the service it
	// reached across every workload in scope, counting the distinct
	// workloads that saw it: the rows of a simulation review (ADR-0019
	// decision 4(b)).
	GroupByPeerService GroupBy = "peer,service"
)

// GroupBys lists every grouping, in the order a document names them.
var GroupBys = []GroupBy{GroupByRule, GroupByRulePeer, GroupBySrcDst, GroupByDstService, GroupByPeerService, GroupByReporterPeer}

// ErrUnknownGroupBy is returned for a grouping outside GroupBys.
var ErrUnknownGroupBy = errors.New("flowstore: unknown grouping")

// ParseGroupBy resolves a comma-joined grouping, tolerating spaces around
// the names. It accepts the members of GroupBys and nothing else.
func ParseGroupBy(s string) (GroupBy, error) {
	parts := strings.Split(s, ",")
	for i := range parts {
		parts[i] = strings.ToLower(strings.TrimSpace(parts[i]))
	}
	joined := GroupBy(strings.Join(parts, ","))
	for _, g := range GroupBys {
		if g == joined {
			return g, nil
		}
	}
	return "", fmt.Errorf("%w %q; one of %s", ErrUnknownGroupBy, s, GroupByNames())
}

// GroupByNames joins the allowed groupings for a message.
func GroupByNames() string {
	names := make([]string, 0, len(GroupBys))
	for _, g := range GroupBys {
		names = append(names, string(g))
	}
	return strings.Join(names, " | ")
}

// Keys returns the dimensions of the grouping, in order.
func (g GroupBy) Keys() []string {
	return strings.Split(string(g), ",")
}

// GroupOrder says how a grouped rollup is ordered before it is bounded.
type GroupOrder string

// Orders of a grouped rollup.
const (
	// OrderByConnections puts the busiest groups first. The default.
	OrderByConnections GroupOrder = "connections"
	// OrderByRecency puts the most recently seen groups first.
	OrderByRecency GroupOrder = "recent"
)

// Endpoint says which end of a stored record a grouped rollup's workload
// set selects. A record is reported by its destination workload and
// names its source as the peer ingestion resolved (ADR-0019 decision 2),
// so a workload set can select either end without resolving anything at
// read time but the set itself.
type Endpoint string

// Endpoints of a grouped rollup's workload set.
const (
	// EndpointDst selects the records the workloads in the set reported:
	// the traffic that reached them. The default.
	EndpointDst Endpoint = "dst"
	// EndpointEither also selects the records whose source resolved to a
	// workload in the set: the traffic they sent as well as received. A
	// record with both ends in the set is selected once.
	EndpointEither Endpoint = "either"
)

// ErrUnknownEndpoint is returned for an endpoint other than dst or either.
var ErrUnknownEndpoint = errors.New("flowstore: unknown endpoint")

// ParseEndpoint resolves an endpoint name; empty is the default, dst.
func ParseEndpoint(s string) (Endpoint, error) {
	switch e := Endpoint(strings.ToLower(strings.TrimSpace(s))); e {
	case "":
		return EndpointDst, nil
	case EndpointDst, EndpointEither:
		return e, nil
	default:
		return "", fmt.Errorf("%w %q; one of dst | either", ErrUnknownEndpoint, s)
	}
}

// DefaultGroupLimit is the number of groups a grouped rollup returns when
// the query sets none; MaxGroupLimit is the most it ever returns. A rollup
// with more groups than its limit returns the top groups in its order and
// says so; the screens show top-N with totals, never an unbounded list
// (ADR-0007 as amended).
const (
	DefaultGroupLimit = 200
	MaxGroupLimit     = 1000
)

// GroupQuery is a grouped rollup over the windows in [Since, Until). An
// empty WorkloadIDs means every workload; Endpoint says which end of a
// record a non-empty WorkloadIDs selects, the destination when zero; a
// zero Decision or Direction
// means any; a zero Protocol means every service, otherwise exactly the
// service (Protocol, DstPort).
type GroupQuery struct {
	GroupBy     GroupBy
	WorkloadIDs []identity.WorkloadID
	Endpoint    Endpoint
	Since       time.Time
	Until       time.Time
	Decision    nolateralv1.PolicyDecision
	Direction   nolateralv1.Direction
	Protocol    nolateralv1.Protocol
	DstPort     uint16
	Order       GroupOrder
	// Limit bounds the groups returned; DefaultGroupLimit when zero,
	// never more than MaxGroupLimit.
	Limit int
}

// Group is one group of a grouped rollup. Which key fields are set
// depends on the grouping: RuleID for rule and rule,peer; Peer for
// rule,peer, src,dst, and peer,service; WorkloadID for src,dst and
// dst,service; DstPort and Protocol for dst,service and peer,service.
// The peer's labels are the snapshot stored with its most recently seen
// record in the group (ADR-0019).
type Group struct {
	RuleID     string
	Peer       Peer
	WorkloadID identity.WorkloadID
	DstPort    uint16
	Protocol   nolateralv1.Protocol

	// WorkloadCount is the number of distinct workloads that saw the
	// group. Only rule and peer,service count it; it is zero for the
	// others: src,dst and dst,service name their one workload in their
	// keys, and rule,peer, whose key names none, is not counted.
	WorkloadCount int64
	// FlowCount is the number of stored records in the group.
	FlowCount       int64
	ConnectionCount uint64
	ByteCount       uint64
	FirstSeen       time.Time
	LastSeen        time.Time
}

// GroupResult is a grouped rollup. EffectiveFrom and EffectiveTo are the
// bounds of the windows actually covered, which quantize the requested
// range to window boundaries; both are zero when no window matched.
// GroupCount and the totals cover every group, including those beyond
// the limit.
type GroupResult struct {
	Groups          []Group
	EffectiveFrom   time.Time
	EffectiveTo     time.Time
	GroupCount      int64
	FlowCount       int64
	ConnectionCount uint64
	ByteCount       uint64
}

// Truncated reports whether groups beyond those returned exist.
func (r *GroupResult) Truncated() bool {
	return r.GroupCount > int64(len(r.Groups))
}

// DefaultPageLimit is the number of windows a page holds when the query
// sets none; MaxPageLimit is the most a page ever holds.
const (
	DefaultPageLimit = 100
	MaxPageLimit     = 500
)

// WindowCursor is the position after which a page continues: the
// (window start, id) of the last row served, since pages run newest
// first.
type WindowCursor struct {
	WindowStart time.Time
	ID          int64
}

// WindowPageQuery selects one page of a workload's windows in [Since,
// Until), newest first, after Before. A nil Before is the first page. A
// zero Decision or Direction means any; an empty PeerKey means every
// peer; a zero Protocol means every service.
type WindowPageQuery struct {
	WorkloadID identity.WorkloadID
	Since      time.Time
	Until      time.Time
	Decision   nolateralv1.PolicyDecision
	Direction  nolateralv1.Direction
	PeerKey    string
	RemoteAddress string
	Protocol   nolateralv1.Protocol
	DstPort    uint16
	Before     *WindowCursor
	Limit      int
}

func boundedGroupLimit(n int) int {
	switch {
	case n <= 0:
		return DefaultGroupLimit
	case n > MaxGroupLimit:
		return MaxGroupLimit
	default:
		return n
	}
}

func boundedPageLimit(n int) int {
	switch {
	case n <= 0:
		return DefaultPageLimit
	case n > MaxPageLimit:
		return MaxPageLimit
	default:
		return n
	}
}
