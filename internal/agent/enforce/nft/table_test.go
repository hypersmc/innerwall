package nft

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// tablesRunner answers the table list and nothing else.
type tablesRunner struct {
	Runner
	tables []string
	err    error
}

func (r *tablesRunner) Tables(context.Context) ([]string, error) { return r.tables, r.err }

// TestTablePresent reads the owned table's presence from the kernel's
// table list, by name, among tables the agent does not own.
func TestTablePresent(t *testing.T) {
	ctx := context.Background()
	runner := &tablesRunner{tables: []string{"filter", "innerwall"}}
	if present, err := TablePresent(ctx, runner, ""); err != nil || !present {
		t.Fatalf("present = %v, %v", present, err)
	}
	runner.tables = []string{"filter", "innerwall2"}
	if present, err := TablePresent(ctx, runner, ""); err != nil || present {
		t.Fatalf("after removal: present = %v, %v", present, err)
	}
	if present, err := TablePresent(ctx, runner, "innerwall2"); err != nil || !present {
		t.Fatalf("a table of another name: present = %v, %v", present, err)
	}
	runner.err = errors.New("nft: not found")
	if _, err := TablePresent(ctx, runner, ""); err == nil {
		t.Fatal("a failed read reported an answer")
	}
	if got := parseTables("table inet filter\ntable inet innerwall\n\n"); !slices.Equal(got, []string{"filter", "innerwall"}) {
		t.Fatalf("parseTables = %q", got)
	}
}
