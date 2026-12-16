# Secure agent updates (proposed design; no updater enabled)

## Mandatory trust boundary

Linux and Windows agents run privileged. An update is privileged code execution,
not an ordinary policy change. A controller (including an administrator or a
compromised controller) may schedule an update but cannot authorize new
executable content or change the agent's release trust roots.

Use The Update Framework (TUF) with a maintained implementation, not a bespoke
signature verifier or custom trust-on-first-use protocol. Pin initial trusted
root metadata in an independently distributed installer/binary. Do not fetch
the initial root from the enrolled controller. Release signing is distinct
from enrollment, mTLS, SSO, and policy credentials. Do not use the controller's
CA as a software-signing CA.

Proposed production root threshold: 2 of 3 independently held offline keys.
Separate delegated release/targets signing keys from online timestamp keys;
protect release keys in a dedicated signing service or hardware-backed store,
with a separately approved release job. Use root rotation authorized by the
required old and new root thresholds. Document key loss and compromise recovery
before production. Never put private signing keys in Git, the controller,
agent binaries, ordinary CI logs, or deployment artifacts. No keys are created
by this design change.

The existing keyless Cosign release signatures and SBOMs remain useful for
build provenance. Verify the exact approved repository/workflow identity and
issuer, not any valid Sigstore signature. A signed build alone does not grant
permission to self-update; require TUF release authorization and approved
channel/target metadata. Windows Authenticode signing is a separate OS
trust/application-control requirement, not a substitute for TUF. Linux package
signatures remain relevant for initial installation.

## Distribution and verification

- Controller offers only release IDs from a bounded, authenticated catalog,
  can cache/relay approved metadata and artifacts for agents without internet.
  Agent makes outbound requests only, to configured management endpoints.
  No arbitrary URL, file path, shell command, or public key in an update job.
- Independently verify signed metadata thresholds, expiration, version
  monotonicity, snapshot/targets consistency, signed artifact size and SHA-256,
  product, OS, architecture, release channel and controller compatibility.
  Persist trusted metadata and security version floor across reboots. Reject
  expired, unknown, mismatched, replayed or downgraded targets; handle clock
  errors by declining updates, never turning validation off.
- Download into bounded privileged staging storage with restrictive permissions.
  No archive path traversal, symlinks/reparse points, arbitrary install paths,
  or commands supplied by the release catalog. Verify exact bytes again before
  installation; avoid check/use races.
- Keep the existing running agent when verification fails, the release source
  is unavailable, or installation prerequisites are missing. Report status
  without blocking policy sync, credential renewal, or flow collection.
- Protect against a malicious distribution server; a compromised authorized
  signing quorum or privileged local administrator is outside that guarantee.
  Revocation is bounded by delivery of fresh trusted metadata; an offline host
  cannot instantly learn that a signing key was revoked.

## Scheduling and UI

Default disabled automatic updates. Opt-in fleet policy with workload/label
group overrides, stable channel default, maintenance window, canary cohorts,
concurrency caps, pause and failure thresholds. Manual update per workload and
bulk selected workloads use the same verification path. Viewer cannot change
update settings or issue jobs; require an explicit operator permission, audit
actor, scope, requested release, result and timestamps.

Show installed, available and last-known-good version, signature/metadata
verification outcome, update job state and per-host failure reason. Distinguish
controller catalog checks from verification on the host. An offline host has
a queued job, not a successful installation. Controller may request a specific
approved release but cannot override downgrade checks or host update policy.

## Installation and rollback

Use platform-specific, fixed-function privileged install helpers; no remote
shell. Linux systemd and Windows SCM must preserve installed service
configuration, enrollment credentials, ACLs, management endpoint and persisted
policy. Stage beside the final binary on the same volume; atomic replacement
on Linux and a stopped-service helper on Windows. Do not call agent down,
flush rules, or temporarily weaken enforcement. Persist a transactional journal
and recover from reboot/power loss. Support package-managed installations
through their approved update path rather than overwriting package-owned files.

Health checks require local startup, policy read-back where supported, renewed
management connection and heartbeat, and current identity/credential state.
Rollback only to the independently verified previous locally installed
last-known-good artifact on failed activation, if not below the trusted
security floor or revoked by known metadata; never accept an arbitrary
remote downgrade. If neither candidate is admissible, stop the rollout and
use a documented local recovery process without clearing enforcement.
Management reachability remains mandatory. A short restart is expected,
not a promise of zero interruption.

## Delivery stages

1. Review and select TUF library and release key custody. Threat model and
   test fixtures, no network downloader or installer enabled.
2. Signed Linux/Windows release artifacts, root bootstrap, rotation/revocation
   ceremony, reproducible metadata generation, offline verification tests.
3. Read-only catalog and version display, RBAC/audited scheduling, capability
   negotiation for older agents.
4. Isolated platform update helper with crash-safe staging, preflight, health
   checks, safe rollback and management invariant tests.
5. Manual canary update, then explicit opt-in automated rollout and fleet UI.
   Production only after adversarial tests and operational security review.

Required negative tests: attacker-generated key and signature, another
repository's valid Cosign identity, tampered binary/metadata, wrong platform,
expired metadata, old signed target, replayed/mixed snapshot, root rotation
and compromised online key, malicious paths, oversized downloads, power loss,
failed restart, revoked old version, controller outage, update during enforced
deny-all, reconnect and certificate renewal, and viewer authorization failure.

References:
- https://theupdateframework.github.io/specification/latest/
- https://docs.sigstore.dev/quickstart/quickstart-cosign/
- docs/design/management-connectivity-invariant.md
