-- The render lock and the notification channel (ADR-0017, ADR-0024
-- decision 7). The render transaction holds an advisory lock so that two
-- renders never interleave, and it notifies listeners of every set and
-- target it changed on commit, so that the replicas holding streams that
-- reference them send the change without anything polling (ADR-0002).

-- name: AcquireRenderLock :exec
SELECT pg_advisory_xact_lock(sqlc.arg(key)::bigint);

-- name: NotifyPolicyChanged :exec
SELECT pg_notify(sqlc.arg(channel)::text, sqlc.arg(payload)::text);

-- A directive for the stream of one workload rides the same channel as
-- render announcements, keyed by the workload; the replica holding that
-- stream, if any, sends it (ADR-0018 as amended). It is sent outside any
-- transaction, so it is delivered at once.
-- name: NotifyDirective :exec
SELECT pg_notify(sqlc.arg(channel)::text, sqlc.arg(payload)::text);
