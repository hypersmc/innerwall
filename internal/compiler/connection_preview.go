package compiler

import (
	"net/netip"

	nolateralv1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
	"github.com/nolateral/nolateral/internal/identity"
	"github.com/nolateral/nolateral/internal/policy"
)

// ConnectionDecision is a model of a new connection, not a packet verdict.
// Current is persisted desired allow-list membership, not agent enforcement.
type ConnectionDecision struct {
	Current string `json:"current"`
	Future string `json:"future"`
	Reason string `json:"reason"`
	CurrentMode string `json:"current_mode"`
	LegacyRuleIDs []string `json:"legacy_rule_ids"`
}

// ConnectionPreview reuses the compiler's resolved live and template-assigned
// peers and service ranges. Explicit draft blocks override inherited allows;
// opposing explicit proposals are unresolved. Defaults are scenario inputs.
type ConnectionPreview struct {
	current, future *nolateralv1.WorkloadPolicy
	proposals *policy.DraftSimulation
	inboundDefault, outboundDefault string
}

func NewConnectionPreview(p *TemplatePreview, id identity.WorkloadID, inboundDefault, outboundDefault string) *ConnectionPreview {
	return &ConnectionPreview{current:p.Current[id], future:p.Future[id], proposals:policy.NewDraftSimulation(p.Templates,id.UUID()), inboundDefault:inboundDefault, outboundDefault:outboundDefault}
}

func matchingInbound(p *nolateralv1.WorkloadPolicy, remote netip.Addr, protocol string, port int) []string {
	out := []string{}
	for _, r := range p.GetInboundRules() {
		if policy.ProtocolName(r.GetProtocol()) != protocol {
			continue
		}
		portMatch := len(r.GetPorts()) == 0
		for _, pr := range r.GetPorts() {
			if int(pr.GetStart()) <= port && port <= int(pr.GetEnd()) {
				portMatch = true
			}
		}
		if !portMatch { continue }
		for _, cidr := range r.GetPeerCidrs() {
			prefix, err := netip.ParsePrefix(cidr)
			if err == nil && prefix.Contains(remote) {
				out = append(out,r.GetRuleId())
				break
			}
		}
	}
	return out
}

func (s *ConnectionPreview) Evaluate(direction string, remote netip.Addr, protocol string, port int) ConnectionDecision {
	d := ConnectionDecision{Current:"unknown", Future:"unknown", Reason:"invalid or missing connection data", CurrentMode:"unknown", LegacyRuleIDs:[]string{}}
	if s.current != nil { d.CurrentMode = policy.ModeName(s.current.GetMode()) }
	if !remote.IsValid() || remote.Zone() != "" ||
		(direction != "inbound" && direction != "outbound") ||
		(protocol != "tcp" && protocol != "udp" && protocol != "icmp") ||
		(protocol == "icmp" && port != 0) || (protocol != "icmp" && (port < 1 || port > 65535)) {
		return d
	}
	remote = remote.Unmap()
	if direction == "inbound" && s.current != nil {
		d.Current = "block"
		if len(matchingInbound(s.current,remote,protocol,port)) > 0 { d.Current = "allow" }
	}
	if s.future == nil {
		d.Reason = "workload inactive or missing from authored snapshot"
		return d
	}
	if direction == "inbound" {
		d.LegacyRuleIDs = matchingInbound(s.future,remote,protocol,port)
	}
	switch s.proposals.EvaluateRemote(direction,remote,protocol,port) {
	case "conflict":
		d.Future, d.Reason = "conflict", "opposing explicit proposals"
	case "block":
		d.Future, d.Reason = "block", "explicit block proposal"
	case "allow":
		d.Future, d.Reason = "allow", "explicit allow proposal"
	default:
		switch {
		case len(d.LegacyRuleIDs) > 0:
			d.Future, d.Reason = "allow", "inherited allow rule"
		case direction == "inbound":
			d.Future, d.Reason = s.inboundDefault, "inbound scenario default"
		default:
			d.Future, d.Reason = s.outboundDefault, "outbound scenario default"
		}
	}
	return d
}

func (s *ConnectionPreview) Groups(direction string) []policy.DraftSimulationGroup {
	return s.proposals.Groups(direction)
}

func (s *ConnectionPreview) ProposalOutcome(direction string, remote netip.Addr, protocol string, port int) string {
	return s.proposals.EvaluateRemote(direction,remote,protocol,port)
}
