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

// TestWorkloadStatusSpeaksTheReadModelsWords checks `innerwall workload
// status` over the same workloads the operator surface's test reads
// (TestWorkloadSyncStates in internal/api): the sync state and the
// activation state are printed in the read model's names, which are the
// surface's, each set a waiting direction needs is named with what it
// holds, a refusal names its kind, and nothing prints a per-workload
// version (ADR-0024 decision 16).
func TestWorkloadStatusSpeaksTheReadModelsWords(t *testing.T) {
	now := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	st, cases := readmodeltest.SyncCaseStore(now)
	reads := &readmodel.Reader{Store: st, Flows: &readmodeltest.MemFlows{}, Now: func() time.Time { return now }}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			wl, err := reads.GetWorkload(context.Background(), c.Record.ID)
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			printWorkloadStatus(&out, wl, now)
			text := out.String()
			t.Log("\n" + text)
			want := []string{"sync state      " + readmodel.SyncStateName(wl.Sync.State) + "\n", "sync state      " + c.State + "\n", "desired    revision 5, enforced"}
			if c.Record.Inbound.Desired.Revision == 4 {
				want[2] = "desired    revision 4, enforced"
			}
			if c.Activation != "" {
				want = append(want, "activation "+c.Activation, "activation "+string(wl.Sync.Inbound.Effective.Activation))
				if r := wl.Sync.Inbound.Effective.Reason; r != "" {
					want = append(want, "activation "+c.Activation+": "+r+"\n")
				}
			} else {
				want = append(want, "effective  none reported\n")
			}
			for _, id := range c.WaitsFor {
				want = append(want, "waiting for set "+id[:12])
			}
			if len(c.WaitsFor) > 0 {
				want = append(want, "(workloads role=db): needs generation 7, holds 6", "(address group office): needs generation 4, holds 0")
			}
			if c.Record.Refusal != nil {
				want = append(want, "refusal         "+readmodel.RefusalContractVersion+" since ", "the agent speaks contract version 0, the control plane 1")
			}
			for _, w := range want {
				if !strings.Contains(text, w) {
					t.Errorf("output lacks %q:\n%s", w, text)
				}
			}
			for _, gone := range []string{"applied", "latest"} {
				if strings.Contains(text, gone) {
					t.Errorf("output still speaks of %q:\n%s", gone, text)
				}
			}
		})
	}
}
