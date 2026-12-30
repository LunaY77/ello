package memory_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/pkg/constants"
)

func TestMemoryMaintenanceFrontmatterAndExplicitParamForwarding(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "mem_maint.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	projID := constants.MustNewPrefixedID(constants.PrefixProject)
	if err := db.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID: botID, Name: "MaintBot", NameKey: "maintbot",
		DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := db.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID: projID, Name: "MaintProj", RootPath: tmp, HostID: "local",
		NestedReposJSON: "[]", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}

	svc, err := memory.NewService(db, tmp, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	ownerCaller := memory.WriteCaller{}

	// 1. Embedded YAML frontmatter `maintenance: manual` is parsed and persisted on raw content write.
	rawWithFrontmatter := "---\ndescription: Release freeze rules\ntype: feedback\nmaintenance: manual\n---\n\nNever deploy on Friday.\n"
	if _, err := svc.InternalWriteWithOptions(ctx, botID, nil, "release-freeze", rawWithFrontmatter, nil, "bot", ownerCaller, memory.InternalWriteOptions{}); err != nil {
		t.Fatalf("InternalWriteWithOptions frontmatter: %v", err)
	}
	gotFM, err := svc.GetBotTopic(ctx, botID, "release-freeze")
	if err != nil {
		t.Fatalf("GetBotTopic release-freeze: %v", err)
	}
	if gotFM.Maintenance != memory.MaintenanceManual || gotFM.Type != memory.TypeFeedback || gotFM.Description != "Release freeze rules" {
		t.Fatalf("frontmatter metadata not preserved: maint=%q type=%q desc=%q", gotFM.Maintenance, gotFM.Type, gotFM.Description)
	}

	// 2. Explicit Maintenance parameter overrides frontmatter on project memory raw content write.
	manual := memory.MaintenanceManual
	if _, err := svc.InternalWriteWithOptions(ctx, "", &projID, "arch-invariants", "---\ndescription: Arch\ntype: project\nmaintenance: auto\n---\n\nKeep layers acyclic.\n", nil, "project", ownerCaller, memory.InternalWriteOptions{
		Maintenance: &manual,
	}); err != nil {
		t.Fatalf("InternalWriteWithOptions explicit override: %v", err)
	}
	gotProj, err := svc.GetProjectTopic(ctx, projID, "arch-invariants")
	if err != nil {
		t.Fatalf("GetProjectTopic arch-invariants: %v", err)
	}
	if gotProj.Maintenance != memory.MaintenanceManual {
		t.Fatalf("explicit maintenance override failed: got %q, want manual", gotProj.Maintenance)
	}

	// 3. Subsequent raw content write without maintenance preserves existing maintenance=manual.
	if _, err := svc.InternalWriteWithOptions(ctx, botID, nil, "release-freeze", "Updated body without frontmatter.", nil, "bot", ownerCaller, memory.InternalWriteOptions{}); err != nil {
		t.Fatalf("InternalWriteWithOptions preserve: %v", err)
	}
	gotPreserved, err := svc.GetBotTopic(ctx, botID, "release-freeze")
	if err != nil {
		t.Fatalf("GetBotTopic preserved: %v", err)
	}
	if gotPreserved.Maintenance != memory.MaintenanceManual {
		t.Fatalf("expected existing maintenance=manual preserved, got %q", gotPreserved.Maintenance)
	}
}
