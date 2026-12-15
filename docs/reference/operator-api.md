# Operator API

The operator surface is the control plane's public REST/JSON API: what the console and automation consume, and the only thing the console talks to (ADR-0007, ADR-0021). Its contract is hand-authored in [`api/openapi.yaml`](../../api/openapi.yaml), which describes the implementation as it is; this page is the orientation and the index.

## The listener

- **One TLS-only listener** beside the agent gateway, on `--operator-listen` (`:8080` by default), serving every endpoint under `/api/v1` and the embedded console at `/`. There is no plaintext option. Without `--operator-tls-cert` and `--operator-tls-key` the control plane generates a self-signed certificate on first start and logs its SHA-256 fingerprint ([docs/deploy/README.md](../deploy/README.md#operator-surface)).
- **No domain logic in the handlers.** Each handler calls the same domain function the command line calls, so the two transports admit and write exactly the same things.

## Authentication

Except for password login and the three explicit public lab OIDC login routes, every endpoint requires a credential. Legacy credentials resolve to the local operator; explicitly admitted lab SSO users resolve to their own issuer/subject identity and assigned role. Administrator, Policy Operator and Viewer permissions are enforced at protected route handlers; insufficient privilege returns 403 forbidden.

- **A session cookie**, set by `POST /api/v1/session` with the operator password. It lives seven days, is never extended, and is stored in Postgres, so it survives a control-plane restart. `DELETE /api/v1/session` ends it.
- **An operator token**, presented as `Authorization: Bearer <token>`. Tokens are minted on the host (`nolateral operator token mint`) or through `POST /api/v1/operator-tokens`; the plaintext is shown once and only its digest is stored.

```sh
curl -H "Authorization: Bearer $NOLATERAL_OPERATOR_TOKEN" https://localhost:8080/api/v1/me
```

That holds as written with an operator certificate from an authority the host trusts. Against the generated self-signed certificate, fetch the served certificate, check its fingerprint against the logged one, and pass it with `--cacert` ([verifying it from the command line](../deploy/README.md#operator-surface)); turning verification off is not the answer.

A request without a valid credential is `401 unauthenticated`. A request that is not a read is refused as `403 cross-origin` when a browser marks it as coming from another origin. No endpoint sets or resets the password: the command line on the host does that.

## OIDC discovery (experimental fork extension)

Authenticated operators can read host-provisioned issuer/client ID metadata with `GET /oidc/config` and request metadata discovery with `POST /oidc/discovery`. The latter accepts no caller-supplied issuer or credentials. A successful discovery check does not enable SSO or validate app registration credentials. Local sign-in is unchanged. The separate opt-in lab sign-in uses `GET /oidc/status`, `GET /oidc/start`, and `GET /oidc/callback`. See [lab OIDC deployment](../deploy/oidc-lab.md) for admission, session lifetime and limitations.

## External identity management (experimental fork extension)

Administrator-only endpoints: `GET /external-users`, `PUT /external-users/{id}`
with `{ "disabled": true }` or `false`, `GET /external-sessions`,
`DELETE /external-sessions/{id}`, and `GET /external-audit`.
Lists return up to 100 items and `has_more`, with a numeric `offset` for paging.
Account status is a local access restriction, not an Entra role assignment;
self-disable is refused. Session revocation takes effect on subsequent requests.
Only identity events are audited, and legacy local and automation credentials
are not individually attributable. Existing operator tokens are unaffected.

## Conventions

- **Errors** are problem documents (`application/problem+json`) with a stable `type` (a URN under `urn:nolateral:problem:`) a client branches on. A `validation` problem carries `errors`, one finding per field to fix, each with a `path` into the request body, the stable name of the `rule` it breaks, and a `message`.
- **Conditional writes.** Every authored object (ruleset, rule, service, address group) and a workload's label set carries an opaque `version`, also returned as the `ETag`. Updating or deleting one requires `If-Match` with that version: without it the write is `428 precondition-required`, and against a version that has moved it is `412 precondition-failed` with the current version. Creating needs no precondition.
- **Cursors.** Unbounded reads page by an opaque `cursor`; a page carries `next_cursor`, null on the last page.
- **Timestamps** are RFC 3339 in UTC; fields are `snake_case`.
- **Fan-out** is acknowledged, not awaited. `POST /mode-changes` records an intent; convergence is observed on the workload reads as each workload's effective revision against its desired one ([effective state](#effective-state-on-the-workload-read)). `POST /workloads/{id}/resend-snapshot` is best-effort by design ([states](states.md#resend-snapshot)).
- **Filters.** `label` filters are repeatable `key=value` requirements in the label grammar, ANDed. The `sync_state` filter on `GET /workloads` matches the stored sync state, so it does not exclude workloads whose enforcement was removed on the host; `GET /workloads/counts` counts those in `removed` and in no sync state ([states](states.md#sync-states)). `GET /workloads` lists the active fleet; `lifecycle=retired` lists the retired workloads instead ([states](states.md#retired)).

## Endpoints

Paths are relative to `/api/v1`. Parameters, request and response schemas, and every problem each endpoint returns are in [`api/openapi.yaml`](../../api/openapi.yaml).

### Session

| Method | Path | What it does |
|---|---|---|
| `POST` | `/session` | Log in with the operator password. |
| `DELETE` | `/session` | Log out. |
| `GET` | `/me` | The authenticated operator, the site label, the advertised agent gateway address, and the control plane's version. |

### Workloads

| Method | Path | What it does |
|---|---|---|
| `GET` | `/workloads` | One page of the fleet in fleet order. |
| `GET` | `/workloads/counts` | How many workloads the active fleet holds, in total, in each sync state, and with enforcement removed, and how many are retired. |
| `GET` | `/workloads/{id}` | One workload, in the shape the list uses. |
| `GET` | `/workloads/{id}/rendered-policy` | One workload's persisted desired state read as rules, each naming the sets its peers are held in and their generations. |
| `GET` | `/workloads/{id}/labels` | A workload's labels, as the resource a label edit is conditioned on. |
| `PUT` | `/workloads/{id}/labels` | Replace a workload's labels. |
| `POST` | `/workloads/{id}/resend-snapshot` | Direct a workload's agent to reconnect and receive a fresh snapshot. |
| `POST` | `/workloads/{id}/retire` | Retire a workload, one way: its credential is refused from then on and it leaves every peer set ([states](states.md#retired)). |

### Effective state on the workload read

The workload read (`GET /workloads` and `GET /workloads/{id}`, one object shape) describes what each host enforces as its agent read it back from the kernel, beside what the control plane wants it to enforce (ADR-0024 decision 16). There is no per-workload policy version. Under `sync`:

- **`state`** is one of the four sync states, derived by the control plane from the effective state the agent reports: `synced` when the kernel enforces the desired revision, committed, with every set it references at or above its floor; `pending` while something sent is not yet reported effective, or while the direction waits for a set or segment it references; `degraded` for an activation that failed (not activated, with a reason), an effective state the agent cannot read, or a refusal; `offline` when no sync stream is recorded open ([states](states.md#sync-states)). The `sync_state` filter, the counts and the fleet order read the same state.
- **`inbound`** is the inbound direction, the one direction with rules in this release. `inbound.desired` is its desired revision, mode and render instant, null before anything has been rendered. `inbound.effective` is the latest effective state the agent reported for it, null before any report: the revision and mode the kernel enforces and when that revision was activated; `activation`, which is `committed`, `not-activated` (with `reason`) or `unknown` (with `reason`); `held_revision`, the desired revision the agent holds on the host; `sets_behind_floor`, each set the held revision waits for with the generation it needs (`floor`), the one the agent holds, and what the set holds (`peers`: a selector, an address group by id and current name, or prefixes); and `missing_segment_ids`. The report outlives the stream that sent it: an offline workload's is what its kernel held when it was last heard from.
- **`inbound.promotion_estimate`** is, while the direction is simulated, the agent's count of the live connections enforcement would revoke, reported with its effective state: `revocations`, the installed `revision` it judged against, `counted_at`, and `incomplete` when the scan was cut short by its limit. It is null when the last report carried none: the direction is not simulated, or no count has completed since the agent started or the direction entered simulation. It estimates sessions already open that promotion would interrupt and is not a guarantee, nor the would-block count of new connections ([the estimate of open sessions](../guides/promotion-and-enforcement.md#the-estimate-of-open-sessions)).
- **`inbound.reconciliation`** is the reconciliation pass over tracked connections that the agent reported with that effective state (ADR-0024 decision 11), null when it has reported none (no pass has run or is pending since the agent started). A pass follows a restrictive change on an enforced direction ([connections already open](../guides/promotion-and-enforcement.md#connections-already-open)). Its `state` is `pending`, `running`, `complete`, `incomplete` (with the agent's `reason`: the scan was cut short at its limit, a newer installed state superseded it, the connections could not be read, or the agent was stopping; only the free text tells these apart) or `unknown`; `revision` is the installed revision it judged against, or will; `started_at`, `finished_at` and `duration_ms` are null until it has started and finished; `counts` lists, by `name` and in a fixed order, the agent's numbers: `examined`, `retained`, `skipped_system`, `skipped_ambiguous`, `revoked`, `revocations_failed`, `deletions_attempted`, `deletions_succeeded`, `deletions_failed`. Read counts by name; one the agent stops reporting is left out. The pass is a field of its own: `state` above never reads it, so a workload whose rules are applied is `synced` while its pass is pending or after it ended incomplete, and no filter, count or fleet order reads it. Rules applied (`effective.activation`) and reconciliation complete are reported apart. A complete pass says that matching connections were targeted, as far as its scan reached; it does not say that the affected sessions have ended.
- **`error`**, **`refusal`**, **`last_acked_at`** (the last effective-state report), **`last_apply_failed_at`** and **`last_snapshot_sent_at`** are as before.

`applied_version`, `latest_version` and `latest_rendered_at` are removed: automation that read them reads `sync.inbound.effective.revision`, `sync.inbound.desired.revision` and `sync.inbound.desired.rendered_at` instead, and looks at the sets separately. A set's membership changes advance its generation and no revision, so comparing two revisions alone no longer says whether a host holds the addresses its rules name.

The rendered-policy read and the dry run keep their shapes. The rendered-policy read's `version` is the inbound desired revision. Rules are resolved from the stored segments and sets when they are read; each rule's `peer_cidrs` are its sets' members, and each rule now names its `sets`, each with its `id`, `generation` and `peers`. In a dry run, a set the hypothetical rules would create has no generation yet (`null`).

### Flows

| Method | Path | What it does |
|---|---|---|
| `GET` | `/flows/rollup` | A grouped rollup of stored flow windows. |
| `GET` | `/flows/gaps` | The evidence gaps of a workload set intersecting a range. |
| `GET` | `/flows` | One page of a workload's stored flow windows. |

### Policy

| Method | Path | What it does |
|---|---|---|
| `GET` | `/rulesets` | Every ruleset, and the version of the state a policy editor authors against. |
| `POST` | `/rulesets` | Create a ruleset with its rules. |
| `GET` | `/rulesets/{id}` | One ruleset with its rules. |
| `PUT` | `/rulesets/{id}` | Replace a ruleset and all of its rules. |
| `DELETE` | `/rulesets/{id}` | Delete a ruleset and its rules. |
| `POST` | `/rulesets/{id}/rules` | Add one rule to a ruleset. |
| `GET` | `/rulesets/{id}/rules/{rule_id}` | One rule. |
| `PUT` | `/rulesets/{id}/rules/{rule_id}` | Replace one rule, conditioned on the rule's own version. |
| `DELETE` | `/rulesets/{id}/rules/{rule_id}` | Remove one rule, conditioned on the rule's own version. |
| `GET` | `/services` | Every named service. |
| `POST` | `/services` | Create a named service. |
| `GET` | `/services/{id}` | One service. |
| `PUT` | `/services/{id}` | Replace a service's name and entries. |
| `DELETE` | `/services/{id}` | Delete a service no rule references. |
| `GET` | `/address-groups` | Every address group. |
| `POST` | `/address-groups` | Create an address group. |
| `GET` | `/address-groups/{id}` | One address group. |
| `PUT` | `/address-groups/{id}` | Replace an address group's name and members. |
| `DELETE` | `/address-groups/{id}` | Delete an address group no rule references. |
| `POST` | `/selectors/preview` | What a selector resolves to now. |
| `POST` | `/policies/render-dryrun` | Render a hypothetical policy set and report what would change, persisting nothing; each reported rule names its sets and their generations. |

### Mode changes

| Method | Path | What it does |
|---|---|---|
| `POST` | `/mode-changes` | Change the enforcement mode of a set of workloads. |

### Tokens

| Method | Path | What it does |
|---|---|---|
| `GET` | `/provisioning-tokens` | Every provisioning token, prefix and metadata only. |
| `POST` | `/provisioning-tokens` | Mint a provisioning token. |
| `DELETE` | `/provisioning-tokens/{id}` | Revoke a provisioning token. |
| `GET` | `/operator-tokens` | Every operator token, prefix and metadata only. |
| `POST` | `/operator-tokens` | Mint an operator token for automation. |
| `DELETE` | `/operator-tokens/{id}` | Revoke an operator token. |

## Deliberately absent

Generic bulk operations, any endpoint that sets or resets the operator password, any job or progress resource, and roles, scopes, or permissions of any kind (ADR-0021). There is also no endpoint, and no command, that deletes a workload or undoes a retirement (ADR-0023).
