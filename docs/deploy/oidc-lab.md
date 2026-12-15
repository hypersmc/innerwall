# Lab OIDC sign-in

This fork extends the existing operator listener with opt-in browser sign-in.
It is experimental, not a production-ready identity/RBAC implementation.

## Configuration

- Register a single-tenant confidential Web application in Microsoft Entra ID.
- Register the exact HTTPS console origin plus /api/v1/oidc/callback as the
  Web redirect URI. Use trusted TLS for the operator listener.
- Define an enabled app role with allowed member types Users/Groups and value
  Innerwall.Admin. In Enterprise applications, require assignment and assign
  only designated test administrators to this role. Optionally add enabled Users/Groups roles Innerwall.PolicyOperator and Innerwall.Viewer and assign test users to them.
- A signed ID token without any of the three exact recognized roles is refused even if authentication
  at the identity provider succeeded. No Graph API permissions are needed by
  this implementation; its scopes are openid and profile.
- Create a short-lived client secret. Mount its value as a read-only file
  accessible only to the control-plane runtime and host administrator.
  Do not commit the file or send the secret to the UI.

Container environment:

    INNERWALL_OIDC_ISSUER=https://login.microsoftonline.com/TENANT-GUID/v2.0
    INNERWALL_OIDC_CLIENT_ID=APPLICATION-CLIENT-ID
    INNERWALL_OIDC_REDIRECT_URI=https://CONSOLE-HOST/api/v1/oidc/callback
    INNERWALL_OIDC_CLIENT_SECRET_FILE=/run/secrets/innerwall_oidc_client_secret
    INNERWALL_OIDC_ENABLED=true

Leave INNERWALL_OIDC_ENABLED unset or false until the application and TLS are
configured. Missing or invalid settings leave local password authentication
available. Provider discovery remains independently available.

## Behavior

The control plane starts authorization code flow with PKCE S256, random
state, a browser-bound HttpOnly Secure SameSite=Lax transaction cookie,
and nonce. Transactions expire after five minutes and are consumed once.
The callback exchanges the code on the server and uses go-oidc to check
issuer, audience, signature and expiry; it checks nonce, authorized party,
subject and the recognized application role before minting an independent session.
Identity is the verified issuer and subject, not a mutable email address.
The external session is persisted in PostgreSQL, identified by a random cookie whose
digest is stored, expires after at most 30 minutes or the ID token expiry,
and is removed on local sign-out. No upstream tokens are persisted.
The local session database and existing API token behavior are unchanged.

This is single-replica lab functionality for the in-flight OIDC transaction; authenticated sessions survive a restart until expiry. Role removal at the provider may take until the external session expires unless an administrator revokes the session or disables the account. A fresh successful login with a different recognized role revokes the previous-role sessions. Sign-out ends Innerwall's session, not the provider's
session. Admitted SSO administrators have full operator permissions,
including minting persistent operator API tokens. Revoke those tokens
separately when withdrawing access. The API now enforces three fixed roles: Administrator (all operations), Policy Operator (policy and workload changes), and Viewer (read access, selector previews and policy dry runs). All credential management and OIDC configuration are administrator-only. Multiple recognized role assignments resolve to the highest privilege. Migration 00025 adds external users, sessions and identity audit events without changing legacy operator tables. Administrators can list and disable external users and revoke individual sessions. Identity audit covers successful SSO session creation/end, disable/enable and administrative revocation only; no policy/action audit, token attribution, custom roles or audit retention is implemented. Local and API-token administrators are indistinguishable in this audit. No agent listener changes.

## Validation before enabling

Run go mod tidy to generate dependency checksums, go test -race
./internal/oidclogin ./internal/oidcsetup, go test ./internal/api and
the usual console build and tests. The generated API types must be
regenerated and committed before merge. Confirm both assigned and
unassigned accounts, invalid callbacks, local login, API token behavior,
logout, and expiry. Do not deploy this experimental build in production.
