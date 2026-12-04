// Package compiler renders the authored policy model plus registry state
// into the effective-state structure (ADR-0024 decisions 2, 3, 4, 10): the
// desired state agents are sent.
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
// Join resolves a target's segments and sets back into a WorkloadPolicy,
// which the dry run and the rendered-policy read describe; nothing on the
// wire carries it. The Engine runs a render inside one store transaction
// that holds the render lock, so renders are serialized across processes
// (ADR-0017), and every set whose generation advanced and every target
// whose revision advanced is announced to every replica.
// Compilation is inbound-only (ADR-0010): admission never lets an outbound
// rule reach this package, and the renderer emits only inbound rules
// regardless.
package compiler
