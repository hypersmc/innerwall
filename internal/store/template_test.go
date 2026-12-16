package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/nolateral/nolateral/internal/compiler"
	"github.com/nolateral/nolateral/internal/policy"
	"github.com/nolateral/nolateral/internal/storetest"
)

func TestTemplateDraftLifecycle(t *testing.T) {
	ctx := context.Background()
	s := storetest.Open(t)
	id := enrollWorkload(t, s)
	eng := &compiler.Engine{Store: s}
	if _, err := eng.Render(ctx); err != nil {
		t.Fatal(err)
	}
	before, err := s.GetWorkloadPolicy(ctx, id)
	if err != nil || before == nil {
		t.Fatalf("initial policy: %v %v", before, err)
	}
	a := &policy.Template{ID: uuid.New(), Name: "baseline", WorkloadIDs: []uuid.UUID{id.UUID()}}
	b := &policy.Template{ID: uuid.New(), Name: "additional", WorkloadIDs: []uuid.UUID{id.UUID()}}
	for _, draft := range []*policy.Template{a, b} {
		if err := s.CreateTemplate(ctx, draft); err != nil {
			t.Fatal(err)
		}
	}
	preview, err := s.PreviewTemplates(ctx)
	if err != nil || len(preview.Assigned) != 1 || len(preview.Diffs) != 0 { t.Fatalf("preview: %v %v", preview, err) }
	all, err := s.ListTemplates(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("templates: %v %v", all, err)
	}
	got, err := s.GetTemplate(ctx, a.ID)
	if err != nil || got.Version != 1 || len(got.WorkloadIDs) != 1 || got.WorkloadIDs[0] != id.UUID() {
		t.Fatalf("round trip: %v %v", got, err)
	}
	if err := s.DeleteTemplate(ctx, a.ID, policy.FormatVersion(a.Version)); !errors.Is(err, policy.ErrInUse) {
		t.Fatalf("assigned delete: %v", err)
	}
	stale := *got
	a.Description = "updated"
	if err := s.UpdateTemplate(ctx, a, policy.FormatVersion(got.Version)); err != nil {
		t.Fatal(err)
	}
	updatedPreview, err := s.PreviewTemplates(ctx)
	if err != nil || updatedPreview.StateVersion == preview.StateVersion { t.Fatalf("preview revision did not change: %v %v", updatedPreview, err) }
	if err := s.UpdateTemplate(ctx, &stale, policy.FormatVersion(stale.Version)); err == nil {
		t.Fatal("stale update accepted")
	}
	bad := *a
	bad.WorkloadIDs = []uuid.UUID{uuid.New()}
	if err := s.UpdateTemplate(ctx, &bad, policy.FormatVersion(a.Version)); !errors.Is(err, policy.ErrInvalidTemplate) {
		t.Fatalf("missing reference: %v", err)
	}
	got, err = s.GetTemplate(ctx, a.ID)
	if err != nil || got.Version != a.Version || got.Description != "updated" || len(got.WorkloadIDs) != 1 || got.WorkloadIDs[0] != id.UUID() {
		t.Fatalf("rollback: %v %v", got, err)
	}
	a.WorkloadIDs = nil
	if err := s.UpdateTemplate(ctx, a, policy.FormatVersion(a.Version)); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTemplate(ctx, a.ID, policy.FormatVersion(a.Version)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetTemplate(ctx, a.ID); !errors.Is(err, policy.ErrTemplateUnknown) {
		t.Fatalf("deleted template: %v", err)
	}
	rep, err := eng.Render(ctx)
	if err != nil || len(rep.Changed) != 0 {
		t.Fatalf("draft changed desired state: %v %v", rep, err)
	}
	after, err := s.GetWorkloadPolicy(ctx, id)
	if err != nil || after == nil || after.GetVersion() != before.GetVersion() {
		t.Fatalf("desired revision changed: %v %v", after, err)
	}
}
