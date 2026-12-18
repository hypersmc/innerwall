package api

import (
	"net/http"

	"github.com/nolateral/nolateral/internal/policy"
	"github.com/nolateral/nolateral/internal/readmodel"
)

type draftSimulationResult struct {
	FlowID int64 `json:"flow_id"`
	Outcome string `json:"outcome"`
}

type draftSimulationResponse struct {
	Page flowsResponse `json:"page"`
	Results []draftSimulationResult `json:"results"`
	Groups []policy.DraftSimulationGroup `json:"groups"`
}

// simulateDrafts reads a bounded page of recorded flow windows and saved
// proposal groups independently. This is not a deployment snapshot.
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
	req.Limit = 500
	page, err := s.reads.ListFlows(r.Context(), req)
	if err != nil {
		s.readProblem(w, err)
		return
	}
	templates, err := s.templates.ListTemplates(r.Context())
	if err != nil {
		s.templateError(w, err)
		return
	}
	sim := policy.NewDraftSimulation(templates, id.UUID())
	out := draftSimulationResponse{
		Page: flowsPageJSON(page),
		Results: make([]draftSimulationResult, 0, len(page.Flows)),
		Groups: sim.Groups(q.text("direction")),
	}
	for i := range page.Flows {
		f := &page.Flows[i]
		result := sim.Evaluate(policy.DirectionName(f.Direction), f.SrcAddress, f.DstAddress, policy.ProtocolName(f.Service.Protocol), int(f.Service.Port))
		out.Results = append(out.Results, draftSimulationResult{FlowID: f.ID, Outcome: result})
	}
	writeJSON(w, out)
}
