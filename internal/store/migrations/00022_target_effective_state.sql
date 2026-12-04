-- Effective state per target, as the agent reads it back from the kernel,
-- and the end of the per-workload rendered policy (ADR-0024 decisions 6,
-- 7, 15, 16).
--
--   * target_effective_states: one row per workload and target (a host is
--     one target, "host"), the latest effective state the agent reported:
--     for the inbound direction the revision the kernel enforces, its
--     mode, the activation state with its reason and instant, and the
--     desired revision the agent holds; the sets the barrier still waits
--     for and the segments it is missing; every set the kernel's
--     generation map records, with its generation; and the refusals the
--     report carried. It is written only while the workload's record
--     names the stream that reported it (sync_stream_id, migration
--     00019), in the same statement as the workload's derived sync state,
--     so a report from an older stream never lands on a newer one's.
--     stream_id is the stream that wrote it.
--   * workloads.applied_policy_version becomes effective_revision: the
--     inbound revision the kernel enforces, copied from the latest report
--     so the fleet read needs no join. There is no per-workload version
--     any more; it starts at 0 and is written by the next report.
--   * workload_policies goes. Desired state lives in target_desired_states
--     (migration 00020), and a workload's rendered policy is its segments
--     joined with its sets when it is read.
--
-- The latest_version the operator surface reports is now the inbound
-- desired revision, read from target_desired_states.

-- +goose Up
CREATE TABLE target_effective_states (
    workload_id                  uuid        NOT NULL REFERENCES workloads (id) ON DELETE CASCADE,
    target                       text        NOT NULL,
    region_id                    text        NOT NULL DEFAULT 'default',
    stream_id                    uuid        NOT NULL,
    reported_at                  timestamptz NOT NULL,
    inbound_revision             bigint      NOT NULL,
    inbound_mode                 integer     NOT NULL,
    inbound_activation           integer     NOT NULL,
    inbound_reason               text        NOT NULL,
    inbound_activated_at         timestamptz,
    inbound_desired_revision     bigint      NOT NULL,
    inbound_sets_behind_floor    jsonb       NOT NULL,
    inbound_missing_segment_ids  text[]      NOT NULL,
    installed_sets               jsonb       NOT NULL,
    refused_set_changes          jsonb       NOT NULL,
    refused                      jsonb,
    PRIMARY KEY (workload_id, target)
);

ALTER TABLE workloads RENAME COLUMN applied_policy_version TO effective_revision;
UPDATE workloads SET effective_revision = 0;

DROP TABLE workload_policies;

-- +goose Down
CREATE TABLE workload_policies (
    workload_id  uuid        PRIMARY KEY REFERENCES workloads (id) ON DELETE CASCADE,
    version      bigint      NOT NULL,
    policy       bytea       NOT NULL,
    rendered_at  timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE workloads RENAME COLUMN effective_revision TO applied_policy_version;

DROP TABLE target_effective_states;
