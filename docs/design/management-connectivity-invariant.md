# Management connectivity invariant (NoLateral fork)

Status: mandatory design and release acceptance requirement for the Windows
port and future Linux/controller changes. This document specifies requirements,
not a new implemented firewall mechanism.

## Invariant

NoLateral's own workload policy must never prevent an authorized agent from
reaching its configured control-plane gateway, including establishing a fresh
connection after disconnect, restarting, renewing credentials, reporting
telemetry, or receiving a corrective policy. This must remain true under the
most restrictive supported policy and after a reboot. A live stream alone
is not sufficient evidence of compliance.

This guarantee applies to NoLateral-owned rules and reconciliation, not to
external outages, administrator-owned firewall rules, routing, DNS failures,
or intentional identity retirement/revocation. Never weaken mTLS or bypass
other security controls to satisfy this invariant.

## Current Linux implementation

The existing Linux backend is inbound-only (ADR-0010). The nftables input
chain accepts established/related traffic before normal policy matches.
The reconciliation pass excludes locally originated connections from inbound
policy evaluation. See internal/agent/enforce/nft/render.go and
internal/agent/reconcile/pass.go. Preserve these properties. This does not
by itself prove that a managed controller host accepts fresh incoming
connections from its agents.

## Windows and future outbound enforcement

- Keep management connectivity outside user-authored workload policy.
  Inbound-only enforcement must preserve replies to locally initiated
  connections and never revoke those connections.
- Before adding any outbound filtering, provide a narrowly scoped,
  locally validated management protection mechanism for the agent's
  configured gateway endpoints and necessary transport dependencies.
  Restrict the exception to the agent/service identity where supported;
  never exempt a whole subnet, all traffic, or arbitrary applications.
- The effective protection must survive policy changes, reconnects,
  certificate renewal, service restart and boot. Protect both the old
  and validated replacement endpoint during gateway migration.
- When the gateway/controller host is itself managed, explicitly protect
  legitimate incoming agent gateway traffic in the actual packet-filter
  path (including container forwarding/NAT where relevant). Preserve
  mTLS authorization. Do not blanket-exempt the operator UI or database.
- Reject incompatible policy changes before activation. Use atomic
  transactions, kernel read-back, and retain the last safe policy if
  validation fails. A connectivity check must exercise a fresh authenticated
  connection, not merely an already established stream; provide a bounded
  local rollback mechanism if a candidate can disrupt management.
- External loss of the controller must remain fail-static (ADR-0011):
  do not flush policy, open the host, or grant unrelated network access.
  Provide a documented local administrative recovery path.

## Required acceptance tests before enforcement release

Run with a real gateway and representative native firewall backend, for
both supported IP families where available:

1. Apply a policy admitting no ordinary inbound peers. Verify a fresh
   authenticated agent stream, inventory and heartbeat, and delivery of a
   corrective policy; confirm unrelated inbound traffic is still blocked.
2. Disconnect the stream and restart the agent/service; verify reconnect
   and snapshot receipt without deleting the installed policy.
3. Reboot with a restrictive persisted policy; verify restoration and
   subsequent management reconnect.
4. Force a restrictive reconciliation pass and certificate renewal; verify
   the management connection survives or reconnects successfully.
5. Where the controller host is managed, repeat from a remote agent with a
   new connection to the gateway, including the supported Docker topology.
6. If outbound policy is introduced, repeat with deny-all ordinary egress,
   gateway DNS/address changes and gateway migration; verify non-agent
   traffic is not granted the management exception.
7. Induce an incompatible candidate and a real external controller outage;
   confirm safe rejection/rollback where applicable and fail-static behavior
   during the outage. Test that retired/revoked agents remain unauthorized.

Do not mark enforcement production-ready until these tests pass for each
supported platform and deployment topology.
