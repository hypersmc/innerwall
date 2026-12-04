-- The effective-state structure the render maintains (ADR-0024 decisions
-- 2, 3, 4, 10). The render reads it whole and writes back exactly the rows
-- that changed, inside the transaction that holds the render lock.

-- name: ListPeerSets :many
SELECT id, kind, selector, address_group_id, prefixes, observer_domain, element_type, reach, generation
FROM peer_sets
ORDER BY id;

-- name: ListPeerSetMembers :many
SELECT set_id, element FROM peer_set_members
ORDER BY set_id, element;

-- name: UpsertPeerSet :exec
INSERT INTO peer_sets (id, kind, selector, address_group_id, prefixes, observer_domain, element_type, reach, generation)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (id) DO UPDATE SET generation = EXCLUDED.generation;

-- name: DeletePeerSet :exec
DELETE FROM peer_sets WHERE id = $1;

-- name: DeletePeerSetMembers :exec
DELETE FROM peer_set_members WHERE set_id = $1;

-- name: InsertPeerSetMembers :exec
INSERT INTO peer_set_members (set_id, element)
SELECT sqlc.arg(set_id)::text, unnest(sqlc.arg(elements)::text[]);

-- name: ListSegments :many
SELECT id, content FROM segments
ORDER BY id;

-- name: InsertSegment :exec
INSERT INTO segments (id, content) VALUES ($1, $2)
ON CONFLICT (id) DO NOTHING;

-- name: DeleteSegment :exec
DELETE FROM segments WHERE id = $1;

-- name: ListTargetDesiredStates :many
SELECT workload_id, direction, revision, segment_ids, mode, barrier
FROM target_desired_states
ORDER BY workload_id, direction;

-- name: UpsertTargetDesiredState :exec
INSERT INTO target_desired_states (workload_id, direction, revision, segment_ids, mode, barrier, rendered_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (workload_id, direction) DO UPDATE
SET revision = EXCLUDED.revision, segment_ids = EXCLUDED.segment_ids, mode = EXCLUDED.mode,
    barrier = EXCLUDED.barrier, rendered_at = EXCLUDED.rendered_at;

-- name: DeleteTargetDesiredState :exec
DELETE FROM target_desired_states WHERE workload_id = $1 AND direction = $2;

-- name: ListLabelSelectorIndex :many
SELECT key, value, selector_kind, selector_ref FROM label_selector_index
ORDER BY key, value, selector_kind, selector_ref;

-- name: InsertLabelSelectorIndexEntry :exec
INSERT INTO label_selector_index (key, value, selector_kind, selector_ref)
VALUES ($1, $2, $3, $4)
ON CONFLICT DO NOTHING;

-- name: DeleteLabelSelectorIndexEntry :exec
DELETE FROM label_selector_index
WHERE key = $1 AND value = $2 AND selector_kind = $3 AND selector_ref = $4;

-- name: ListRenderBasisWorkloads :many
SELECT workload_id, labels, addresses, mode FROM render_basis_workloads
ORDER BY workload_id;

-- name: UpsertRenderBasisWorkload :exec
INSERT INTO render_basis_workloads (workload_id, labels, addresses, mode)
VALUES ($1, $2, $3, $4)
ON CONFLICT (workload_id) DO UPDATE
SET labels = EXCLUDED.labels, addresses = EXCLUDED.addresses, mode = EXCLUDED.mode;

-- name: DeleteRenderBasisWorkload :exec
DELETE FROM render_basis_workloads WHERE workload_id = $1;

-- name: ListRenderBasisAuthored :many
SELECT kind, id, digest, scope FROM render_basis_authored
ORDER BY kind, id;

-- name: UpsertRenderBasisAuthored :exec
INSERT INTO render_basis_authored (kind, id, digest, scope)
VALUES ($1, $2, $3, $4)
ON CONFLICT (kind, id) DO UPDATE SET digest = EXCLUDED.digest, scope = EXCLUDED.scope;

-- name: DeleteRenderBasisAuthored :exec
DELETE FROM render_basis_authored WHERE kind = $1 AND id = $2;

-- name: ListRenderCounters :many
SELECT set_generation FROM render_counters
WHERE region_id = 'default';

-- name: SaveRenderCounters :exec
INSERT INTO render_counters (region_id, set_generation)
VALUES ('default', $1)
ON CONFLICT (region_id) DO UPDATE SET set_generation = EXCLUDED.set_generation;

-- What a sync stream sends, read by the replica serving it: one
-- target's desired state, and the segments and sets it names, each read
-- by id. The desired state is read before the sets, so every set read
-- after it is at or above the floor its barrier names (generations only
-- advance).

-- name: GetTargetDesiredState :one
SELECT workload_id, direction, revision, segment_ids, mode, barrier, rendered_at
FROM target_desired_states
WHERE workload_id = $1 AND direction = $2;

-- name: ListSegmentsByID :many
SELECT id, content FROM segments
WHERE id = ANY(sqlc.arg(ids)::text[])
ORDER BY id;

-- name: ListPeerSetsByID :many
SELECT id, kind, selector, address_group_id, prefixes, observer_domain, element_type, reach, generation
FROM peer_sets
WHERE id = ANY(sqlc.arg(ids)::text[])
ORDER BY id;

-- name: ListPeerSetMembersByID :many
SELECT set_id, element FROM peer_set_members
WHERE set_id = ANY(sqlc.arg(ids)::text[])
ORDER BY set_id, element;
