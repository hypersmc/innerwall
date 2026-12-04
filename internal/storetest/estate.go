package storetest

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"github.com/google/uuid"

	"github.com/innerwall-dev/innerwall/internal/compiler"
	"github.com/innerwall-dev/innerwall/internal/enroll"
	"github.com/innerwall-dev/innerwall/internal/flowstore"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/ingest"
	"github.com/innerwall-dev/innerwall/internal/policy"
	"github.com/innerwall-dev/innerwall/internal/registry"
	"github.com/innerwall-dev/innerwall/internal/rendered"
	"github.com/innerwall-dev/innerwall/internal/store"
)

// An estate app is one label group of the review estate: its app label,
// how many workloads carry it, and the mode they run in.
type estateApp struct {
	app  string
	tier string
	n    int
	mode innerwallv1.EnforcementMode
}

// estateTraffic is one source-to-destination edge of the review estate:
// connections per workload pair per window on one port. The decision
// follows from the destination's mode: a visibility destination
// observes, a simulating one allows or would block, an enforced one
// allows or blocks, and whether a rule admits the source decides which.
type estateTraffic struct {
	src, dst string
	port     uint16
	conns    uint64
}

const (
	visibility = innerwallv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY
	simulation = innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION
	enforced   = innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED
)

var estateApps = []estateApp{
	{"ci-runners", "infra", 6, visibility},
	{"storefront-web", "web", 24, visibility},
	{"bastion", "infra", 2, visibility},
	{"storefront-api", "api", 18, visibility},
	{"search", "api", 9, visibility},
	{"checkout", "api", 42, simulation},
	{"billing", "api", 16, visibility},
	{"auth", "api", 61, enforced},
	{"metrics-collector", "infra", 4, visibility},
	{"ledger", "api", 8, simulation},
}

// The simulation review's states on the checkout scope: two of its
// workloads were never moved out of visibility, and one refused its
// latest apply and still enforces the version before it. Hosts are named
// by their number within the app.
var (
	estateVisibilityHosts = map[string]bool{"checkout-prod-41": true, "checkout-prod-42": true}
	estateDegradedHost    = "checkout-prod-07"
)

// estateSkewedHost is the agent whose clock is 72 minutes behind, as a
// VM's is after its host slept: its flow reports show the skew, and its
// detail notes it above the flow table.
const estateSkewedHost = "billing-prod-06"

// The unlabeled workloads, enrolled with no labels at all.
const estateUnlabeled = 30

var estateEdges = []estateTraffic{
	{"office", "bastion", 22, 600},
	{"office", "checkout", 22, 20},
	{"office", "unlabeled", 22, 44},
	{"corp-vpn", "checkout", 8443, 155},
	{"corp-vpn", "auth", 8443, 470},
	{"corp-vpn", "storefront-api", 8443, 1050},
	{"ci-runners", "search", 9200, 2200},
	{"ci-runners", "auth", 8443, 7},
	{"storefront-web", "storefront-api", 8443, 445_500},
	{"storefront-api", "checkout", 8443, 206_440},
	{"storefront-api", "auth", 8443, 116_500},
	{"storefront-api", "search", 9200, 60_000},
	{"storefront-api", "billing", 8443, 29_000},
	{"bastion", "checkout", 22, 44},
	{"bastion", "auth", 22, 30},
	{"bastion", "billing", 22, 15},
	{"checkout", "billing", 8443, 38_000},
	{"checkout", "auth", 8443, 45_500},
	{"unlabeled", "billing", 5432, 950},
	{"metrics-collector", "checkout", 9100, 9_102},
	{"metrics-collector", "auth", 9100, 13_500},
	{"metrics-collector", "billing", 9100, 5_500},
	{"metrics-collector", "search", 9100, 3_000},
	{"unknown", "checkout", 22, 1},
	{"unknown", "auth", 22, 4},
	{"billing", "ledger", 8443, 12_400},
	{"bastion", "ledger", 22, 36},
}

// estateAdmits is what the review estate's rulesets admit: which source
// may reach which destination, by the rule the flows name.
var estateAdmits = map[string][]string{
	"checkout": {"storefront-api", "bastion", "corp-vpn"},
	"auth":     {"storefront-api", "checkout", "bastion", "metrics-collector", "corp-vpn"},
	// Everything that reaches the ledger is admitted, its workloads all
	// simulate and sync: the scope a review finds safe to enforce.
	"ledger": {"billing", "bastion"},
}

// SeedEstate adds a review estate to a fleet Seed has loaded: the label
// groups, address groups, modes, and traffic of the flow map's design
// (a few hundred workloads under ten app labels plus thirty unlabeled
// ones, two address groups, and unknown sources), so the map and the
// fleet can be reviewed at the shape they were designed for. extra adds
// that many more app groups of three workloads each, every one reached
// by the storefront API, to exercise the map at estate scale. Every
// instant is relative to f.Now. It is development data only; no test
// asserts on its shape beyond that it loads.
func SeedEstate(ctx context.Context, s *store.Store, f *Fleet, extra int) error {
	if extra < 0 || extra > 700 {
		return fmt.Errorf("extra app groups %d: want 0 to 700", extra)
	}
	apps := append([]estateApp(nil), estateApps...)
	edges := append([]estateTraffic(nil), estateEdges...)
	for i := 1; i <= extra; i++ {
		name := fmt.Sprintf("svc-%03d", i)
		apps = append(apps, estateApp{name, "api", 3, visibility})
		edges = append(edges, estateTraffic{"storefront-api", name, 8443, 50 + 7*uint64(i)}) //nolint:gosec // i is in 1..700
	}

	members := map[string][]identity.WorkloadID{}
	addrs := map[identity.WorkloadID]netip.Addr{}
	modeOf := map[identity.WorkloadID]innerwallv1.EnforcementMode{}
	var degraded, skewed identity.WorkloadID
	enrolled := f.Now.Add(-20 * 24 * time.Hour)
	enrollOne := func(hostname string, labels []enroll.Label, addr netip.Addr) (identity.WorkloadID, error) {
		id, err := identity.NewWorkloadID()
		if err != nil {
			return id, err
		}
		w := enroll.Workload{ID: id, TokenID: f.Token.ID, Hostname: hostname, Labels: labels, EnrolledAt: enrolled, CredentialSerial: hostname + "-1", CredentialExpiresAt: f.Now.Add(18 * time.Hour)}
		if err := s.CreateWorkload(ctx, w, enrolled); err != nil {
			return id, err
		}
		facts := &innerwallv1.HostFacts{Hostname: hostname, Os: &innerwallv1.OsInfo{Family: "linux", Name: "debian", Version: "13", KernelVersion: "6.12", Architecture: "amd64"}, Interfaces: []*innerwallv1.NetworkInterface{{Name: "eth0", Addresses: []string{addr.String() + "/16"}}}}
		if _, err := s.RecordFacts(ctx, id, facts, enrolled); err != nil {
			return id, err
		}
		// Renewed six hours ago for a day, as the agent does by the
		// two-thirds mark of each lifetime: the next renewal falls due in
		// ten hours.
		renewed := f.Now.Add(-6 * time.Hour)
		if err := s.RecordRenewal(ctx, id, hostname+"-2", renewed.Add(24*time.Hour), renewed, nil); err != nil {
			return id, err
		}
		addrs[id] = addr
		return id, nil
	}
	for ai, a := range apps {
		for i := 1; i <= a.n; i++ {
			// 10.64.0.0/10 holds the estate: one /16-ish block per app.
			addr := netip.AddrFrom4([4]byte{10, byte(64 + ai/4), byte(ai%4*64 + i/250), byte(i % 250)})
			labels := []enroll.Label{{Key: "app", Value: a.app}, {Key: "env", Value: "prod"}, {Key: "tier", Value: a.tier}}
			hostname := fmt.Sprintf("%s-prod-%02d", a.app, i)
			id, err := enrollOne(hostname, labels, addr)
			if err != nil {
				return err
			}
			m := a.mode
			if estateVisibilityHosts[hostname] {
				m = visibility
			}
			if err := s.SetWorkloadMode(ctx, id, m); err != nil {
				return err
			}
			if hostname == estateDegradedHost {
				degraded = id
			}
			if hostname == estateSkewedHost {
				skewed = id
			}
			modeOf[id] = m
			members[a.app] = append(members[a.app], id)
		}
	}
	for i := 1; i <= estateUnlabeled; i++ {
		id, err := enrollOne(fmt.Sprintf("legacy-vm-%04d", 100+i), nil, netip.AddrFrom4([4]byte{10, 250, 0, byte(i)}))
		if err != nil {
			return err
		}
		modeOf[id] = visibility
		members["unlabeled"] = append(members["unlabeled"], id)
	}

	// A first render before any estate ruleset exists, so the workloads
	// the rulesets scope advance to a later version when they land and a
	// workload that refused the later one can still hold the first.
	engine := &compiler.Engine{Store: s}
	if _, err := engine.Render(ctx); err != nil {
		return err
	}
	authoring := &policy.Authoring{Store: s, Renderer: renderer{engine}, Now: func() time.Time { return f.Now.Add(-6 * time.Hour) }}
	corpVPN := policy.AddressGroup{Name: "corp-vpn", CIDRs: []string{"10.40.0.0/16"}}
	if err := authoring.CreateAddressGroup(ctx, &corpVPN); err != nil {
		return err
	}
	// SSH is a named service definition, so the bastion's rules reference
	// it rather than stating tcp/22 inline: the policy editor draws a
	// reference apart from an inline entry. The rendered rules are the
	// same either way.
	ssh := policy.Service{Name: "ssh", Entries: []policy.ServiceEntry{{Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []policy.PortRange{{Start: 22, End: 22}}}}}
	if err := authoring.CreateService(ctx, &ssh); err != nil {
		return err
	}
	// The seed's office group is 192.0.2.0/24; the estate's office traffic
	// comes from inside it.
	peerFor := func(src string) policy.Peer {
		if src == "corp-vpn" {
			return policy.Peer{Kind: policy.PeerAddressGroup, AddressGroupID: corpVPN.ID}
		}
		return policy.Peer{Kind: policy.PeerWorkloads, Workloads: policy.Selector{"app": {src}}}
	}
	ruleFor := map[[2]string]string{}
	for _, dst := range []string{"checkout", "auth", "ledger"} {
		rs := policy.Ruleset{Name: dst + "-inbound", Description: "what reaches " + dst, Enabled: true, Scope: policy.Selector{"app": {dst}}}
		for _, src := range estateAdmits[dst] {
			r := policy.Rule{
				Direction: innerwallv1.Direction_DIRECTION_INBOUND, Enabled: true, Description: src + " to " + dst,
				Peers: []policy.Peer{peerFor(src)},
			}
			port := uint32(8443)
			if src == "metrics-collector" {
				port = 9100
			}
			if src == "bastion" {
				r.ServiceIDs = []uuid.UUID{ssh.ID}
			} else {
				r.Entries = []policy.ServiceEntry{{Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []policy.PortRange{{Start: port, End: port}}}}
			}
			rs.Rules = append(rs.Rules, r)
		}
		if dst == "checkout" {
			// Collectors scrape the checkout workloads' exporters, and the
			// rule that would admit them was authored but left disabled.
			rs.Rules = append(rs.Rules, policy.Rule{
				Direction: innerwallv1.Direction_DIRECTION_INBOUND, Enabled: false, Description: "metrics-scrape",
				Peers:   []policy.Peer{peerFor("metrics-collector")},
				Entries: []policy.ServiceEntry{{Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Ports: []policy.PortRange{{Start: 9100, End: 9100}}}},
			})
		}
		if err := authoring.CreateRuleset(ctx, &rs); err != nil {
			return err
		}
		for i, src := range estateAdmits[dst] {
			ruleFor[[2]string{src, dst}] = rendered.RuleID(rs.Rules[i].ID.String(), innerwallv1.Protocol_PROTOCOL_TCP)
		}
	}
	if _, err := engine.Render(ctx); err != nil {
		return err
	}

	// Every estate agent is connected and synced, except a few that
	// dropped flow records, so the map warns that it may be incomplete,
	// and the one checkout workload that refused its latest version.
	droppers := map[identity.WorkloadID]bool{members["checkout"][30]: true, members["auth"][7]: true, members["billing"][2]: true, members["ledger"][2]: true}
	for _, ids := range members {
		for _, id := range ids {
			p, err := s.GetWorkloadPolicy(ctx, id)
			if err != nil {
				return err
			}
			v := p.GetVersion()
			seen := f.Now.Add(-20 * time.Second)
			if err := s.RecordAgent(ctx, id, registry.AgentInfo{Version: "0.3.0", Capabilities: []string{"nftables", "conntrack"}}, nil, seen); err != nil {
				return err
			}
			if id == degraded && v > 1 {
				if err := reportApplyFailed(ctx, s, id, v-1, v, "apply refused: set element exceeds the table's size", seen); err != nil {
					return err
				}
			} else if err := reportCommitted(ctx, s, id, v, seen); err != nil {
				return err
			}
			var dropped uint64
			if droppers[id] {
				dropped = 212
			}
			if err := s.RecordHeartbeat(ctx, id, registry.Heartbeat{DroppedFlowRecords: dropped, OwnedTable: innerwallv1.OwnedTableState_OWNED_TABLE_STATE_PRESENT}, seen); err != nil {
				return err
			}
		}
	}
	if err := s.RecordClockReading(ctx, skewed, -72*time.Minute, true, f.Now.Add(-40*time.Second)); err != nil {
		return err
	}

	workloads, err := s.ListWorkloads(ctx)
	if err != nil {
		return err
	}
	groups, err := s.ListAddressGroups(ctx)
	if err != nil {
		return err
	}
	index := ingest.BuildIndex(workloads, groups)
	// Sources that are not workloads: addresses inside the address
	// groups, and addresses no group holds.
	unmanaged := map[string][]netip.Addr{
		"office":   {netip.MustParseAddr("192.0.2.21"), netip.MustParseAddr("192.0.2.22")},
		"corp-vpn": {netip.MustParseAddr("10.40.3.7"), netip.MustParseAddr("10.40.9.12"), netip.MustParseAddr("10.40.12.4")},
		"unknown":  {netip.MustParseAddr("198.51.100.19"), netip.MustParseAddr("198.51.100.44"), netip.MustParseAddr("203.0.113.61")},
	}
	// The decision follows from the destination workload's own mode, so a
	// workload left in visibility inside a simulating scope observes.
	decision := func(src, dst string, to identity.WorkloadID) (innerwallv1.PolicyDecision, string) {
		rule, admitted := ruleFor[[2]string{src, dst}]
		switch modeOf[to] {
		case innerwallv1.EnforcementMode_ENFORCEMENT_MODE_UNSPECIFIED, visibility:
			return innerwallv1.PolicyDecision_POLICY_DECISION_OBSERVED, ""
		case simulation:
			if admitted {
				return innerwallv1.PolicyDecision_POLICY_DECISION_ALLOWED, rule
			}
			return innerwallv1.PolicyDecision_POLICY_DECISION_WOULD_BLOCK, ""
		case enforced:
			if admitted {
				return innerwallv1.PolicyDecision_POLICY_DECISION_ALLOWED, rule
			}
			return innerwallv1.PolicyDecision_POLICY_DECISION_BLOCKED, ""
		default:
			return innerwallv1.PolicyDecision_POLICY_DECISION_OBSERVED, ""
		}
	}
	for _, start := range []time.Time{f.Window1, f.Window2} {
		byDst := map[identity.WorkloadID][]flowstore.Record{}
		for _, e := range edges {
			dsts := members[e.dst]
			// Each edge reaches a handful of the destination's workloads
			// from a handful of its sources, spread by the edge's index.
			var srcs []netip.Addr
			if u, ok := unmanaged[e.src]; ok {
				srcs = u
			} else {
				for _, id := range members[e.src] {
					srcs = append(srcs, addrs[id])
				}
			}
			for i := 0; i < min(4, len(dsts)); i++ {
				dst := dsts[(i*7)%len(dsts)]
				src := srcs[i%len(srcs)]
				d, rule := decision(e.src, e.dst, dst)
				conns := max(1, e.conns/uint64(min(4, len(dsts)))) //nolint:gosec // at most 4
				byDst[dst] = append(byDst[dst], flowstore.Record{
					Peer: index.Resolve(src), SrcAddress: src, DstAddress: addrs[dst], DstPort: e.port,
					Protocol: innerwallv1.Protocol_PROTOCOL_TCP, Direction: innerwallv1.Direction_DIRECTION_INBOUND, Decision: d,
					MatchedRuleID: rule, ConnectionCount: conns, ByteCount: conns * 900,
					FirstSeen: start.Add(10 * time.Second), LastSeen: start.Add(f.WindowLength - 10*time.Second),
				})
			}
		}
		for dst, records := range byDst {
			w := flowstore.Window{WorkloadID: dst, Start: start, End: start.Add(f.WindowLength), Records: records}
			if _, err := s.Flows().WriteWindow(ctx, w); err != nil {
				return err
			}
		}
	}
	return seedEvidenceGaps(ctx, s, f)
}

// seedEvidenceGaps gives the fleet's db-1 a lost-evidence state: its log
// source overran for seven seconds inside the second window, which fails
// the review of its scope on missing evidence, and its buffer dropped the
// 42 records its heartbeat counts half an hour before the first window,
// which the map and its detail show over the day. The heartbeat counts
// three overruns.
func seedEvidenceGaps(ctx context.Context, s *store.Store, f *Fleet) error {
	lost := uint64(42)
	w := flowstore.Window{WorkloadID: f.DB, Start: f.Window2, End: f.Window2.Add(f.WindowLength), Gaps: []flowstore.Gap{
		{Kind: innerwallv1.EvidenceGapKind_EVIDENCE_GAP_KIND_SOURCE_OVERRUN, Source: innerwallv1.EvidenceSource_EVIDENCE_SOURCE_NFLOG, From: f.Window2.Add(90 * time.Second), To: f.Window2.Add(97 * time.Second)},
		{Kind: innerwallv1.EvidenceGapKind_EVIDENCE_GAP_KIND_BUFFER_OVERFLOW, From: f.Window1.Add(-30 * time.Minute), To: f.Window1.Add(-25 * time.Minute), Count: &lost},
	}}
	if _, err := s.Flows().WriteWindow(ctx, w); err != nil {
		return err
	}
	return s.RecordHeartbeat(ctx, f.DB, registry.Heartbeat{DroppedFlowRecords: 42, SourceOverruns: 3, RenewalError: "renewal refused: authority unreachable", OwnedTable: innerwallv1.OwnedTableState_OWNED_TABLE_STATE_PRESENT}, f.Now.Add(-5*time.Minute))
}
