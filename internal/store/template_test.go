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

func TestFlowProposalPersistenceIsolatedFromDesiredPolicy(t *testing.T) {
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
	draft := &policy.Template{ID: uuid.New(), Name: "Flow review", DraftRules: []policy.DraftFlowRule{
		{WorkloadID: id.UUID(), Direction: "inbound", Action: "allow", RemoteCIDR: "192.0.2.4/32", Protocol: "tcp", Port: 443},
		{WorkloadID: id.UUID(), Direction: "outbound", Action: "block", RemoteCIDR: "2001:0db8::1/128", Protocol: "udp", Port: 53},
	}}
	if err := s.CreateTemplate(ctx, draft); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTemplate(ctx, draft.ID)
	if err != nil || len(got.DraftRules) != 2 || got.DraftRules[0].ID == uuid.Nil || got.DraftRules[1].RemoteCIDR != "2001:db8::1/128" || len(got.WorkloadIDs) != 0 {
		t.Fatalf("round trip: %v %v", got, err)
	}
	preview, err := s.PreviewTemplates(ctx)
	if err != nil || len(preview.Diffs) != 0 || len(preview.Warnings) != 1 {
		t.Fatalf("proposal must not render: %v %v", preview, err)
	}
	oldVersion := policy.FormatVersion(got.Version)
	ruleID := got.DraftRules[0].ID
	legacy := &policy.Template{ID: draft.ID, Name: "Renamed"}
	if err := s.UpdateTemplate(ctx, legacy, oldVersion); err != nil || len(legacy.DraftRules) != 2 {
		t.Fatalf("omitted proposals must survive: %v %v", legacy, err)
	}
	got.DraftRules[0].Action = "block"
	if err := s.UpdateTemplate(ctx, got, oldVersion); err == nil {
		t.Fatal("stale edit accepted")
	}
	got, err = s.GetTemplate(ctx, draft.ID)
	if err != nil { t.Fatal(err) }
	got.DraftRules[0].Action = "block"
	got.DraftRules = got.DraftRules[:1]
	if err := s.UpdateTemplate(ctx, got, policy.FormatVersion(got.Version)); err != nil {
		t.Fatal(err)
	}
	if len(got.DraftRules) != 1 || got.DraftRules[0].ID != ruleID {
		t.Fatalf("lost proposal identity: %v", got)
	}
	bad := *got
	bad.DraftRules = append([]policy.DraftFlowRule{}, got.DraftRules...)
	bad.DraftRules[0].RemoteCIDR = "192.0.2.4/24"
	if err := s.UpdateTemplate(ctx, &bad, policy.FormatVersion(got.Version)); err != nil || bad.DraftRules[0].RemoteCIDR != "192.0.2.0/24" {
		t.Fatalf("CIDR proposal not canonicalized: %v %v", bad, err)
	}
	saved := bad
	got = &saved
	bad = *got
	bad.DraftRules = append([]policy.DraftFlowRule{}, got.DraftRules...)
	bad.DraftRules[0].RemoteCIDR = "192.0.2.4/33"
	if err := s.UpdateTemplate(ctx, &bad, policy.FormatVersion(got.Version)); !errors.Is(err, policy.ErrInvalidTemplate) {
		t.Fatalf("invalid prefix accepted: %v", err)
	}
	bad.DraftRules[0].RemoteCIDR = "192.0.2.4/32"
	bad.DraftRules[0].Port = 0
	if err := s.UpdateTemplate(ctx, &bad, policy.FormatVersion(got.Version)); !errors.Is(err, policy.ErrInvalidTemplate) {
		t.Fatalf("invalid port accepted: %v", err)
	}
	bad.DraftRules[0].Port = 443
	bad.DraftRules[0].WorkloadID = uuid.New()
	if err := s.UpdateTemplate(ctx, &bad, policy.FormatVersion(got.Version)); !errors.Is(err, policy.ErrInvalidTemplate) {
		t.Fatalf("missing workload accepted: %v", err)
	}
	got, err = s.GetTemplate(ctx, draft.ID)
	if err != nil || got.DraftRules[0].Action != "block" || got.DraftRules[0].Port != 443 {
		t.Fatalf("invalid edit changed draft: %v %v", got, err)
	}
	got.DraftRules = []policy.DraftFlowRule{}
	if err := s.UpdateTemplate(ctx, got, policy.FormatVersion(got.Version)); err != nil {
		t.Fatal(err)
	}
	empty, err := s.GetTemplate(ctx, draft.ID)
	if err != nil || len(empty.DraftRules) != 0 {
		t.Fatalf("explicit empty collection did not clear drafts: %v %v", empty, err)
	}
	if rep, err := eng.Render(ctx); err != nil || len(rep.Changed) != 0 {
		t.Fatalf("drafts changed live desired state: %v %v", rep, err)
	}
	after, err := s.GetWorkloadPolicy(ctx, id)
	if err != nil || after == nil || after.GetVersion() != before.GetVersion() {
		t.Fatalf("desired revision changed: %v %v", after, err)
	}
}
