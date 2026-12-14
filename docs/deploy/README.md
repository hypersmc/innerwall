# Deploying NoLateral

## Supported v1 deployment

One control-plane binary and one Postgres, co-located or adjacent (ADR-0017). `docker-compose.yml` at the repository root is that deployment. In a checkout of the release's tag, name the release's control-plane image in `.env` and start it:

```sh
echo 'NOLATERAL_IMAGE=ghcr.io/nolateral/nolateral:0.7.0' > .env
docker compose up -d
```

It starts Postgres with a persistent volume and the control plane from the released image, with the console embedded in the binary (ADR-0008); the [quickstart](../../README.md#with-docker-compose) has the whole sequence, and [versioning and install](../reference/versioning-and-install.md) how to verify the image and the binaries. `make dev` builds the image from the checkout instead. The control plane reads its Postgres connection string from `NOLATERAL_DATABASE_URL`. Ports: the operator surface on 8080, over TLS only, serving the console and the REST/JSON API it uses (bound to localhost in the compose file); the agent gateway on 8443. To place agents on other machines, the gateway's certificate and advertised address must name the control plane's host before the first start ([multi-host evaluation](multi-host-evaluation.md)).

On first start the control plane applies migrations, creates its signing authority in the `nolateral-state` volume, and serves the agent gateway on 8443. It is ready once it logs `control plane serving`, after migrations are applied and both listeners are bound (`docker compose logs nolateral | grep "control plane serving"`); there is no health endpoint, and the compose file has no health check for it. An unauthenticated `GET /api/v1/me` that answers `401` with the problem type `urn:nolateral:problem:unauthenticated` also says the operator surface is serving.

The control-plane command line runs in the container as `docker compose exec nolateral /nolateral <command>`. Compose gives `exec` a terminal by default, so from a script, or over SSH without a terminal, every `docker compose exec` needs `-T` after `exec`, not only the ones below whose input is piped. Enrolling an agent from the host, with the agent installed at `/usr/local/bin/nolateral-agent` as the [quickstart](../../README.md#enroll-an-agent) installs it:

```sh
docker compose exec nolateral /nolateral token mint --name dev --label env=dev
docker compose cp nolateral:/var/lib/nolateral/ca/ca.crt ./ca.crt
sudo /usr/local/bin/nolateral-agent enroll --server localhost:8443 --token <token> --bootstrap-ca ./ca.crt
sudo /usr/local/bin/nolateral-agent daemon --server localhost:8443
```

Labels follow one grammar everywhere they enter (ADR-0022): a key is 1 to 63 ASCII letters, digits, `.`, `_`, `-`, or `/`, a value 1 to 63 letters, digits, `.`, `_`, or `-`, each beginning and ending with a letter or digit, so `--label app=web --label env=lab` is two labels and nothing can be stored that the `key=value` form cannot write back. A token, a label edit, a selector, or a read filter outside the grammar is refused with the offending text quoted. A token minted before the grammar with labels outside it is refused at enrollment; mint a new one, and repair the labels of workloads it already enrolled with `nolateral workload set-labels` or the label editor on the workload's page in the console.

The bootstrap anchor is the authority's certificate, handed to the agent out of band with the token; without it the agent would send the token to whatever answered at the address. The daemon holds the sync stream and converges the nftables table it owns (`inet nolateral`) to the desired state the control plane pushes: every piece of desired state is persisted durably in the state directory before anything acts on it, the table is changed in place, one direction per kernel transaction, and the daemon answers with the effective state it reads back from the kernel, so the console shows what the kernel holds, not what was sent (ADR-0024); every convergence that changes the table is logged. After a change that takes a permission away from an enforced workload, it reviews the connections already open and revokes, best effort, those no rule admits any more ([connections already open](../guides/promotion-and-enforcement.md#connections-already-open)). It reports inventory and heartbeats, renews its credential at two thirds of its lifetime, less a random jitter of up to a twelfth (so a 24-hour credential renews 14 to 16 hours after issue), and observes inbound connections through the kernel's connection tracker and the terminal rule's log, aggregating them per reporting window and shipping them on a stream of their own. Observation needs the daemon to run as root (the connection-tracking events are a privileged netlink subscription), and byte counts need the kernel's per-connection accounting (`sysctl net.netfilter.nf_conntrack_acct=1`); without it connections are counted and bytes are zero, and the daemon says so at start. Each open window holds at most `--flow-window-keys` distinct flow keys; observations for new keys past it are dropped until the window closes. Windows the control plane cannot receive are held in a bounded in-memory buffer (`--flow-buffer-records`); beyond it the oldest are dropped and the count is reported on the heartbeat. Connections already open when the daemon starts are found by a dump of the connection table, bounded by `--flow-dump-max`; each source's netlink socket is sized by `--flow-netlink-buffer`; every report carries the agent's clock at send, so the control plane can tell an agent whose clock has drifted (which misdates its windows) from windows it delivers late after an outage ([troubleshooting](../troubleshooting.md#flow-times-are-wrong-the-agents-clock-has-drifted)); and every interval in which the daemon knows it lost evidence (the kernel dropped events, a source restarted, the dump was cut at its bound, the open window was full, the buffer dropped windows) is logged and shipped with the next window as an evidence gap; the heartbeat also counts the kernel's overruns. An expired credential never stops it: at start or while running, it keeps enforcing from the persisted desired state and retries renewal with backoff (at least every five minutes once expired), and the control plane accepts an expired credential for renewal, and nothing else, for `--renewal-grace` after its expiry (72 hours by default; `nolateral serve` flag). So a control-plane outage longer than the renewal window heals by itself when the control plane returns, each late renewal logged at warning level and shown on the workload. A sync stream ends with the credential it opened on: the control plane directs the daemon to reconnect five minutes before that credential expires, which a daemon that has renewed does on its fresh credential. Beyond the grace the daemon still enforces from disk and still retries, and every refusal it logs says re-enrollment with a new provisioning token is required (the workload reads `past-grace` in `health.credential.lifecycle`); `nolateral-agent enroll` then overwrites the expired credential (it refuses a valid one), and a daemon still running over the directory stops so its restart runs as the new workload ([credential lifecycle](../guides/credential-lifecycle.md)). `nolateral-agent renew` rotates a credential by hand, for a host whose daemon is not running: a running daemon keeps presenting the credential it holds in memory.

Policy is authored with the control-plane command line against the database; the running control plane learns of every change through Postgres and pushes it to connected agents (ADR-0018):

```sh
docker compose exec nolateral /nolateral service create --name postgres --entry tcp:5432
docker compose exec nolateral /nolateral address-group create --name corp --cidr 10.0.0.0/8
cat > web-to-db.json <<'JSON'
{"name": "web-to-db", "scope": {"role": ["db"]},
 "rules": [{"direction": "inbound",
            "peers": [{"workloads": {"role": ["web"]}}, {"address_group": "corp"}],
            "services": ["postgres"]}]}
JSON
docker compose exec -T nolateral /nolateral ruleset create -f - < web-to-db.json
docker compose exec nolateral /nolateral workload list
docker compose exec nolateral /nolateral workload set-mode <workload-id> simulation
docker compose exec nolateral /nolateral policy show <workload-id>
```

The scope is the destination: every rule in `web-to-db` applies to every workload `role=db` matches, and a rule names no destination of its own, so each protected tier gets a ruleset of its own ([docs/policy.md](../policy.md)). Only inbound rules are admitted (ADR-0010). A workload in `visibility` mode has no verdict installed: its table holds one chain, `observe`, whose one rule engages the kernel's connection tracking and accepts, so connections are observed on a host where nothing else engages it, and nothing is dropped; `simulation` installs the enforced ruleset with the terminal rule accepting and reporting what enforcement would drop as `would_block`; `enforced` drops it and reports `blocked` (ADR-0020). The agent restores its persisted desired state from disk on every start, before it dials the control plane, and leaves the kernel rules in place when it exits. Root on the host removes them with the local kill switch:

```sh
sudo /usr/local/bin/nolateral-agent down
```

It deletes the owned table, and a table named `innerwall` that v0.6 and earlier installed when the host still holds one whose rules it recognizes as that release's, and nothing else, and says which it removed ([the kill switch](../guides/promotion-and-enforcement.md#the-kill-switch)): the persisted desired state stays on disk, a running daemon reinstalls the table at its next convergence and a restarted one on start, so stopping enforcement for good means stopping the daemon too. Until then a running daemon reports the table gone on its next heartbeat (every 30 seconds): the console shows the workload as enforcement removed on host, and the time without the table is recorded as a `table_removed` evidence gap, because nothing is observed while it is gone. Resend snapshot on the workload reinstalls it. The agent writes its rule attribution into bits 16 through 31 of the connection mark (mask `0xffff0000`), with three values there reserved and never given to a rule, so a workload may hold at most 65,532 resolved rules, and leaves the low sixteen bits exactly as it finds them, so a host tool that marks connections in the low bits keeps working; a tool that uses the high bits conflicts with the agent (ADR-0020, ADR-0024). The other firewall tables on the host are never touched: the agent's chain runs at input priority `filter + 10`, after the host's own filter chains, and a packet must be accepted by both.

Stored flows are read with the `flows` commands, which issue the same queries as the operator surface the console reads (ADR-0019); a command's flags come before its positional arguments:

```sh
docker compose exec nolateral /nolateral flows list --since 1h <workload-id>
docker compose exec nolateral /nolateral flows rollup --label role=db --decision observed --since 24h
docker compose exec nolateral /nolateral flows totals <workload-id>
docker compose exec nolateral /nolateral flows gaps --label role=db --since 24h
```

Windows older than `--flow-retention` (30 days by default) are deleted by a job that runs every `--flow-retention-interval` on whichever replica takes the lock first, and evidence gaps once they ended before the same horizon; totals since first seen are kept. Expired operator sessions are pruned on the same schedule.

## Operator surface

The control plane serves the operator-facing REST/JSON API on `--operator-listen` (`:8080` by default), over TLS and nothing else (ADR-0021). Give it a certificate with `--operator-tls-cert` and `--operator-tls-key`; without them it generates a self-signed certificate on first start, keeps it as `operator.crt` and `operator.key` beside the signing authority (so the compose stack's `nolateral-state` volume carries it), and logs its SHA-256 fingerprint. Verify that fingerprint in the browser before trusting the first connection; a deployment with several replicas provisions the same pair on each, as it does the authority directory. A generated certificate that has expired is replaced on the next start, with the new fingerprint logged.

Version 1 has one operator. Set the password on the control-plane host; there is no endpoint that does it, and until it is set the login endpoint refuses with a problem the console recognizes as a fresh install:

```sh
nolateral operator set-password --name "Ada"     # prompts twice; or pipe the password on stdin
```

Automation authenticates with an operator token presented as a bearer credential. Tokens are minted, listed, and revoked on the host; the plaintext is shown once at mint and only its digest is stored:

```sh
nolateral operator token mint --name ci --ttl 720h   # omit --ttl for a token that does not expire
nolateral operator token list
nolateral operator token revoke <token-id>
curl -H "Authorization: Bearer nlo_..." https://localhost:8080/api/v1/me
```

The `curl` line holds as written with an operator certificate from an authority the host already trusts (`--operator-tls-cert`), which needs none of what follows. Against the generated self-signed certificate it fails verification, and the answer is to verify that certificate, not to turn verification off. Fetch the certificate the listener serves, compare its fingerprint with the one the control plane logged, and pass it to `curl` as the one authority to trust:

```sh
openssl s_client -connect localhost:8080 -servername localhost </dev/null 2>/dev/null | openssl x509 -out operator.crt
openssl x509 -in operator.crt -noout -fingerprint -sha256
docker compose logs nolateral | grep "operator listener certificate"    # release binaries: the same line in serve's log
curl --cacert operator.crt -H "Authorization: Bearer nlo_..." https://localhost:8080/api/v1/me
```

The second line prints the fingerprint after `Fingerprint=` in the same colon-separated hex as the logged `sha256_fingerprint`; use `operator.crt` only when the two match. The certificate names the `--tls-hosts`, so address the listener by one of them (`localhost` or `127.0.0.1` by default). `operator.crt` stays valid until the control plane generates a new certificate, which it logs with a new fingerprint.

A browser logs in with `POST /api/v1/session` and receives a session cookie that lives seven days and is never extended; `DELETE /api/v1/session` ends it. Every error is a problem document (`application/problem+json`) whose `type` a client branches on. `--site` (or `NOLATERAL_SITE`) sets the label the console header shows; `/api/v1/me` returns it with the operator's display name. `--gateway-advertise-address` (or `NOLATERAL_GATEWAY_ADVERTISE_ADDRESS`) states the `host:port` agents reach the agent gateway at, which `/api/v1/me` returns as `gateway_address` for the console's enroll command; the bind address (`--listen`) is not one, and when none is configured the field is null and the console shows a placeholder. `/api/v1/me` also returns the control plane's own `version`, the string `nolateral version` prints, which the console shows in the account popover; like every read but login, it answers only an authenticated caller.

The read endpoints, all behind the same credential, all `GET`, with timestamps in RFC 3339 UTC and `snake_case` fields:

| Endpoint | Parameters | Returns |
|---|---|---|
| `/api/v1/flows/rollup` | `group_by` (required: `rule`, `rule,peer`, `src,dst`, `dst,service`, or `peer,service`), `from`/`to` (default the last day), `verdict`, `direction`, `workload`, `label` (repeatable `key=value`), `endpoint` (`dst`, the default: the scope selects the flows its workloads received; or `either`: also the flows they sent), `service` (`tcp/5432` or `icmp`), `order` (`connections` or `recent`), `limit` (default 200, at most 1000) | The requested and the actually covered range, the groups with their keys and counters, the group count, a `truncated` marker, and the totals across every group |
| `/api/v1/flows/gaps` | `from`/`to` (default the last day), `workload`, `label` (repeatable), `limit` (default 500, at most 5000) | The evidence gaps intersecting the range, newest first: workload, kind (`source_overrun`, `source_restart`, `buffer_overflow`, `dump_truncated`, `window_overflow`, `window_rejected`, `table_removed`, `agent_silent`), source (`conntrack`, `nflog`, or null), bounds, and the count lost where known, with a `truncated` marker |
| `/api/v1/flows` | `workload` (required), `from`/`to`, `verdict`, `direction`, `peer`, `service`, `cursor`, `limit` (default 100, at most 500) | One page of stored windows, newest first, with `next_cursor` |
| `/api/v1/workloads` | `label` (repeatable), `mode`, `sync_state`, `cursor`, `limit` (default 100, at most 500) | One page of the fleet in attention order (degraded or enforcement removed, offline, pending, synced; then most recently seen), with `next_cursor` |
| `/api/v1/workloads/{id}` | | One workload in the list's shape: labels, mode, addresses, agent, listening services, sync state with the inbound desired revision against the effective state the agent reported (activation, the revision its kernel enforces, the sets it waits for), the reconciliation pass the agent last reported, the promotion estimate while it is simulated, when it last reported and last reported a failed activation, and health (last seen, credential state, lifecycle against the renewal grace, and last renewal, dropped flow records, source overruns, and the latest clock skew its flow reports showed, with whether it is current) |
| `/api/v1/workloads/{id}/rendered-policy` | | The persisted desired state read as rules: the desired revision (`version`), mode, the terminal verdict of that mode, and the rules with their match criteria, the sets that hold their peers with each set's generation, and provenance |

Rule hit counters are `group_by=rule` scoped by `workload` or by `label` requirements, where each group also carries `workload_count`, the distinct workloads in scope that reported the rule; a simulation review's rows are `group_by=peer,service` scoped by the ruleset's `label` requirements, where each group also carries `workload_count`, the distinct workloads in scope that saw it, and its would-block traffic is `verdict=would_block`. The flow map's edges are `group_by=src,dst` with `endpoint=either`, so a workload that only sends traffic, such as a bastion, still shows its outbound edges under a label scope. A malformed parameter is a `urn:nolateral:problem:invalid-parameter` problem whose detail names the parameter. The command line issues the same rollup with `nolateral flows rollup --group-by`.

Running more than one replica: the signing authority directory (`NOLATERAL_CA_DIR`, created once by `nolateral ca init`) is configuration and must be identical on every replica, like the database connection string. `serve --init-ca` is a single-replica development convenience; two replicas that each initialise their own authority issue credentials the other will not accept (ADR-0017).

## High availability

Control-plane replicas are stateless; anything durable is in Postgres. HA is therefore N replicas behind a load balancer plus a properly highly available Postgres. Postgres is the availability story.

The property that makes downtime survivable is agent-side: agents fail static (ADR-0011). Control-plane downtime degrades management, never enforcement.

Long-lived agent streams need a load balancer and any intermediate firewalls that tolerate persistent outbound TLS (ADR-0002):

- **Pass TLS through at layer 4.** The agent gateway terminates the agents' mutual TLS itself and reads each workload's identity from its client certificate, so anything in front of it must forward the TCP connection untouched. A proxy that terminates TLS strips the certificate and every agent call except enrollment is refused.
- **Idle timeouts above 30 seconds.** Each agent sends a heartbeat on its sync stream every 30 seconds (the control plane's default in `SyncConfig`), and that traffic is what keeps the stream active through a middlebox: neither side configures transport-level keepalive pings, so a NAT, firewall, or load balancer that drops connections idle for less than the heartbeat interval will cut streams. Any idle timeout comfortably above 30 seconds is enough.
- **A cut stream costs a reconnect, not policy.** An agent whose stream is cut keeps enforcing (ADR-0011), reconnects with full-jitter backoff, and receives a fresh snapshot of its current policy on the new stream (ADR-0015). A load balancer that caps connection lifetime therefore causes periodic reconnects and nothing worse; set the cap long, hours rather than minutes, so a fleet does not churn handshakes.
- **Flow reports are short-lived.** The reporter opens one `ReportFlows` call per window (60 seconds by default) on a connection of its own; it needs nothing beyond what the sync stream needs.

## Sizing honesty

Single binary plus single Postgres is the supported deployment until real estates demand more. The seams for splitting the control plane into processes, adding a relay tier, and federating regions exist as interfaces and schema (ADR-0012); the split is not built and no sizing numbers are published until they are measured.
