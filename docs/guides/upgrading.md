# Upgrading in place

The control plane holds no state of its own: everything durable is in Postgres, and the signing authority is configuration in its directory (ADR-0017). So upgrading it is replacing the binary (or the image) and applying the new migrations, with the database and the authority directory kept. Agents fail static across the gap and reconnect by themselves.

## What an upgrade keeps

An upgrade that keeps the database and the authority directory keeps everything:

- workloads, their labels and modes, and their rendered desired state;
- rulesets, services, and address groups;
- provisioning tokens and operator tokens;
- every agent's credential, which stays valid because the authority that issued it is unchanged;
- the operator's sessions, which are stored in Postgres, so a signed-in console stays signed in;
- the flow history, evidence gaps, and totals.

> [!CAUTION]
> With Docker Compose, the database lives in the `pgdata` volume and the signing authority (with the operator certificate) in the `innerwall-state` volume. `docker compose down -v`, or deleting either volume, destroys it: every workload, policy, token, and flow, and the authority every agent's credential chains to. Agents would then have to be enrolled again, each as a new workload. Never remove the volumes to upgrade.

## Order

Upgrade the control plane first, then the agents. Each release's notes in [CHANGELOG.md](../../CHANGELOG.md) say what an older agent keeps doing against a newer control plane and what works in full only once both ends are upgraded.

A control plane and an agent of different contract versions do not synchronize. Each end announces its contract version when a sync stream opens, the version changes only in a release that breaks the wire, and the control plane refuses an agent of another version before it sends any policy: the workload reads degraded with the refusal and both versions, and the agent logs it. An agent that is refused keeps enforcing the policy it holds and keeps retrying with its backoff, so the host stays enforced through the gap; once its binary is replaced with the control plane's release, its next stream is served.

## The control plane

<!-- tabs -->
### Docker Compose

1. **Check out the new release.** In the checkout the stack runs from: `git fetch --tags`, then `git checkout <release-tag>`, so the compose file is the release's.
2. **Name the new image.** In `.env`, set `INNERWALL_IMAGE=ghcr.io/innerwall-dev/innerwall:<version>`, the tag without its `v`.
3. **Restart on it.** `docker compose up -d` pulls the image and recreates the control-plane container. The compose file runs `serve --migrate`, so pending migrations are applied before it serves. Keep the volumes. A stack that runs an image built from the checkout is rebuilt and restarted with `make dev` instead.
4. **Confirm the version.** The account popover in the console shows the control plane's version, as does `docker compose exec innerwall /innerwall version`.

### Release binaries

1. **Install the new release.** Download, verify, and install the new `innerwall` as [versioning and install](../reference/versioning-and-install.md#download-verify-install) shows. Built from source instead: check out the tag and run `make console` and `make build`.
2. **Apply the migrations.** `innerwall migrate` (or start with `serve --migrate`).
3. **Restart** each control-plane process on the new binary, with the same flags, database, and `--ca-dir`.
4. **Confirm the version** with `innerwall version` or the console's account popover.
<!-- /tabs -->

## While it is down

- **Enforcement is unchanged on every host.** Agents keep enforcing their persisted policy (ADR-0011).
- **Agents reconnect unaided** when the control plane returns, with full-jitter backoff (at most about five minutes apart), and each new stream begins with a snapshot.
- **Flow windows are buffered** in each agent's bounded buffer and delivered after it reconnects, stamped with when they happened. A window delivered late covers the time it was held back, so an outage the agents ride out records no evidence gap; only windows that overflowed the buffer are recorded as lost (`buffer_overflow`).
- **Renewals that came due** during the outage succeed on the agent's next attempt. An outage long enough for credentials to expire still heals by itself within the renewal grace ([credential lifecycle](credential-lifecycle.md#the-renewal-grace)).

## The agents

Agents never update themselves (ADR-0011). On each host, download and verify the new release's `innerwall-agent` ([versioning and install](../reference/versioning-and-install.md#download-verify-install)), then replace the binary and restart the daemon:

```sh
sudo systemctl stop innerwall-agent        # or however the daemon is run on the host
sudo install -m 0755 innerwall-agent /usr/local/bin/innerwall-agent
sudo systemctl start innerwall-agent
```

The kernel rules stay in place while the daemon is stopped, and the restarted daemon restores its persisted desired state before it dials, so the host is enforced throughout. The workload's Agent column shows the new version once it has reconnected. Running the daemon as a service is in [multi-host evaluation](../deploy/multi-host-evaluation.md#run-the-agent-as-a-service).

### Upgrading onto the earlier policy file

This release changes the wire and what an agent persists (ADR-0024), so upgrade the control plane first and then the agents while it is reachable. An upgraded agent finds the earlier release's policy file, loads nothing from it, and leaves the kernel as it is: the table the earlier agent installed keeps enforcing until the agent's first synchronization, whose snapshot rebuilds the table once, in one transaction, keeping each rule's connection-mark value, and only then is the earlier file removed. A host rebooted between the agent's upgrade and its first synchronization comes up with no table and is unenforced until it synchronizes; its heartbeat reports enforcement absent, so the console shows it as such.
