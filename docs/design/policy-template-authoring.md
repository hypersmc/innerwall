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

## Read-only deployment preview

The controller's policy templates page can render saved drafts via
`GET /api/v1/policy-templates/preview` (viewer or higher). The store reads drafts,
authoring inputs, and desired state in a read-only repeatable-read transaction.
Future policy combines live label scope with assigned enabled inbound rules;
the response names draft rule references per assigned active workload. Its diff
compares that hypothetical fleet against persisted desired state, not against
installed or effective agent policy. The impact counts are per-workload rule
deltas, not counts of connections or reachable systems.

Rule overlap detection reports intersecting peer prefixes and protocol/port
ranges involving added or changed allow rules. It is advisory, limited to 200
reported pairs with an explicit truncation warning, and does not infer a deny
conflict, traffic reachability, or effective enforcement. A supplied
`state_version` reports whether a previous preview is stale; the response
contains a newly computed snapshot, not an authorization to publish. Template
edits, authored policy changes, and desired revision/generation changes can
invalidate a preview. No publication route, enforcement control, or change to
agent contracts is introduced.

## Workload protection evidence

The workload Protection tab is read-only. It distinguishes a hypothetical
Future Policy (on-demand saved-draft preview), controller Desired Policy,
agent-held revision and last reported installation evidence, Effective
Policy report, and connection reconciliation. The future preview's rule
deltas compare against desired state, not the agent's firewall. The desired
rule list is never presented as a verified installed rule snapshot.

Revision agreement and ownership-table presence alone do not prove complete
rule/set convergence or protection. Activation, dependency gaps, last contact,
refusal, reported mode, and reconciliation are shown separately. Offline and
retired reports are historical. The API does not expose a complete installed
rule or set membership readback. Visibility and simulation do not enforce
unmatched traffic, Windows enforcement is not supported in this release,
and outbound flow visibility is not outbound enforcement. The tab adds no
write endpoint, migration, capability gate, or agent contract change.

## Inbound Attack Surface observation

The workload Protection tab reads the existing inbound `peer,service` rollup
for the workload and selected screen range. It requests up to 200 groups
ranked by recorded connections. The graph shows at most four returned peer
identities; the underlying table can inspect every returned group. Counts
of deduplicated peer identities are lower bounds when the result is
truncated and are not counts of hosts within an address group. Coverage
bounds and known telemetry gaps remain visible.

Desired and saved-draft service comparisons count rendered rules matching
the observed service protocol and port only. They are intentionally not
source-address admission results, enforcement decisions or reachability
estimates. The grouped read does not resolve each historical source IP
behind a stored workload/group identity. Unknown policy, missing preview,
and unavailable evidence are not treated as zero. Draft results remain
hypothetical. No new API, storage, policy distribution, or enforcement
semantics are introduced.

## Outbound Blast Radius observation

The same bounded peer/service read and diagram are used for outbound
records (explicit `direction=outbound`, scoped to the reporting workload).
Its peers are the stored destination identities, and service keys are the
destination protocol and port. The arrows point from the workload toward
those identities, with a separate selection and connection totals. Missing
record coverage and truncated groups are explicit. Workload-wide evidence
gaps do not establish which direction lost records.

No inbound rule coverage is copied into Blast Radius: outbound policy
preview, admission decisions, and potential reachability are not available.
Reported outbound connections can be attempts or observations, not proof
of establishment. Destination identities are not host counts; neither
direction's counters are combined or interpreted as unique network flows.
The view remains read-only with no changes to agent contracts or enforcement.
