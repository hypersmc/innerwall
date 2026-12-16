-- Controller-side draft authoring only. No desired-state or enforcement changes.
-- +goose Up
CREATE TABLE policy_templates (
    id uuid PRIMARY KEY,
    region_id text NOT NULL DEFAULT 'default',
    name text NOT NULL UNIQUE CHECK (btrim(name) <> ''),
    description text NOT NULL DEFAULT '',
    version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE policy_template_rulesets (
    template_id uuid NOT NULL REFERENCES policy_templates(id) ON DELETE CASCADE,
    ruleset_id uuid NOT NULL REFERENCES rulesets(id) ON DELETE RESTRICT,
    PRIMARY KEY (template_id, ruleset_id)
);
CREATE INDEX policy_template_rulesets_ruleset_idx ON policy_template_rulesets(ruleset_id);

CREATE TABLE policy_template_draft_assignments (
    template_id uuid NOT NULL REFERENCES policy_templates(id) ON DELETE RESTRICT,
    workload_id uuid NOT NULL REFERENCES workloads(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (template_id, workload_id)
);
CREATE INDEX policy_template_draft_assignments_workload_idx ON policy_template_draft_assignments(workload_id);

-- +goose Down
DROP TABLE policy_template_draft_assignments;
DROP TABLE policy_template_rulesets;
DROP TABLE policy_templates;
