package policy

import (
	"net/netip"
	"sort"

	"github.com/google/uuid"
)

// DraftSimulationKey identifies a single recorded service at the reporting workload.
// The workload is scoped when the index is constructed; the address is the actual
// remote endpoint, not a resolved peer label or address-group identity.
type DraftSimulationKey struct {
	Direction string `json:"direction"`
	RemoteCIDR string `json:"remote_cidr"`
	Protocol string `json:"protocol"`
	Port int `json:"port"`
}

type DraftSimulationMatch struct {
	TemplateID uuid.UUID `json:"template_id"`
	TemplateName string `json:"template_name"`
	TemplateVersion string `json:"template_version"`
	RuleID uuid.UUID `json:"rule_id"`
	Action string `json:"action"`
}

type DraftSimulationGroup struct {
	DraftSimulationKey
	Outcome string `json:"outcome"`
	Matches []DraftSimulationMatch `json:"matches"`
}

// DraftSimulation evaluates only saved flow proposals; it never consults a
// publisher or treats absence of a proposal as an implicit deny.
type DraftSimulation struct {
	groups map[DraftSimulationKey]DraftSimulationGroup
}

func NewDraftSimulation(templates []Template, workload uuid.UUID) *DraftSimulation {
	s := &DraftSimulation{groups: make(map[DraftSimulationKey]DraftSimulationGroup)}
	for i := range templates {
		t := &templates[i]
		for j := range t.DraftRules {
			r := &t.DraftRules[j]
			if r.WorkloadID != workload || (r.Action != "allow" && r.Action != "block") {
				continue
			}
			prefix, err := netip.ParsePrefix(r.RemoteCIDR)
			if err != nil || prefix.Addr().Is4In6() {
				continue
			}
			key := DraftSimulationKey{Direction: r.Direction, RemoteCIDR: prefix.Masked().String(), Protocol: r.Protocol, Port: r.Port}
			g := s.groups[key]
			g.DraftSimulationKey = key
			if g.Outcome == "" {
				g.Outcome = r.Action
			} else if g.Outcome != r.Action {
				g.Outcome = "conflict"
			}
			g.Matches = append(g.Matches, DraftSimulationMatch{TemplateID: t.ID, TemplateName: t.Name, TemplateVersion: FormatVersion(t.Version), RuleID: r.ID, Action: r.Action})
			s.groups[key] = g
		}
	}
	return s
}

func (s *DraftSimulation) Evaluate(direction string, src, dst netip.Addr, protocol string, port int) string {
	var remote netip.Addr
	switch direction {
	case "inbound":
		remote = src
	case "outbound":
		remote = dst
	default:
		return "no_proposal"
	}
	if !remote.IsValid() || remote.Zone() != "" {
		return "no_proposal"
	}
	remote = remote.Unmap()
	if protocol == "icmp" {
		port = 0
	}
	return s.EvaluateRemote(direction, remote, protocol, port)
}

// EvaluateRemote evaluates every matching prefix, so overlapping allow/block
// proposals remain unresolved regardless of template or CIDR ordering.
func (s *DraftSimulation) EvaluateRemote(direction string, remote netip.Addr, protocol string, port int) string {
	if !remote.IsValid() || remote.Zone() != "" {
		return "no_proposal"
	}
	remote = remote.Unmap()
	if protocol == "icmp" {
		port = 0
	}
	outcome := "no_proposal"
	for k, g := range s.groups {
		if k.Direction != direction || k.Protocol != protocol || k.Port != port {
			continue
		}
		prefix, err := netip.ParsePrefix(k.RemoteCIDR)
		if err != nil || !prefix.Contains(remote) {
			continue
		}
		if g.Outcome == "conflict" || (outcome != "no_proposal" && outcome != g.Outcome) {
			return "conflict"
		}
		outcome = g.Outcome
	}
	return outcome
}

// Groups lists proposals whether or not a sampled flow matches, so a
// contradictory intent cannot disappear merely because telemetry is missing.
func (s *DraftSimulation) Groups(direction string) []DraftSimulationGroup {
	out := make([]DraftSimulationGroup, 0)
	for _, g := range s.groups {
		if direction == "" || direction == g.Direction {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Direction != b.Direction {
			return a.Direction < b.Direction
		}
		if a.RemoteCIDR != b.RemoteCIDR {
			return a.RemoteCIDR < b.RemoteCIDR
		}
		if a.Protocol != b.Protocol {
			return a.Protocol < b.Protocol
		}
		return a.Port < b.Port
	})
	return out
}
