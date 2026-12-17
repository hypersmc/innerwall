package store

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/nolateral/nolateral/internal/compiler"
	"github.com/nolateral/nolateral/internal/policy"
	"github.com/nolateral/nolateral/internal/store/db"
)

// PreviewTemplates reads a consistent snapshot without acquiring the render
// lock or calling SaveEffective. PostgreSQL also prohibits writes in this tx.
func (s *Store) PreviewTemplates(ctx context.Context) (*compiler.TemplatePreview, error) {
	var result *compiler.TemplatePreview
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		rt := &renderTx{q: db.New(tx)}
		in, err := rt.LoadInputs(ctx)
		if err != nil { return err }
		prev, err := rt.LoadEffective(ctx)
		if err != nil { return err }
		rows, err := tx.Query(ctx, templateSelect+" ORDER BY t.id")
		if err != nil { return err }
		defer rows.Close()
		var templates []policy.Template
		for rows.Next() {
			t, err := scanTemplate(rows)
			if err != nil { return err }
			templates = append(templates, t)
		}
		if err := rows.Err(); err != nil { return err }
		result = compiler.PreviewTemplates(in, prev, templates)
		return nil
	})
	return result, err
}
