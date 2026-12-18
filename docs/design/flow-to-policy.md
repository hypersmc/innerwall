# Flow-to-policy: observed connection proposal

This phase adds **Propose** to Attack Surface, Blast Radius and inbound/outbound workload flow tables. Only policy operators and administrators see the action. Direction, source, destination and service are copied from observation; nothing is inferred about the actual firewall.

- Allow and Block are unsaved operator intents. Only inbound Allow can be rendered by the existing API. Both actions and directions can now be saved as draft data.
- An inbound allow uses an exact observed IPv4 /32 or IPv6 /128, and one observed TCP/UDP port (or ICMP). An aggregated workload or address group without a single address must be inspected in the flow table first.
- The reporting destination must be active and have labels. Its full label selector must select exactly that workload as checked by the controller. A selector is not a permanent workload identity.
- The full existing ruleset collection plus one hypothetical enabled inbound allow ruleset is passed to the existing render-dryrun endpoint. The original state version is sent; stale or unexpected scope results are warned about. No live rule, draft template, mode or agent is mutated.
- Dry-run output is a desired-policy delta, not a connection verdict or traffic replay. Explicit block, outbound rendering, publication, firewall snapshots/history and impact replay remain separate work.

## Lab acceptance

1. Open a workload's Protection tab and propose an inbound address/service. Confirm direction, exact peer address and port.
2. Select Allow, run Preview allow rule. If the workload has a unique current label scope, inspect the controller delta; if it has no unique scope, verify the clear refusal and no dry run.
3. Select Block; verify that no render or live write is possible.
4. Open a managed-peer aggregate without an address; verify the prompt to select an individual flow. Open a raw inbound flow and verify an exact address is populated.
5. Open an outbound row in Blast Radius or Outbound flows; direction must be outbound and source the reporting workload. Both intents remain unsupported for rendering.
6. Close the dialog and verify desired revision, template assignments, effective state and mode have not changed. Viewer role has no Propose action.

No agent update or enforcement changes are required.


## Phase 2: persistent proposals

Migration 00027 stores the versioned draft rule collection on each policy template. No live rule or assignment is created or modified by saving a proposal. Each proposal is pinned to the reporting workload UUID and an exact remote host prefix, direction, action and protocol/port (ICMP uses zero). The server allocates proposal UUIDs and validates protocol, port, action, direction, host prefix, and target existence; a template can contain at most 200 flow proposals. The template's existing If-Match contract guards append, edit and removal. Omitted draft_rules fields preserve the stored list; an explicit empty list clears it. Deleting a template also deletes its proposals, subject to existing assignment restrictions.

A saved proposal does not participate in the existing deployment preview, even for an inbound allow, until the combined draft evaluator is implemented. The preview warns about excluded proposals. The per-flow inbound dry run remains a separate read-only operation. No outbound or explicit-deny result is implied.

### Lab acceptance

1. From an individual inbound flow, select Allow, Save as draft, and create a template. Confirm the workload ID, remote address, protocol and port.
2. Append an inbound Block and outbound Allow and Block to that template. Existing rulesets and draft assignments must remain unchanged.
3. Refresh the browser and controller; proposals remain in Policy Templates.
4. Edit a proposal's action and service, save, reopen, and remove another proposal. The version advances and other proposals remain.
5. Attempt to save from two tabs with the same template version; the older update is refused. No overwriting.
6. Generate Deployment Preview; it warns that saved flow proposals are excluded. Check desired revision, effective policy and modes are unchanged.
7. A viewer can read proposals but cannot edit or save them.
