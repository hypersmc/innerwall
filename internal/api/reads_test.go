package api_test

import (
	"context"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/innerwall-dev/innerwall/internal/api"
	"github.com/innerwall-dev/innerwall/internal/compiler"
	"github.com/innerwall-dev/innerwall/internal/flowstore"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/policy"
	"github.com/innerwall-dev/innerwall/internal/readmodel"
	"github.com/innerwall-dev/innerwall/internal/readmodel/readmodeltest"
	"github.com/innerwall-dev/innerwall/internal/registry"
	"github.com/innerwall-dev/innerwall/internal/rendered"
)

// readFixture is a two-workload estate behind the read model's doubles:
// db-1 degraded in simulation with a failing renewal, web-1 synced and
// enforced, one rule between them, a rollup with would-block traffic,
// and five windows on db-1.
type readFixture struct {
	store  *readmodeltest.MemStore
	flows  *readmodeltest.MemFlows
	reader *readmodel.Reader
	web    identity.WorkloadID
	db     identity.WorkloadID
	ruleID string
	group  policy.AddressGroup
}

func newReadFixture(now time.Time) *readFixture {
	web, _ := identity.NewWorkloadID()
	db, _ := identity.NewWorkloadID()
	seen := now.Add(-time.Minute)
	renderedAt := now.Add(-30 * time.Minute)
	acked := now.Add(-2 * time.Minute)
	failed := now.Add(-2 * time.Hour)
	removed := now.Add(-90 * time.Second)
	reported := now.Add(-30 * time.Second)
	renewedLate := now.Add(-4 * time.Hour)
	rule := policy.Rule{ID: uuid.New(), Direction: innerwallv1.Direction_DIRECTION_INBOUND, Enabled: true, Description: "postgres from web"}
	rs := policy.Ruleset{ID: uuid.New(), Name: "web-to-db", Enabled: true, Scope: policy.Selector{"role": {"db"}}, Rules: []policy.Rule{rule}, CreatedAt: now.Add(-2 * time.Hour), UpdatedAt: now.Add(-time.Hour)}
	ruleID := rendered.RuleID(rule.ID.String(), innerwallv1.Protocol_PROTOCOL_TCP)
	group := policy.AddressGroup{ID: uuid.New(), Name: "office", CIDRs: []string{"192.0.2.0/24"}}
	st := &readmodeltest.MemStore{
		Workloads: []readmodel.WorkloadRecord{
			{Workload: registry.Workload{ID: web, Hostname: "web-1", Labels: []registry.Label{{Key: "env", Value: "prod"}, {Key: "role", Value: "web"}}, Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED, Addresses: []netip.Addr{netip.MustParseAddr("10.0.0.10")}, Agent: registry.AgentInfo{Version: "0.3.0", Capabilities: []string{"nftables"}}, EnrolledAt: now.Add(-24 * time.Hour), LastSeenAt: &seen, SyncState: innerwallv1.SyncState_SYNC_STATE_SYNCED, EffectiveRevision: 3, LastAckedAt: &acked, CredentialSerial: "2c", CredentialExpiresAt: now.Add(20 * time.Hour), PresentedCredential: &registry.PresentedCredential{Serial: "1b", ExpiresAt: now.Add(10 * time.Minute)}, LateRenewal: &registry.LateRenewal{RenewedAt: renewedLate, ExpiredAt: renewedLate.Add(-14 * time.Hour)}, OwnedTable: innerwallv1.OwnedTableState_OWNED_TABLE_STATE_ABSENT, OwnedTableAbsentSince: &removed, LastFlowReportAt: &reported},
				Inbound: readmodel.DirectionSync{Desired: &readmodel.DesiredDirection{Revision: 3, Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED, RenderedAt: renderedAt},
					Effective: &readmodel.EffectiveDirection{ReportedAt: acked, Revision: 3, Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED, ActivatedAt: &acked, Activation: readmodel.ActivationCommitted, HeldRevision: 3}}},
			{Workload: registry.Workload{ID: db, Hostname: "db-1", Labels: []registry.Label{{Key: "env", Value: "prod"}, {Key: "role", Value: "db"}}, Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION, Facts: &innerwallv1.HostFacts{Os: &innerwallv1.OsInfo{Family: "linux", Name: "debian"}}, EnrolledAt: now.Add(-20 * time.Hour), SyncState: innerwallv1.SyncState_SYNC_STATE_DEGRADED, SyncError: "apply refused", LastApplyFailedAt: &failed, CredentialExpiresAt: now.Add(2 * time.Hour), CredentialRenewalError: "authority unreachable", DroppedFlowRecords: 42},
				Inbound: readmodel.DirectionSync{Desired: &readmodel.DesiredDirection{Revision: 5, Mode: innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION, RenderedAt: renderedAt},
					Effective: &readmodel.EffectiveDirection{ReportedAt: failed, Activation: readmodel.ActivationNotActivated, Reason: "apply refused", HeldRevision: 5}},
				ListeningServices: []registry.ListeningService{{Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Port: 5432, ProcessName: "postgres"}}},
		},
		AddressGroups: []policy.AddressGroup{group},
		Rulesets:      []policy.Ruleset{rs},
		Targets:       map[identity.WorkloadID]*compiler.Target{db: readmodeltest.SelectorTarget(5, innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION, ruleID, 5432, policy.Selector{"role": {"web"}}, []string{"10.0.0.10"}, 7)},
	}
	fl := &readmodeltest.MemFlows{
		Result: &flowstore.GroupResult{
			Groups: []flowstore.Group{
				// The memory store answers every grouping with these groups,
				// so each carries every key any grouping reads: a service
				// grouping of the rule's traffic is tcp/5432, never an
				// unspecified protocol the contract does not admit.
				{RuleID: ruleID, Peer: flowstore.Peer{Kind: flowstore.PeerWorkload, Key: web.String(), Labels: map[string]string{"role": "web", "env": "prod"}}, WorkloadID: db, DstPort: 5432, Protocol: innerwallv1.Protocol_PROTOCOL_TCP, FlowCount: 2, ConnectionCount: 240, ByteCount: 960_000, FirstSeen: now.Add(-2 * time.Hour), LastSeen: now.Add(-time.Hour)},
				{Peer: flowstore.Peer{Kind: flowstore.PeerAddressGroup, Key: group.ID.String()}, WorkloadID: db, DstPort: 5432, Protocol: innerwallv1.Protocol_PROTOCOL_TCP, WorkloadCount: 2, FlowCount: 2, ConnectionCount: 6, FirstSeen: now.Add(-2 * time.Hour), LastSeen: now.Add(-time.Hour)},
				{Peer: flowstore.Peer{Kind: flowstore.PeerUnknown, Key: "198.51.100.7"}, WorkloadID: db, DstPort: 22, Protocol: innerwallv1.Protocol_PROTOCOL_TCP, WorkloadCount: 1, FlowCount: 2, ConnectionCount: 18, FirstSeen: now.Add(-2 * time.Hour), LastSeen: now.Add(-time.Hour)},
			},
			EffectiveFrom: now.Add(-2 * time.Hour), EffectiveTo: now.Add(-55 * time.Minute), GroupCount: 3, FlowCount: 6, ConnectionCount: 264, ByteCount: 963_600,
		},
	}
	for i := range 5 {
		start := now.Add(-2 * time.Hour).Add(time.Duration(i) * 10 * time.Minute)
		fl.Rows = append(fl.Rows, flowstore.WindowRow{ID: int64(i + 1), WorkloadID: db, WindowStart: start, WindowEnd: start.Add(5 * time.Minute), Record: flowstore.Record{
			Peer: flowstore.Peer{Kind: flowstore.PeerWorkload, Key: web.String(), Labels: map[string]string{"role": "web"}}, SrcAddress: netip.MustParseAddr("10.0.0.10"), DstAddress: netip.MustParseAddr("10.0.0.20"),
			DstPort: 5432, Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Direction: innerwallv1.Direction_DIRECTION_INBOUND, Decision: innerwallv1.PolicyDecision_POLICY_DECISION_ALLOWED, MatchedRuleID: ruleID, ConnectionCount: 10, FirstSeen: start, LastSeen: start.Add(time.Minute),
		}})
	}
	return &readFixture{store: st, flows: fl, reader: &readmodel.Reader{Store: st, Flows: fl, FlowWindow: time.Minute, Now: func() time.Time { return now }}, web: web, db: db, ruleID: ruleID, group: group}
}

// readSurface is a surface with a password set, a live token, and the
// read fixture behind the read endpoints.
type readSurface struct {
	*surface
	fx     *readFixture
	bearer map[string]string
}

func newReadSurface(t *testing.T) *readSurface {
	t.Helper()
	fx := newReadFixture(time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC))
	s := newSurface(t, api.Deps{Reads: fx.reader})
	s.setPassword(t, "Ada")
	token, _, err := s.operators.MintToken(context.Background(), "reads", 0)
	if err != nil {
		t.Fatal(err)
	}
	return &readSurface{surface: s, fx: fx, bearer: map[string]string{"Authorization": "Bearer " + token}}
}

func (s *readSurface) get(t *testing.T, path string) (*reply, map[string]any) {
	t.Helper()
	return s.do(t, s.client(false), request{method: http.MethodGet, path: path, headers: s.bearer})
}

// hasNull reports whether obj carries key with a JSON null, as opposed to
// leaving it out.
func hasNull(obj map[string]any, key string) bool {
	v, present := obj[key]
	return present && v == nil
}

// field walks a dotted path through a decoded JSON document.
func field(body any, path string) any {
	cur := body
	for _, key := range strings.Split(path, ".") {
		switch v := cur.(type) {
		case map[string]any:
			cur = v[key]
		case []any:
			idx := 0
			for _, c := range key {
				idx = idx*10 + int(c-'0')
			}
			if idx >= len(v) {
				return nil
			}
			cur = v[idx]
		default:
			return nil
		}
	}
	return cur
}

func expectInvalidParameter(t *testing.T, resp *reply, body map[string]any, param string) {
	t.Helper()
	expectProblem(t, resp, body, http.StatusBadRequest, api.ProblemInvalidParameter)
	if detail, _ := body["detail"].(string); !strings.HasPrefix(detail, "parameter "+param+":") {
		t.Fatalf("detail %q does not name parameter %s", detail, param)
	}
}

// TestReadEndpointsRequireCredential extends the middleware matrix to
// every read path: none is reachable without a credential, and each
// answers the same request once one is presented.
func TestReadEndpointsRequireCredential(t *testing.T) {
	s := newReadSurface(t)
	paths := []string{
		"/api/v1/flows/rollup?group_by=rule",
		"/api/v1/flows?workload=" + s.fx.db.String(),
		"/api/v1/flows/gaps",
		"/api/v1/workloads",
		"/api/v1/workloads/" + s.fx.db.String(),
		"/api/v1/workloads/" + s.fx.db.String() + "/rendered-policy",
		"/api/v1/workloads/counts",
		// Even a request that would be refused for its parameters is
		// refused for its credential first.
		"/api/v1/flows/rollup",
		"/api/v1/flows",
		"/api/v1/workloads/not-an-id",
	}
	c := s.client(false)
	for _, p := range paths {
		resp, body := s.do(t, c, request{method: http.MethodGet, path: p})
		expectProblem(t, resp, body, http.StatusUnauthorized, api.ProblemUnauthenticated)
		resp, body = s.do(t, c, request{method: http.MethodGet, path: p, headers: map[string]string{"Cookie": api.SessionCookie + "=" + strings.Repeat("A", 43)}})
		expectProblem(t, resp, body, http.StatusUnauthorized, api.ProblemUnauthenticated)
	}
	for _, p := range paths[:7] {
		resp, body := s.get(t, p)
		if resp.status != http.StatusOK {
			t.Fatalf("GET %s with a credential: %d %v", p, resp.status, body)
		}
	}
}

func TestRollupEndpoint(t *testing.T) {
	s := newReadSurface(t)
	bad := []struct{ query, param string }{
		{"", "group_by"},
		{"group_by=peer", "group_by"},
		{"group_by=rule%2Cpeer%2Cservice", "group_by"},
		{"group_by=rule&from=yesterday", "from"},
		{"group_by=rule&to=2026-09-13", "to"},
		{"group_by=rule&verdict=maybe", "verdict"},
		{"group_by=rule&direction=sideways", "direction"},
		{"group_by=rule&workload=not-an-id", "workload"},
		{"group_by=rule&label=novalue", "label"},
		{"group_by=rule&service=tcp", "service"},
		{"group_by=rule&order=alphabetical", "order"},
		{"group_by=rule&limit=0", "limit"},
		{"group_by=rule&from=2026-09-13T12:00:00Z&to=2026-09-13T11:00:00Z", "to"},
	}
	for _, tc := range bad {
		resp, body := s.get(t, "/api/v1/flows/rollup?"+tc.query)
		expectInvalidParameter(t, resp, body, tc.param)
		if tc.param == "group_by" && !strings.Contains(body["detail"].(string), flowstore.GroupByNames()) {
			t.Fatalf("group_by problem does not name the allowed set: %v", body["detail"])
		}
	}
	resp, body := s.get(t, "/api/v1/flows/rollup?group_by=rule&workload="+uuid.NewString())
	expectProblem(t, resp, body, http.StatusNotFound, api.ProblemNotFound)

	q := url.Values{"group_by": {"rule, peer"}, "verdict": {"would_block"}, "label": {"env=prod", "role=db"}, "service": {"tcp/5432"}, "order": {"recent"}, "limit": {"2"}, "from": {"2026-09-13T09:00:00Z"}}
	resp, body = s.get(t, "/api/v1/flows/rollup?"+q.Encode())
	if resp.status != http.StatusOK {
		t.Fatalf("rollup: %d %v", resp.status, body)
	}
	if ct := resp.header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content type %q", ct)
	}
	if got := field(body, "group_by"); len(got.([]any)) != 2 || got.([]any)[0] != "rule" || got.([]any)[1] != "peer" {
		t.Fatalf("group_by = %v", got)
	}
	if body["from"] != "2026-09-13T09:00:00Z" || body["to"] != "2026-09-13T12:00:00Z" || body["effective_from"] != "2026-09-13T10:00:00Z" || body["effective_to"] != "2026-09-13T11:05:00Z" {
		t.Fatalf("range fields = %v %v %v %v", body["from"], body["to"], body["effective_from"], body["effective_to"])
	}
	// The doubles truncate at the limit; the totals are the whole's.
	if body["truncated"] != true || body["group_count"] != float64(3) || field(body, "totals.connection_count") != float64(264) || len(field(body, "groups").([]any)) != 2 {
		t.Fatalf("bounds = truncated %v group_count %v totals %v", body["truncated"], body["group_count"], body["totals"])
	}
	if field(body, "groups.0.keys.rule.id") != s.fx.ruleID || field(body, "groups.0.keys.rule.protocol") != "tcp" || field(body, "groups.0.keys.peer.workload_id") != s.fx.web.String() || field(body, "groups.0.keys.peer.name") != "web-1" || field(body, "groups.0.keys.peer.labels.env") != "prod" || field(body, "groups.0.keys.peer.kind") != "workload" {
		t.Fatalf("group 0 keys = %v", field(body, "groups.0.keys"))
	}
	if field(body, "groups.0.connection_count") != float64(240) || field(body, "groups.0.flow_count") != float64(2) || field(body, "groups.0.first_seen") != "2026-09-13T10:00:00Z" {
		t.Fatalf("group 0 = %v", field(body, "groups.0"))
	}
	if v, present := field(body, "groups.1.keys").(map[string]any)["rule"]; !present || v != nil || field(body, "groups.1.keys.peer.address_group_id") != s.fx.group.ID.String() || field(body, "groups.1.keys.peer.name") != "office" {
		t.Fatalf("group 1 keys = %v", field(body, "groups.1.keys"))
	}
	// What reached the store is what was asked, resolved: the selector
	// to db-1, the service, the verdict, the order, the limit.
	sq := s.fx.flows.LastGroup
	if sq == nil || sq.GroupBy != flowstore.GroupByRulePeer || len(sq.WorkloadIDs) != 1 || sq.WorkloadIDs[0] != s.fx.db || sq.DstPort != 5432 || sq.Decision != innerwallv1.PolicyDecision_POLICY_DECISION_WOULD_BLOCK || sq.Order != flowstore.OrderByRecency || sq.Limit != 2 {
		t.Fatalf("store query = %+v", sq)
	}
	// Other groupings carry their own keys.
	resp, body = s.get(t, "/api/v1/flows/rollup?group_by=src,dst")
	if resp.status != http.StatusOK || field(body, "groups.2.keys.src.address") != "198.51.100.7" || field(body, "groups.2.keys.dst.hostname") != "db-1" || field(body, "groups.2.keys.dst.labels.role") != "db" {
		t.Fatalf("src,dst keys = %v", field(body, "groups.2.keys"))
	}
	resp, body = s.get(t, "/api/v1/flows/rollup?group_by=dst,service")
	if resp.status != http.StatusOK || field(body, "groups.2.keys.service.protocol") != "tcp" || field(body, "groups.2.keys.service.port") != float64(22) || field(body, "groups.2.keys.dst.id") != s.fx.db.String() {
		t.Fatalf("dst,service keys = %v", field(body, "groups.2.keys"))
	}
	if _, present := field(body, "groups.2").(map[string]any)["workload_count"]; present {
		t.Fatalf("dst,service group carries workload_count: %v", field(body, "groups.2"))
	}
	// Every service key, in every grouping that has one, names a protocol
	// the contract admits.
	for _, groupBy := range []string{"dst,service", "peer,service&verdict=would_block&label=role=db"} {
		resp, body = s.get(t, "/api/v1/flows/rollup?group_by="+groupBy)
		if resp.status != http.StatusOK {
			t.Fatalf("%s: %d %v", groupBy, resp.status, body)
		}
		for i, g := range field(body, "groups").([]any) {
			proto := g.(map[string]any)["keys"].(map[string]any)["service"].(map[string]any)["protocol"]
			switch proto {
			case "tcp", "udp", "icmp":
			default:
				t.Fatalf("%s group %d service protocol = %v", groupBy, i, proto)
			}
		}
	}
	// A rule group carries the workloads that reported it, as hit
	// counters with "matched on N workloads".
	resp, body = s.get(t, "/api/v1/flows/rollup?group_by=rule&verdict=would_block&label=role=db")
	if resp.status != http.StatusOK || field(body, "groups.1.workload_count") != float64(2) || field(body, "groups.2.workload_count") != float64(1) {
		t.Fatalf("rule groups = %v", field(body, "groups"))
	}
	if keys := field(body, "groups.1.keys").(map[string]any); len(keys) != 1 {
		t.Fatalf("rule keys = %v", keys)
	}
	resp, body = s.get(t, "/api/v1/flows/rollup?group_by=peer,service&verdict=would_block&label=role=db")
	if got := field(body, "group_by"); resp.status != http.StatusOK || len(got.([]any)) != 2 || got.([]any)[0] != "peer" || got.([]any)[1] != "service" {
		t.Fatalf("peer,service: %d group_by %v", resp.status, field(body, "group_by"))
	}
	if field(body, "groups.1.keys.peer.name") != "office" || field(body, "groups.1.keys.service.port") != float64(5432) || field(body, "groups.1.workload_count") != float64(2) || field(body, "groups.2.workload_count") != float64(1) {
		t.Fatalf("peer,service groups = %v", field(body, "groups"))
	}
	if keys := field(body, "groups.1.keys").(map[string]any); len(keys) != 2 {
		t.Fatalf("peer,service keys = %v", keys)
	}
	if sq := s.fx.flows.LastGroup; sq.GroupBy != flowstore.GroupByPeerService || len(sq.WorkloadIDs) != 1 || sq.WorkloadIDs[0] != s.fx.db || sq.Endpoint != flowstore.EndpointDst {
		t.Fatalf("store query = %+v", sq)
	}
	// A label scope selects the destination by default; endpoint=either
	// also selects the records its workloads sent.
	resp, body = s.get(t, "/api/v1/flows/rollup?group_by=src,dst&label=role%3Dweb&endpoint=either")
	if sq := s.fx.flows.LastGroup; resp.status != http.StatusOK || sq.Endpoint != flowstore.EndpointEither || len(sq.WorkloadIDs) != 1 || sq.WorkloadIDs[0] != s.fx.web {
		t.Fatalf("endpoint=either: %d %v, store query = %+v", resp.status, body, sq)
	}
	resp, body = s.get(t, "/api/v1/flows/rollup?group_by=src,dst&endpoint=src")
	expectInvalidParameter(t, resp, body, "endpoint")
	// A requirement outside the label grammar matches no label, so it is
	// refused, not answered with an empty rollup (ADR-0022).
	resp, body = s.get(t, "/api/v1/flows/rollup?group_by=src,dst&label=app%3Dweb%20env%3Dlab")
	expectInvalidParameter(t, resp, body, "label")
	if !strings.Contains(body["detail"].(string), `"web env=lab"`) {
		t.Fatalf("detail = %v", body["detail"])
	}
	resp, body = s.get(t, "/api/v1/flows/gaps?label=role%3D")
	expectInvalidParameter(t, resp, body, "label")
	resp, body = s.get(t, "/api/v1/workloads?label=ro%20le%3Ddb")
	expectInvalidParameter(t, resp, body, "label")
	// A scope matching nothing is an empty rollup with null bounds.
	resp, body = s.get(t, "/api/v1/flows/rollup?group_by=rule&label=role=cache")
	if resp.status != http.StatusOK || len(field(body, "groups").([]any)) != 0 || body["effective_from"] != nil || body["group_count"] != float64(0) {
		t.Fatalf("empty rollup = %v", body)
	}
}

func TestFlowsEndpoint(t *testing.T) {
	s := newReadSurface(t)
	resp, body := s.get(t, "/api/v1/flows")
	expectInvalidParameter(t, resp, body, "workload")
	resp, body = s.get(t, "/api/v1/flows?workload=nope")
	expectInvalidParameter(t, resp, body, "workload")
	resp, body = s.get(t, "/api/v1/flows?workload="+s.fx.db.String()+"&cursor=garbage")
	expectInvalidParameter(t, resp, body, "cursor")
	resp, body = s.get(t, "/api/v1/flows?workload="+s.fx.db.String()+"&limit=-1")
	expectInvalidParameter(t, resp, body, "limit")
	resp, body = s.get(t, "/api/v1/flows?workload="+uuid.NewString())
	expectProblem(t, resp, body, http.StatusNotFound, api.ProblemNotFound)

	resp, body = s.get(t, "/api/v1/flows?workload="+s.fx.db.String()+"&limit=2&peer="+s.fx.web.String()+"&service=tcp/5432&verdict=allowed&direction=inbound")
	if resp.status != http.StatusOK {
		t.Fatalf("flows: %d %v", resp.status, body)
	}
	if field(body, "workload.hostname") != "db-1" || len(field(body, "flows").([]any)) != 2 || body["next_cursor"] == nil {
		t.Fatalf("page 1 = %v", body)
	}
	f0 := field(body, "flows.0").(map[string]any)
	if f0["id"] != float64(5) || f0["window_start"] != "2026-09-13T10:40:00Z" || f0["verdict"] != "allowed" || f0["direction"] != "inbound" || field(f0, "service.port") != float64(5432) || field(f0, "peer.name") != "web-1" || field(f0, "rule.authored_rule_id") == nil || f0["src_address"] != "10.0.0.10" {
		t.Fatalf("flow 0 = %v", f0)
	}
	pq := s.fx.flows.LastPage
	if pq == nil || pq.PeerKey != s.fx.web.String() || pq.DstPort != 5432 || pq.Decision != innerwallv1.PolicyDecision_POLICY_DECISION_ALLOWED || pq.Direction != innerwallv1.Direction_DIRECTION_INBOUND || pq.Limit != 3 {
		t.Fatalf("store query = %+v", pq)
	}
	var ids []float64
	for _, f := range field(body, "flows").([]any) {
		ids = append(ids, f.(map[string]any)["id"].(float64))
	}
	for body["next_cursor"] != nil {
		resp, body = s.get(t, "/api/v1/flows?workload="+s.fx.db.String()+"&limit=2&cursor="+url.QueryEscape(body["next_cursor"].(string)))
		if resp.status != http.StatusOK {
			t.Fatalf("next page: %d %v", resp.status, body)
		}
		for _, f := range field(body, "flows").([]any) {
			ids = append(ids, f.(map[string]any)["id"].(float64))
		}
	}
	if len(ids) != 5 || ids[0] != 5 || ids[4] != 1 {
		t.Fatalf("walked %v", ids)
	}
}

func TestWorkloadEndpoints(t *testing.T) {
	s := newReadSurface(t)
	resp, body := s.get(t, "/api/v1/workloads")
	if resp.status != http.StatusOK || len(field(body, "workloads").([]any)) != 2 || body["next_cursor"] != nil {
		t.Fatalf("list: %d %v", resp.status, body)
	}
	// Fleet order: web-1's owned table is removed (below), so it ranks with
	// degraded db-1 at the top whatever its synced state, and leads it as
	// the more recently seen (issue #96).
	web := field(body, "workloads.0").(map[string]any)
	db := field(body, "workloads.1").(map[string]any)
	if db["id"] != s.fx.db.String() || db["hostname"] != "db-1" || db["mode"] != "simulation" || field(db, "labels.role") != "db" || field(db, "os.family") != "linux" {
		t.Fatalf("db-1 = %v", db)
	}
	if field(db, "sync.state") != "degraded" || field(db, "sync.inbound.desired.revision") != float64(5) || field(db, "sync.inbound.desired.mode") != "simulation" || field(db, "sync.inbound.desired.rendered_at") != "2026-09-13T11:30:00Z" || field(db, "sync.error") != "apply refused" {
		t.Fatalf("db-1 sync = %v", db["sync"])
	}
	// Not activated with its reason, on a kernel that enforces nothing of
	// this contract yet: revision 0 and no mode.
	if e := field(db, "sync.inbound.effective").(map[string]any); e["revision"] != float64(0) || !hasNull(e, "mode") || e["activation"] != "not-activated" || e["reason"] != "apply refused" || e["held_revision"] != float64(5) || !hasNull(e, "activated_at") || len(e["sets_behind_floor"].([]any)) != 0 || len(e["missing_segment_ids"].([]any)) != 0 {
		t.Fatalf("db-1 effective = %v", e)
	}
	// The per-workload version is gone from the surface.
	for _, k := range []string{"applied_version", "latest_version", "latest_rendered_at"} {
		if _, present := db["sync"].(map[string]any)[k]; present {
			t.Fatalf("sync still carries %s: %v", k, db["sync"])
		}
	}
	// The ack and failure instants are always present, null when none
	// has been recorded.
	if sync := db["sync"].(map[string]any); sync["last_apply_failed_at"] != "2026-09-13T10:00:00Z" || !hasNull(sync, "last_acked_at") {
		t.Fatalf("db-1 instants = %v", sync)
	}
	if field(db, "health.credential.state") != "renewal-failed" || field(db, "health.credential.last_error") != "authority unreachable" || field(db, "health.credential.expires_at") != "2026-09-13T14:00:00Z" || field(db, "health.dropped_flow_records") != float64(42) || field(db, "health.last_seen_at") != nil {
		t.Fatalf("db-1 health = %v", db["health"])
	}
	if field(db, "listening_services.0.port") != float64(5432) || field(db, "listening_services.0.protocol") != "tcp" {
		t.Fatalf("db-1 listening = %v", db["listening_services"])
	}
	if field(web, "sync.state") != "synced" || field(web, "health.credential.state") != "renews" || field(web, "health.last_seen_at") != "2026-09-13T11:59:00Z" || field(web, "agent.capabilities.0") != "nftables" || field(web, "addresses.0") != "10.0.0.10" {
		t.Fatalf("web-1 = %v", web)
	}
	if sync := web["sync"].(map[string]any); sync["last_acked_at"] != "2026-09-13T11:58:00Z" || !hasNull(sync, "last_apply_failed_at") {
		t.Fatalf("web-1 instants = %v", sync)
	}
	// The latest late renewal (issue #93): present with both instants,
	// and present and null for a workload that never renewed late.
	if field(web, "health.credential.last_late_renewal.renewed_at") != "2026-09-13T08:00:00Z" || field(web, "health.credential.last_late_renewal.expired_at") != "2026-09-12T18:00:00Z" {
		t.Fatalf("web-1 late renewal = %v", field(web, "health.credential"))
	}
	if c := field(db, "health.credential").(map[string]any); !hasNull(c, "last_late_renewal") {
		t.Fatalf("db-1 credential = %v", c)
	}
	// The credential the live stream presented (issue #112), apart from
	// the one last issued: web-1's stream opened before its renewal and
	// still holds the replaced credential. Present and null for a
	// workload with no stream recorded.
	if field(web, "health.credential.serial") != "2c" || field(web, "health.credential.expires_at") != "2026-09-14T08:00:00Z" ||
		field(web, "health.credential.last_presented.serial") != "1b" || field(web, "health.credential.last_presented.expires_at") != "2026-09-13T12:10:00Z" {
		t.Fatalf("web-1 credential = %v", field(web, "health.credential"))
	}
	if c := field(db, "health.credential").(map[string]any); !hasNull(c, "last_presented") || c["serial"] != "" {
		t.Fatalf("db-1 credential = %v", c)
	}
	// The owned table: synced on its version and removed on the host, the
	// state issue #64 makes visible; a workload whose agent has not said
	// reads unknown, with the instant present and null.
	if field(web, "health.owned_table.state") != "absent" || field(web, "health.owned_table.absent_since") != "2026-09-13T11:58:30Z" {
		t.Fatalf("web-1 owned table = %v", field(web, "health.owned_table"))
	}
	if ot := field(db, "health.owned_table").(map[string]any); ot["state"] != "unknown" || !hasNull(ot, "absent_since") {
		t.Fatalf("db-1 owned table = %v", ot)
	}
	// Flow report receipt and the liveness judged from it (issue #61):
	// one 30s ago is live in a one-minute window; none is not.
	if field(web, "health.last_flow_report_at") != "2026-09-13T11:59:30Z" || field(web, "health.telemetry_live") != true {
		t.Fatalf("web-1 telemetry = %v", web["health"])
	}
	if h := db["health"].(map[string]any); !hasNull(h, "last_flow_report_at") || h["telemetry_live"] != false {
		t.Fatalf("db-1 telemetry = %v", h)
	}

	for _, tc := range []struct{ query, param string }{{"mode=strict", "mode"}, {"sync_state=asleep", "sync_state"}, {"label=x", "label"}, {"cursor=x", "cursor"}, {"limit=many", "limit"}} {
		resp, body := s.get(t, "/api/v1/workloads?"+tc.query)
		expectInvalidParameter(t, resp, body, tc.param)
	}
	resp, body = s.get(t, "/api/v1/workloads?sync_state=synced&mode=enforced&label=role=web")
	if resp.status != http.StatusOK || len(field(body, "workloads").([]any)) != 1 || field(body, "workloads.0.hostname") != "web-1" {
		t.Fatalf("filtered list = %v", body)
	}
	resp, body = s.get(t, "/api/v1/workloads?limit=1")
	if resp.status != http.StatusOK || len(field(body, "workloads").([]any)) != 1 || body["next_cursor"] == nil {
		t.Fatalf("first page = %v", body)
	}
	resp, body = s.get(t, "/api/v1/workloads?limit=1&cursor="+url.QueryEscape(body["next_cursor"].(string)))
	if resp.status != http.StatusOK || field(body, "workloads.0.hostname") != "db-1" || body["next_cursor"] != nil {
		t.Fatalf("second page = %v", body)
	}

	// Counts: every state present, zero included, and the total their
	// sum plus removed; the literal segment is not read as a workload id.
	// Removed web-1 counts in removed and not as the synced it is stored
	// as (issue #96).
	resp, body = s.get(t, "/api/v1/workloads/counts")
	if resp.status != http.StatusOK || body["total"] != float64(2) || body["removed"] != float64(1) || field(body, "by_sync_state.degraded") != float64(1) || field(body, "by_sync_state.synced") != float64(0) || field(body, "by_sync_state.pending") != float64(0) || field(body, "by_sync_state.offline") != float64(0) {
		t.Fatalf("counts = %d %v", resp.status, body)
	}

	// Detail: the same shape.
	resp, body = s.get(t, "/api/v1/workloads/"+s.fx.db.String())
	if resp.status != http.StatusOK || body["hostname"] != "db-1" || field(body, "sync.state") != "degraded" || field(body, "sync.last_apply_failed_at") != "2026-09-13T10:00:00Z" || field(body, "health.credential.state") != "renewal-failed" {
		t.Fatalf("detail = %d %v", resp.status, body)
	}
	resp, body = s.get(t, "/api/v1/workloads/"+uuid.NewString())
	expectProblem(t, resp, body, http.StatusNotFound, api.ProblemNotFound)
	resp, body = s.get(t, "/api/v1/workloads/not-an-id")
	expectProblem(t, resp, body, http.StatusNotFound, api.ProblemNotFound)
	resp, body = s.get(t, "/api/v1/workloads/"+s.fx.db.String()+"/nothing")
	expectProblem(t, resp, body, http.StatusNotFound, api.ProblemNotFound)
	resp, body = s.do(t, s.client(false), request{method: http.MethodPost, path: "/api/v1/workloads", headers: s.bearer})
	expectProblem(t, resp, body, http.StatusMethodNotAllowed, api.ProblemMethodNotAllowed)
	if resp.header.Get("Allow") != "GET" {
		t.Fatalf("Allow %q", resp.header.Get("Allow"))
	}

	// Rendered policy: configuration only.
	resp, body = s.get(t, "/api/v1/workloads/"+s.fx.db.String()+"/rendered-policy")
	if resp.status != http.StatusOK || body["version"] != float64(5) || body["mode"] != "simulation" || body["terminal_verdict"] != "would_block" || body["rendered_at"] != "2026-09-13T11:30:00Z" || field(body, "workload.hostname") != "db-1" {
		t.Fatalf("rendered policy = %d %v", resp.status, body)
	}
	r0 := field(body, "rules.0").(map[string]any)
	if r0["id"] != s.fx.ruleID || r0["verdict"] != "allowed" || r0["protocol"] != "tcp" || field(r0, "ports.0.start") != float64(5432) || field(r0, "peer_cidrs.0") != "10.0.0.10/32" || field(r0, "ruleset.name") != "web-to-db" || field(r0, "ruleset.id") == nil || r0["description"] != "postgres from web" {
		t.Fatalf("rule 0 = %v", r0)
	}
	// Each rule names its sets and their generations; the peers are the
	// sets' members resolved when read (ADR-0024 decision 16).
	if len(field(r0, "sets").([]any)) != 1 || field(r0, "sets.0.id") != webSetID() || field(r0, "sets.0.generation") != float64(7) ||
		field(r0, "sets.0.peers.kind") != "selector" || field(r0, "sets.0.peers.selector.role.0") != "web" || field(r0, "sets.0.peers.address_group") != nil {
		t.Fatalf("rule 0 sets = %v", r0["sets"])
	}
	for k := range r0 {
		if strings.Contains(k, "count") {
			t.Fatalf("rendered policy carries a count: %s", k)
		}
	}
	// No per-rule instants exist in persisted state, and the ruleset's
	// are not substituted for them.
	for k := range field(r0, "ruleset").(map[string]any) {
		if strings.HasSuffix(k, "_at") {
			t.Fatalf("rendered rule carries a timestamp it has no persisted source for: ruleset.%s", k)
		}
	}
	resp, body = s.get(t, "/api/v1/workloads/"+s.fx.web.String()+"/rendered-policy")
	if resp.status != http.StatusOK || body["version"] != float64(0) || body["terminal_verdict"] != "blocked" || len(field(body, "rules").([]any)) != 0 {
		t.Fatalf("unrendered policy = %v", body)
	}
	resp, body = s.get(t, "/api/v1/workloads/"+uuid.NewString()+"/rendered-policy")
	expectProblem(t, resp, body, http.StatusNotFound, api.ProblemNotFound)
}

// TestFlowGapsEndpoint checks GET /flows/gaps: its parameters, the label
// scope and workload reaching the store as ids, and each gap encoded with
// its workload, kind, source (null for a buffer overflow), bounds, and
// count (null when unknown).
func TestFlowGapsEndpoint(t *testing.T) {
	s := newReadSurface(t)
	now := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	five := uint64(5)
	s.fx.flows.Gaps = []flowstore.GapRow{
		{ID: 1, WorkloadID: s.fx.db, Gap: flowstore.Gap{Kind: innerwallv1.EvidenceGapKind_EVIDENCE_GAP_KIND_SOURCE_OVERRUN, Source: innerwallv1.EvidenceSource_EVIDENCE_SOURCE_NFLOG, From: now.Add(-2 * time.Hour), To: now.Add(-2*time.Hour + 3*time.Second)}},
		{ID: 2, WorkloadID: s.fx.db, Gap: flowstore.Gap{Kind: innerwallv1.EvidenceGapKind_EVIDENCE_GAP_KIND_BUFFER_OVERFLOW, From: now.Add(-time.Hour), To: now.Add(-55 * time.Minute), Count: &five}},
	}
	bad := []struct{ query, param string }{
		{"from=yesterday", "from"},
		{"workload=not-an-id", "workload"},
		{"label=novalue", "label"},
		{"limit=0", "limit"},
		{"from=2026-09-13T12:00:00Z&to=2026-09-13T11:00:00Z", "to"},
	}
	for _, tc := range bad {
		resp, body := s.get(t, "/api/v1/flows/gaps?"+tc.query)
		expectInvalidParameter(t, resp, body, tc.param)
	}
	resp, body := s.get(t, "/api/v1/flows/gaps?workload="+uuid.NewString())
	expectProblem(t, resp, body, http.StatusNotFound, api.ProblemNotFound)

	resp, body = s.get(t, "/api/v1/flows/gaps?label=role%3Ddb&from=2026-09-13T00:00:00Z&to=2026-09-13T12:00:00Z&limit=10")
	if resp.status != http.StatusOK {
		t.Fatalf("gaps: %d %v", resp.status, body)
	}
	q := s.fx.flows.LastGaps
	if q == nil || len(q.WorkloadIDs) != 1 || q.WorkloadIDs[0] != s.fx.db || q.Limit != 11 {
		t.Fatalf("store query = %+v", q)
	}
	if body["from"] != "2026-09-13T00:00:00Z" || body["truncated"] != false || len(field(body, "gaps").([]any)) != 2 {
		t.Fatalf("gaps = %v", body)
	}
	g0 := field(body, "gaps.0").(map[string]any)
	if field(g0, "workload.hostname") != "db-1" || g0["kind"] != "buffer_overflow" || g0["source"] != nil || g0["count"] != float64(5) || g0["from"] != "2026-09-13T11:00:00Z" || g0["to"] != "2026-09-13T11:05:00Z" {
		t.Fatalf("gap 0 = %v", g0)
	}
	g1 := field(body, "gaps.1").(map[string]any)
	if g1["kind"] != "source_overrun" || g1["source"] != "nflog" || g1["count"] != nil {
		t.Fatalf("gap 1 = %v", g1)
	}
}

// webSetID is the id of the set the workloads labeled role=web are held
// in.
func webSetID() string {
	set := compiler.SelectorSet(policy.Selector{"role": {"web"}})
	return set.ID()
}

// TestWorkloadSyncStates checks the workload read's sync object in every
// state the surface distinguishes, list and detail alike: the state and
// activation words are the read model's names (the command line prints
// the same, TestWorkloadStatusSpeaksTheReadModelsWords), the desired
// revision stands beside the effective one, a waiting direction names its
// sets with what they hold, the reconciliation pass stands beside both
// without changing the state, and the per-workload version is gone.
func TestWorkloadSyncStates(t *testing.T) {
	now := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	st, cases := readmodeltest.SyncCaseStore(now)
	reader := &readmodel.Reader{Store: st, Flows: &readmodeltest.MemFlows{}, Now: func() time.Time { return now }}
	s := newSurface(t, api.Deps{Reads: reader})
	s.setPassword(t, "Ada")
	token, _, err := s.operators.MintToken(context.Background(), "reads", 0)
	if err != nil {
		t.Fatal(err)
	}
	rs := &readSurface{surface: s, bearer: map[string]string{"Authorization": "Bearer " + token}}
	_, list := rs.get(t, "/api/v1/workloads")
	listed := map[string]map[string]any{}
	for _, w := range field(list, "workloads").([]any) {
		wm := w.(map[string]any)
		listed[wm["id"].(string)] = wm
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			resp, body := rs.get(t, "/api/v1/workloads/"+c.Record.ID.String())
			if resp.status != http.StatusOK {
				t.Fatalf("detail: %d %v", resp.status, body)
			}
			for _, w := range []map[string]any{body, listed[c.Record.ID.String()]} {
				sync := w["sync"].(map[string]any)
				if sync["state"] != c.State || sync["state"] != readmodel.SyncStateName(c.Record.SyncState) {
					t.Fatalf("state = %v, want %s", sync["state"], c.State)
				}
				for _, k := range []string{"applied_version", "latest_version", "latest_rendered_at"} {
					if _, present := sync[k]; present {
						t.Fatalf("sync carries %s", k)
					}
				}
				if field(w, "sync.inbound.desired.revision") != float64(c.Record.Inbound.Desired.Revision) || field(w, "sync.inbound.desired.mode") != "enforced" {
					t.Fatalf("desired = %v", field(w, "sync.inbound.desired"))
				}
				if c.Activation == "" {
					if !hasNull(field(w, "sync.inbound").(map[string]any), "effective") {
						t.Fatalf("effective = %v, want null", field(w, "sync.inbound.effective"))
					}
				} else if field(w, "sync.inbound.effective.activation") != c.Activation || field(w, "sync.inbound.effective.activation") != string(c.Record.Inbound.Effective.Activation) ||
					field(w, "sync.inbound.effective.revision") != float64(c.Record.Inbound.Effective.Revision) || field(w, "sync.inbound.effective.reason") != c.Record.Inbound.Effective.Reason {
					t.Fatalf("effective = %v", field(w, "sync.inbound.effective"))
				}
				if len(c.WaitsFor) > 0 {
					behind := field(w, "sync.inbound.effective.sets_behind_floor").([]any)
					if len(behind) != 2 || field(behind[0], "set_id") != c.WaitsFor[0] || field(behind[0], "floor") != float64(7) || field(behind[0], "held_generation") != float64(6) ||
						field(behind[0], "peers.kind") != "selector" || field(behind[0], "peers.selector.role.0") != "db" || field(behind[0], "peers.address_group") != nil {
						t.Fatalf("selector set = %v", behind)
					}
					if field(behind[1], "set_id") != c.WaitsFor[1] || field(behind[1], "held_generation") != float64(0) || field(behind[1], "peers.kind") != "address-group" ||
						field(behind[1], "peers.address_group.name") != "office" || field(behind[1], "peers.address_group.id") != readmodeltest.SyncCaseGroup.ID.String() || field(behind[1], "peers.selector") != nil {
						t.Fatalf("address group set = %v", behind[1])
					}
				}
				if c.Name == "contract version refused" && (field(w, "sync.refusal.kind") != readmodel.RefusalContractVersion || field(w, "sync.refusal.agent_contract_version") != float64(0) || field(w, "sync.refusal.control_plane_contract_version") != float64(1)) {
					t.Fatalf("refusal = %v", field(w, "sync.refusal"))
				}
				checkReconciliation(t, c, w)
				if c.Name == "offline" && field(w, "sync.inbound.effective.reported_at") != "2026-09-13T11:59:30Z" {
					t.Fatalf("offline effective = %v", field(w, "sync.inbound.effective"))
				}
			}
		})
	}
}

// checkReconciliation holds a workload's encoded reconciliation pass to
// the case: null when none is reported; otherwise the read model's state
// name, the revision, the instants and the duration, the agent's reason,
// and every count under the read model's name in its order, with the
// agent's number.
func checkReconciliation(t *testing.T, c readmodeltest.SyncCase, w map[string]any) {
	t.Helper()
	inbound := field(w, "sync.inbound").(map[string]any)
	if c.Reconciliation == "" {
		if !hasNull(inbound, "reconciliation") {
			t.Fatalf("reconciliation = %v, want null", inbound["reconciliation"])
		}
		return
	}
	rc := inbound["reconciliation"].(map[string]any)
	want := c.Record.Inbound.Reconciliation
	if rc["state"] != c.Reconciliation || rc["state"] != string(want.State) || rc["revision"] != float64(4) || rc["reason"] != want.Reason {
		t.Fatalf("reconciliation = %v", rc)
	}
	switch c.Name {
	case "synced, pass pending":
		if !hasNull(rc, "started_at") || !hasNull(rc, "finished_at") || !hasNull(rc, "duration_ms") {
			t.Fatalf("pending = %v", rc)
		}
	case "synced, pass running":
		if rc["started_at"] != "2026-09-13T11:59:10Z" || !hasNull(rc, "finished_at") || !hasNull(rc, "duration_ms") {
			t.Fatalf("running = %v", rc)
		}
	default:
		if rc["started_at"] != "2026-09-13T11:59:10Z" || rc["finished_at"] == nil || rc["duration_ms"] != float64(1250) {
			t.Fatalf("finished = %v", rc)
		}
	}
	counts := rc["counts"].([]any)
	names := readmodel.ReconciliationCountNames()
	if len(counts) != len(names) {
		t.Fatalf("counts = %v, names %v", counts, names)
	}
	for i, name := range names {
		if field(counts[i], "name") != name || field(counts[i], "value") != float64(want.Counts[i].Value) {
			t.Fatalf("count %d = %v, want %s %d", i, counts[i], name, want.Counts[i].Value)
		}
	}
	if c.Name == "synced, pass complete" && (field(counts[0], "value") != float64(120) || field(counts[5], "name") != "revocations_failed" || field(counts[5], "value") != float64(1)) {
		t.Fatalf("complete counts = %v", counts)
	}
}
