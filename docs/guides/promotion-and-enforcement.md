# Promotion and enforcement

Promotion moves workloads from simulation to enforced: from then on, a new inbound connection no rule admits is dropped, and the agent cuts, best effort, the inbound sessions already open that no rule admits. This guide covers what to check before promoting, the promote flow, what enforcement looks like on the host, what happens to connections already open when policy narrows, how it behaves when the control plane is away, and the local kill switch.

## Before you promote: admit your management path

> [!CAUTION]
> Enforcement drops every new inbound connection no rule admits, and that includes yours. It also cuts the inbound sessions already open that no rule admits, so an SSH session you hold to the host while you promote it ends unless a rule admits it ([connections already open](#connections-already-open)). A workload that no ruleset's scope matches holds no rules at all: in simulation every inbound connection to it is would-block, the operator's own SSH or management traffic included, and enforced, every one is dropped. Before promoting, make sure a rule admits the path you manage the host by (a CIDR or address-group peer for your administration network or bastion, on the port you use), and that it appears as `allowed`, not would-block, in the review. A packet that belongs to no connection, such as a late segment of a session already closed, is not counted as a connection in either mode, so a stray packet does not make an admitted path read as would-block.

The agent's own connection to the control plane is never at risk: the agent only dials out, the return traffic of a connection the host opened is accepted before any rule, and the agent never revokes a connection the host opened. Outbound traffic is not filtered at all in this version (ADR-0010).

## The promote flow

Promotion starts from a ruleset's simulation review ([reading a simulation review](simulation-review.md)):

<!-- steps -->
1. **Read the verdict.** **Safe to enforce** means traffic was observed in simulation in the range, every observed inbound connection on the simulating workloads matched an enabled rule, and nothing else failed. **Not safe to enforce yet** lists each failing condition.
2. **Open the promote dialog.** **Promote to enforced…** opens **Switch scope to enforced**, which restates the verdict and, when it is not safe, the cost: how many peer/service pairs and connections would be dropped, and whether the evidence for the range is incomplete. Workloads in scope that are still in visibility are listed and skipped (they never simulated); a degraded or pending workload is skipped unless you include it, and its row says why in the words the Workloads table and its own page use ("revision 42 not activated", "revision 5 waiting for 2 sets"): its kernel does not enforce the desired state the review judged. Below the workloads, the dialog shows the **estimate** of open sessions enforcement would interrupt on the workloads it would move, with the age of its oldest count, or says that none has been reported yet ([the estimate of open sessions](#the-estimate-of-open-sessions)).
3. **Acknowledge, if the verdict is not safe.** Enforcing past an unsafe verdict takes an explicit acknowledgment of exactly that cost ("I understand … will be dropped", with "and that the evidence for this range is incomplete" when it is). Without it, nothing is enforced.
4. **Enforce.** The dialog records one mode change covering the listed workloads. Each workload's sync state shows when its kernel enforces the new desired revision: the workload page's Policy card shows the desired revision against the effective one, the activation state, and any set the direction still waits for ([states](../reference/states.md#sync-states)).

![The promote dialog over a review that is not safe: the cost restated, the workloads included and skipped, and the acknowledgment the enforce button waits on](../img/console/04-simulation-review-promote-dialog-dark.png "Promoting past an unsafe verdict: the cost is restated, and enforcing waits on the acknowledgment.")

**Rolling back is the same action in reverse:** change the workloads' mode back to simulation (the fleet's **Change mode for selected…**, the **change…** beside the mode on the workload page, or `nolateral workload set-mode <workload-id> simulation`). Nothing is dropped from the moment the agent applies it, and the agent deletes the connection-tracking entry of every session it had revoked, so each such session's next packet is judged afresh. A TCP session that was cut has usually been given up by its ends by then; a rollback does not bring it back.

> [!WARNING]
> The console gates every change to enforced, wherever it starts. The fleet's **Change mode for selected…** and the **change…** beside the mode on the workload page give each workload the change would move the verdict the review composes for that workload alone, over the review's default range (the last 24 hours), and when any of them is not safe or never simulated, the dialog counts them ("No simulation evidence for N of M selected", "Not safe to enforce for N of M selected"), names the workloads behind each count, and enforces only after the same explicit acknowledgment a promotion past an unsafe verdict takes. It is the deliberate way to enforce what the review would not offer, such as a re-enrolled host whose previous identity earned enforcement; promote through the review otherwise. Changes to visibility or simulation stay one step. The gate is the console's: `nolateral workload set-mode` and `POST /api/v1/mode-changes` set any mode, enforced included, in one step. A change to enforced through either is not checked against any evidence and asks for no acknowledgment, even for a workload with no simulation evidence at all, and each says so in its help and its description. A server-side evidence guard is on the [roadmap](../../ROADMAP.md).

## What enforcement looks like on the host

The agent owns one nftables table, `inet nolateral`, and touches nothing outside it (ADR-0003, ADR-0020, ADR-0024). Every piece of desired state it receives is written durably to its state directory first, then applied to the kernel in place, one transaction at a time, and acknowledged with the effective state it reads back from the kernel. A change of structure refills the chain and changes the sets it references in one transaction; a change of membership alone updates the sets' elements and nothing else. No mixture of revisions is ever installed.

In outline, the table an enforced workload holds:

```text title="inet nolateral (outline)"
table inet nolateral {
	map generations { … }
	map directions { … }
	set s_<set-key>_v4 { type ipv4_addr; elements = { <peer addresses> } }
	set s_<set-key>_v6 { type ipv6_addr; elements = { <peer addresses> } }
	chain inbound {
		type filter hook input priority filter + 10; policy accept;
		iif "lo" accept
		ct mark & 0xffff0000 == 0xfffd0000 log prefix "nolateral " group 200 drop comment "nolateral revoked"
		ct state established,related accept
		ct state invalid counter drop
		ip saddr @s_<set-key>_v4 tcp dport { 5432 } ct state untracked accept
		ip saddr @s_<set-key>_v4 tcp dport { 5432 } ct mark set (ct mark & 0x0000ffff) | <rule mark> accept
		ip6 saddr @s_<set-key>_v6 tcp dport { 5432 } ct state untracked accept
		ip6 saddr @s_<set-key>_v6 tcp dport { 5432 } ct mark set (ct mark & 0x0000ffff) | <rule mark> accept
		log prefix "nolateral " group 200 drop
	}
}
```

- **Loopback** is accepted first.
- **Revoked connections** are refused next, every packet, logged as the terminal rule logs: a connection the agent revoked because policy no longer admits it ([connections already open](#connections-already-open)). Only an enforced chain holds this line.
- **Established traffic** is accepted before any rule, so the return traffic of every connection the host opens keeps working, and so does an inbound connection policy still admits.
- **Each set** holds peers, one kernel set per address family, shared by every rule that names the same peers. Host addresses go in plain sets and prefixes in interval sets. Workload peers resolve to the addresses their workloads report and follow them as they change. The `generations` map records which generation of each set the kernel holds.
- **Untracked traffic.** Each rule's accept is paired with one that admits the same traffic when the kernel does not track it, without marking it. The kernel never tracks IPv6 neighbor discovery, and a host's own `notrack` rules can exempt more; a mark write cannot complete for such a packet, so without the pair it would fall through to the terminal rule. Admitted untracked traffic has no connection to attribute and leaves no flow record.
- **Attribution.** An admitted connection's connection-tracking mark carries the rule that admitted it, in bits 16 to 31 (mask `0xffff0000`). Three values there are reserved and never given to a rule: `0xffff` would-block, `0xfffe` management and system, `0xfffd` revoked; a policy may therefore carry 65,532 rules. The low sixteen bits are left exactly as found, so a host tool that marks connections there keeps working; one that uses the high bits conflicts with the agent. `nft list` prints the write as `ct mark & 0x000Nffff | 0x000N0000`, its own reading of the kernel's mask-and-xor form; it is the same write as the rendered `(ct mark & 0x0000ffff) | 0x000N0000`, because the or sets the extra bits the printed mask keeps.
- **The terminal rule** logs every new inbound connection no rule admitted to netlink log group 200 and, enforced, drops it. In simulation the same rule accepts instead (and marks the connection as would-block). It also logs untracked traffic no rule admitted. What does not reach it is a packet connection tracking classes as invalid: one that belongs to no connection and starts none, such as a late segment of a connection already closed or one outside the window. The line directly after the established accept gives it its verdict, drop enforced and accept in simulation, the same verdict the terminal rule gave it, and counts it without logging it, so it is never reported as a blocked or would-block connection; `nft list` shows the count. The revoked refusal, the invalid line's verdict and the terminal rule are the three lines simulation and enforcement differ in. In visibility the table holds a single `observe` chain that engages connection tracking and accepts everything.
- **The host's own firewall** is untouched. The chain runs at input priority `filter + 10`, after the host's own filter chains, and a packet must be accepted by both.

Inspect it with `sudo nft list table inet nolateral`. The kernel prints its own formatting of the same rules.

## Connections already open

Established traffic is accepted before any rule, so a change that takes a permission away refuses only new connections by itself. What reaches the sessions already open is the agent's reconciliation pass (ADR-0024 decision 11). It is best effort.

**When it runs.** A full pass, which reviews every tracked connection, follows a restrictive change the agent applies to a workload that is enforced: a peer leaving a rule's set (a retired workload, a label change, an address that moved, an edited selector), a rule removed or narrowed, or the move to enforced itself. It also follows, on an enforced workload:

- the first transaction an agent process applies to a table of this layout before it has installed anything itself, whatever the transaction changes: at a start that finds the kernel behind the persisted desired state (a revision not yet activated, a set generation the kernel does not record), or at the first snapshot after a start that could not load its persisted state, because the process cannot say member for member what the kernel enforced before;
- the reinstall of the table by a running daemon after the kill switch removed it, since nothing was enforced while it was gone;
- the first desired state built into a host that had no table and nothing persisted to restore.

Any other change to an enforced workload, and the move out of enforced mode, runs a narrower pass over the connections already marked revoked only, to delete those policy admits again. No pass runs on a workload in visibility or simulation (a simulated workload's agent runs it with writes off instead, for [the estimate](#the-estimate-of-open-sessions)), at a start that restores the persisted desired state onto an intact table that already holds it or into a table a reboot removed, or at the one rebuild of a table of an earlier layout.

Policy distribution never waits for a pass: the agent records the pending work durably before it applies the change, so a restart resumes it once the agent has read back what the kernel holds (a record that does not verify is resumed as a full pass), and changes that arrive while a pass runs are coalesced into the next. Before each batch of 256 connections the pass checks that no newer installed state has replaced the one it judges against, and stops if one has, so a permission restored meanwhile is not undone; a pass against the newer state follows. A pass that cannot read the connection-tracking table is reported incomplete and stays pending; it runs again after the agent's next convergence, or at its next start.

**What it does.** It reads the host's tracked connections and judges each against the rules the agent installed; it evaluates no selector or label. A connection a peer opened that no rule admits any more is marked revoked and left in place, and the revoked refusal drops its packets from then on, whichever end talks next. Each dropped packet is logged and reported as a `blocked` attempt. Another peer's sessions on the same rule are untouched. A revoked connection that policy admits again, because the permission was restored, has its connection-tracking entry deleted, and so does every revoked connection when the workload leaves enforced mode; the session's next packet is then judged afresh.

**What it never touches.** Connections the host itself opened (the agent's own stream to the control plane among them), loopback, connections with no local address or with both ends local, connections carrying the management and system mark value, connections whose addresses or ports the host's kernel rewrites (a published container port, a local port redirect), connections another connection expected (a protocol helper's data channel), and anything whose protocol, direction or peer it cannot establish. Connections the host opened are counted as retained, the management and system value as skipped system, and the rest as skipped ambiguous. A session through a rewritten address or port is therefore never cut by the pass: it ends when it ends, and new connections are judged by the rules as always.

**What it reports.** The workload's effective state carries the pass apart from activation: activation says the rules are applied, the pass says what was done with connections already open. The pass reports its state (pending, running, complete, incomplete), the revision it judged against, when it started and finished, why it is incomplete, and how many connections it examined, retained, skipped as system, skipped as ambiguous and revoked, how many revocations failed, and how many deletions it attempted, and of those how many succeeded and failed. A workload whose rules are applied reads synced while its pass is still pending. The workload page shows the pass in the **reconciliation** row of the Policy card, `nolateral workload status` in its `reconciliation` line and the API in `sync.inbound.reconciliation` ([states](../reference/states.md#sync-states)).

**Its limits.**

- Between the rule change and the pass, sessions already open continue.
- Neither end of a cut session is told: there is no reset. A cut session ends when its ends time out. Outbound is not enforced in this version, so the workload's own packets still leave; only the peer's packets are dropped.
- A pass judges at most 1,048,576 tracked connections; one cut short at that limit is reported incomplete, and the connections past it are not reviewed until the next pass.
- The mark write cannot be made conditional on the connection's identity, so a new connection that reuses the same addresses and ports between the pass's read and its write is revoked wrongly, until a later pass finds that policy admits it and deletes its entry; passes run only after changes, so that can be long after its ends gave up.
- A deletion names the connection's kernel id, but the id is not proof of identity: on kernel 6.8 a new connection on a reused address and port pair was given the id of the one just removed.
- A start that rebuilds the table from the persisted desired state, after a reboot or after the kill switch with the daemon restarted, runs no pass; connections opened while the table was absent are reviewed only by the next full pass.
- A pass judges only what the connection-tracking table says. A connection whose addresses or ports the kernel rewrites, or one another connection expected, is never revoked, so a peer removed from policy keeps such a session until it ends.
- The behaviour was measured on kernels 5.14, 6.8, 6.18 and 7.2 with nftables 1.0.9, in IPv4 and IPv6. Kernels and distributions other than those are not checked.

The pass guarantees that restrictive rules are installed and that matching connections were targeted, as far as its scan reached. It does not guarantee that every affected session has ended.

### The estimate of open sessions

The simulation review shows which new connections enforcement would refuse. It says nothing about sessions already open, because established traffic is never evaluated again; yet promotion cuts those the rules do not admit. So while a workload is in simulation, its agent runs the same pass with writes off and reports how many live connections enforcement would revoke (ADR-0024 decision 12).

**What it is.** The pass the agent would run right after promotion, judged against the rules it simulates as if they were enforced, with the same classification and the same bounds, changing nothing: no connection is marked or deleted. The count is the number of connections a peer opened that those rules would not admit. The promote dialog sums it over the workloads it would move and shows it as an estimate, with the age of the oldest count and how many workloads reported one. `nolateral workload status` prints a workload's own, and the workload read carries it as `sync.inbound.promotion_estimate` (`revocations`, `counted_at`, `revision`, `incomplete`), null when there is none.

**When it is counted.** After each activation of the simulated direction (the move to simulation, a change of its rules, and the rebuild of the table after a reboot or the kill switch), and at the agent's inventory interval, every five minutes, while its sync stream is up. A change of membership alone does not recount; the next interval does. Nothing asks the agent for it, and policy distribution never waits for it. An agent that has just restarted onto a table it finds intact reports none until its next interval. The estimate disappears as soon as the workload leaves simulation.

**Its limits.**

- It is an estimate, not a guarantee. Sessions opened after the count are not in it, and sessions that ended since still are.
- What the pass skips is not counted: connections the host opened, loopback, connections whose addresses or ports the kernel rewrites, connections another connection expected, and connections carrying the management and system mark. Those are not cut by promotion either.
- A count cut short at the scan limit is marked incomplete and counts only what it judged; the dialog says so ("the count was cut short").
- It covers promotion of the rules the agent already holds. It predicts nothing for a policy edit made afterwards.
- It is not the would-block count of new connections the review shows; the two answer different questions.

There is no grace period. The pass runs as soon as each host activates enforcement, and the sessions it revokes are cut from then on.

## Fail static

An agent fails static: never open, never closed (ADR-0011).

- **The control plane goes away:** nothing changes on any host. Enforcement continues from the installed table; flow windows are held in a bounded buffer and delivered when the control plane returns.
- **The agent restarts or the host reboots:** the daemon restores its persisted desired state from disk before it dials anything, so the host is enforcing before it is connected. The persisted revision and mode survive.
- **The control plane returns:** agents reconnect by themselves, with exponential backoff and full jitter (at most five minutes between attempts), and each new stream begins with a snapshot of the workload's current desired state. No operator action is needed.
- **The daemon stops:** the kernel rules stay in place, still enforcing. Only the kill switch removes them.

## The kill switch

Root on the host can remove enforcement at any time, without the control plane:

```sh
sudo /usr/local/bin/nolateral-agent down
```

It deletes the owned table, and then a table named `innerwall` that v0.6 and earlier installed when the host still holds one that it recognizes as that release's, and nothing else, and says which tables it removed and what happens next. An `innerwall` table it does not recognize is left in place and named in one line ([an innerwall table left in place](../troubleshooting.md#an-innerwall-table-left-in-place)):

```text
ENFORCEMENT REMOVED FROM THIS HOST.
The owned nftables table "nolateral" was deleted.
This agent no longer evaluates or drops any inbound connection; every other firewall table on the host is untouched.
```

A last line says what becomes of the persisted desired state, as the list below does. On a host that still holds the `innerwall` table of v0.6 beside the `nolateral` table, as during the [move from v0.6](upgrading.md#moving-a-host), `down` removes both and prints a line for each:

```text
ENFORCEMENT REMOVED FROM THIS HOST.
The owned nftables table "nolateral" was deleted.
The earlier release's table "innerwall" was in the kernel and was deleted too.
This agent no longer evaluates or drops any inbound connection; every other firewall table on the host is untouched.
```

When it does not recognize the `innerwall` table as that release's, the third line reads instead as below, its `…` saying what did not match, and that table stays exactly as it was:

```text
The inet table "innerwall" was left in place: …. Inspect it with `nft list table inet innerwall`.
```

The persisted desired state stays on disk, so the removal lasts only until the agent's next convergence:

- **A running daemon** reinstalls the table on the next piece of desired state it receives, and on any new sync stream, because every stream begins with a snapshot; on an enforced workload a full reconciliation pass follows ([connections already open](#connections-already-open)). **Resend snapshot** on the workload (or `nolateral workload resend-snapshot`) is therefore the way to restore enforcement from the console.
- **A restarted daemon** reinstalls it on start, from its persisted desired state, and runs no pass for it.
- **To keep enforcement off**, stop the daemon too (and keep it from starting at boot).

While the table is gone and the daemon runs, the daemon reports it on its next heartbeat (every 30 seconds). The workload then reads **Enforcement removed on host** in the Workloads table and on its page, the fleet's `removed` filter selects it, and the time without the table is recorded as a `table_removed` evidence gap, because nothing is observed while it is gone.

> [!NOTE]
> The removal is reported only by a running daemon. A host where `down` is followed by stopping the daemon before its next heartbeat is never reported as enforcement removed: its stream ends, and the workload reads Offline.

## Next

Keep the workload's credential healthy: [credential lifecycle](credential-lifecycle.md). Each state the console shows is in [states](../reference/states.md).
