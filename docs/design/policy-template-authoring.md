# Policy template authoring and protection management

Status: proposed controller design, not an enforcement feature.
Baseline: d9c0cb361a04e02b37e997cdb119ea2bb775dd17.
Integration target: develop. Coordinate schema, API and compiler changes with the agent track before implementation.

## Authoring model

Existing rulesets are scoped, live authoring objects; attaching one to a template must not change its scope or publish it. A template is a named, versioned collection of references to rulesets. Multiple templates may be assigned to a workload. Draft assignments and membership edits are inert. Existing rulesets continue to work unchanged. The first implementation must explicitly distinguish existing live scope from proposed template scope; do not silently broaden either.

Use stable IDs, optimistic concurrency, referential integrity and existing backend RBAC. Before publishing, resolve references and versions, deduplicate identical rule identities, preserve provenance and validate the resulting intent with the existing policy admission and compiler. Reject stale previews and unsupported directions. A ruleset referenced by a draft must not disappear silently. Decide deletion and revision retention semantics before exposing mutation endpoints.

## State and deployment

Future policy is draft intent; desired state is published segments, sets, per-direction revisions and barriers. Installed and effective state are reported by agents, not inferred from desired state. Show activation, set floors, actual generations, reconciliation and freshness separately. Use the existing dry-run renderer as the preview foundation; do not write desired state or trigger rendering on draft edits. Publication must be atomic with existing render transactions and authorization. A preview is not a guarantee of reachability or session termination.

## Protection views

Attack Surface: inbound observations, listening services, policy evidence and proposed changes.
Blast Radius: outbound observations and proposed reachability, clearly marked observational until outbound enforcement exists. Do not sum two endpoint perspectives as unique connections. Missing telemetry is unknown, not zero. Do not infer permitted paths from observed traffic or claim transitive reachability without a validated model.

Linux currently supports inbound enforcement only; Windows has no enforcement backend. Do not expose an actionable enforcement control for unsupported directions. AgentInfo.capabilities is informational under ADR-0024, not an authorization or activation guard. Use the existing required-features contract and verified platform support when designing deployment gates.

Breach Response is design-only until management protection, native enforcement and recovery acceptance tests pass. External controller outages remain fail-static; never open a host on disconnect.

## Delivery gates

1. Agree on schema migration allocation and API contract with agent track.
2. Implement inert draft persistence and tests (including unchanged desired state, concurrent edits, reference integrity).
3. Add RBAC-protected API and UI, with viewer mutation rejection tests.
4. Add read-only preview using existing compiler, with scope/provenance and stale-preview tests.
5. Add explicit publication only after coordinated compiler and management safety review.
6. Add effective-state and directional evidence views, then capability-gated deployment.

References: ADR-0010, ADR-0011, ADR-0024, ADR-0025; bidirectional-flow-visibility.md; management-connectivity-invariant.md; secure-agent-updates.md.
