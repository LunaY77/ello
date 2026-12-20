package workspacert_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
)

func TestListVisibleProjectsScopingAndPagination(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{
		Path: filepath.Join(t.TempDir(), "projects.db"),
	})
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = pair.Close() })

	now := pair.NowISO()
	for _, b := range []*model.Bot{
		{ID: "bot_bound", Name: "bound", NameKey: "bound", Role: "r", DefaultHarnessID: "native", DefaultEffort: "medium", DefaultPermissionMode: "accept_edits", CreatedAt: now, UpdatedAt: now},
		{ID: "bot_unbound", Name: "unbound", NameKey: "unbound", Role: "r", DefaultHarnessID: "native", DefaultEffort: "medium", DefaultPermissionMode: "accept_edits", CreatedAt: now, UpdatedAt: now},
	} {
		if err := pair.WriterQuery.Bot.WithContext(ctx).Create(b); err != nil {
			t.Fatalf("seed bot %s: %v", b.ID, err)
		}
	}

	defBot := "bot_bound"
	archived := now
	projects := []*model.Project{
		{ID: "proj_1", Name: "alpha", RootPath: t.TempDir(), HostID: "local", Revision: 1, CreatedAt: now, UpdatedAt: "2026-12-21T00:00:03Z"},
		{ID: "proj_2", Name: "beta", RootPath: t.TempDir(), HostID: "local", DefaultBotID: &defBot, Revision: 1, CreatedAt: now, UpdatedAt: "2026-12-21T00:00:02Z"},
		{ID: "proj_3", Name: "gamma", RootPath: t.TempDir(), HostID: "local", Revision: 1, CreatedAt: now, UpdatedAt: "2026-12-21T00:00:01Z"},
		{ID: "proj_arch", Name: "archived", RootPath: t.TempDir(), HostID: "local", Revision: 1, CreatedAt: now, UpdatedAt: "2026-12-21T00:00:04Z", ArchivedAt: &archived},
	}
	for _, p := range projects {
		if err := pair.WriterQuery.Project.WithContext(ctx).Create(p); err != nil {
			t.Fatalf("seed project %s: %v", p.ID, err)
		}
	}
	if err := pair.WriterQuery.BotProject.WithContext(ctx).Create(&model.BotProject{
		BotID:      "bot_bound",
		ProjectID:  "proj_1",
		AccessRole: "readonly",
		CreatedAt:  now,
	}); err != nil {
		t.Fatalf("seed bot_project: %v", err)
	}

	svc := wsrt.NewInternalWorktreeService(pair, nil)

	// 1. Session bound to a single project returns only that project with grant access_role.
	boundRes, err := svc.ListVisibleProjects(ctx, wsrt.InternalWorktreeScope{
		BotID:     "bot_bound",
		ProjectID: "proj_1",
	}, "", 10)
	if err != nil {
		t.Fatalf("ListVisibleProjects bound: %v", err)
	}
	if len(boundRes.Items) != 1 || boundRes.Items[0].ID != "proj_1" || boundRes.Items[0].AccessRole != "readonly" {
		t.Fatalf("unexpected bound project list: %+v", boundRes.Items)
	}

	// 2. Unbound session for bot with explicit grant + default_bot_id sees proj_1 & proj_2 only.
	grantedRes, err := svc.ListVisibleProjects(ctx, wsrt.InternalWorktreeScope{
		BotID: "bot_bound",
	}, "", 10)
	if err != nil {
		t.Fatalf("ListVisibleProjects granted: %v", err)
	}
	if len(grantedRes.Items) != 2 || grantedRes.Items[0].ID != "proj_1" || grantedRes.Items[1].ID != "proj_2" {
		t.Fatalf("expected proj_1 + proj_2 for bot_bound, got %+v", grantedRes.Items)
	}

	// 3. Unbound bot with no explicit bindings sees all 3 unarchived projects (excludes archived), paginated cleanly.
	page1, err := svc.ListVisibleProjects(ctx, wsrt.InternalWorktreeScope{
		BotID: "bot_unbound",
	}, "", 2)
	if err != nil {
		t.Fatalf("ListVisibleProjects page1: %v", err)
	}
	if !page1.HasMore || page1.NextCursor == nil || len(page1.Items) != 2 {
		t.Fatalf("expected 2 items + hasMore on page1, got %+v", page1)
	}
	page2, err := svc.ListVisibleProjects(ctx, wsrt.InternalWorktreeScope{
		BotID: "bot_unbound",
	}, *page1.NextCursor, 2)
	if err != nil {
		t.Fatalf("ListVisibleProjects page2: %v", err)
	}
	if page2.HasMore || len(page2.Items) != 1 || page2.Items[0].ID != "proj_3" {
		t.Fatalf("expected remaining proj_3 on page2, got %+v", page2)
	}
}
