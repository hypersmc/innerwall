# Draft: operator identity and delegated sign-on (fork proposal)

Status: proposal only; does not supersede ADR-0021 yet.

The first delivery is metadata discovery for an explicitly host-configured HTTPS issuer.
It does not accept ID tokens, authenticate external users, or change authorization.
The operator password and operator tokens remain unchanged. No agent listener changes.

The second lab delivery added opt-in OIDC authorization code login; the third
added the three fixed application roles. The fourth adds PostgreSQL-backed
external users, sessions and identity audit events in migration 00025. The
session still expires after at most 30 minutes. Role changes on a subsequent
successful login revoke older-role sessions, and a local account disable
revokes all external sessions and blocks admission. Only administrators may
manage external accounts and sessions. The local and automation paths remain
unchanged; scoped automation, custom roles, broader audit and production
security review remain future gates. See [lab deployment](../deploy/oidc-lab.md).

## Subsequent delivery gates

- Use a maintained OpenID Connect verification library, not hand-written JWT verification.
- Use authorization code flow with PKCE S256, random browser-bound state and nonce,
  single-use short-lived transactions, a fixed HTTPS redirect URI, and strict issuer,
  audience, expiry and signature verification. Do not trust email as identity.
- Persist external identity using the issuer and subject pair, with explicit admission
  (no automatic operator grants). For Entra ID use a tenant-specific issuer and
  explicit assignments or trusted group/app-role mapping. Fail closed on missing claims.
- Introduce principal-bound sessions, separate local break-glass and automation
  principals, and authorization checks at every operator endpoint; include read-only,
  policy operator and administrator roles with deny-by-default permissions.
- Preserve existing local sessions and operator tokens through an explicitly reviewed
  migration. Treat existing automation tokens as full access until scoped tokens
  are designed. Add per-principal revocation and attributable audit events.
- Keep secrets out of the frontend, logs, source control and API read responses.
  Provision secret material on the host initially; any later UI write requires
  a dedicated secure storage and reauthentication design.
- Keep SSO disabled by default; local recovery must work during identity-provider
  outages. Do not deploy to production before login, negative security and role
  enforcement tests pass.

## Current lab configuration

Set INNERWALL_OIDC_ISSUER and optionally INNERWALL_OIDC_CLIENT_ID in the
control-plane container environment. No secret is needed for discovery.
For Entra ID use the tenant GUID in
https://login.microsoftonline.com/TENANT-GUID/v2.0, not common or organizations.

Settings > Authentication > Test provider discovery checks TLS, the exact issuer,
HTTPS endpoint metadata, code flow and RS256 advertisement, and reports whether
S256 PKCE is advertised. It does not fetch signing keys, test app registration
credentials, or enable sign-in. No database migration is needed for this stage.
