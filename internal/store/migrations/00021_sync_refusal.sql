-- The refusal that stands between a workload and its policy (ADR-0024
-- decision 14).
--
-- Two refusals are permanent until something changes on one end, so the
-- control plane never answers them by sending again, and the operator is
-- the one who ends them:
--
-- - a contract version refusal: the agent announced a wire contract
--   version other than the control plane's, or none, and the control plane
--   ended its stream before sending any policy. Both versions are kept,
--   because the operator's fix is to bring one end to the other's release.
-- - an incompatible policy: the agent refused an update because it names
--   required features the agent does not know, and changed nothing. The
--   feature names are kept. It is not a failed apply, which the control
--   plane answers with a snapshot and records in last_apply_failed_at
--   (migration 00007): sending again would be refused again.
--
-- Each is written with the degraded state and a detail in sync_error, which
-- the stream's later writes replace as they always have; these columns keep
-- the refusal and its instant beside them until it is resolved. A stream
-- that opens resolves a contract version refusal, since it opens only at a
-- matching version; an APPLIED acknowledgement resolves either.
--
-- sync_refusal: 0 none, 1 contract version, 2 incompatible policy.

-- +goose Up
ALTER TABLE workloads
    ADD COLUMN sync_refusal                         smallint    NOT NULL DEFAULT 0 CHECK (sync_refusal BETWEEN 0 AND 2),
    ADD COLUMN sync_refused_at                      timestamptz,
    ADD COLUMN sync_refused_agent_contract          bigint,
    ADD COLUMN sync_refused_control_plane_contract  bigint,
    ADD COLUMN sync_refused_features                text[]      NOT NULL DEFAULT '{}',
    ADD CONSTRAINT workloads_sync_refused_at_check
        CHECK ((sync_refusal = 0) = (sync_refused_at IS NULL)),
    ADD CONSTRAINT workloads_sync_refused_contract_check
        CHECK ((sync_refusal = 1) = (sync_refused_agent_contract IS NOT NULL)
           AND (sync_refusal = 1) = (sync_refused_control_plane_contract IS NOT NULL)),
    ADD CONSTRAINT workloads_sync_refused_features_check
        CHECK (sync_refusal = 2 OR cardinality(sync_refused_features) = 0);

-- +goose Down
ALTER TABLE workloads
    DROP CONSTRAINT workloads_sync_refused_features_check,
    DROP CONSTRAINT workloads_sync_refused_contract_check,
    DROP CONSTRAINT workloads_sync_refused_at_check,
    DROP COLUMN sync_refused_features,
    DROP COLUMN sync_refused_control_plane_contract,
    DROP COLUMN sync_refused_agent_contract,
    DROP COLUMN sync_refused_at,
    DROP COLUMN sync_refusal;
