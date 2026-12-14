# Workload states

Every word the console and the API use for a workload's condition, what each one means, and what to do about it. The workload's page shows its exceptional states as chips beside the tabs, critical first, each opening its explanation; the Workloads table shows its sync state, mode, and agent.

## Modes

A workload's mode decides what its table does with a new inbound connection that no rule admits (ADR-0001, ADR-0020). Every workload starts in visibility.

| Mode | API value | The table | Such a connection is recorded as |
|---|---|---|---|
| Visibility | `visibility` | One `observe` chain that engages connection tracking and accepts everything; no rules installed | `observed` |
| Simulation | `simulation` | The exact enforced ruleset, with a terminal rule that accepts and records | `would_block` |
| Enforced | `enforced` | The ruleset, with a terminal rule that logs and drops | `blocked` |

A connection a rule admits is recorded as `allowed` in simulation and enforced.

## Sync states

A workload's sync state is its convergence with its desired state, derived by the control plane from the effective state its agent reads back from the kernel and reports (ADR-0024 decision 16). The API's `sync.state` is one of four values; the console draws each with a glyph as well as a word, so color is never the only signal, and `nolateral workload status` prints the same word.

| State | Glyph | Meaning | What to do |
|---|---|---|---|
| Synced | solid disc | The kernel enforces the desired revision, committed, with every set it references at or above its floor. | Nothing. |
| Pending | half-filled ring | Something sent is not yet reported effective (the revision was just rendered, or the stream just began), or the direction waits for a set or segment it references. While it waits, the revision it had before keeps enforcing. | Wait; it clears when the agent reports the revision committed. If a set stays behind its floor, the workload page names it. |
| Degraded | solid triangle | The desired revision was not activated, with a reason (an activation that failed on the kernel); or the agent cannot say what its kernel holds; or synchronization was refused (a contract version the two ends do not share, or a desired state naming a feature the agent does not know). The host keeps enforcing the last complete state it activated. | Read the reason on the workload page (`nolateral workload status` prints it), fix its cause on the host. A transient kernel failure the agent retries by itself; the control plane never answers a failure with a fresh snapshot, which would loop. |
| Offline | × in a square | The control plane recorded the workload's sync stream ending, or the agent has never connected. | Check the host and the agent. Enforcement on the host is unchanged (fail static). |

Beside the state, each direction reports its **desired** revision and mode against its **effective** state: the revision and mode the kernel enforces, when that revision was activated, the **activation** state, and the desired revision the agent holds. Only the inbound direction has rules in this release.

| Activation | API value | Meaning |
|---|---|---|
| committed | `committed` | The kernel holds the desired revision the agent holds. |
| not activated | `not-activated` | The agent holds a desired revision the kernel does not, and says why: a set or segment not yet held, a set below its floor, a kernel failure. The revision installed before it keeps enforcing. |
| unknown | `unknown` | The agent cannot say what its kernel holds (the table could not be read back, or the persisted state could not be loaded), and says why. |

A set's members change without any revision changing: each change advances the set's generation, and a desired revision names, for each set it references, the lowest generation it needs (its floor). A direction **waiting for a set** is pending and names each such set by what it holds (the workloads a selector matches, an address group, or prefixes) with the generation it needs and the one the agent holds; on the workload page this is the **waiting for** row of the Policy card, and in `workload status` a `waiting for set` line.

**Reconciliation.** After a restrictive change on an enforced direction, the agent's reconciliation pass reviews the connections already open ([connections already open](../guides/promotion-and-enforcement.md#connections-already-open)). Each direction reports the pass apart from its activation: activation says the rules are applied, the pass what was done with the connections already open. On the workload page it is the **reconciliation** row of the Policy card, in `workload status` the `reconciliation` line, and in the API `sync.inbound.reconciliation`, all in the same words.

| Reconciliation | API value | Meaning |
|---|---|---|
| none reported | `null` | The agent has run no pass and has none pending since it started. |
| pending | `pending` | A restrictive change was applied and its pass has not started. Connections already open continue until it runs. |
| running | `running` | A pass is reviewing the tracked connections. |
| complete | `complete` | The last pass reviewed every tracked connection it was handed; its counts are shown. |
| incomplete | `incomplete` | The last pass ended before it had, and says why: the scan was cut short at its limit (1,048,576 connections), a newer installed state superseded it (a pass for that one follows), the connections could not be read (the pass stays pending), or the agent was stopping (a restart resumes it). Its counts cover what it reviewed. The state alone does not tell a pass that reviewed nothing from one cut short; the reason does. |
| unknown | `unknown` | The report names no state this version knows. |

The counts are the agent's, by name: examined, retained, skipped system, skipped ambiguous, revoked, revocations failed, deletions attempted, deletions succeeded, deletions failed. Every connection examined is counted in exactly one of the others. The pass is best effort: a complete one says that matching connections were targeted, not that the affected sessions have ended. It never changes the sync state: a workload whose rules are applied is **Synced** while its pass is pending, and an incomplete pass is marked in its row but raises no state chip, no alert card and no fleet note.

**Promotion estimate.** While a direction is simulated, its agent also reports how many live connections enforcement would revoke, counted by the same pass with writes off ([the estimate of open sessions](../guides/promotion-and-enforcement.md#the-estimate-of-open-sessions)). It is not a state: nothing derives a sync state from it. The workload read carries it as `sync.inbound.promotion_estimate`, `nolateral workload status` prints it on an `estimate` line, and the promote dialog sums it over the workloads it would move; it is absent outside simulation and until a first count completes.

There is no per-workload policy version any more: the API's `applied_version` and `latest_version` are gone, and the console's Workloads table shows each workload's **Effective** revision (with the desired one beside it, `r4 → r5`, while the two differ) where it showed an applied version.

![The Workloads table: each workload's labels, mode, sync state with its note, revision, credential, and agent version](../img/console/13-fleet-workloads-dark.png "The Workloads table, in attention order.")

The note beside the state says more: the revision sent and not yet reported, the sets a pending direction waits for ("revision 5 waiting for 2 sets"), the revision not activated and when it failed, an unknown effective state or a refusal, or how long there has been no contact ("no contact for 2h", "never connected").

**Reconnecting.** A workload whose sync stream is down while its flow reports still arrive reads **Reconnecting** instead of Offline: the control channel is reconnecting, but the agent is running and reporting ("control channel down · flow reports arriving"). Flow reports count as live when one arrived within two flow windows (two minutes by default) of the read; the API's `health.telemetry_live`. In the API it is still `sync.state` `offline`, and the simulation review counts the workload as offline.

**Enforcement removed on host.** A workload whose agent reports that its owned table is gone from the kernel (the local kill switch, or anything else that deleted it) reads **Enforcement removed on host**, whatever its sync state: nothing on the host is enforced or observed. The API's `health.owned_table.state` is `absent`. Otherwise it is `present` once a heartbeat has reported the table in the kernel, and `unknown` until a heartbeat that knows has arrived: a workload that has never connected, or whose agent has not yet applied its first snapshot (an agent holding no desired state expects no table and says nothing about one); a heartbeat whose read of the kernel failed leaves the last known state. `nolateral workload status` prints the same word on its `owned table` line. **Enforcement removed on host** is never shown for `unknown`. The fleet's `removed` filter selects these workloads, they rank with the degraded ones at the top of the fleet's order, and `GET /api/v1/workloads/counts` counts them in `removed` and in no sync state. The stored sync state still records what the agent last reported, so the sync-state filters (the fleet's state chips, `GET /api/v1/workloads?sync_state=…`) still match a removed workload by that state: a kill-switched host whose last report was synced is listed under `synced`, where its row reads Enforcement removed on host, but is not in the `synced` count. To restore the table, **Resend snapshot** ([the kill switch](../guides/promotion-and-enforcement.md#the-kill-switch)).

### Retired

A workload the operator retired (`nolateral workload retire`, `POST /api/v1/workloads/{id}/retire`) is in a state of its own, not a sync state: offline is something to fix, and retired is something the operator decided (ADR-0023). In the API its `lifecycle` is `retired` and `retired_at` says when; its `sync.state` is only the last its stream recorded. It is outside the fleet's attention ordering: `GET /api/v1/workloads` lists the active fleet unless asked for `lifecycle=retired`, and `GET /api/v1/workloads/counts` counts it in `retired` alone, in no sync state and not in the total. Retirement is one way. The workload's credential is refused at renewal and on every agent call, with a refusal that names no reason; its live stream is ended; its addresses leave every peer set, so an enforced peer refuses its new connections, and the peer's agent cuts, best effort, the sessions it already had open to that peer ([connections already open](../guides/promotion-and-enforcement.md#connections-already-open)); flow ingest no longer attributes its addresses to it; and its labels and mode are frozen, so a write naming it is refused with the instant. Its flows, totals, and evidence gaps stay readable under its id, and a silence its agent was in when it was retired is stored as an `agent_silent` gap ending at the retirement. Retiring does not revoke the provisioning token that enrolled it. The host returns only by enrolling again, as a new workload; its old credential is still valid on the host until it expires, so stop the daemon and remove the agent's state directory before enrolling, since enrollment refuses to overwrite a valid credential ([credential lifecycle](../guides/credential-lifecycle.md#beyond-the-grace-re-enrollment)).

In the console a retired workload is drawn as the operator's decision, not as health: the gray circle-minus icon and the word **Retired** in the neutral tone, never a status glyph, so it reads apart from an offline row. The fleet's **retired** chip, beside the state chips and counted from `retired`, lists the retired workloads instead of the active fleet, most recently retired first; their rows cannot be selected, since their mode is frozen. The Workloads count in the sidebar never includes them. A retired workload's page leads with the retirement and its instant; its live chrome is quiet: no offline, removed, degraded, or expired-credential alarm, no **Resend snapshot**, no label edit or mode change, and the Status card's facts are what was last recorded before it. Only the states that change how its history reads (clock skew, evidence gaps) remain.

![A retired workload's page: the retirement and its instant above the cards, the credential refused, and nothing live](../img/console/workload-detail-retired-dark.png "A retired workload.")

**Retire…** on a workload's page (in Host facts, beside its identity) and **Retire selected…** on the fleet retire through `POST /api/v1/workloads/{id}/retire`, one request per workload, behind a dialog that says what retiring does and an acknowledgment that it cannot be undone. A workload already retired is reported with the instant it was, and an id nothing is registered under is reported as such; nothing changes for either.

## Credential

| API `health.credential.state` | Console | Meaning |
|---|---|---|
| `renews` | "renewal due in 9h", then "renewal due now" | Valid, and the last renewal that was due succeeded. |
| `renewal-failed` | "renewal failed · retrying" | Valid, but the agent's last renewal attempt failed; the error is on the workload page. |
| `expired` | by `lifecycle`, below, and the **Credential expired** chip | Past its expiry. It may still renew, and do nothing else, within the control plane's renewal grace (72 hours unless set otherwise); beyond it the workload must be re-enrolled. |

`health.credential.lifecycle` says what the control plane will still accept from the credential, judged against the renewal grace it is configured with, which no client can know; `health.credential.renewable_until` is when that grace ends.

| API `health.credential.lifecycle` | Console (fleet · workload page) | Meaning |
|---|---|---|
| `valid` | the state's words · "valid · renews by 10-21 21:00 UTC" | Not yet expired. The page dates renewal by the two-thirds mark of the lifetime since the credential was issued: the agent's first attempt falls by then, never later. |
| `in-grace` | "expired 5h ago · in grace" · "expired 5h ago · will recover by renewal", until `renewable_until` | Expired, and may still renew until `renewable_until`. The agent keeps retrying; the workload recovers by itself, with the same identity, once a renewal succeeds. |
| `past-grace` | "expired 4d ago · re-enroll" · "expired 4d ago · needs re-enrollment", with **Mint a provisioning token** | Expired beyond the grace. Nothing accepts it; the agent keeps enforcing its last policy and retrying, and the workload returns only by enrolling the host again with a new provisioning token, as a new workload ([credential lifecycle](../guides/credential-lifecycle.md#beyond-the-grace-re-enrollment)). |

A retired workload's credential is refused whatever its lifecycle says ([retired](#retired)); the console says "refused · retired".

After a renewal made with an already expired credential, the console shows "renewed 3h late" beside the countdown, from `health.credential.last_late_renewal`. What each case means for the host is in [credential lifecycle](../guides/credential-lifecycle.md).

`health.credential.serial` and `expires_at` describe the credential last issued; `health.credential.last_presented` is the serial and expiry of the one the workload's latest sync stream opened on, null until a stream has opened. A stream keeps its credential until that credential's end, so after a renewal the two differ until the next stream. `last_presented` is the credential in use only while `sync.state` is not `offline`.

The workload page's Status card shows both: **issued**, the serial last issued with its expiry, and **in use**, the serial the live stream presented with its expiry, or **presented** while the stream is down, as what the last stream opened on; nothing is shown before a stream has opened since the control plane began recording it. When the stream's credential is not the one issued, the in-use serial is marked with the alert glyph ("not the one issued"). After every renewal this is expected until the stream reconnects, by five minutes before its credential expires; a hand renewal under a running daemon reads the same ([credential lifecycle](../guides/credential-lifecycle.md#rotating-a-credential-by-hand)). If the two still differ after that reconnect, a second party may be renewing the identity with a copy of its key: retire the workload and enroll the host again.

## Other chips

| Chip | Meaning | What to do |
|---|---|---|
| **Clock skew** | A flow report showed the agent's clock off from the control plane's by more than two flow windows. The workload's windows are stamped with the wrong time by about that much. | Re-sync the host's clock ([troubleshooting](../troubleshooting.md#flow-times-are-wrong-the-agents-clock-has-drifted)). |
| **Evidence gap** | The workload has an evidence gap in the range shown (below). | Read its kind. |

## Evidence gaps

An evidence gap is an interval in which a workload's observation is known to be incomplete (ADR-0019). Gaps are shown on the workload's Overview ("the agent was not reporting between 13:02 and 13:04 UTC"), on the flow map, and in the simulation review, where a gap intersecting the review's range fails the verdict on its own. They are read with `GET /api/v1/flows/gaps` and `nolateral flows gaps`.

| Kind | Console text | What happened | What to do |
|---|---|---|---|
| `source_overrun` | the kernel dropped events | A flow source's socket buffer was full and the kernel dropped connection events. | Raise `--flow-netlink-buffer` on a host with bursts of new connections. |
| `source_restart` | a flow source was down | A flow source failed and was down until it subscribed again. | Read the agent's journal for the failure. |
| `buffer_overflow` | the agent dropped buffered windows | The control plane was unreachable long enough that the agent's buffer of closed windows overflowed, and the oldest were dropped. | Expected after a long outage; raise `--flow-buffer-records` to ride out longer ones. |
| `dump_truncated` | the connection table was cut at its bound | At subscribe, the connection table held more entries than `--flow-dump-max`. | Raise `--flow-dump-max` on a host with very many connections. |
| `window_overflow` | the agent's flow window was full | An open window held `--flow-window-keys` distinct keys, and observations for new keys were dropped until it closed. | Raise `--flow-window-keys` on a host with very many distinct peers. |
| `window_rejected` | the control plane refused a malformed window | The control plane refused a closed window as malformed, and the agent dropped it rather than retry it. | Read the agent's journal (`flow window refused by the control plane as malformed`) and the control plane's log for the window it refused. |
| `table_removed` | enforcement was removed on the host, so nothing was observed | The owned table was gone from the kernel, so nothing was enforced, observed, or classified. Reported with each window while it lasts. | Restore the table ([the kill switch](../guides/promotion-and-enforcement.md#the-kill-switch)). |
| `agent_silent` | the agent was not reporting | No flow report arrived from the agent for longer than two flow windows, no window delivered afterwards covered the interval, and no heartbeat showed one agent process running through it: the agent process was down, or it lost what it would have reported. | Find out why the agent was down: the host's journal around the interval. |

`agent_silent` is the one kind the control plane derives itself, from the instants it received consecutive reports, so it needs no cooperation from the agent and the agent cannot claim it. It is written when the agent reports again: while the silence lasts, the workload shows it as offline (or as a live control channel with no flow reports), and the stored gap appears once the agent returns. Windows that arrive late because the agent buffered them through an outage cover the time they were held back, so an outage the agent rode out, or a quick restart, records no gap. A quiet workload records none either: the agent sends no report for a window in which it saw nothing, and each heartbeat's uptime shows the control plane that the process which sent the last report is the one sending the next. Every other kind is reported by the agent, which knows it lost evidence; its source is `conntrack` or `nflog` where one source lost it, and null otherwise.

## Flow counts

A stored flow window aggregates connections by peer, service, decision, and rule (ADR-0009). Its counters mean:

- **Connections** (`connection_count`): connections opened, or found live when the flow source subscribed, in the window. A connection that predates the source's subscription (at agent start, or after the source restarted) is counted once, first seen at the subscription.
- **First seen** (`first_seen`): the first time the agent saw the key in the window, which is not necessarily when the connection opened.
- **Bytes**: counted only when the host has per-connection accounting enabled (`net.netfilter.nf_conntrack_acct=1`); zero otherwise.

## Resend snapshot

**Resend snapshot** on a workload (`POST /api/v1/workloads/{id}/resend-snapshot`, `nolateral workload resend-snapshot`) directs the workload's agent to reconnect, so its new stream begins with a fresh snapshot of its policy. It is a request, not a command with a confirmation:

- A `200` means the directive was fired, not that it reached the agent. No replica can know for certain that a stream exists, so delivery is best-effort by design (ADR-0018), and nothing records or retries it.
- The confirmation is the **last snapshot** instant on the workload (`sync.last_snapshot_sent_at`) moving. The console says "Reconnect requested. The snapshot instant above moves once the agent has reconnected." and then "The agent reconnected and was sent a fresh snapshot."
- A workload the control plane last recorded as offline (Reconnecting included) is refused with when it was last heard from: an offline agent is sent a fresh snapshot whenever it next connects anyway.

If the instant never moves, see [troubleshooting](../troubleshooting.md#resend-snapshot-is-accepted-but-the-snapshot-instant-never-moves).
