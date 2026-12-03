# ADR-0003: Enforce via native OS firewalls with an owned table, changed atomically

**Status:** Accepted

## Context

Enforcement could be built as a custom datapath (kernel module, packet-processing proxy, overlay) or by programming the packet filter every mainstream OS already ships. A custom datapath adds performance risk, kernel-compatibility burden, and an opaque failure mode to every host. Meanwhile, mutating firewall state that other software also manages is a classic source of rule-clobbering bugs and partial-application outages.

## Decision

- The agent programs the **native host firewall**: nftables on Linux (v1). The Windows filtering platform is the intended second backend behind the same enforcement interface.
- All Innerwall rules live in an **Innerwall-owned nftables table**. The agent never edits rules outside its table and other software's tables are never touched.
- Ruleset application is **atomic**: every application is one kernel transaction that touches only what changes, so a host runs the state before it or the state after it, never a partially applied mixture. The owned table is built whole only when it is absent or of another layout (ADR-0024 decision 9). *(Amended 2026-09-13 and 2026-12-03; see Amendments.)*
- Flow collection starts from **conntrack** (universally available, zero kernel dependencies); eBPF-based collection is a later additive backend behind the collector interface, not a prerequisite.

## Consequences

- Near-zero datapath overhead; enforcement failure modes are inspectable with standard OS tooling.
- Coexistence with host-managed firewall rules is clean by construction (table ownership).
- Capability is bounded by what native filters express; that boundary is accepted for the problem domain (L3/L4 segmentation).
- Per-OS enforcement backends are required; the enforcement interface is the seam.

## Amendments

- **2026-09-13 (ADR-0020).** The core decision stands: the native host firewall, one owned table never mutated by or mutating other software, atomic application, conntrack first. The atomicity bullet is corrected in place to state the unit of atomicity precisely: a kernel transaction. A full apply replaces the table as a unit; a peer-only change updates the rule's named sets inside the owned table in one transaction, which is the high-churn path ADR-0015's rendered model was designed for. Both are all-or-nothing, and neither can leave a mixture of versions installed. ADR-0020 carries the enforcement design in full.
- **2026-12-03 (ADR-0024).** The core decision stands: the native host firewall, one owned table never mutated by or mutating other software, atomic application, conntrack first. The unit that is replaced atomically is no longer the table. The atomicity bullet is corrected in place: every application is one kernel transaction that touches only what changes, and the owned table is built whole only when it is absent or of another layout (ADR-0024 decision 9); the versions N and N+1 the bullet named are gone with the per-workload version. The title is corrected from "Enforce via native OS firewalls with an owned, atomically replaced ruleset" to "Enforce via native OS firewalls with an owned table, changed atomically".
