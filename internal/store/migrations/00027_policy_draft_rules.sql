-- Persist controller-side flow proposals only; no live policy references.
-- +goose Up
ALTER TABLE policy_templates ADD COLUMN draft_rules jsonb NOT NULL DEFAULT '[]'::jsonb
    CHECK (jsonb_typeof(draft_rules) = 'array');

-- +goose Down
ALTER TABLE policy_templates DROP COLUMN draft_rules;
