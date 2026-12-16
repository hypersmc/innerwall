# Bidirectional flow visibility (NoLateral fork)

Status: end-to-end Windows TCP visibility preview implemented behind explicit
controller and agent flags. CI and native runtime validation are required before
lab rollout. Linux conntrack outbound collection is implemented behind an explicit agent flag;
CI and runtime verification are pending.

## Scope and compatibility

Build on Innerwall's existing microsegmentation engine. Keep changes additive
where possible so upstream fixes can be merged independently. This is
observation, not outbound enforcement. The existing inbound policy compiler,
reconciliation, enforcement, and simulation semantics must not change.
Preserve the management connectivity invariant in this directory.

The current protobuf already defines DIRECTION_OUTBOUND, and flow_windows and
flow_totals already store direction; direction is part of the totals key.
Do not rewrite historical migration 00003. Add migrations only as needed.
Existing agents' unspecified internal Observation direction defaults to inbound.
The default controller still rejects outbound reports. The serve flag
`--outbound-visibility-preview` explicitly enables observational ingest.
An upgraded controller advertises support in authenticated Sync response
metadata (`nolateral-outbound-observation: 1`). Agents default to no support
until HelloAck and clear support on disconnect. The reporter additionally
negotiates on the actual ReportFlows stream before sending outbound records.
A legacy or explicitly unsupported controller receives only inbound records;
withheld outbound records are recorded as an evidence gap. No protobuf version
or database migration is needed. The feature never changes policy admission.

## Observation semantics

- Direction describes which endpoint the reporting workload owns; source
  and destination describe the initiator and responder, not the direction
  of each packet. A reply is not a new connection.
- Inbound observations resolve the source address as peer; outbound
  observations resolve the destination address as peer. Preserve the peer
  label snapshot at ingestion. The authenticated reporter remains the
  reporting workload; address matches are not identity or authorization.
- Outbound visibility uses OBSERVED and no matched rule. Never interpret a
  successful outbound connect as evidence of an inbound policy decision.
- Sources classify only what they can establish; never label unclassified
  UDP receive traffic as inbound. Report known evidence gaps.
- Maintain bounded memory and aggregate locally without retaining packet
  payloads or exporting per-connection identities. Keep management
  reporting separate from policy sync.

## Storage, API and map

Preserve both endpoint perspectives when both agents observe a connection.
The existing totals key separates direction, but rollups, API, and UI
contain inbound assumptions (peer as source; reporter as destination).
Audit every query, grouping, API filter, workload list and map orientation
before allowing outbound ingestion. Existing inbound policy/simulation
rollups must explicitly remain inbound. Add a distinct outbound tab and
direction filter.

The graph should use a canonical directed edge (initiator, responder),
with perspective metadata (source observation, destination observation,
or both). Do not sum source and destination counts/bytes and call them
unique network connections. Current aggregated records omit ephemeral
source ports and connection identifiers, so exact cross-agent matching
is not possible. Show per-perspective counters; if a combined view needs
one counter, choose a clearly labeled observation perspective (prefer
destination for policy evidence), not a purported exact deduplicated
total. Preserve unmatched source observations when no destination agent
exists. Distinguish missing coverage from observed zero.

## Current implementation

- Shared aggregation retains direction in its key; legacy sources default to inbound.
- Ingest validates outbound as OBSERVED with no rule and resolves destination peers;
  the existing tables already store both directions without a migration.
- The existing per-workload flow endpoint supports direction filtering. The console
  now requests inbound and outbound separately, shows the remote destination for
  outbound, and keeps the inbound tab count explicitly inbound.
- Legacy grouped rollups and policy evidence remain inbound by default.
  The direction-neutral `reporter,peer` grouping supports an explicit outbound
  filter, where reporter is the initiating workload and peer is the destination.
  `endpoint=either` matches either endpoint; the legacy `dst` selector refers
  to the reporting workload for this grouping.
- The map loads inbound policy verdicts and outbound observations separately,
  orients both into initiator-to-responder edges, and preserves both counters.
  Outbound-only edges support unmanaged destinations and have no policy actions.
  The headline counters are separate; they are not unique connection totals.
- Linux conntrack uses `--flow-outbound` for original-direction TCP, UDP and
  ICMP observations. Locally initiated entries must have one local endpoint;
  ambiguous translated/related entries are skipped. The existing inbound
  mark classifier and firewall are unchanged. Outbound sightings have a
  separate bound; the dump processing cap and flow buffer remain shared.
  The reporter negotiates on the actual telemetry stream, including when
  management Sync is temporarily disconnected. This is connection tracking,
  not proof of successful establishment or process ownership.
- Native Windows ETW TCP Connect (IPv4/IPv6) emits outbound OBSERVED only when
  `--windows-flow-etw --windows-flow-outbound` are both enabled and support was
  negotiated. Accept remains inbound. UDP and byte correlation are pending.
- CI includes Postgres-backed rollup isolation, controller build, agent tests,
  negotiation and compatibility tests, and console/map tests. Native end-to-end
  runtime validation remains pending.

## Implementation stages

1. Shared direction-aware aggregation; existing Linux and Windows sources
   unchanged, regression tests for default inbound and distinct directions.
2. Direction-aware ingest, storage/query and API; validate outbound records
   as observational only. Keep inbound policy evidence isolated. Add
   explicit controller support negotiation before sources emit outbound.
3. Map and workload UI orientation, separate counters and filters.
4. Windows ETW TCP Connect and Accept; correlate UDP and byte observations
   only after direction and count semantics are validated. Linux conntrack
   source can subsequently emit locally initiated flows as well.
5. Integration and upgrade tests with old inbound-only agents, both new
   agents, an unmanaged destination, dual observations, controller outage,
   and restrictive inbound policy. Verify management remains reachable
   and outbound observation never changes firewall state.

Do not change outbound policy admission or ship outbound enforcement as
part of this feature. Exact cross-agent deduplication, if later required,
needs a separate privacy and protocol design.
