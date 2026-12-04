package nft

import (
	"fmt"
	"slices"
	"strings"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// ApplyKind says how an apply reached the kernel.
type ApplyKind string

// Apply kinds.
const (
	// ApplyNone: nothing has been applied by this store.
	ApplyNone ApplyKind = ""
	// ApplyFull: the table was built whole, because it was absent or of
	// another layout.
	ApplyFull ApplyKind = "full"
	// ApplyInPlace: an activation in place: the chain refilled, with the
	// sets and generation map entries the change needed.
	ApplyInPlace ApplyKind = "in-place"
	// ApplyMembers: element additions and deletions and generation map
	// entries only; the chain was not touched.
	ApplyMembers ApplyKind = "members"
	// ApplyUnchanged: the kernel already held the state; no transaction
	// was needed.
	ApplyUnchanged ApplyKind = "unchanged"
)

// Installed is what the kernel holds of the owned table, read back from
// the kernel: whether the table exists, its layout marker, the base chains
// in it, and, when it carries a generation map, every set's generation by
// set id.
type Installed struct {
	Present bool
	// Layout is the table's comment; empty when it carries none.
	Layout string
	// Chains are the names of the chains in the table.
	Chains []string
	// HasGenerations reports whether the table holds GenerationMap.
	HasGenerations bool
	// Generations maps each set id the map records to its generation.
	Generations map[string]uint64
	// HasDirections reports whether the table holds DirectionMap, which
	// only the desired-state path writes.
	HasDirections bool
	// Directions maps each direction the map records (by its
	// innerwallv1.Direction number) to the revision, mode and instant of
	// its activation.
	Directions map[uint32]DirectionRecord
}

// Current reports whether the installed table is of this package's layout
// and can be changed in place.
func (i Installed) Current() bool {
	return i.Present && i.Layout == LayoutMarker && i.HasGenerations
}

// Plan returns the one transaction that moves the kernel from what it
// holds to desired, and what kind of transaction it is.
//
// An absent table, or one of another layout, is built whole (RenderFull).
// Otherwise the table is changed in place. installed says which
// generation of each set the kernel holds; prev is the state this process
// last installed, or nil, and its members are used for an element-level
// update only for a set whose generation the kernel still records as
// prev's. Any other set whose generation differs is flushed and refilled
// within the same transaction, so a set is never trusted on memory alone.
// When the chain prev installed is the chain desired needs and the kernel
// holds exactly desired's sets, the change is membership only, and the
// chain is not touched; when nothing differs at all there is no script.
func Plan(desired *Inbound, installed Installed, prev *Inbound, opts Options) (ApplyKind, string, error) {
	if err := desired.Validate(); err != nil {
		return ApplyNone, "", err
	}
	if !installed.Current() {
		script, err := RenderFull(desired, opts)
		return ApplyFull, script, err
	}
	table := opts.table()
	chain, other := chainOf(desired.Mode), otherChain(desired.Mode)
	structural := !sameStructure(prev, desired) ||
		!slices.Contains(installed.Chains, chain) || slices.Contains(installed.Chains, other)

	var sets strings.Builder
	var genDelete, genAdd []string
	for _, s := range desired.Sets {
		gen, held := installed.Generations[s.ID]
		switch {
		case !held:
			structural = true
			writeAddSet(&sets, table, s)
		case gen == s.Generation:
			continue
		default:
			if p := prev.Set(s.ID); p != nil && p.Generation == gen && p.Type == s.Type {
				writeElementDiff(&sets, table, s, p.Members)
			} else {
				writeRefill(&sets, table, s)
			}
			genDelete = append(genDelete, generationKey(s.ID))
		}
		genAdd = append(genAdd, generationKey(s.ID)+" : "+generationValue(s.Generation))
	}
	var removed []string
	for id := range installed.Generations {
		if desired.Set(id) == nil {
			removed = append(removed, id)
		}
	}
	slices.Sort(removed)
	if len(removed) > 0 {
		structural = true
	}
	for _, id := range removed {
		genDelete = append(genDelete, generationKey(id))
	}
	slices.Sort(genDelete)

	if !structural && sets.Len() == 0 && len(genDelete) == 0 && len(genAdd) == 0 {
		return ApplyUnchanged, "", nil
	}
	var b strings.Builder
	b.WriteString(sets.String())
	if structural {
		if slices.Contains(installed.Chains, other) {
			fmt.Fprintf(&b, "flush chain inet %s %s\n", table, other)
			fmt.Fprintf(&b, "delete chain inet %s %s\n", table, other)
		}
		fmt.Fprintf(&b, "add chain inet %s %s { %s }\n", table, chain, chainSpec())
		fmt.Fprintf(&b, "flush chain inet %s %s\n", table, chain)
		for _, r := range chainRules(desired, opts.group()) {
			fmt.Fprintf(&b, "add rule inet %s %s %s\n", table, chain, r)
		}
	}
	// Sets leave only after the chain that referenced them is refilled,
	// inside the same transaction.
	for _, id := range removed {
		fmt.Fprintf(&b, "delete set inet %s %s\n", table, SetName(id, false))
		fmt.Fprintf(&b, "delete set inet %s %s\n", table, SetName(id, true))
	}
	// A map entry is replaced by deleting it and adding it again: adding a
	// key the map holds keeps the value it had.
	if len(genDelete) > 0 {
		fmt.Fprintf(&b, "delete element inet %s %s { %s }\n", table, GenerationMap, strings.Join(genDelete, ", "))
	}
	if len(genAdd) > 0 {
		fmt.Fprintf(&b, "add element inet %s %s { %s }\n", table, GenerationMap, strings.Join(genAdd, ", "))
	}
	if structural {
		return ApplyInPlace, b.String(), nil
	}
	return ApplyMembers, b.String(), nil
}

// otherChain names the base chain a state of mode does not use, which a
// change of mode between visibility and the two modes with sets removes.
func otherChain(mode innerwallv1.EnforcementMode) string {
	if carriesSets(mode) {
		return ObserveChainName
	}
	return ChainName
}

func writeAddSet(b *strings.Builder, table string, s Set) {
	v4, v6 := byFamily(s.Members)
	fmt.Fprintf(b, "add set inet %s %s %s\n", table, SetName(s.ID, false), setSpec("ipv4_addr", s.Type))
	fmt.Fprintf(b, "add set inet %s %s %s\n", table, SetName(s.ID, true), setSpec("ipv6_addr", s.Type))
	writeElements(b, "add", table, SetName(s.ID, false), v4)
	writeElements(b, "add", table, SetName(s.ID, true), v6)
}

func writeRefill(b *strings.Builder, table string, s Set) {
	v4, v6 := byFamily(s.Members)
	fmt.Fprintf(b, "flush set inet %s %s\n", table, SetName(s.ID, false))
	fmt.Fprintf(b, "flush set inet %s %s\n", table, SetName(s.ID, true))
	writeElements(b, "add", table, SetName(s.ID, false), v4)
	writeElements(b, "add", table, SetName(s.ID, true), v6)
}

func writeElementDiff(b *strings.Builder, table string, s Set, held []string) {
	added, removed := diffMembers(held, s.Members)
	a4, a6 := byFamily(added)
	r4, r6 := byFamily(removed)
	writeElements(b, "delete", table, SetName(s.ID, false), r4)
	writeElements(b, "delete", table, SetName(s.ID, true), r6)
	writeElements(b, "add", table, SetName(s.ID, false), a4)
	writeElements(b, "add", table, SetName(s.ID, true), a6)
}

func writeElements(b *strings.Builder, verb, table, set string, elements []string) {
	if len(elements) == 0 {
		return
	}
	fmt.Fprintf(b, "%s element inet %s %s { %s }\n", verb, table, set, strings.Join(elements, ", "))
}

// diffMembers returns the members of cur not in old, and of old not in cur.
func diffMembers(old, cur []string) (added, removed []string) {
	was := make(map[string]bool, len(old))
	for _, m := range old {
		was[m] = true
	}
	is := make(map[string]bool, len(cur))
	for _, m := range cur {
		is[m] = true
		if !was[m] {
			added = append(added, m)
		}
	}
	for _, m := range old {
		if !is[m] {
			removed = append(removed, m)
		}
	}
	return added, removed
}
