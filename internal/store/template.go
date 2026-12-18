package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/nolateral/nolateral/internal/policy"
)

// Template reads use a single statement so membership and version share a snapshot.
const templateSelect = `SELECT t.id, t.name, t.description, t.version, t.created_at, t.updated_at, t.draft_rules,
 ARRAY(SELECT ruleset_id FROM policy_template_rulesets WHERE template_id=t.id ORDER BY ruleset_id),
 ARRAY(SELECT workload_id FROM policy_template_draft_assignments WHERE template_id=t.id ORDER BY workload_id)
 FROM policy_templates t WHERE t.region_id='default'`

func scanTemplate(row pgx.Row) (policy.Template, error) {
	var t policy.Template
	var raw []byte
	if err := row.Scan(&t.ID, &t.Name, &t.Description, &t.Version, &t.CreatedAt, &t.UpdatedAt, &raw, &t.RulesetIDs, &t.WorkloadIDs); err != nil {
		return t, err
	}
	return t, json.Unmarshal(raw, &t.DraftRules)
}

func (s *Store) GetTemplate(ctx context.Context, id uuid.UUID) (*policy.Template, error) {
	t, err := scanTemplate(s.pool.QueryRow(ctx, templateSelect+" AND t.id=$1", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, policy.ErrTemplateUnknown
	}
	if err != nil {
		return nil, fmt.Errorf("store: reading template: %w", err)
	}
	return &t, nil
}

func (s *Store) ListTemplates(ctx context.Context) ([]policy.Template, error) {
	rows, err := s.pool.Query(ctx, templateSelect+" ORDER BY t.name, t.id")
	if err != nil {
		return nil, fmt.Errorf("store: listing templates: %w", err)
	}
	defer rows.Close()
	out := make([]policy.Template, 0)
	for rows.Next() {
		t, err := scanTemplate(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scanning template: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func templateWriteError(err error) error {
	if isPgCode(err, pgUniqueViolation) {
		return fmt.Errorf("%w: template", policy.ErrDuplicateName)
	}
	if isPgCode(err, pgForeignKeyViolation) {
		return fmt.Errorf("%w: missing template reference", policy.ErrInvalidTemplate)
	}
	return fmt.Errorf("store: writing template: %w", err)
}

func replaceTemplateMembers(ctx context.Context, tx pgx.Tx, t *policy.Template) error {
	if _, err := tx.Exec(ctx, "DELETE FROM policy_template_rulesets WHERE template_id=$1 AND NOT (ruleset_id = ANY($2::uuid[]))", t.ID, append([]uuid.UUID{}, t.RulesetIDs...)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "DELETE FROM policy_template_draft_assignments WHERE template_id=$1 AND NOT (workload_id = ANY($2::uuid[]))", t.ID, append([]uuid.UUID{}, t.WorkloadIDs...)); err != nil {
		return err
	}
	for _, id := range t.RulesetIDs {
		if _, err := tx.Exec(ctx, "INSERT INTO policy_template_rulesets(template_id,ruleset_id) VALUES($1,$2) ON CONFLICT DO NOTHING", t.ID, id); err != nil {
			return err
		}
	}
	for _, id := range t.WorkloadIDs {
		if _, err := tx.Exec(ctx, "INSERT INTO policy_template_draft_assignments(template_id,workload_id) VALUES($1,$2) ON CONFLICT DO NOTHING", t.ID, id); err != nil {
			return err
		}
	}
	return nil
}

// Draft target references are validated in the same transaction. They are
// independent of ruleset assignments and cannot broaden their scope.
func checkDraftTargets(ctx context.Context, tx pgx.Tx, rules []policy.DraftFlowRule) error {
	seen := make(map[uuid.UUID]bool)
	for _, rule := range rules {
		if seen[rule.WorkloadID] {
			continue
		}
		seen[rule.WorkloadID] = true
		var id uuid.UUID
		err := tx.QueryRow(ctx, "SELECT id FROM workloads WHERE id=$1 AND region_id='default' FOR KEY SHARE", rule.WorkloadID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return policy.ErrInvalidTemplate
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) CreateTemplate(ctx context.Context, t *policy.Template) error {
	if t == nil {
		return policy.ErrInvalidTemplate
	}
	next := *t
	rules, err := policy.NormalizeDraftRules(t.DraftRules)
	if err != nil {
		return err
	}
	if rules == nil {
		rules = []policy.DraftFlowRule{}
	}
	next.DraftRules = rules
	if err := policy.ValidateTemplate(&next); err != nil {
		return err
	}
	raw, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := checkDraftTargets(ctx, tx, rules); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO policy_templates(id,name,description,draft_rules) VALUES($1,$2,$3,$4)
 RETURNING version,created_at,updated_at`, t.ID, t.Name, t.Description, raw).Scan(&next.Version, &next.CreatedAt, &next.UpdatedAt); err != nil {
			return err
		}
		return replaceTemplateMembers(ctx, tx, t)
	})
	if err != nil {
		return templateWriteError(err)
	}
	*t = next
	return nil
}

// UpdateTemplate requires an exact version; stale writes never replace membership.
func (s *Store) UpdateTemplate(ctx context.Context, t *policy.Template, expect string) error {
	if t == nil {
		return policy.ErrInvalidTemplate
	}
	next := *t
	rules, err := policy.NormalizeDraftRules(t.DraftRules)
	if err != nil {
		return err
	}
	next.DraftRules = rules
	if err := policy.ValidateTemplate(&next); err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var version int64
		var previous []byte
		err := tx.QueryRow(ctx, "SELECT version,draft_rules FROM policy_templates WHERE id=$1 AND region_id='default' FOR UPDATE", t.ID).Scan(&version, &previous)
		if errors.Is(err, pgx.ErrNoRows) {
			return policy.ErrTemplateUnknown
		}
		if err != nil {
			return err
		}
		if expect != policy.FormatVersion(version) {
			return &policy.VersionMismatchError{Current: policy.FormatVersion(version)}
		}
		raw := previous
		if rules == nil {
			// Old clients omit draft_rules. Preserve the existing collection.
			if err := json.Unmarshal(previous, &next.DraftRules); err != nil {
				return err
			}
		} else {
			if err := checkDraftTargets(ctx, tx, rules); err != nil {
				return err
			}
			encoded, err := json.Marshal(rules)
			if err != nil {
				return err
			}
			raw = encoded
		}
		if err := tx.QueryRow(ctx, `UPDATE policy_templates SET name=$2,description=$3,draft_rules=$4,version=version+1,updated_at=now()
 WHERE id=$1 RETURNING version,created_at,updated_at`, t.ID, t.Name, t.Description, raw).Scan(&next.Version, &next.CreatedAt, &next.UpdatedAt); err != nil {
			return err
		}
		return replaceTemplateMembers(ctx, tx, t)
	})
	if err != nil {
		return templateWriteError(err)
	}
	*t = next
	return nil
}

// DeleteTemplate refuses assigned templates and requires an exact version.
func (s *Store) DeleteTemplate(ctx context.Context, id uuid.UUID, expect string) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var version int64
		err := tx.QueryRow(ctx, "SELECT version FROM policy_templates WHERE id=$1 AND region_id='default' FOR UPDATE", id).Scan(&version)
		if errors.Is(err, pgx.ErrNoRows) {
			return policy.ErrTemplateUnknown
		}
		if err != nil {
			return err
		}
		if expect != policy.FormatVersion(version) {
			return &policy.VersionMismatchError{Current: policy.FormatVersion(version)}
		}
		_, err = tx.Exec(ctx, "DELETE FROM policy_templates WHERE id=$1", id)
		return err
	})
	if isPgCode(err, pgForeignKeyViolation) {
		return policy.ErrInUse
	}
	return err
}
