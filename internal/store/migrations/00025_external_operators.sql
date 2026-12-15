-- Independent external identities and sessions; legacy local credentials stay untouched.
-- +goose Up
CREATE TABLE external_operators (
    id uuid PRIMARY KEY,
    region_id text NOT NULL DEFAULT 'default',
    issuer text NOT NULL CHECK (issuer <> ''),
    subject text NOT NULL CHECK (subject <> ''),
    display_name text NOT NULL,
    role text NOT NULL CHECK (role IN ('administrator', 'policy_operator', 'viewer')),
    disabled boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL,
    last_login_at timestamptz NOT NULL,
    UNIQUE (issuer, subject)
);
CREATE TABLE external_operator_sessions (
    id uuid PRIMARY KEY,
    region_id text NOT NULL DEFAULT 'default',
    operator_id uuid NOT NULL REFERENCES external_operators(id) ON DELETE CASCADE,
    id_hash bytea NOT NULL UNIQUE CHECK (octet_length(id_hash) = 32),
    client_id text NOT NULL,
    role text NOT NULL CHECK (role IN ('administrator', 'policy_operator', 'viewer')),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL CHECK (expires_at > created_at)
);
CREATE INDEX external_operator_sessions_expiry_idx ON external_operator_sessions(expires_at);
CREATE INDEX external_operator_sessions_operator_idx ON external_operator_sessions(operator_id);
CREATE TABLE external_operator_audit (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    region_id text NOT NULL DEFAULT 'default',
    occurred_at timestamptz NOT NULL DEFAULT now(),
    actor_issuer text NOT NULL,
    actor_subject text NOT NULL,
    actor_role text NOT NULL,
    action text NOT NULL,
    target_id uuid NOT NULL
);
-- +goose Down
DROP TABLE external_operator_audit;
DROP TABLE external_operator_sessions;
DROP TABLE external_operators;
