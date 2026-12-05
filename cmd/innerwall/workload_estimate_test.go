package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/innerwall-dev/innerwall/internal/readmodel"
	"github.com/innerwall-dev/innerwall/internal/readmodel/readmodeltest"
)

// TestWorkloadStatusPrintsPromotionEstimate checks that `innerwall
// workload status` prints a simulated direction's promotion estimate
// from the same read as the operator surface (ADR-0024 decisions 12, 16),
// as an approximate count of open sessions with its age and revision,
// says when the scan was cut short, and prints nothing for a direction
// whose agent reported none.
func TestWorkloadStatusPrintsPromotionEstimate(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	st, cases := readmodeltest.SyncCaseStore(now)
	st.Workloads[0].Inbound.PromotionEstimate = &readmodel.PromotionEstimate{Revision: 4, CountedAt: now.Add(-3 * time.Minute), Revocations: 12, Incomplete: true}
	reads := &readmodel.Reader{Store: st, Flows: &readmodeltest.MemFlows{}, Now: func() time.Time { return now }}
	status := func(c readmodeltest.SyncCase) string {
		wl, err := reads.GetWorkload(context.Background(), c.Record.ID)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		printWorkloadStatus(&out, wl, now)
		return out.String()
	}
	text := status(cases[0])
	for _, w := range []string{"estimate   enforcing would interrupt about 12 open sessions, counted ", " against revision 4; the scan was cut short"} {
		if !strings.Contains(text, w) {
			t.Errorf("output lacks %q:\n%s", w, text)
		}
	}
	if text := status(cases[1]); strings.Contains(text, "estimate") {
		t.Errorf("a direction with no estimate prints one:\n%s", text)
	}
}
