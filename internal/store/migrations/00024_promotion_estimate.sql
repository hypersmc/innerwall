-- The promotion estimate, stored with the effective state it arrived in
-- (ADR-0024 decision 12).
--
--   * target_effective_states.inbound_estimate_*: while the inbound
--     direction is simulated, the count of the reconciliation pass the
--     agent ran with writes off, judging the installed state as if it were
--     enforced: how many live connections enforcement would revoke
--     (revocations), the installed revision the count judged against, the
--     instant the count read the tracked connections (counted_at), and
--     whether the scan was cut short by its limit (incomplete). All four
--     are NULL when the report carried none: the direction is not
--     simulated, or no count has completed since the agent started or the
--     direction entered simulation. They are written by the same statement
--     as the rest of the effective state, so a report without an estimate
--     clears the last one.

-- +goose Up
ALTER TABLE target_effective_states
    ADD COLUMN inbound_estimate_revision bigint,
    ADD COLUMN inbound_estimate_revocations bigint,
    ADD COLUMN inbound_estimate_counted_at timestamptz,
    ADD COLUMN inbound_estimate_incomplete boolean,
    ADD CONSTRAINT target_effective_states_inbound_estimate_whole CHECK (
        (inbound_estimate_revision IS NULL) = (inbound_estimate_revocations IS NULL)
        AND (inbound_estimate_revision IS NULL) = (inbound_estimate_counted_at IS NULL)
        AND (inbound_estimate_revision IS NULL) = (inbound_estimate_incomplete IS NULL));

-- +goose Down
ALTER TABLE target_effective_states
    DROP CONSTRAINT target_effective_states_inbound_estimate_whole,
    DROP COLUMN inbound_estimate_incomplete,
    DROP COLUMN inbound_estimate_counted_at,
    DROP COLUMN inbound_estimate_revocations,
    DROP COLUMN inbound_estimate_revision;
