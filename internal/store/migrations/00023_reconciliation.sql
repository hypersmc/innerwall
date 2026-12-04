-- The reconciliation pass's report, stored with the effective state it
-- arrived in (ADR-0024 decision 11).
--
--   * target_effective_states.inbound_reconciliation: the inbound
--     direction's reconciliation pass as the agent last reported it, a
--     JSON object: its state, the revision it ran against, when it started
--     and finished, why it is incomplete, and its counts of connections
--     examined, retained, skipped as system, skipped as ambiguous and
--     revoked, of revocations that failed, and of deletions attempted,
--     succeeded and failed. NULL when the report carried none: the agent
--     has run no pass and has none pending since it started. It is written by the same statement as
--     the rest of the effective state, so it is never newer or older than
--     the activation it is reported beside.

-- +goose Up
ALTER TABLE target_effective_states ADD COLUMN inbound_reconciliation jsonb;

-- +goose Down
ALTER TABLE target_effective_states DROP COLUMN inbound_reconciliation;
