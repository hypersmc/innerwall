package nft

import (
	"errors"
	"maps"
	"slices"
	"testing"
)

// The fixtures are what nft 1.0.9 prints.
const (
	tablesJSON   = `{"nftables": [{"metainfo": {"version": "1.0.9", "release_name": "Old Doc Yak #3", "json_schema_version": 1}}, {"table": {"family": "inet", "name": "filter", "handle": 1}}, {"table": {"family": "inet", "name": "innerwall", "handle": 2, "comment": "innerwall layout 2"}}]}`
	legacyJSON   = `{"nftables": [{"metainfo": {"version": "1.0.9", "release_name": "Old Doc Yak #3", "json_schema_version": 1}}, {"table": {"family": "inet", "name": "innerwall", "handle": 2}}]}`
	emptyJSON    = `{"nftables": [{"metainfo": {"version": "1.0.9", "release_name": "Old Doc Yak #3", "json_schema_version": 1}}]}`
	chainsJSON   = `{"nftables": [{"metainfo": {"version": "1.0.9", "release_name": "Old Doc Yak #3", "json_schema_version": 1}}, {"chain": {"family": "inet", "table": "innerwall", "name": "inbound", "handle": 1, "type": "filter", "hook": "input", "prio": 10, "policy": "accept"}}, {"chain": {"family": "inet", "table": "other", "name": "c", "handle": 1}}]}`
	genMapJSON   = `{"nftables": [{"metainfo": {"version": "1.0.9", "release_name": "Old Doc Yak #3", "json_schema_version": 1}}, {"map": {"family": "inet", "name": "generations", "table": "innerwall", "type": ["mark", "mark", "mark", "mark"], "handle": 1, "map": "mark . mark", "elem": [[{"concat": [19088743, 2309737967, 19088743, 2309737967]}, {"concat": [0, 5]}], [{"concat": [0, 0, 0, 1]}, {"concat": [1, 2]}]]}}]}`
	emptyMapJSON = `{"nftables": [{"metainfo": {"version": "1.0.9", "release_name": "Old Doc Yak #3", "json_schema_version": 1}}, {"map": {"family": "inet", "name": "generations", "table": "innerwall", "type": ["mark", "mark", "mark", "mark"], "handle": 1, "map": "mark . mark"}}]}`
)

// TestParseReadBack reads the owned table's presence, layout marker,
// chains and generations out of nft's JSON, and refuses what it cannot
// read rather than guessing.
func TestParseReadBack(t *testing.T) {
	inst, err := parseTablesJSON([]byte(tablesJSON), "innerwall")
	if err != nil || !inst.Present || inst.Layout != LayoutMarker {
		t.Fatalf("tables = %+v, %v", inst, err)
	}
	if inst, err := parseTablesJSON([]byte(legacyJSON), "innerwall"); err != nil || !inst.Present || inst.Layout != "" {
		t.Fatalf("earlier layout = %+v, %v", inst, err)
	}
	if inst, err := parseTablesJSON([]byte(emptyJSON), "innerwall"); err != nil || inst.Present {
		t.Fatalf("absent = %+v, %v", inst, err)
	}
	if chains, err := parseChainsJSON([]byte(chainsJSON), "innerwall"); err != nil || !slices.Equal(chains, []string{"inbound"}) {
		t.Fatalf("chains = %v, %v", chains, err)
	}
	gens, err := parseGenerationsJSON([]byte(genMapJSON))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]uint64{"0123456789abcdef0123456789abcdef": 5, "00000000000000000000000000000001": 1<<32 | 2}
	if !maps.Equal(gens, want) {
		t.Fatalf("generations = %v, want %v", gens, want)
	}
	if gens, err := parseGenerationsJSON([]byte(emptyMapJSON)); err != nil || len(gens) != 0 {
		t.Fatalf("empty map = %v, %v", gens, err)
	}
	if _, err := parseGenerationsJSON([]byte(`{"nftables": [{"map": {"name": "generations", "elem": [[{"concat": [1, 2]}, {"concat": [0, 5]}]]}}]}`)); !errors.Is(err, ErrUnreadableListing) {
		t.Fatalf("a short key: %v", err)
	}
	if _, err := parseTablesJSON([]byte("not json"), "innerwall"); !errors.Is(err, ErrUnreadableListing) {
		t.Fatalf("not json: %v", err)
	}
}

// TestGenerationEncodingRoundTrips checks that the key and value the
// renderer writes read back to the set id and generation they encode.
func TestGenerationEncodingRoundTrips(t *testing.T) {
	id := "0123456789abcdef0123456789abcdef"
	if got := generationKey(id); got != "0x01234567 . 0x89abcdef . 0x01234567 . 0x89abcdef" {
		t.Fatalf("key = %s", got)
	}
	if got := generationValue(1<<32 | 2); got != "0x00000001 . 0x00000002" {
		t.Fatalf("value = %s", got)
	}
}
