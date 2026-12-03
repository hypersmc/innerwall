-- The effective-state structure the render maintains (ADR-0024 decisions
-- 2, 3, 4, 10): peer sets stored once with a generation, content-addressed
-- segments, each target's desired state per direction, the inverted label
-- index, and the basis the structure was built from.
--
--   * peer_sets: one row per set, its id the hash of its identity (the
--     canonical selector, the address group, or the literal prefixes; the
--     observer domain; the element type; the reach). An edited selector is
--     another set. generation advances on every change of the set's
--     members and at no other time; it is drawn from render_counters, so a
--     set dropped and needed again never reuses a generation.
--     peer_set_members holds each set's members once.
--   * segments: content-addressed lists of resolved rules, stored as the
--     canonical serialization their id is the hash of. A segment holds rule
--     ids, protocols, ports and set ids, never an address or a generation,
--     and is never updated: other rules are another segment.
--   * target_desired_states: per workload (a host is one target) and per
--     direction, the desired revision, the ordered segment list, the mode
--     and the barrier (set id to minimum generation, as JSON). The revision
--     advances when the segment list, the mode or the barrier changes.
--   * label_selector_index: label (key, value) to each selector that names
--     it: a selector set (kind 1, ref = set id) or the scope of an enabled
--     ruleset (kind 2, ref = ruleset id).
--   * render_basis_workloads and render_basis_authored: what each workload
--     and authored object looked like to the render that last built the
--     structure; the next render compares the inputs against them to find
--     what changed.
--
-- None of it is authored; every row is derived and rewritten by the render
-- under the render lock, in the transaction that produces it. region_id is
-- reserved on the top-level tables (ADR-0012).

-- +goose Up
CREATE TABLE peer_sets (
    id                text    PRIMARY KEY,
    region_id         text    NOT NULL DEFAULT 'default',
    kind              integer NOT NULL,
    selector          jsonb,
    address_group_id  uuid,
    prefixes          text[],
    observer_domain   text    NOT NULL,
    element_type      integer NOT NULL,
    reach             integer NOT NULL,
    generation        bigint  NOT NULL,
    CHECK (
        (kind = 1 AND selector IS NOT NULL AND address_group_id IS NULL AND prefixes IS NULL) OR
        (kind = 2 AND selector IS NULL AND address_group_id IS NOT NULL AND prefixes IS NULL) OR
        (kind = 3 AND selector IS NULL AND address_group_id IS NULL AND prefixes IS NOT NULL)
    )
);

CREATE TABLE peer_set_members (
    set_id   text NOT NULL REFERENCES peer_sets (id) ON DELETE CASCADE,
    element  text NOT NULL,
    PRIMARY KEY (set_id, element)
);

CREATE TABLE segments (
    id         text PRIMARY KEY,
    region_id  text NOT NULL DEFAULT 'default',
    content    text NOT NULL
);

CREATE TABLE target_desired_states (
    workload_id  uuid        NOT NULL REFERENCES workloads (id) ON DELETE CASCADE,
    direction    integer     NOT NULL,
    region_id    text        NOT NULL DEFAULT 'default',
    revision     bigint      NOT NULL,
    segment_ids  text[]      NOT NULL,
    mode         integer     NOT NULL,
    barrier      jsonb       NOT NULL,
    rendered_at  timestamptz NOT NULL,
    PRIMARY KEY (workload_id, direction)
);

CREATE TABLE label_selector_index (
    key            text    NOT NULL,
    value          text    NOT NULL,
    selector_kind  integer NOT NULL,
    selector_ref   text    NOT NULL,
    region_id      text    NOT NULL DEFAULT 'default',
    PRIMARY KEY (key, value, selector_kind, selector_ref)
);

CREATE INDEX label_selector_index_ref_idx ON label_selector_index (selector_kind, selector_ref);

CREATE TABLE render_basis_workloads (
    workload_id  uuid    PRIMARY KEY REFERENCES workloads (id) ON DELETE CASCADE,
    labels       jsonb   NOT NULL,
    addresses    text[]  NOT NULL,
    mode         integer NOT NULL
);

CREATE TABLE render_basis_authored (
    kind    integer NOT NULL,
    id      uuid    NOT NULL,
    digest  text    NOT NULL,
    scope   jsonb,
    PRIMARY KEY (kind, id)
);

-- The highest set generation ever assigned, one row per region.
CREATE TABLE render_counters (
    region_id       text   PRIMARY KEY DEFAULT 'default',
    set_generation  bigint NOT NULL
);

-- +goose Down
DROP TABLE render_counters;
DROP TABLE render_basis_authored;
DROP TABLE render_basis_workloads;
DROP TABLE label_selector_index;
DROP TABLE target_desired_states;
DROP TABLE segments;
DROP TABLE peer_set_members;
DROP TABLE peer_sets;
