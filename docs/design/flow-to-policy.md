# Flow-to-policy: observed connection proposal

This phase adds **Propose** to Attack Surface, Blast Radius and inbound/outbound workload flow tables. Only policy operators and administrators see the action. Direction, source, destination and service are copied from observation; nothing is inferred about the actual firewall.

- Allow and Block are unsaved operator intents. Only inbound Allow can be rendered by the existing API.
- An inbound allow uses an exact observed IPv4 /32 or IPv6 /128, and one observed TCP/UDP port (or ICMP). An aggregated workload or address group without a single address must be inspected in the flow table first.
- The reporting destination must be active and have labels. Its full label selector must select exactly that workload as checked by the controller. A selector is not a permanent workload identity.
- The full existing ruleset collection plus one hypothetical enabled inbound allow ruleset is passed to the existing render-dryrun endpoint. The original state version is sent; stale or unexpected scope results are warned about. No live rule, draft template, mode or agent is mutated.
- Dry-run output is a desired-policy delta, not a connection verdict or traffic replay. Explicit block, outbound rendering, durable proposals, publication, firewall snapshots/history and impact replay remain separate work.

## Lab acceptance

1. Open a workload's Protection tab and propose an inbound address/service. Confirm direction, exact peer address and port.
2. Select Allow, run Preview allow rule. If the workload has a unique current label scope, inspect the controller delta; if it has no unique scope, verify the clear refusal and no dry run.
3. Select Block; verify that no render or live write is possible.
4. Open a managed-peer aggregate without an address; verify the prompt to select an individual flow. Open a raw inbound flow and verify an exact address is populated.
5. Open an outbound row in Blast Radius or Outbound flows; direction must be outbound and source the reporting workload. Both intents remain unsupported for rendering.
6. Close the dialog and verify desired revision, template assignments, effective state and mode have not changed. Viewer role has no Propose action.

No database migration, agent update or enforcement changes are required.
