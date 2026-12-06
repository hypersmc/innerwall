package api_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/innerwall-dev/innerwall/internal/api"
	"github.com/innerwall-dev/innerwall/internal/readmodel"
	"github.com/innerwall-dev/innerwall/internal/readmodel/readmodeltest"
)

// TestPromotionEstimateOnDirectionRead covers the promotion estimate on
// the workload read (ADR-0024 decisions 12, 16): the count, the revision
// it judged, its instant and whether the scan was incomplete, on the
// detail and on the fleet page alike, beside the desired and effective
// state and apart from them; null where the agent reported none.
func TestPromotionEstimateOnDirectionRead(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	st, cases := readmodeltest.SyncCaseStore(now)
	st.Workloads[0].Inbound.PromotionEstimate = &readmodel.PromotionEstimate{Revision: 4, CountedAt: now.Add(-3 * time.Minute), Revocations: 12, Incomplete: true}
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
	with, without := cases[0].Record.ID.String(), cases[1].Record.ID.String()
	resp, detail := rs.get(t, "/api/v1/workloads/"+with)
	if resp.status != http.StatusOK {
		t.Fatalf("detail: %d %v", resp.status, detail)
	}
	for _, w := range []map[string]any{detail, listed[with]} {
		if field(w, "sync.inbound.promotion_estimate.revocations") != float64(12) || field(w, "sync.inbound.promotion_estimate.revision") != float64(4) ||
			field(w, "sync.inbound.promotion_estimate.counted_at") != "2026-12-05T11:57:00Z" || field(w, "sync.inbound.promotion_estimate.incomplete") != true {
			t.Fatalf("promotion estimate = %v", field(w, "sync.inbound.promotion_estimate"))
		}
		if field(w, "sync.inbound.effective.activation") != cases[0].Activation {
			t.Fatalf("the estimate changed the effective state: %v", field(w, "sync.inbound.effective"))
		}
	}
	_, other := rs.get(t, "/api/v1/workloads/"+without)
	for _, w := range []map[string]any{other, listed[without]} {
		if !hasNull(field(w, "sync.inbound").(map[string]any), "promotion_estimate") {
			t.Fatalf("promotion estimate = %v, want null", field(w, "sync.inbound.promotion_estimate"))
		}
	}
}
