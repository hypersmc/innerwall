-- Workload identity registry (ADR-0016). The id column is the workload_id
-- carried in the credential's URI SAN; labels are assigned at enrollment from
-- the provisioning token's scope and are never read from a certificate.

-- name: CreateWorkload :exec
INSERT INTO workloads (id, provisioning_token_id, hostname, enrolled_at, credential_serial, credential_expires_at)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: AddWorkloadLabel :exec
INSERT INTO workload_labels (workload_id, key, value)
VALUES ($1, $2, $3);

-- name: GetWorkload :one
SELECT * FROM workloads
WHERE id = $1;

-- name: ListWorkloadLabels :many
SELECT * FROM workload_labels
WHERE workload_id = $1
ORDER BY key;

-- A late renewal (one made with an already-expired credential, within the
-- grace) also replaces the workload's late-renewal record; an on-time one
-- leaves it (ADR-0016 as amended).
-- A retired workload renews nothing (ADR-0023): the write is conditioned
-- on it, so a retirement committed after the renewal was admitted still
-- refuses it here.
-- name: RecordWorkloadRenewal :execrows
UPDATE workloads
SET credential_serial = sqlc.arg(credential_serial),
    credential_expires_at = sqlc.arg(credential_expires_at),
    last_renewed_at = sqlc.arg(last_renewed_at),
    late_renewal_at = CASE WHEN sqlc.narg(late_expired_at)::timestamptz IS NULL
                           THEN late_renewal_at ELSE sqlc.arg(last_renewed_at) END,
    late_renewal_expired_at = coalesce(sqlc.narg(late_expired_at)::timestamptz, late_renewal_expired_at)
WHERE id = sqlc.arg(id) AND retired_at IS NULL;

-- --- inventory and status (ADR-0018) ------------------------------------------

-- name: ListWorkloads :many
SELECT * FROM workloads
ORDER BY enrolled_at, id;

-- name: ListAllWorkloadLabels :many
SELECT * FROM workload_labels
ORDER BY workload_id, key;

-- name: DeleteWorkloadLabels :exec
DELETE FROM workload_labels
WHERE workload_id = $1;

-- name: SetWorkloadMode :execrows
UPDATE workloads
SET mode = $2
WHERE id = $1;

-- The writes a sync stream makes from what its agent sends (inventory,
-- Hello, heartbeats, acknowledgements) are conditioned on the workload not
-- being retired: no row means it is unknown or retired, and the stream of a
-- retired workload ends at the next one (ADR-0023).
-- name: RecordWorkloadInventory :execrows
UPDATE workloads
SET facts = $2, hostname = $3, last_seen_at = $4
WHERE id = $1 AND retired_at IS NULL;

-- The Hello also stamps the credential the stream opened on (migration
-- 00018); a caller that knows of none passes both NULL and leaves the
-- stamp as it was, so the pair is never half-written or made up.
-- name: RecordWorkloadAgent :execrows
UPDATE workloads
SET agent_version = sqlc.arg(agent_version), agent_capabilities = sqlc.arg(agent_capabilities),
    last_seen_at = sqlc.arg(last_seen_at),
    presented_credential_serial = coalesce(sqlc.narg(presented_serial)::text, presented_credential_serial),
    presented_credential_expires_at = coalesce(sqlc.narg(presented_expires_at)::timestamptz, presented_credential_expires_at)
WHERE id = sqlc.arg(id) AND retired_at IS NULL;

-- name: ListWorkloadAddresses :many
SELECT address FROM workload_addresses
WHERE workload_id = $1
ORDER BY address;

-- name: ListAllWorkloadAddresses :many
SELECT * FROM workload_addresses
ORDER BY workload_id, address;

-- name: DeleteWorkloadAddresses :exec
DELETE FROM workload_addresses
WHERE workload_id = $1;

-- name: AddWorkloadAddress :exec
INSERT INTO workload_addresses (workload_id, address)
VALUES ($1, $2);

-- name: DeleteWorkloadListeningServices :exec
DELETE FROM workload_listening_services
WHERE workload_id = $1;

-- name: AddWorkloadListeningService :exec
INSERT INTO workload_listening_services (workload_id, protocol, port, process_name, process_path)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (workload_id, protocol, port) DO UPDATE
SET process_name = EXCLUDED.process_name, process_path = EXCLUDED.process_path;

-- name: ListWorkloadListeningServices :many
SELECT * FROM workload_listening_services
WHERE workload_id = $1
ORDER BY protocol, port;

-- A heartbeat's counters, renewal status, and owned-table state (migration
-- 00012). An unknown state leaves the stored one; the absent instant is the
-- first heartbeat's that said absent, kept while the state stays absent.
-- The heartbeat's receipt and the start of the process it came from are
-- written together, so the pair is always one heartbeat's (migration 00016).
-- name: RecordWorkloadHeartbeat :execrows
UPDATE workloads
SET last_seen_at = sqlc.arg(last_seen_at), dropped_flow_records = sqlc.arg(dropped_flow_records),
    last_heartbeat_at = sqlc.arg(last_seen_at), agent_started_at = sqlc.arg(agent_started_at),
    credential_renewal_error = sqlc.arg(credential_renewal_error), source_overruns = sqlc.arg(source_overruns),
    owned_table_absent_since = CASE
        WHEN sqlc.arg(owned_table_state)::smallint = 0 THEN owned_table_absent_since
        WHEN sqlc.arg(owned_table_state)::smallint = 2 THEN coalesce(owned_table_absent_since, sqlc.arg(last_seen_at))
        ELSE NULL END,
    owned_table_state = CASE WHEN sqlc.arg(owned_table_state)::smallint = 0 THEN owned_table_state ELSE sqlc.arg(owned_table_state)::smallint END
WHERE id = sqlc.arg(id) AND retired_at IS NULL;

-- One flow report's reading of the agent's clock (migration 00010). A
-- skewed reading records its offset and instant and marks the skew current;
-- a reading within tolerance only clears the mark, and writes nothing when
-- there is no mark to clear, so a healthy agent's reports cost no write.
-- name: RecordWorkloadClockReading :exec
UPDATE workloads
SET clock_skew_offset_ms   = CASE WHEN sqlc.arg(skewed)::boolean THEN sqlc.arg(offset_ms)::bigint ELSE clock_skew_offset_ms END,
    clock_skew_observed_at = CASE WHEN sqlc.arg(skewed)::boolean THEN sqlc.arg(observed_at)::timestamptz ELSE clock_skew_observed_at END,
    clock_skew_current     = sqlc.arg(skewed)::boolean
WHERE id = sqlc.arg(id) AND (sqlc.arg(skewed)::boolean OR clock_skew_current);

-- The receipt of one flow report (migration 00013). Never moved backwards,
-- so reports handled out of order across replicas leave the latest. The
-- row it replaces comes back so ingest can derive the agent-silence gap
-- (migration 00015): the locking subquery serializes concurrent reports of
-- one workload, so each silence is seen by exactly one of them. The latest
-- heartbeat's receipt and process start ride along, read under the same
-- lock, so the derivation can tell a quiet agent from an absent one
-- (migration 00016). No row means the receipt did not advance (a stale
-- report, or no such workload). A retired workload's receipt never moves:
-- its retirement closed the silence the receipt would bound, under the same
-- row lock, so a report racing it derives nothing twice (ADR-0023).
-- name: RecordWorkloadFlowReport :many
UPDATE workloads
SET last_flow_report_at = sqlc.arg(received_at)
FROM (
    SELECT w.id AS locked_id, w.last_flow_report_at AS prev,
           w.last_heartbeat_at AS heartbeat_at, w.agent_started_at AS started_at,
           w.retired_at AS retired_at
    FROM workloads w
    WHERE w.id = sqlc.arg(id)
    FOR UPDATE
) locked
WHERE workloads.id = locked.locked_id
  AND locked.retired_at IS NULL
  AND (locked.prev IS NULL OR locked.prev < sqlc.arg(received_at))
RETURNING locked.prev, locked.heartbeat_at, locked.started_at;

-- name: SetWorkloadSyncState :execrows
UPDATE workloads
SET sync_state = $2, sync_error = $3, last_seen_at = $4
WHERE id = $1;

-- The open of a sync stream, once the serving replica has registered it:
-- the stream's state and the random id the replica gave it (migration
-- 00019), in one statement, so a stream registering replaces the id
-- atomically. Only this and the offline mark, which releases the id,
-- write sync_stream_id. A stream opens only at a
-- matching contract version, so it resolves a contract version refusal
-- (migration 00021); an incompatible policy stands until an APPLIED
-- acknowledgement.
-- name: RecordWorkloadStreamOpen :execrows
UPDATE workloads
SET sync_state = sqlc.arg(sync_state), sync_error = '', last_seen_at = sqlc.arg(last_seen_at),
    sync_stream_id = sqlc.arg(sync_stream_id)::uuid,
    sync_refusal = CASE WHEN sync_refusal = 1 THEN 0 ELSE sync_refusal END,
    sync_refused_at = CASE WHEN sync_refusal = 1 THEN NULL ELSE sync_refused_at END,
    sync_refused_agent_contract = NULL, sync_refused_control_plane_contract = NULL
WHERE id = sqlc.arg(id);

-- The offline mark of an ending sync stream, written only while the
-- record still names that stream (migration 00019): a different id means
-- a newer stream has registered since, on this replica or another, and
-- the mark would describe a stream the record no longer does. A NULL id
-- names no stream, so nothing newer is known and the mark is written.
-- The mark releases the id in the same statement: the stream has ended,
-- and a write of its own still in flight when it ended (an effective
-- state, a pending mark), conditioned on the record naming it, finds the
-- record naming no stream and is not written, so it never lands on top
-- of the mark and leaves the workload reading connected with no stream.
-- No row means the mark was not written: the workload is unknown, or a
-- newer stream holds the record.
-- name: MarkWorkloadStreamOffline :execrows
UPDATE workloads
SET sync_state = sqlc.arg(sync_state), sync_error = '', last_seen_at = sqlc.arg(last_seen_at),
    sync_stream_id = NULL
WHERE id = sqlc.arg(id)
  AND (sync_stream_id IS NULL OR sync_stream_id = sqlc.arg(sync_stream_id)::uuid);

-- The pending mark after something is sent on a stream (ADR-0024
-- decision 16): written only while the record names that stream, so a
-- push on an older stream never moves a newer stream's state (issue
-- #263), and only while the workload is active. No row means it was not
-- written: the workload is unknown, retired, or a newer stream holds the
-- record.
-- name: MarkWorkloadStreamPending :execrows
UPDATE workloads
SET sync_state = sqlc.arg(sync_state), sync_error = ''
WHERE id = sqlc.arg(id) AND retired_at IS NULL
  AND sync_stream_id = sqlc.arg(sync_stream_id)::uuid;

-- An effective state the agent reported on a stream (ADR-0024 decisions
-- 6, 7, 16), with the sync state derived from it, in one statement: both
-- are written only while the record names the stream that reported it
-- and the workload is active, so an older stream's report never lands on
-- a newer stream's (issue #263). Nothing else writes last_acked_at
-- (migration 00007); a failed kernel apply stamps last_apply_failed_at.
-- A committed activation installed the owned table, so a table recorded
-- absent is present again (migration 00012). A report with no refusal
-- resolves the incompatible refusal; one naming unknown features records
-- it (migration 00021). The reconciliation pass's report is stored with
-- it (migration 00023), and so is the promotion estimate, whose four
-- columns are NULL together when the report carried none (migration
-- 00024). No row means nothing was written.
-- name: RecordTargetEffectiveState :execrows
WITH w AS (
    UPDATE workloads
    SET sync_state = sqlc.arg(sync_state), sync_error = sqlc.arg(sync_error),
        last_seen_at = sqlc.arg(reported_at), last_acked_at = sqlc.arg(reported_at),
        last_apply_failed_at = CASE WHEN sqlc.arg(apply_failed)::boolean THEN sqlc.arg(reported_at) ELSE last_apply_failed_at END,
        effective_revision = sqlc.arg(inbound_revision),
        owned_table_state = CASE WHEN sqlc.arg(committed)::boolean AND owned_table_state = 2 THEN 1 ELSE owned_table_state END,
        owned_table_absent_since = CASE WHEN sqlc.arg(committed)::boolean THEN NULL ELSE owned_table_absent_since END,
        sync_refusal = CASE WHEN sqlc.arg(incompatible)::boolean THEN 2 WHEN sync_refusal = 2 THEN 0 ELSE sync_refusal END,
        sync_refused_at = CASE WHEN sqlc.arg(incompatible)::boolean THEN coalesce(CASE WHEN sync_refusal = 2 THEN sync_refused_at END, sqlc.arg(reported_at))
                               WHEN sync_refusal = 2 THEN NULL ELSE sync_refused_at END,
        sync_refused_features = CASE WHEN sqlc.arg(incompatible)::boolean THEN sqlc.arg(refused_features)::text[]
                                     WHEN sync_refusal = 2 THEN '{}' ELSE sync_refused_features END
    WHERE id = sqlc.arg(id) AND retired_at IS NULL
      AND sync_stream_id = sqlc.arg(stream_id)::uuid
    RETURNING id
)
INSERT INTO target_effective_states (
    workload_id, target, stream_id, reported_at, inbound_revision, inbound_mode, inbound_activation,
    inbound_reason, inbound_activated_at, inbound_desired_revision, inbound_sets_behind_floor,
    inbound_missing_segment_ids, installed_sets, refused_set_changes, refused, inbound_reconciliation,
    inbound_estimate_revision, inbound_estimate_revocations, inbound_estimate_counted_at, inbound_estimate_incomplete)
SELECT w.id, sqlc.arg(target)::text, sqlc.arg(stream_id)::uuid, sqlc.arg(reported_at), sqlc.arg(inbound_revision),
       sqlc.arg(inbound_mode), sqlc.arg(inbound_activation), sqlc.arg(inbound_reason)::text,
       sqlc.narg(inbound_activated_at)::timestamptz, sqlc.arg(inbound_desired_revision)::bigint,
       sqlc.arg(inbound_sets_behind_floor)::jsonb, sqlc.arg(inbound_missing_segment_ids)::text[],
       sqlc.arg(installed_sets)::jsonb, sqlc.arg(refused_set_changes)::jsonb, sqlc.narg(refused)::jsonb,
       sqlc.narg(inbound_reconciliation)::jsonb,
       sqlc.narg(inbound_estimate_revision)::bigint, sqlc.narg(inbound_estimate_revocations)::bigint,
       sqlc.narg(inbound_estimate_counted_at)::timestamptz, sqlc.narg(inbound_estimate_incomplete)::boolean
FROM w
ON CONFLICT (workload_id, target) DO UPDATE
SET stream_id = EXCLUDED.stream_id, reported_at = EXCLUDED.reported_at,
    inbound_revision = EXCLUDED.inbound_revision, inbound_mode = EXCLUDED.inbound_mode,
    inbound_activation = EXCLUDED.inbound_activation, inbound_reason = EXCLUDED.inbound_reason,
    inbound_activated_at = EXCLUDED.inbound_activated_at, inbound_desired_revision = EXCLUDED.inbound_desired_revision,
    inbound_sets_behind_floor = EXCLUDED.inbound_sets_behind_floor,
    inbound_missing_segment_ids = EXCLUDED.inbound_missing_segment_ids,
    installed_sets = EXCLUDED.installed_sets, refused_set_changes = EXCLUDED.refused_set_changes,
    refused = EXCLUDED.refused, inbound_reconciliation = EXCLUDED.inbound_reconciliation,
    inbound_estimate_revision = EXCLUDED.inbound_estimate_revision,
    inbound_estimate_revocations = EXCLUDED.inbound_estimate_revocations,
    inbound_estimate_counted_at = EXCLUDED.inbound_estimate_counted_at,
    inbound_estimate_incomplete = EXCLUDED.inbound_estimate_incomplete;

-- name: GetTargetEffectiveState :one
SELECT * FROM target_effective_states
WHERE workload_id = $1 AND target = $2;

-- A stream refused for its contract version (migration 00021): the
-- degraded state, the refusal's detail, both versions, and the instant.
-- name: RecordWorkloadContractRefused :execrows
UPDATE workloads
SET sync_state = sqlc.arg(sync_state), sync_error = sqlc.arg(sync_error), last_seen_at = sqlc.arg(refused_at),
    sync_refusal = 1, sync_refused_at = sqlc.arg(refused_at),
    sync_refused_agent_contract = sqlc.arg(agent_contract)::bigint,
    sync_refused_control_plane_contract = sqlc.arg(control_plane_contract)::bigint,
    sync_refused_features = '{}'
WHERE id = sqlc.arg(id) AND retired_at IS NULL;

-- name: RecordWorkloadHeartbeatSeen :execrows
UPDATE workloads
SET last_seen_at = $2
WHERE id = $1 AND retired_at IS NULL;

-- Stamped by the sync path whenever it sends the workload a snapshot,
-- whatever caused it; nothing else writes it (ADR-0018 as amended). The
-- instant is the one the snapshot went onto the stream, and the stamp
-- only moves forward, so a late write from a stream that has ended never
-- moves it behind a newer stream's own (issue #263).
-- name: RecordWorkloadSnapshotSent :execrows
UPDATE workloads
SET last_snapshot_sent_at = GREATEST(last_snapshot_sent_at, $2)
WHERE id = $1;

-- --- operator read model (ADR-0007 as amended) -------------------------------

-- One page of the fleet in the order the fleet screen shows it: the
-- workloads needing attention first (degraded or enforcement removed,
-- then offline, then pending, then synced), most recently seen first
-- within a rank, then by id. A workload whose owned table is recorded
-- absent (migration 00012) ranks with the degraded ones whatever its
-- stored sync state, which stays the agent's honest record (issue #96). The cursor is the (rank, last seen, id) of the last row served; the
-- first page passes a rank below every row. A workload never seen sorts
-- as if seen at the epoch. An empty id array means every workload; a zero
-- mode or sync state means any. The inbound desired state's revision,
-- mode and render instant ride along from target_desired_states; the
-- effective state the agent reported is read for the page apart
-- (ListTargetEffectiveStatesFor).
--
-- A retired workload is outside the attention ordering (ADR-0023): the
-- lifecycle argument selects active workloads (1) or retired ones (2),
-- never both, and a retired one takes a rank of its own below every
-- other with its retirement instant as the sort key, so the retired list
-- runs most recently retired first through the same cursor.
-- name: ListWorkloadPage :many
SELECT w.id, w.region_id, w.provisioning_token_id, w.hostname, w.enrolled_at,
       w.credential_serial, w.credential_expires_at, w.last_renewed_at,
       w.mode, w.facts, w.agent_version, w.agent_capabilities, w.last_seen_at,
       w.sync_state, w.effective_revision, w.sync_error, w.dropped_flow_records,
       w.credential_renewal_error, w.last_snapshot_sent_at, w.last_acked_at, w.last_apply_failed_at,
       w.source_overruns, w.clock_skew_offset_ms, w.clock_skew_observed_at, w.clock_skew_current,
       w.owned_table_state, w.owned_table_absent_since, w.last_flow_report_at,
       w.late_renewal_at, w.late_renewal_expired_at, w.retired_at,
       w.presented_credential_serial, w.presented_credential_expires_at,
       w.sync_refusal, w.sync_refused_at, w.sync_refused_agent_contract,
       w.sync_refused_control_plane_contract, w.sync_refused_features,
       w.sync_rank::integer AS sync_rank, w.seen_key::timestamptz AS seen_key,
       d.revision AS desired_revision, d.mode AS desired_mode, d.rendered_at AS desired_rendered_at
FROM (
    SELECT workloads.*,
           CASE WHEN workloads.retired_at IS NOT NULL THEN 5
                WHEN workloads.owned_table_state = 2 THEN 0
                WHEN workloads.sync_state = 3 THEN 0 WHEN workloads.sync_state = 4 THEN 1
                WHEN workloads.sync_state = 2 THEN 2 WHEN workloads.sync_state = 1 THEN 3 ELSE 4 END AS sync_rank,
           coalesce(workloads.retired_at, workloads.last_seen_at, '1970-01-01 00:00:00+00'::timestamptz) AS seen_key
    FROM workloads
) AS w
LEFT JOIN target_desired_states d ON d.workload_id = w.id AND d.direction = 1
WHERE (cardinality(sqlc.arg(workload_ids)::uuid[]) = 0 OR w.id = ANY(sqlc.arg(workload_ids)::uuid[]))
  AND (sqlc.arg(mode)::integer = 0 OR w.mode = sqlc.arg(mode)::integer)
  AND (sqlc.arg(sync_state)::integer = 0 OR w.sync_state = sqlc.arg(sync_state)::integer)
  AND ((sqlc.arg(lifecycle)::integer = 2) = (w.retired_at IS NOT NULL))
  AND (w.sync_rank > sqlc.arg(cursor_rank)::integer
       OR (w.sync_rank = sqlc.arg(cursor_rank)::integer
           AND (w.seen_key < sqlc.arg(cursor_seen)::timestamptz
                OR (w.seen_key = sqlc.arg(cursor_seen)::timestamptz AND w.id > sqlc.arg(cursor_id)::uuid))))
ORDER BY w.sync_rank, w.seen_key DESC, w.id
LIMIT sqlc.arg(row_limit);

-- One workload with its inbound desired state's revision, mode and render
-- instant, for the detail read.
-- name: GetWorkloadWithPolicy :one
SELECT sqlc.embed(w), d.revision AS desired_revision, d.mode AS desired_mode, d.rendered_at AS desired_rendered_at
FROM workloads w
LEFT JOIN target_desired_states d ON d.workload_id = w.id AND d.direction = 1
WHERE w.id = $1;

-- The effective state each workload on one page last reported for one
-- target (ADR-0024 decision 16), fetched once per page.
-- name: ListTargetEffectiveStatesFor :many
SELECT * FROM target_effective_states
WHERE workload_id = ANY(sqlc.arg(workload_ids)::uuid[]) AND target = sqlc.arg(target)::text
ORDER BY workload_id;

-- The promotion estimate each workload on one page last reported for one
-- target (ADR-0024 decisions 12, 16), fetched once per page; a workload
-- whose last report carried none is absent.
-- name: ListPromotionEstimatesFor :many
SELECT workload_id, inbound_estimate_revision::bigint AS revision,
       inbound_estimate_revocations::bigint AS revocations,
       inbound_estimate_counted_at::timestamptz AS counted_at,
       inbound_estimate_incomplete::boolean AS incomplete
FROM target_effective_states
WHERE workload_id = ANY(sqlc.arg(workload_ids)::uuid[]) AND target = sqlc.arg(target)::text
  AND inbound_estimate_revision IS NOT NULL
ORDER BY workload_id;

-- The children of the workloads on one page, fetched once per page.
-- name: ListWorkloadLabelsFor :many
SELECT * FROM workload_labels
WHERE workload_id = ANY(sqlc.arg(workload_ids)::uuid[])
ORDER BY workload_id, key;

-- name: ListWorkloadAddressesFor :many
SELECT * FROM workload_addresses
WHERE workload_id = ANY(sqlc.arg(workload_ids)::uuid[])
ORDER BY workload_id, address;

-- name: ListWorkloadListeningServicesFor :many
SELECT * FROM workload_listening_services
WHERE workload_id = ANY(sqlc.arg(workload_ids)::uuid[])
ORDER BY workload_id, protocol, port;

-- How many workloads hold each sync state, split by whether their owned
-- table is recorded absent (migration 00012) and by whether they are
-- retired (ADR-0023), in one statement so the counts agree with each
-- other. A combination no workload holds has no row.
-- name: CountWorkloadsByStatus :many
SELECT sync_state, (owned_table_state = 2)::boolean AS removed, (retired_at IS NOT NULL)::boolean AS retired, count(*)::bigint AS workloads
FROM workloads
GROUP BY 1, 2, 3
ORDER BY 1, 2, 3;

-- --- retirement (ADR-0023) ----------------------------------------------------

-- The row a retirement or a label write locks before it reads, so the two
-- serialize with each other and with flow ingest's receipt: the instant it
-- was retired (NULL while active), and what the silence derivation reads,
-- the last report's receipt and the latest heartbeat's pair.
-- name: LockWorkload :one
SELECT retired_at, last_flow_report_at, last_heartbeat_at, agent_started_at
FROM workloads
WHERE id = $1
FOR UPDATE;

-- Retirement stamps the instant once; nothing clears it.
-- name: RetireWorkload :execrows
UPDATE workloads
SET retired_at = sqlc.arg(retired_at)
WHERE id = sqlc.arg(id) AND retired_at IS NULL;

-- Why a conditioned write found no row: absent, or retired since when.
-- name: GetWorkloadRetiredAt :one
SELECT retired_at FROM workloads
WHERE id = $1;
