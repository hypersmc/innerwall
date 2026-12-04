// Package reconcile is the agent's desired-state path (ADR-0024): desired
// state per target, segments and sets, persisted durably before anything
// acts on it, and one Reconciler per target that converges the target's
// owned table to it.
//
// A direction activates only when every set its desired segments
// reference is held at or above its floor (the barrier); until then the
// structure last activated keeps enforcing, and changes of membership to
// the sets it references are still installed on their own. Every
// convergence reads the kernel back before and after: what is installed,
// the direction's revision, mode and activation instant and every set's
// generation, is read from the owned table, never from memory, so the
// effective state it reports survives a crash and describes the kernel
// (ADR-0024 decisions 4, 6, 8).
//
// The applier is the nftables backend's model (enforce/nft): rules that
// reference sets with generations, changed in place. Segments and sets
// from the wire become that model directly; set names in the kernel
// derive from set ids, and rules keep their connection-mark values
// through one persistent allocation, the one the earlier release wrote,
// so a connection names the rule that admitted it across revisions and
// across the upgrade.
//
// An agent upgraded onto the earlier release's state finds its policy
// file and no desired state: it loads nothing from the file and leaves
// the kernel as it is, so the earlier table keeps enforcing and the
// target reports why; the first snapshot rebuilds the table once, in one
// transaction, and the file is removed once a desired state is installed
// (ADR-0024 decision 17).
package reconcile
