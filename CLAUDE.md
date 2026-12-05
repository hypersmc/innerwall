# CLAUDE.md — standing instructions for coding agents

You are working on **Innerwall**, an open-source microsegmentation platform: host agents observe flows and program native OS firewalls; a control plane compiles label-based policy into per-host rulesets and renders a live dependency map.

## Read order

1. `ARCHITECTURE.md` — the system as designed.
2. `docs/adr/` — the decisions and their reasoning. ADRs are the source of truth; ARCHITECTURE.md describes the system they produce.
3. This file — the rules you must not casually break.

## Hard rules (distilled from Accepted ADRs)

These are the constraints a plausible-looking change is most likely to violate. Each cites its ADR; a change that contradicts one requires a **superseding ADR in the same PR**.

- **No ORM, no query builders, no runtime SQL generation.** Hand-written SQL in `internal/store/queries/`, sqlc-generated Go, goose migrations. Every production query lives in the repo. (ADR-0006)
- **Nothing polls the control plane in steady state.** The one recorded host-local exception is the agent's 30-second re-read of its own addresses, with a netlink address watch as backlog (ADR-0002 as amended). Agents hold one persistent gRPC sync stream for policy, which carries the desired state of shared segments and sets: a full snapshot at every stream open, changes within the stream, and effective state read from the kernel acknowledged back; flow telemetry travels on its own `ReportFlows` RPC so it can never head-of-line-block a policy update; every reconnect uses exponential backoff with full jitter. (ADR-0002, ADR-0015, ADR-0024)
- **Agents never touch firewall state outside the Innerwall-owned nftables table**, and every ruleset application is one kernel transaction that touches only what changes — an activation refills the direction's chain and changes the sets it references and the generation map, and nothing else in the table; a change of membership alone is element updates and generation-map entries; the table is never deleted and recreated to change policy, and is built whole only when it is absent or of another layout. Each set's generation is written to the table in the same transaction as the set and read back from the kernel. Nothing ever edits live rules one at a time or leaves a mixture installed. (ADR-0003 as amended, ADR-0024)
- **Agents fail static — never open, never closed.** The last persisted desired state survives restarts and reboots, and rules outlive the daemon; fail static across a reboot depends on persisted state that is intact and of a format the agent reads. The local kill switch must always work without the control plane. (ADR-0011, ADR-0024)
- **No agent self-update code.** Not a flag, not a stub, not "for later." (ADR-0011)
- **Flows are aggregated at the agent** into `(src, dst, port, proto, count, bytes)` windows before shipping. Never ship per-connection records. (ADR-0009)
- **All flow reads/writes go through the `FlowStore` interface.** No direct SQL against flow tables outside its Postgres implementation. (ADR-0009)
- **The UI talks only to the public REST façade.** No private endpoints, no backchannel, no direct DB access from anything in `ui/`. (ADR-0007, ADR-0008)
- **The agent contract is defined in `proto/` first**, and breaking proto changes fail CI without an ADR reference. The operator surface's REST endpoints are hand-shaped HTTP handlers in `internal/api` that hold no domain logic: every handler calls the same domain functions the command line calls, and a handler that grows logic of its own is the defect. (ADR-0007 as amended, ADR-0021)
- **Policy compilation is inbound-only in v1.** The schema reserves direction; the compiler must not emit outbound rules. (ADR-0010)
- **Certificates carry identity only:** exactly one URI SAN, `innerwall://workload/<uuid>`, with a control-plane-assigned UUID, formatted and parsed by `internal/identity` alone. Labels, hostnames, and other mutable attributes never go in certs. A signing request contributes only its public key; identity is read from the verified connection credential and nowhere else. (ADR-0016)
- **Statelessness is load-bearing:** no control-plane replica may hold state that matters beyond its process; anything durable goes in Postgres. The one exception is the signing authority's key, which is operator-provisioned configuration identical on every replica, never database state. (ADR-0017)
- **Rendered policy carries an authenticity envelope before it transits anything other than the mutually authenticated sync stream** (relays, caches, regional intermediaries); signing is deferred until then, and that condition is the tripwire. `region_id` stays in the schema even while unused. These seams are cheap now and expensive later. (ADR-0012, ADR-0018)
- **Sets carry generations and directions carry revisions.** A set's generation advances on every change of its members and at no other time; a direction's desired revision advances when its segment list, mode or barrier changes and at no other time; rendering follows the change. The incremental-equals-full-render property test and the end-to-end convergence test are the contract. Rendered state (sets, segments, desired state) lives in Postgres; a stream is served the persisted state, and connecting is not a render trigger (the one exception is repairing a workload that has no persisted desired state at all). (ADR-0018, ADR-0024 decisions 3, 4, 10)
- **The operator surface is one TLS-only listener beside the agent gateway, with one operator and binary authorization.** No plaintext listener option; no endpoint that sets or resets the password (the command line on the host does that); no role, scope, or permission field anywhere in the schema or the API; both credential forms (session cookie, bearer operator token) resolve to one principal and handlers never learn which. Every endpoint is a thin handler over the shared domain layer; TLS only; the login endpoint is the one named public route. (ADR-0021)
- **Labels have one grammar, defined in `internal/policy` and admitted wherever a label enters** (token mint, label edit, scopes and peers, selectors, read filters): key 1–63 ASCII letters, digits, `.` `_` `-` `/`; value 1–63 letters, digits, `.` `_` `-`; both begin and end with a letter or digit. No surface parses labels more loosely or stores one outside it; enrollment refuses a token whose stored labels fail it; the console's label inputs share one parser that mirrors it, and a stored label outside it is drawn quoted, never as healthy text. (ADR-0022)
- **Retirement is one way and refused at every door.** A retired workload's registry row stays, `retired_at` stamped and the identity resolvable forever, so flows and gaps keep naming it. Its credential is refused at renewal and on every agent call with one `Unauthenticated` that names no reason; its live stream is ended, and any stream write that finds it retired ends the stream too. It leaves every render and every resolution that acts on the present, and history reads keep it. There is no un-retire: the host returns by re-enrolling, as a new identity. (ADR-0023)
- **The Makefile stays dumb.** Targets are 1–3-line wrappers over real tools; anything with logic becomes a script in `scripts/` that a target calls.

ADR-0024 is accepted and being built. Still unbuilt: the reconciliation pass over tracked connections and the revoked mark (decisions 11 and 13), the promotion estimate from the dry pass (decision 12), and, of the operator surface's description of effective state (decision 16), the reconciliation state beside each direction, which waits on the agent reporting it. Each change that builds one corrects the rules above it touches in the same pull request.

## Vocabulary and framing

- Project terminology only: **provisioning token**, **agent**, **control plane**, **workload**, **label**, **signing authority**.
- All docs, comments, commit messages, and identifiers argue from **first principles**. No comparisons to competing products, and no origin-story references (what the design was modeled on, which product it answers), anywhere in the repo. If a design needs motivation, derive it (e.g. "central planes fail by being chatty"), don't compare.
- The implementation stack may be named: the languages, databases, libraries, tools, and services the repository builds on or runs with (the database, the packet filter, the UI framework, the review automation, a font's license holder). Required attribution and license text is never removed or reworded to satisfy this rule.

## Commands

- `make build` / `make test` / `make lint` — the whole loop. `make dev` runs the compose stack (control plane + Postgres).
- `make proto` regenerates from `proto/` (buf); `make sqlc` regenerates the store. **Never edit generated code** — CI regenerates and fails on drift.
- Console: `make console` builds it into `ui/dist/` for the embed; `-tags noconsole` swaps in a stub so Go-only work never needs Node. Biome handles lint + format in `ui/` (one `biome.json`, no eslint/prettier); `ui/src/tokens.css` is the palette, its token names and values verbatim from the design package, and colors are plain `var()` references to it.
- Migrations: new goose file in `internal/store/migrations/`, never edit an applied one. Applied means present on `main`; CI fails any change to one.

## Change protocol

- An ADR's core decision is immutable once Accepted; reversing or replacing it takes a superseding ADR (next number, `Supersedes: ADR-XXXX` header, old one marked Superseded, maintainer sign-off named in the PR). Additive detail, clarification, narrowing, or correction of a subsidiary point is a dated amendment note in the ADR itself, never a restatement. See `docs/adr/README.md`.
- CI runs an automated review against the Accepted ADRs of every PR that is ready for review (a draft is reviewed when it is marked ready), except one whose every changed file is generated output or a lockfile. The pass requires the triggering actor to hold write access; a PR from any other author gets a "did not post" note in the job summary instead, and an `@claude` mention reviews it by hand. If it flags your change, the fix is either the change or a superseding ADR — never silent drift.
- Commits require DCO sign-off (`git commit -s`). (ADR-0013)
- Public GitHub content (commits, PR titles and descriptions, issues, comments) carries no session URLs and no Linear URLs. `.claude/settings.json` sets `attribution.sessionUrl: false`, which keeps the session link out of generated commit text, and `attribution.pr: ""`, which drops the generated pull-request footer that would otherwise carry one; `attribution.commit` stays as it is. Plain tracker IDs (INN-73, BIZ-8) are fine.
