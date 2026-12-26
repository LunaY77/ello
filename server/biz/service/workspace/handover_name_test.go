package workspace_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/pkg/constants"
)

func TestHandoverWorktreeResolvesTargetBotByNameCaseInsensitive(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = pair.Close() })

	now := pair.NowISO()
	botDev := constants.MustNewPrefixedID(constants.PrefixBot)
	botRev := constants.MustNewPrefixedID(constants.PrefixBot)
	projID := constants.MustNewPrefixedID(constants.PrefixProject)
	wtID := constants.MustNewPrefixedID(constants.PrefixWorktree)

	for _, b := range []*model.Bot{
		{ID: botDev, Name: "developer", NameKey: "developer", Enabled: 1, CreatedAt: now, UpdatedAt: now},
		{ID: botRev, Name: "reviewer", NameKey: "reviewer", Enabled: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := pair.WriterQuery.Bot.WithContext(ctx).Create(b); err != nil {
			t.Fatalf("seed bot: %v", err)
		}
	}
	defaultBranch := "main"
	if err := pair.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID: projID, Name: "demo", RootPath: filepath.Join(tmp, "repo"),
		HostID: "local", DefaultBranch: &defaultBranch, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := pair.WriterQuery.Worktree.WithContext(ctx).Create(&model.Worktree{
		ID: wtID, ProjectID: projID, Path: filepath.Join(tmp, "repo"), Branch: "feat/demo",
		IsPrimary: 1, OwnerBotID: &botDev, KanbanStatus: "in_progress", SleepState: "active",
		LinkedRefsJSON: "[]", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed worktree: %v", err)
	}

	svc := wssvc.NewService(wssvc.ServiceConfig{DB: pair, WorktreesBaseDir: filepath.Join(tmp, "worktrees")})

	// Handover by "@Reviewer" (mixed case with leading @) resolves to botRev ID.
	res, err := svc.HandoverWorktree(ctx, wtID, "@Reviewer", nil, "keep_current", nil)
	if err != nil {
		t.Fatalf("HandoverWorktree by @name: %v", err)
	}
	if res.TargetBotId != botRev {
		t.Fatalf("TargetBotId = %q, want %q", res.TargetBotId, botRev)
	}
	if res.Worktree == nil || res.Worktree.OwnerBotId == nil || *res.Worktree.OwnerBotId != botRev {
		t.Fatalf("expected worktree.owner_bot_id = %q, got %+v", botRev, res.Worktree)
	}

	// Handover back by pure name "developer".
	res2, err := svc.HandoverWorktree(ctx, wtID, "developer", nil, "keep_current", nil)
	if err != nil {
		t.Fatalf("HandoverWorktree by pure name: %v", err)
	}
	if res2.TargetBotId != botDev {
		t.Fatalf("TargetBotId = %q, want %q", res2.TargetBotId, botDev)
	}
}
