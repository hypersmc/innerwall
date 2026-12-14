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
> With Docker Compose, the database lives in the `pgdata` volume and the signing authority (with the operator certificate) in the `nolateral-state` volume. `docker compose down -v`, or deleting either volume, destroys it: every workload, policy, token, and flow, and the authority every agent's credential chains to. Agents would then have to be enrolled again, each as a new workload. Never remove the volumes to upgrade.

## Order

Upgrade the control plane first, then the agents. Each release's notes in [CHANGELOG.md](../../CHANGELOG.md) say what an older agent keeps doing against a newer control plane and what works in full only once both ends are upgraded.

A control plane and an agent of different contract versions do not synchronize. Each end announces its contract version when a sync stream opens, the version changes only in a release that breaks the wire, and the control plane refuses an agent of another version before it sends any policy: the workload reads degraded with the refusal and both versions, and the agent logs it. An agent that is refused keeps enforcing the policy it holds and keeps retrying with its backoff, so the host stays enforced through the gap; once its binary is replaced with the control plane's release, its next stream is served.

## The control plane

<!-- tabs -->
### Docker Compose

1. **Check out the new release.** In the checkout the stack runs from: `git fetch --tags`, then `git checkout <release-tag>`, so the compose file is the release's.
2. **Name the new image.** In `.env`, set `NOLATERAL_IMAGE=ghcr.io/nolateral/nolateral:<version>`, the tag without its `v`.
3. **Restart on it.** `docker compose up -d` pulls the image and recreates the control-plane container. The compose file runs `serve --migrate`, so pending migrations are applied before it serves. Keep the volumes. A stack that runs an image built from the checkout is rebuilt and restarted with `make dev` instead.
4. **Confirm the version.** The account popover in the console shows the control plane's version, as does `docker compose exec nolateral /nolateral version`.

### Release binaries

1. **Install the new release.** Download, verify, and install the new `nolateral` as [versioning and install](../reference/versioning-and-install.md#download-verify-install) shows. Built from source instead: check out the tag and run `make console` and `make build`.
2. **Apply the migrations.** `nolateral migrate` (or start with `serve --migrate`).
3. **Restart** each control-plane process on the new binary, with the same flags, database, and `--ca-dir`.
4. **Confirm the version** with `nolateral version` or the console's account popover.
<!-- /tabs -->

## While it is down

- **Enforcement is unchanged on every host.** Agents keep enforcing their persisted desired state (ADR-0011).
- **Agents reconnect unaided** when the control plane returns, with full-jitter backoff (at most about five minutes apart), and each new stream begins with a snapshot.
- **Flow windows are buffered** in each agent's bounded buffer and delivered after it reconnects, stamped with when they happened. A window delivered late covers the time it was held back, so an outage the agents ride out records no evidence gap; only windows that overflowed the buffer are recorded as lost (`buffer_overflow`).
- **Renewals that came due** during the outage succeed on the agent's next attempt. An outage long enough for credentials to expire still heals by itself within the renewal grace ([credential lifecycle](credential-lifecycle.md#the-renewal-grace)).

## The agents

Agents never update themselves (ADR-0011). On each host, download and verify the new release's `nolateral-agent` ([versioning and install](../reference/versioning-and-install.md#download-verify-install)), then replace the binary and restart the daemon:

```sh
sudo systemctl stop nolateral-agent        # or however the daemon is run on the host
sudo install -m 0755 nolateral-agent /usr/local/bin/nolateral-agent
sudo systemctl start nolateral-agent
```

The kernel rules stay in place while the daemon is stopped, and the restarted daemon restores its persisted desired state before it dials, so the host is enforced throughout. The workload's Agent column shows the new version once it has reconnected. Running the daemon as a service is in [multi-host evaluation](../deploy/multi-host-evaluation.md#run-the-agent-as-a-service).

## From v0.6 to v0.7

**v0.7.0 does not upgrade in place from v0.6.** The product is named NoLateral from v0.7.0, and the names of everything it installs changed with it: the binaries (`nolateral` and `nolateral-agent`, were `innerwall` and `innerwall-agent`), the state directories (`/var/lib/nolateral` and `/var/lib/nolateral-agent`, were `/var/lib/innerwall` and `/var/lib/innerwall-agent`), the environment variables (`NOLATERAL_*`, were `INNERWALL_*`), the provisioning and operator token prefixes (`nl_` and `nlo_`, were `iw_` and `iwo_`), the identity in agent credentials (`nolateral://workload/<uuid>`), the owned nftables table (`nolateral`, was `innerwall`), the image (`ghcr.io/nolateral/nolateral`), and the compose service, database, role and state volume (`nolateral` and `nolateral-state`, were `innerwall` and `innerwall-state`). The wire contract and the operator API break in the same release (ADR-0024). Nothing a v0.6 control plane or agent left on a host or in a database is read by v0.7.0, so what an upgrade keeps (above) does not apply to this move: v0.7.0 is installed fresh.

### Moving a control plane

A v0.7.0 control plane is a new stack, and state from the earlier release is not carried over: workloads, labels and modes, rulesets, services and address groups, provisioning and operator tokens, the operator password and sessions, the signing authority, and the flow history all start empty.

1. **Install v0.7.0 as a new deployment.** With Docker Compose, follow the [quickstart](../../README.md) in a new checkout, with `NOLATERAL_IMAGE=ghcr.io/nolateral/nolateral:<version>` in its `.env`; the stack creates the `nolateral` database and the `nolateral-state` volume. From release binaries, install `nolateral` ([versioning and install](../reference/versioning-and-install.md#download-verify-install)) and start it on a new database with a new authority directory (`serve --migrate --init-ca`).
2. **Set it up as a new control plane.** Set the operator password (`nolateral operator set-password`), author the rulesets, services and address groups, and mint provisioning tokens for the hosts. A token of the earlier release is not accepted.
3. **Retire the earlier control plane** once every host is moved. Until then it keeps serving the agents that have not moved; the two stacks share nothing. Its database and its `innerwall-state` volume are not read by v0.7.0.

**Two control planes while hosts move.** Until the last host has moved, both control planes run, and nothing passes between them: each has its own database, signing authority, operator password and tokens, and each is driven by its own release's command line, `innerwall` against the v0.6 deployment (`docker compose exec innerwall /innerwall …` in its checkout) and `nolateral` against the v0.7.0 one. Keep them apart:

- **Separate machines** are the plain arrangement. On one Docker host, the two stacks must at least run from separate checkouts under different Compose project names (a directory of another name, or `COMPOSE_PROJECT_NAME` in `.env`), since both name their database volume `pgdata` and Compose keys volumes by project; and they cannot both start as shipped, since each publishes the agent gateway on port 8443 and binds 8080 and 5432 on the host's loopback.
- **From release binaries**, give each process its own database, its own authority directory (`--ca-dir`), and its own `--listen` and `--operator-listen` addresses.
- **Hosts move one at a time**, each enrolling against the v0.7.0 gateway ([moving a host](#moving-a-host)). A host not yet moved keeps its v0.6 agent, which keeps enforcing and stays connected to the v0.6 control plane; neither control plane sees the other's hosts.
- **Retire the v0.6 control plane** when the last host has moved.

### Moving a host

On each host, with the v0.7.0 control plane reachable:

1. **Stop and remove the earlier agent and its unit.** Stopping it leaves its `innerwall` table in the kernel, enforcing what it last held, as stopping an agent always does.

   ```sh
   sudo systemctl disable --now innerwall-agent    # or however the daemon was run
   sudo rm /etc/systemd/system/innerwall-agent.service /usr/local/bin/innerwall-agent
   sudo systemctl daemon-reload
   ```

2. **Install `nolateral-agent`** ([versioning and install](../reference/versioning-and-install.md#download-verify-install)) and its unit ([run the agent as a service](../deploy/multi-host-evaluation.md#run-the-agent-as-a-service)).
3. **Enroll again** against the v0.7.0 control plane with one of its tokens (`nolateral-agent enroll`). The host becomes a new workload, with the labels the token assigns, in visibility like every newly enrolled workload.
4. **Start the daemon.** At its first snapshot it installs the `nolateral` table, and only once that table is in the kernel does it remove the `innerwall` table, so the host is never left with neither table, and never with a table nothing manages. It removes it only after reading it and recognizing it as the table the earlier agent wrote; every table v0.6 left is recognized. Its log says `the earlier release's table is removed: the owned table is installed`. If it logs instead, at warn level, `a table named innerwall exists that this agent did not recognize as an earlier release's and has left in place`, the table holds something the earlier agent never wrote and may belong to other software ([an innerwall table left in place](../troubleshooting.md#an-innerwall-table-left-in-place)). From then on the host enforces only what its new workload's mode says: a workload in visibility drops nothing, so a host whose earlier table enforced policy is not enforced again until its new workload is simulated and promoted ([promotion and enforcement](promotion-and-enforcement.md)).
5. **Remove the earlier state directory**, `/var/lib/innerwall-agent`, which nothing reads. It holds the earlier agent's key, credential and persisted policy, none of which v0.7.0 uses:

   ```sh
   sudo rm -rf /var/lib/innerwall-agent
   ```

**Without a control plane.** `nolateral-agent down` removes the `nolateral` table and, when the host still holds one that it recognizes as the earlier agent's, the `innerwall` table, and says which it removed, one line for each; an `innerwall` table it does not recognize is left in place and named in one line, and the `nolateral` table goes all the same ([the lines it prints](promotion-and-enforcement.md#the-kill-switch)). It is the way to take a host out of enforcement during the move, or to clear an earlier table from a host that is not being enrolled, without reaching any control plane ([the kill switch](promotion-and-enforcement.md#the-kill-switch)).

**A reboot during the move.** Kernel rules do not survive a reboot. A host rebooted after its earlier agent is removed and before the new agent's first snapshot comes up with no table and enforces nothing until then. The new workload does not read **Enforcement removed on host** meanwhile: until its agent has applied a snapshot, the table's state is `unknown` ([no table after a reboot during the move](../troubleshooting.md#no-table-on-the-host-after-a-reboot-during-the-move-from-v06)).

### What each release shows the other

A v0.6 control plane, agent or token and a v0.7.0 one do not work together in any combination, and each refusal leaves things as they were: nothing is enrolled, nothing changes on the host, and neither control plane's fleet grows. Each agent trusts only its own release's signing authority, and each control plane reads only its own release's token forms.

| What meets what | What it shows |
|---|---|
| A v0.6 agent pointed at a v0.7.0 control plane | The v0.6 agent logs `sync stream ended; reconnecting` with an `error` of gRPC code `Unavailable` (its TLS handshake fails, since the gateway's certificate chains to an authority the agent does not hold) and keeps retrying with its backoff. It keeps enforcing what it holds. The v0.7.0 control plane logs nothing for it. |
| A v0.7.0 agent pointed at a v0.6 gateway | The same: the daemon logs `sync stream ended; reconnecting` with code `Unavailable`, keeps retrying, and enforces what it holds. |
| `nolateral-agent enroll` with a v0.6 provisioning token (`iw_…`) | `nolateral-agent: credential: enroll: rpc error: code = Unauthenticated desc = enroll: provisioning token is malformed`, and the state directory is left as it was. A v0.6 gateway refuses a v0.7.0 token (`nl_…`) the same way. |
| A v0.6 operator token (`iwo_…`) against the v0.7.0 operator API | `401` with a problem of type `urn:nolateral:problem:unauthenticated`, as for any credential the API does not hold. |

Each is the boundary working as designed (ADR-0025): mint tokens on the v0.7.0 control plane, and point a host at it only once its v0.7.0 agent is installed ([moving a host](#moving-a-host)).

### The operator API and the console

The workload read no longer carries a per-workload policy version. `applied_version`, `latest_version` and `latest_rendered_at` are removed from `GET /api/v1/workloads` and `GET /api/v1/workloads/{id}`; their nearest values are `sync.inbound.effective.revision` (the revision the kernel enforces, as the agent read it back), `sync.inbound.desired.revision` and `sync.inbound.desired.rendered_at`. A set's membership changes advance its generation and no revision, so automation that compared the two version numbers to detect drift reads `sync.state` instead, or compares the revisions and looks at `sync.inbound.effective.sets_behind_floor` ([operator API](../reference/operator-api.md#effective-state-on-the-workload-read)). The rendered-policy read keeps its shape; its `version` is now the desired revision. The console's Workloads table shows an **Effective** revision where it showed an applied version, and `nolateral workload list` an `EFFECTIVE/DESIRED` column. Automation written against v0.6 also moves to the new token prefixes and problem types (`urn:nolateral:problem:*`).
