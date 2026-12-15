# NoLateral fork lab port

The port branch is based on upstream NoLateral commit 658014d4f21bdd4614c046e89a80a91d2fa4bf48 (2026-12-14), not a merge into an old installation. It includes the administration console, OIDC, fixed RBAC and Phase 4 persistence changes from the previous lab. This is still experimental.

- The existing Innerwall application-role values remain exactly Innerwall.Admin, Innerwall.PolicyOperator and Innerwall.Viewer. This intentionally allows an existing Entra application registration to be reused. Configure a new exact Web redirect URI for the new console origin. Do not remove the earlier URI while the old lab is in use.
- All new environment variable names start with NOLATERAL_. Session cookie names, module paths, binaries, token formats and the database are NoLateral's.
- Use docker-compose.sso-lab.yml in a separate deployment directory, with a unique Compose project and new volumes. It defaults to loopback UI port 18081 and loopback agent port 18444; Postgres is not published. Explicitly set NOLATERAL_LAB_BIND and NOLATERAL_LAB_TLS_HOSTS to the intended interface/host when accessing remotely. Use a trusted operator TLS certificate before production use.
- Set NOLATERAL_LAB_DB_PASSWORD to random URL-safe hexadecimal characters (e.g. openssl rand -hex 32); store .env with permissions 0600. Set NOLATERAL_IMAGE=nolateral:ui-lab. Mount a secret value file under secrets/oidc-client-secret, mode 0400, owner UID/GID 65532, even when SSO is disabled (an empty file is acceptable until configured).
- Start with NOLATERAL_OIDC_ENABLED=false and set a new local operator password with docker compose exec nolateral /nolateral operator set-password. Enable SSO only after adding the exact reply URL and validating the local login.
- The previous deployment, data and CA are not read or migrated. All external identities are registered anew on successful SSO login; no agent enrollment or previous API token is reused.
- Run sh scripts/test-oidc-lab.sh from the port checkout before starting the new lab; this uses a separate, disposable Postgres container and builds the image only after the focused tests succeed. The script runs go mod tidy to generate dependency checksums locally; generated API and sqlc files, formatting, full regression tests and security review remain pre-merge work.
- Do not use any existing database as NOLATERAL_TEST_DATABASE_URL, since store tests reset the schema's data.

See oidc-lab.md for the SSO and session limitations and the upstream ADR-0025 for the clean break.
