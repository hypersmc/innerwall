# Development

One page: what to install, what the make targets do, how to regenerate code, and where things live. Written against what the repository contains today.

## Prerequisites

| Tool | Version | Why |
|---|---|---|
| Go | as pinned in `go.mod` (a patched release; an older toolchain downloads it) | Both binaries; also runs the protoc plugins via `go tool` |
| Node.js + npm | 22.x | Builds, lints, and tests the operator console in `ui/` |
| buf | 1.72.0 | Proto lint, breaking-change detection, code generation |
| sqlc | 1.31.1 | Compiles `internal/store/queries/*.sql` into Go |
| goose | 3.28.0 | Applies `internal/store/migrations/` |
| golangci-lint | 2.9.0 | Go lint; the config in `.golangci.yml` is the ruleset |
| docker compose | any recent | `make dev` |

`make tools` installs buf, sqlc, goose, and golangci-lint at the pinned versions into `$(go env GOPATH)/bin`. The protoc plugins (`protoc-gen-go`, `protoc-gen-go-grpc`, `protoc-gen-grpc-gateway`) are `tool` directives in `go.mod`; they need no separate install. Biome, Vitest, and the console's whole toolchain come with `npm ci` in `ui/`. Node is needed only to build or test the console: a Go build with `-tags noconsole` compiles a stub in place of the embedded console and never touches `ui/`.

The versions above are mirrored in `.github/workflows/ci.yml`. Keep the two in sync, otherwise local regeneration and the CI drift check disagree.

## Make targets

The Makefile is a thin dispatcher. Every target wraps a tool in one to three lines; anything with logic is a script in `scripts/`.

| Target | Does |
|---|---|
| `make build` | Static (CGO disabled) build of both binaries into `bin/`, embedding whatever `ui/dist/` holds |
| `make build-noconsole` | The same build with the `noconsole` tag: the console stub, no Node needed |
| `make test` | `go test -race ./...`, plus the `noconsole` stub's own test |
| `make test-console` | Vitest over the console (`npm --prefix ui run test`) |
| `make test-netns` | `scripts/test-netns.sh`: the network-namespace suites (build tag `netns`) against the real kernel; Linux, root, `nft`, `nsenter`, and `unshare` (below) |
| `make lint` | golangci-lint twice (`scripts/lint-go.sh`: the default build, then every opt-in build tag, `dev`, `noconsole`, and `netns`, so no tagged file goes unlinted), `buf lint`, and Biome (`biome ci`) over `ui/` |
| `make vulncheck` | govulncheck over the shipped code: fails on a known vulnerability it can reach |
| `make openapi` | Lints the operator surface contract, `api/openapi.yaml` (spec lint only) |
| `make proto` | `buf generate` from `proto/` into `internal/gen/` |
| `make sqlc` | `sqlc generate` from `internal/store/queries/` into `internal/store/db/` |
| `make console-api` | Generates the console's types, `ui/src/api/generated.ts`, from `api/openapi.yaml` |
| `make console` | `npm ci` and a production Vite build of the console into `ui/dist/` (`make ui` is the same target) |
| `make dev` | `scripts/dev.sh`: `docker compose up --build` over `docker-compose.yml` and `docker-compose.dev.yml`, the control plane built from the checkout as `nolateral:dev`, whatever `.env` names as `NOLATERAL_IMAGE`, + Postgres |
| `make seed` | Loads the review fleet into `$NOLATERAL_DATABASE_URL` (`nolateral dev seed`, built with `-tags dev`); see below |
| `make reset` | Empties every table in `$NOLATERAL_DATABASE_URL` and loads nothing (`nolateral dev reset`, built with `-tags dev`); see below |
| `make migrate` | Applies pending migrations to `$NOLATERAL_DATABASE_URL` (`nolateral migrate`) |
| `make drift` | Regenerates everything and fails on any diff (what CI runs) |
| `make tools` | Installs the pinned CLI toolchain |

`docker-compose.yml` is image-only: it runs the image `NOLATERAL_IMAGE` names and never builds, and without the variable every `docker compose` command stops with an error naming the `.env` line to add: the quickstart's release image, or `NOLATERAL_IMAGE=nolateral:dev` in a checkout run with `make dev`. Only `make dev` adds `docker-compose.dev.yml`, which builds the image from the checkout and names it `nolateral:dev`, never a release's image name. Because it names its files, compose no longer reads `docker-compose.override.yml` by itself, so the script passes that file on when it exists. Plain `docker compose` commands against a dev stack (`exec`, `logs`, `down`) still read `.env`. In a checkout with no release named there, put `NOLATERAL_IMAGE=nolateral:dev` in `.env`; `docker compose up -d` then runs the last `make dev` build without building.

`make build test lint` is the loop before a PR. CI additionally runs `make drift`, the proto breaking-change gate, and the DCO check.

**`make test-netns`** runs what the unprivileged tests cannot: the agent against real nftables, real connection tracking and log events, and real traffic. The enforcement suite (`internal/agent/enforce/nft/`) sends traffic over a veth pair into a fresh network namespace and holds the kernel-facing behavior ADR-0020 lists: drops, attribution by connection mark beside a foreign table that marks the low bits, simulation, set updates without reload, rules that outlive the daemon, restart from disk, and teardown, with visibility in a namespace where only the owned table engages connection tracking. The collection suite (`internal/agent/collect/conntrack/`) drives the connection-tracking source's dump, its listen and dump race, and a real overrun, each in a namespace of its own. It needs Linux, root, and `nft`, `nsenter` and `unshare` on the path; the script stops naming whichever is missing. Run it as yourself: it re-runs itself under `sudo`, carrying your `PATH` and Go caches, so the Go toolchain on your path is the one used. Run as `sudo make test-netns` instead, it finds Go only on root's path, which on hosts whose `sudo` resets the path to the system directories (Rocky Linux's default among them) excludes `/usr/local/bin` and `/usr/local/go/bin`. CI runs it in the `enforcement (network namespace)` job, with the `nftables` package installed.

## Regenerating code

Never edit generated code. Change the source, regenerate, commit both.

- **Protobuf → Go.** Edit `proto/nolateral/v1/*.proto`, run `make proto`. Output lands in `internal/gen/nolateral/v1/`. `buf.yaml` at the repo root declares `proto/` as the module root, so package `nolateral.v1` lives at `proto/nolateral/v1/` and files import as `nolateral/v1/<name>.proto`. `buf.gen.yaml` runs the plugins through `go tool`, so the output is pinned by `go.sum`. The contract itself is recorded in ADR-0015.
- **SQL → Go.** Edit or add `internal/store/queries/*.sql`, run `make sqlc`. Output lands in `internal/store/db/`. `sqlc.yaml` at the repo root builds the schema from `internal/store/migrations/`, so a query can only reference tables a migration creates.
- **Operator surface → console types.** Edit `api/openapi.yaml`, run `make console-api` (after `npm --prefix ui ci`). Output lands in `ui/src/api/generated.ts`, which is excluded from Biome like every generated file. The console names the shapes it uses in `ui/src/api/schema.ts`, as aliases into the generated file and nothing more, so the description stays the one contract.
- **Migrations.** Add a new goose file in `internal/store/migrations/` (`NNNNN_description.sql`, `-- +goose Up` / `-- +goose Down`). Never edit an applied one: a migration is applied once it is on `main`, and CI fails a change to one (`scripts/check-migrations.sh`); before merge it may be amended in its own pull request. See the README in that directory for the schema rules the ADRs impose. The files are embedded into the control plane and applied by `nolateral migrate` (or `serve --migrate`) through the goose library, so the binary carries its own schema; the goose CLI is for inspecting and rolling back.
- **Console.** `make console` builds `ui/dist/`, which `ui/embed.go` embeds into the control-plane binary; the operator listener serves it at every path outside `/api/v1` (ADR-0008, ADR-0021). `ui/dist/.gitkeep` is tracked (and copied back in from `ui/public/` on every build) so the embed directory is never empty on a fresh checkout; a binary built from a checkout where the console has not been built answers those paths with a problem document saying so. `ui/scripts/generate-api.mjs` generates `ui/src/api/generated.ts` from `api/openapi.yaml`, before every console build and under `make console-api`; the generated file is committed and is the console's contract with the surface.

## The console

`ui/` is a Vite + React + TypeScript application. The palette is `ui/src/tokens.css`, its token names and values adopted verbatim from the design package and never restyled: every color in the stylesheet is a plain `var()` reference to a token, the dark theme is the `.dark` class on the root element, and the preference lives in `localStorage`. Do not let component tooling regenerate the stylesheet into a channel-based color convention; that silently breaks every color. Type is Inter, Manrope and Source Code Pro, variable woff2 files vendored in `ui/src/fonts/` beside their licenses and bundled by the build, so the console makes no request outside its own origin. The design package is recorded in [`docs/design/`](design/PACKAGE.md). Components under `ui/src/components/ui/` follow the shape component tooling emits, with `components.json` pointing at the stylesheet, so a generated component drops in; the palette stays the tokens.

The review loop against a running control plane, from a checkout with Postgres reachable:

```sh
export NOLATERAL_DATABASE_URL=postgres://nolateral:nolateral@127.0.0.1:5432/nolateral?sslmode=disable
make seed                                   # resets the database and loads the review fleet
go run ./cmd/nolateral operator set-password --name "A. Rao"
make console                                # builds ui/dist/
go run ./cmd/nolateral serve --init-ca --site iad1
```

Then open `https://127.0.0.1:8080/` and accept the generated certificate (its fingerprint is in the startup log). The seed is the fleet the store tests use (`internal/storetest`): three workloads in three states, a ruleset rendered onto them, two windows of flows, and three provisioning tokens (valid, revoked, and expired), so the screens show the same states the tests assert on. The `dev` subcommand is compiled in only with `-tags dev`, and `make seed` builds it that way; it resets every table, so point it only at a disposable database. The operator password is not part of the seed.

`nolateral dev seed --estate` also loads the review estate on top of that fleet: the flow map's label groups (a few hundred workloads under ten `app` labels, thirty unlabeled ones), a second address group, an `ssh` service definition the bastion's rules reference, three rulesets, and traffic with every decision, including agents that dropped flow records, so the map, the fleet, and the simulation review can be reviewed at the shape they were designed for. The checkout scope is not safe to enforce: traffic would be dropped, two of its workloads are still in visibility, one refused its latest version, and its ruleset holds a disabled rule. The ledger scope is safe to enforce: every workload simulates on its latest version and every flow into it was allowed. The fleet's db-1 lost evidence: its log source overran for seven seconds inside the second window, so the review of its scope fails on missing evidence beside its other conditions, and its buffer dropped the 42 records its heartbeat counts half an hour before the first window, so the map and the workload detail list both gaps over the day. billing-prod-06's agent clock is 72 minutes behind the control plane's, as a VM's is after its host slept, so its detail page carries a clock-skew state chip. batch-prod-01 was retired a day before the seed's clock, through the same domain function the command line calls, so the fleet's retired chip and a retired workload's page have something to show. `--estate-extra N` adds N more app groups of three workloads each, all reached from one group, to review the map at estate scale.

`make reset` (`nolateral dev reset`) is the first half of the seed on its own: it migrates the database and empties every table, so after a seed or after enrolling test agents the control plane is empty again without dropping the schema by hand. The operator password goes with the tables; set it again with `nolateral operator set-password`. The signing authority is files in `--ca-dir`, not rows, so a reset keeps it and the `ca.crt` handed to agents stays valid. A host enrolled before the reset still holds a credential that chains to that authority, but its workload no longer exists: stop its daemon, move its state directory aside, and enroll it with a new provisioning token, which makes it a new workload. The list of tables the reset empties is held to the migrated schema by `TestResetTablesAreTheMigratedSchema`, so a migration that adds a table adds it to the reset in `internal/storetest/storetest.go` too.

The simulation review reads only the public surface: the rulesets, each enabled ruleset's would-block traffic for its tab, and for the ruleset under review the peer-and-service and source-by-destination rollups under each decision, scoped by the ruleset's own selector as `label` requirements, with every workload the scope selects. Its verdict is composed in the console from those reads and never fetched; a row's pairs, windows, and rule are read when the operator opens it, and a promotion previews the scope and submits the chosen workloads by id.

The policy editor reads only the public surface and edits live: there is no draft, and every save is a write conditioned on the version the editor read (`If-Match`), refused with the current version when the object has moved. It reads the ruleset listing (whose `state_version` the control plane reads in the same snapshot as the rulesets), the service definitions and address groups that rules reference, what the ruleset's scope matches (`POST /selectors/preview`, joined by id with the scoped workload walk for mode and sync state, and read again as a scope is edited), and the day's admitted traffic per rule (`group_by=rule`, `verdict=allowed`, scoped by the ruleset's selector, with each rule's `workload_count`). The header edits the ruleset's name and description (what the command line's `ruleset update` does), as a ruleset write conditioned on its version exactly as a scope save is; a rename moves no workload's policy, and the editor follows the renamed ruleset to its new address. When a scope edit and a rule edit are both unsaved, the row's save writes the two together as one ruleset write conditioned on its version, which is exactly the set a dry run of the two previews; why the order matters is in [the policy guide's authoring section](policy.md#authoring). A dry run submits every ruleset as read with the unsaved edits in place (a new rule under a temporary id) at the state version read, and renders `POST /policies/render-dryrun`'s per-workload deltas; it never writes and never gates a save. A refused write's findings are placed on the elements their paths name. A rule's peer input reads three forms: `key=value` requirements (several separated by spaces, a key's values by `|`) are a workload selector; text shaped like an address (an IPv4 octet and a dot, or IPv6 groups around two colons, at its start) is a CIDR, so a mistyped one such as `10.0.0.999/8` is refused as not a valid CIDR; anything else names an address group. The rail's two definitions rows open the lists of service definitions (`/policy/services`) and address groups (`/policy/address-groups`): each definition with its entries or CIDRs and the rules that reference it, joined by id from the same ruleset listing, and a dialog that creates one (`POST /services`, `POST /address-groups`) or edits one conditioned on its version (`PUT` with `If-Match`). A rule save refused with `service-unknown` or `address-group-unknown` offers the same dialog from the finding, with the name the row holds; once the definition is created the editor reads the listing again and drops that finding, so the identical write may be saved.

The flow map renders with `@xyflow/react` (ADR-0008) and lays out with `@dagrejs/dagre`; both load with the map's own chunk, so no other screen carries them. The map reads only the public surface: the source-by-destination rollup once per decision, every workload in the map's scope (a page at a time), and the address groups; a pair's windows come from `GET /flows` when the operator opens it. Nothing the graph library draws carries a color of its own: `src/index.css` points its custom properties at the tokens.

The review images in `docs/img/console/` are regenerated by `ui/scripts/capture-composites.mjs`. It drives running control planes through their consoles and puts each screen state in the dark theme beside the same state in the light, captured in the same interaction. Four control planes are used:

- one seeded with the review estate;
- one on an empty database, for the fresh-install states;
- one whose login the run throttles, for the login screen's failure states;
- one whose database has no operator password.

The running console is its own reference: the design package's canvas stays outside the repository; the package itself (tokens, brand book, component specs) is in [`docs/design/`](design/PACKAGE.md), with its amendments and errata in `PACKAGE.md`. The script needs Playwright and a Chromium it can launch; its header has the invocation. Every run writes each screen state in two forms beside each other, and both are committed: the composite `<name>.jpg`, dark beside light, for reading on GitHub; and the per-theme singles `<name>-dark.png` and `<name>-light.png`, the same captures the composite pairs at full size, for docs that show the capture matching the reader's theme (a page embeds the dark single, and docs tooling pairs the light one by file name).

For iterating on the console itself, `npm --prefix ui run dev` serves it with hot reload and proxies `/api` to the control plane (`NOLATERAL_OPERATOR_URL`, default `https://127.0.0.1:8080`), so the cookie and the origin guard behave as in production. `npm --prefix ui run test` runs Vitest; `npm --prefix ui run lint` runs Biome. Screen review is against both themes: `docs/img/console/` holds every designed state, dark beside light.

## CI

`.github/workflows/ci.yml` runs on every push to `main` and every PR:

- `console` (Biome, Vitest, production build on the pinned Node) runs first and hands its `ui/dist/` to `build`, which embeds it, then proves the `noconsole` stub and the `dev` command compile; `test`, `lint` (Go: the two golangci-lint runs `scripts/lint-go.sh` makes, as two steps of the action). The `test` job runs a Postgres service container and sets `NOLATERAL_TEST_DATABASE_URL`; tests that need a database skip when it is unset, so `make test` works offline and runs the integration tests when you point that variable at a disposable database. Database tests hold a session-level advisory lock for their duration, so the packages `go test` runs in parallel take turns on the one database rather than truncating each other's tables.
- `enforcement (network namespace)`: `make test-netns`, which re-runs itself under `sudo` on the runner, with `nftables` installed (see [Make targets](#make-targets)).
- `vulncheck`: `make vulncheck`, on the toolchain `go.mod` pins; a known vulnerability reachable from code built without the `dev` tag fails it.
- `openapi`: `scripts/check-openapi.sh`, which lints `api/openapi.yaml` as OpenAPI 3.1 against the rules in `api/vacuum-ruleset.yaml`. That is a check on the document alone; a Go test in `internal/api` checks the document against the routes the surface mounts and the closed sets it names. Nothing conforms responses to the document at runtime.
- `proto`: `buf lint`, `buf build`, and `scripts/check-proto-breaking.sh`, which runs `buf breaking` against `main` and fails unless the PR title or body references an ADR (`ADR-NNNN`)
- `drift`: `scripts/check-drift.sh`, which runs `make proto sqlc console-api` and fails on any diff or untracked generated file
- `dco`: `scripts/check-dco.sh`, which requires a `Signed-off-by` trailer on every commit in the PR

The same workflow is the gate for a release: `release.yml` calls it on the tagged commit before anything is built for publishing (see [Releasing](#releasing)). There the three checks that compare a change against its base (the proto breaking-change gate, applied migrations, DCO) have no base, and are skipped.

`.github/workflows/claude.yml` runs the coding-agent jobs: `@claude` mentions on issues and PRs, and an advisory ADR-conformance review of every PR ready for review (a draft when it is marked ready; not one that changes only generated output or lockfiles). The review keeps a single PR comment: it posts with the workflow's own `GITHUB_TOKEN` (as `github-actions[bot]`), and every later run finds that comment by the `<!-- nolateral-adr-review -->` marker on its first line and updates it in place instead of adding another. Its findings are advisory and never fail a check. The review runs only when the triggering actor holds write access to the repository; on a fork's PR from any other author the attempt is refused, the job summary says "ADR review did not post", the check stays green, and an `@claude` mention reviews it by hand (ADR-0014). A review that is attempted and fails on a PR from a branch of this repository fails the adr-review check, so a review that never ran is not mistaken for one that found nothing. Both jobs authenticate to the API through workload identity federation; there is no static credential in the workflow.

## Versions

Both binaries report one version string: `nolateral version`, `nolateral-agent version`, the control plane's `control plane serving` log line, the agent's `agent starting` line, and the agent version on the sync stream, which the console shows as a workload's `agent` host fact. It is the tag when the build is of a tagged commit, `dev` otherwise, with the commit as build metadata:

| Build | Reports |
|---|---|
| a tagged commit | `v0.1.0+6007581f652b` |
| any other commit | `dev+f347cd966f58` |
| uncommitted changes in the tree | `dev+f347cd966f58.dirty` |
| no commit known (a tree without `.git`, or no `git` on the build host) | `dev+unknown` |

The commit is the 12-character prefix of what the Go toolchain embeds on every build made in a git checkout (`vcs.revision`), so `make build`, a plain `go build`, and a cross-compile all carry it with no flags; `go version -m <binary>` shows the full value. The image build installs `git` for the same reason. The release build sets both parts at link time instead (`-X github.com/nolateral/nolateral/internal/buildinfo.version=…` and `.commit=…`, in `.goreleaser.yaml`). The logic is `internal/buildinfo`; nothing else formats a version.

## Releasing

A release is a pushed `v*` tag. `.github/workflows/release.yml` builds and uploads everything for it; publishing stays a human act.

1. **Write the notes, and bump the version literals.** The release's `CHANGELOG.md` section (step 2) lands through a PR like any other change, and the same PR moves every command literal that names a release to the version being cut, as well as the README's status line: in `README.md`, the status line, "These docs describe", the `git checkout v…`, the `.env` image line, the control-plane archive, and `VERSION=`; in `docs/reference/versioning-and-install.md`, the download, the `cosign verify` and its `refs/tags/v…` certificate identity, the source fallback, and the version-string examples; in `docs/deploy/README.md`, the `.env` line. The docs are read at the release's tag, so a release cut without the bump publishes commands that fetch the previous release. `git grep -n '<previous version>' -- README.md docs/ ':!docs/adr'` finds what is left; `scripts/check-release-literals.sh v<version>` runs the release gate's check of the bump (step 4) against the checkout.
2. **Title the release's changelog section.** Before tagging, `CHANGELOG.md` holds a `## vX.Y.Z — <subtitle>` section covering every change the tag carries: written in the notes PR, or the `Unreleased` section retitled to it. A tag with no section of its own leaves its changes recorded nowhere, and its notes (step 6) have nothing to be written from.
3. **Tag and push.** `git tag -a v0.4.0 -m v0.4.0 <commit>`, then `git push origin v0.4.0`. A release of the line `main` is on is tagged on the notes PR's merge commit on `main`; a patch for an earlier line, on its release branch (below).
4. **The gate runs.** The workflow first runs `ci.yml` on the tagged commit, every job a pull request runs except the three that need a base (above), and beside it `scripts/check-release-literals.sh`, which fails the tag when the README's `git checkout v…` does not name it: that one literal is the sentinel for step 1's bump. A tag whose commit fails either publishes nothing.
5. **goreleaser builds and uploads a draft.** `goreleaser release --clean` over `.goreleaser.yaml`:
   - `nolateral`, the console embedded, for linux and darwin on amd64 and arm64; `nolateral-agent` for linux on amd64 and arm64 only. CGO is off; the Linux binaries are static. Both report `v0.4.0+<commit>`, the string a source build of the tag reports. The `noconsole` tag is a source-build option only: a release always embeds the console.
   - One archive per binary and platform, `nolateral_0.4.0_<os>_<arch>.tar.gz` and `nolateral-agent_0.4.0_linux_<arch>.tar.gz`, each holding the binary and `LICENSE`, with an SPDX SBOM beside it (`<archive>.spdx.json`, written by syft).
   - `checksums.txt` over the archives and SBOMs, signed keyless with cosign into `checksums.txt.sig` and `checksums.txt.pem`. No key exists: the certificate names the release workflow at the tag as the signer, through the job's OIDC identity.
   - The control-plane image `ghcr.io/nolateral/nolateral:0.4.0`, a manifest list over `0.4.0-amd64` and `0.4.0-arm64`, each the release binary copied into the minimal base by `Dockerfile.release`, and signed keyless by digest. Version tags only; nothing is tagged `latest`. The agent has no image. The image is pushed when the workflow runs, not when the draft is published.
   - Everything above is uploaded to a **draft** release for the tag. A re-run of the workflow for the same tag replaces its own draft.
6. **Publish.** Open the draft, check its assets against the list above, title it and write its notes from the tag's `CHANGELOG.md` section, and publish. Nothing generates notes, and the workflow never publishes.

**A patch for a line `main` has moved past is cut on a release branch.** When `main` carries changes past a line's last tag that the patch must not ship, the patch is cut on `release/vX.Y`, branched from the last tag of that line. The branch carries only cherry-picks and the fixes the branch alone needs to conform (its own version literals and changelog section among them, and the release-gate check, `scripts/check-release-literals.sh` and its `release.yml` job, cherry-picked onto a branch that predates it); it is never merged back to `main`, and its divergence from `main`, ahead and behind, is by design. The first is `release/v0.4`, branched from v0.4.2 for v0.4.3's toolchain rebuild while `main` carried unreleased feature work.

**A new image package is made public once.** The registry creates a package private on its first push, so an image the release workflow pushes for the first time cannot be pulled anonymously, and the quickstart's `docker compose up -d` fails for every reader. After the first push of a new package, two settings change by hand, once each, since the workflow can do neither. The organization's package policy must permit public packages (organization settings, **Packages → Package creation**, **Public**); then the package's own visibility flips to public in its package settings. Every later tag pushes into the public package. `ghcr.io/nolateral/nolateral` was made public this way at v0.4.0; a new image, if one ever ships, repeats the second step.

The tool versions (goreleaser, cosign, syft) are pinned in `release.yml`'s `env`. cosign stays on its v2 line: that is the release that writes the detached `.sig` and `.pem`.

### Dry run

The workflow cannot be run before a tag, so check a change to the release configuration locally, with the goreleaser version `release.yml` pins, Node 22, syft on `PATH`, and Docker with buildx:

```sh
git fetch --tags                                  # the snapshot's version is derived from the latest tag
goreleaser check
goreleaser release --snapshot --clean --skip=sign
```

A snapshot builds every binary, archive, SBOM, the checksums file, and both image platforms into `dist/` (ignored by git) and the local image store, versioned as the next patch with a `-next` suffix (`v0.3.1-next+<commit>`), and publishes nothing; the manifest list is made only on a real release. `--skip=sign` is required: a snapshot still signs, and keyless signing outside the workflow would start an interactive login and record the identity used in the public transparency log.

## Where things live

```
cmd/nolateral/            control-plane main
cmd/nolateral-agent/      agent main
api/openapi.yaml          the operator surface contract, hand-authored OpenAPI 3.1; api/vacuum-ruleset.yaml is its lint ruleset
internal/api              operator surface: REST/JSON handlers (reads and writes), auth middleware, listener TLS
internal/authn            the operator surface's authentication boundary: the one principal and its context, the Authenticator interface (a verifier per credential form over one session minter)
internal/operator         operator authentication domain: the password, sessions, operator tokens; NewAuthenticator implements authn.Authenticator over it
internal/readmodel        operator read model: rollups, flow pages, workloads, rendered policy (shared by the surface and the command line); readmodeltest/ holds its doubles
internal/fleet            operator write domain over the registry and the renderer: label edits, bulk mode changes, selector preview, dry-run render; fleettest/ holds an in-memory store for it and for policy
internal/gateway          agent gRPC surface: enrollment, renewal, the sync stream and its pushes
internal/compiler         renders the authored model into per-workload policies; versions by diff
internal/policy           authored model (services, address groups, rulesets), admission, documents
internal/rendered         rendered-model algebra: canonical form, Diff, Apply (shared with the agent)
internal/ingest           flow ingestion: validation, peer resolution at ingest, writes through the FlowStore (no dedupe: v1 reports each connection once, inbound)
internal/flowstore        FlowStore interface + Postgres implementation
internal/ca               Authority interface; fileca/ is the file-backed implementation
internal/identity         workload identity and its URI SAN form (the only place it is built or parsed)
internal/enroll           provisioning tokens, enrollment, renewal
internal/registry         workloads: labels, mode, facts and addresses, sync status
internal/store            queries/ (SQL), migrations/ (goose), db/ (sqlc output); storetest/ opens a test database and seeds the review fleet and estate (also behind `nolateral dev seed` and `nolateral dev reset`)
internal/buildinfo        the version string both binaries report: tag and commit, from the toolchain's VCS stamp or release link flags
internal/agent            credential/ (enroll, renew, holder, renewal timer), sync/ (daemon), enforce/ (policy store; nft/ is the nftables backend), inventory/, collect/ (sources, aggregation, buffer, reporter), health/ (reserved; no code)
internal/gen              buf output (generated; never edited)
proto/nolateral/v1        the API contract (buf.yaml and buf.gen.yaml at the repo root)
ui/                       the operator console: Vite + React + TypeScript; src/{api,auth,theme,shell,routes,components}
ui/embed.go               go:embed of ui/dist into the control plane; embed_noconsole.go is the stub behind the noconsole tag
ui/src/tokens.css         the design tokens, names and values verbatim; src/index.css maps them onto utilities
ui/src/routes/map/        the flow map: model.ts (rollups to label groups), layout.ts, geometry.ts, the graph and matrix takes, the drawer
ui/src/routes/policy/     the policy editor: model.ts (cells, drafts, findings, the dry run's request and reading), data.ts, the rail, scope card, rules table, and dry-run card
ui/scripts/               generate-api.mjs (the console's types) and capture-composites.mjs (the review composites)
scripts/                  everything the Makefile calls that has logic
docs/adr                  decisions; docs/deploy: running it; docs/policy.md: the policy model and how to author it; docs/troubleshooting.md: symptoms, causes, remedies; docs/img: diagrams
```

## Commits

Every commit is signed off: `git commit -s`. CI rejects PRs with an unsigned commit (ADR-0013).
