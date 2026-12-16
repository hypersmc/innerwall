package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/nolateral/nolateral/internal/policy"
)

// Template reads use a single statement so membership and version share a snapshot.
const templateSelect = `SELECT t.id, t.name, t.description, t.version, t.created_at, t.updated_at,
 ARRAY(SELECT ruleset_id FROM policy_template_rulesets WHERE template_id=t.id ORDER BY ruleset_id),
 ARRAY(SELECT workload_id FROM policy_template_draft_assignments WHERE template_id=t.id ORDER BY workload_id)
 FROM policy_templates t WHERE t.region_id='default'`

func scanTemplate(row pgx.Row) (policy.Template, error) {
	var t policy.Template
	err := row.Scan(&t.ID, &t.Name, &t.Description, &t.Version, &t.CreatedAt, &t.UpdatedAt, &t.RulesetIDs, &t.WorkloadIDs)
	return t, err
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
	if _, err := tx.Exec(ctx, "DELETE FROM policy_template_rulesets WHERE template_id=$1", t.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "DELETE FROM policy_template_draft_assignments WHERE template_id=$1", t.ID); err != nil {
		return err
	}
	for _, id := range t.RulesetIDs {
		if _, err := tx.Exec(ctx, "INSERT INTO policy_template_rulesets(template_id,ruleset_id) VALUES($1,$2)", t.ID, id); err != nil {
			return err
		}
	}
	for _, id := range t.WorkloadIDs {
		if _, err := tx.Exec(ctx, "INSERT INTO policy_template_draft_assignments(template_id,workload_id) VALUES($1,$2)", t.ID, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) CreateTemplate(ctx context.Context, t *policy.Template) error {
	if err := policy.ValidateTemplate(t); err != nil {
		return err
	}
	next := *t
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO policy_templates(id,name,description) VALUES($1,$2,$3)
 RETURNING version,created_at,updated_at`, t.ID, t.Name, t.Description).Scan(&next.Version, &next.CreatedAt, &next.UpdatedAt); err != nil {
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
	if err := policy.ValidateTemplate(t); err != nil {
		return err
	}
	next := *t
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var version int64
		err := tx.QueryRow(ctx, "SELECT version FROM policy_templates WHERE id=$1 AND region_id='default' FOR UPDATE", t.ID).Scan(&version)
		if errors.Is(err, pgx.ErrNoRows) {
			return policy.ErrTemplateUnknown
		}
		if err != nil {
			return err
		}
		if expect != policy.FormatVersion(version) {
			return &policy.VersionMismatchError{Current: policy.FormatVersion(version)}
		}
		if err := tx.QueryRow(ctx, `UPDATE policy_templates SET name=$2,description=$3,version=version+1,updated_at=now()
 WHERE id=$1 RETURNING version,created_at,updated_at`, t.ID, t.Name, t.Description).Scan(&next.Version, &next.CreatedAt, &next.UpdatedAt); err != nil {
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
