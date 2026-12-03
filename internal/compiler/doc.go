// Package compiler renders the authored policy model plus registry state
// into the effective-state structure (ADR-0024 decisions 2, 3, 4, 10) and,
// from it, into each workload's concrete WorkloadPolicy, deciding which
// versions advance (ADR-0018).
//
// The structure is peer sets, stored once with a generation that advances
// on every change of their members; content-addressed segments of resolved
// rules that reference sets and hold no address; per target and direction
// a desired state of revision, segment list, mode and barrier; and an
// inverted index from label to the selectors that mention it. Advance
// renders incrementally: it compares the inputs against the basis the
// structure was last built from, narrows each change through the index to
// the sets and segments it can affect, and returns exactly the rows that
// changed. An address change advances set generations and changes no
// segment; a segment changes on an authored edit and when a workload
// enters or leaves a ruleset's scope.
//
// Render, the render of every workload from the whole authored model, stays
// as the oracle: Derive builds the full structure from the same inputs, and
// the property test holds Advance to Derive and Join(Derive) to Render after
// every step of random edits. Render also serves the dry run.
//
// Until agents receive segments and sets, the adapter joins segments and
// sets back into a WorkloadPolicy for the workloads whose joined output can
// have changed, and Plan diffs each against the persisted policy, so a
// version advances only when the rendered bytes differ. The Engine runs
// all of it inside one store transaction that holds the render lock, so
// renders are serialized across processes (ADR-0017) and every persisted
// change is announced to the replica holding the workload's stream.
// Compilation is inbound-only (ADR-0010): admission never lets an outbound
// rule reach this package, and the renderer emits only inbound rules
// regardless.
package compiler
