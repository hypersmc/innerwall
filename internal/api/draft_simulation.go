package api

import (
	"net/http"
	"net/netip"

	"github.com/nolateral/nolateral/internal/compiler"

	"github.com/nolateral/nolateral/internal/policy"
	"github.com/nolateral/nolateral/internal/readmodel"
)

type draftSimulationResult struct {
	FlowID int64 `json:"flow_id"`
	Outcome string `json:"outcome"`
	Decision compiler.ConnectionDecision `json:"decision"`
}

type draftSimulationResponse struct {
	Page flowsResponse `json:"page"`
	Results []draftSimulationResult `json:"results"`
	Groups []policy.DraftSimulationGroup `json:"groups"`
	Probe *compiler.ConnectionDecision `json:"probe,omitempty"`
	StateVersion string `json:"state_version"`
}

// simulateDrafts reads a bounded page of recorded flow windows and saved
// proposal/desired policy from one consistent compiler snapshot. Historical
// windows are read separately; this is not a deployment authorization.
func (s *Server) simulateDrafts(w http.ResponseWriter, r *http.Request) {
	if s.templates == nil || s.reads == nil {
		writeProblem(w, problemInternal)
		return
	}
	q := queryOf(r)
	if !q.has("workload") {
		writeProblem(w, invalidParameter("workload", "required; this endpoint has no unbounded form"))
		return
	}
	id, err := q.workloadID("workload")
	if err != nil {
		s.readProblem(w, err)
		return
	}
	if id == nil {
		writeProblem(w, invalidParameter("workload", "required"))
		return
	}
	req := readmodel.FlowsRequest{Workload: *id}
	if req.From, err = q.timestamp("from"); err != nil {
		s.readProblem(w, err)
		return
	}
	if req.To, err = q.timestamp("to"); err != nil {
		s.readProblem(w, err)
		return
	}
	if req.Direction, err = q.direction("direction"); err != nil {
		s.readProblem(w, err)
		return
	}
	if req.Service, err = q.service("service"); err != nil {
		s.readProblem(w, err)
		return
	}
	inboundDefault, outboundDefault := q.text("inbound_default"), q.text("outbound_default")
	if inboundDefault == "" { inboundDefault = "block" }
	if outboundDefault == "" { outboundDefault = "allow" }
	if inboundDefault != "allow" && inboundDefault != "block" {
		writeProblem(w, invalidParameter("inbound_default", "allow or block required"))
		return
	}
	if outboundDefault != "allow" && outboundDefault != "block" {
		writeProblem(w, invalidParameter("outbound_default", "allow or block required"))
		return
	}
	var remote netip.Addr
	if q.text("remote_address") != "" {
		remote, err = netip.ParseAddr(q.text("remote_address"))
		if err != nil || remote.Zone() != "" || remote.Is4In6() {
			writeProblem(w, invalidParameter("remote_address", "a single IPv4 or IPv6 address required"))
			return
		}
		if req.Direction == 0 || req.Service == nil {
			writeProblem(w, invalidParameter("remote_address", "direction and service required for direct connection test"))
			return
		}
		if policy.ProtocolName(req.Service.Protocol) != "icmp" && req.Service.Port == 0 {
			writeProblem(w, invalidParameter("service", "destination port must be nonzero"))
			return
		}
		req.RemoteAddress = remote.String()
	}
	req.Limit = 500
	page, err := s.reads.ListFlows(r.Context(), req)
	if err != nil {
		s.readProblem(w, err)
		return
	}
	preview, err := s.templates.PreviewTemplates(r.Context())
	if err != nil {
		s.templateError(w, err)
		return
	}
	sim := compiler.NewConnectionPreview(preview, *id, inboundDefault, outboundDefault)
	out := draftSimulationResponse{
		Page: flowsPageJSON(page),
		Results: make([]draftSimulationResult, 0, len(page.Flows)),
		Groups: sim.Groups(q.text("direction")), StateVersion:preview.StateVersion,
	}
	if remote.IsValid() {
		probe := sim.Evaluate(policy.DirectionName(req.Direction),remote,policy.ProtocolName(req.Service.Protocol),int(req.Service.Port))
		out.Probe = &probe
	}
	for i := range page.Flows {
		f := &page.Flows[i]
		direction := policy.DirectionName(f.Direction)
		address := f.SrcAddress
		if direction == "outbound" { address = f.DstAddress }
		protocol, port := policy.ProtocolName(f.Service.Protocol), int(f.Service.Port)
		result := sim.ProposalOutcome(direction,address,protocol,port)
		out.Results = append(out.Results, draftSimulationResult{FlowID: f.ID, Outcome: result, Decision:sim.Evaluate(direction,address,protocol,port)})
	}
	writeJSON(w, out)
}
