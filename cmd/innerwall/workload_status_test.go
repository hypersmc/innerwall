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
			want = append(want, reconciliationWords(t, c, wl)...)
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

// reconciliationWords are the lines a case's reconciliation pass must
// print: its state in the read model's name, which the case names too, the
// revision it ran against, its duration, its reason, and every count by
// its read model name with its underscores read as spaces.
func reconciliationWords(t *testing.T, c readmodeltest.SyncCase, wl *readmodel.Workload) []string {
	t.Helper()
	r := wl.Sync.Inbound.Reconciliation
	if c.Reconciliation == "" {
		if r != nil {
			t.Fatalf("reconciliation = %+v, want none reported", r)
		}
		if wl.Sync.Inbound.Effective == nil {
			return nil
		}
		return []string{"reconciliation none reported\n"}
	}
	if string(r.State) != c.Reconciliation {
		t.Fatalf("reconciliation state = %s, want %s", r.State, c.Reconciliation)
	}
	want := []string{"reconciliation " + c.Reconciliation + " against revision 4", "reconciliation " + string(r.State) + " against revision 4"}
	switch c.Name {
	case "synced, pass pending":
		want = append(want, "reconciliation pending against revision 4\n", "connections already open continue until the pass runs\n")
	case "synced, pass running":
		want = append(want, "reconciliation running against revision 4, started 50s ago\n")
	case "synced, pass complete":
		want = append(want, "reconciliation complete against revision 4, finished 48s ago, took 1.2 s\n",
			"examined 120, retained 101, skipped system 0, skipped ambiguous 4, revoked 12, revocations failed 1, deletions attempted 2, deletions succeeded 2, deletions failed 0\n",
			"best effort: matching connections were targeted, not confirmed ended\n")
	case "synced, scan incomplete":
		want = append(want, "reconciliation incomplete against revision 4, finished 48s ago, took 1.2 s: "+readmodeltest.PassScanIncomplete.GetReason()+"\n", "examined 1000, retained 990, skipped system 2")
	case "synced, pass failed":
		want = append(want, ": "+readmodeltest.PassFailed.GetReason()+"\n", "examined 0, retained 0")
	}
	if r.FinishedAt != nil {
		for _, name := range readmodel.ReconciliationCountNames() {
			want = append(want, strings.ReplaceAll(name, "_", " ")+" ")
		}
	}
	return want
}

// TestReconciliationWordsAreTheReadModels holds the command line's
// reconciliation vocabulary to the read model's: every state the surface
// sends prints under its own name, and the counts print in the read
// model's order, each the agent's number.
func TestReconciliationWordsAreTheReadModels(t *testing.T) {
	now := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	for _, state := range readmodel.ReconciliationStates {
		var out bytes.Buffer
		printReconciliation(&out, "", &readmodel.Reconciliation{State: state, Revision: 7}, now)
		if want := "reconciliation " + string(state) + " against revision 7\n"; !strings.HasPrefix(out.String(), want) {
			t.Errorf("state %s prints %q, want it to begin %q", state, out.String(), want)
		}
	}
	r := readmodel.ReconciliationOf(readmodeltest.PassComplete)
	names := readmodel.ReconciliationCountNames()
	if len(r.Counts) != len(names) {
		t.Fatalf("counts %v, names %v", r.Counts, names)
	}
	parts := strings.Split(countsText(r.Counts), ", ")
	for i, name := range names {
		if want := strings.ReplaceAll(name, "_", " ") + " "; !strings.HasPrefix(parts[i], want) {
			t.Errorf("count %d prints %q, want %q first", i, parts[i], want)
		}
	}
	for ms, want := range map[int64]string{0: "0 ms", 999: "999 ms", 1000: "1.0 s", 1250: "1.2 s", 1299: "1.2 s", 61500: "61.5 s"} {
		if got := durationText(ms); got != want {
			t.Errorf("durationText(%d) = %q, want %q", ms, got, want)
		}
	}
}
