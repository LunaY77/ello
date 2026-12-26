package workspacert_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/workspacert"
	wsports "github.com/LunaY77/ello/server/biz/service/workspacert/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
)

func TestListWorktreePsPureSQLiteFiltersPortsAndAgentVisibility(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = pair.Close() })

	now := pair.Now().UTC()
	nowISO := dal.FormatISO(now)
	oldISO := dal.FormatISO(now.Add(-14 * 24 * time.Hour))

	botA := constants.MustNewPrefixedID(constants.PrefixBot)
	botB := constants.MustNewPrefixedID(constants.PrefixBot)
	projA := constants.MustNewPrefixedID(constants.PrefixProject)
	projB := constants.MustNewPrefixedID(constants.PrefixProject)
	wtActive := constants.MustNewPrefixedID(constants.PrefixWorktree)
	wtStale := constants.MustNewPrefixedID(constants.PrefixWorktree)
	wtOtherProj := constants.MustNewPrefixedID(constants.PrefixWorktree)
	sessActive := constants.MustNewPrefixedID(constants.PrefixSession)
	runActive := constants.MustNewPrefixedID(constants.PrefixRun)

	// Intentionally point worktree paths to non-existent directories to prove
	// ListWorktreePs never scans disk or invokes git.
	fakeRoot := filepath.Join(t.TempDir(), "does-not-exist-on-disk")

	for _, b := range []*model.Bot{
		{ID: botA, Name: "developer", NameKey: "developer", Enabled: 1, CreatedAt: nowISO, UpdatedAt: nowISO},
		{ID: botB, Name: "reviewer", NameKey: "reviewer", Enabled: 1, CreatedAt: nowISO, UpdatedAt: nowISO},
	} {
		if err := pair.WriterQuery.Bot.WithContext(ctx).Create(b); err != nil {
			t.Fatalf("seed bot: %v", err)
		}
	}
	mainBranch := "main"
	for _, p := range []*model.Project{
		{ID: projA, Name: "alpha-app", RootPath: filepath.Join(fakeRoot, "alpha"), HostID: "local", DefaultBranch: &mainBranch, DefaultBotID: &botA, Revision: 1, CreatedAt: nowISO, UpdatedAt: nowISO},
		{ID: projB, Name: "beta-app", RootPath: filepath.Join(fakeRoot, "beta"), HostID: "local", DefaultBranch: &mainBranch, DefaultBotID: &botB, Revision: 1, CreatedAt: nowISO, UpdatedAt: nowISO},
	} {
		if err := pair.WriterQuery.Project.WithContext(ctx).Create(p); err != nil {
			t.Fatalf("seed project: %v", err)
		}
	}
	for _, wt := range []*model.Worktree{
		{ID: wtActive, ProjectID: projA, Path: filepath.Join(fakeRoot, "alpha-wt1"), Branch: "feat/active", IsPrimary: 0, OwnerBotID: &botA, KanbanStatus: "in_progress", SleepState: "active", LinkedRefsJSON: "[]", Revision: 1, CreatedAt: oldISO, UpdatedAt: oldISO},
		{ID: wtStale, ProjectID: projA, Path: filepath.Join(fakeRoot, "alpha-wt2"), Branch: "chore/stale", IsPrimary: 0, OwnerBotID: &botA, KanbanStatus: "done", SleepState: "sleeping", LinkedRefsJSON: "[]", Revision: 1, CreatedAt: oldISO, UpdatedAt: oldISO},
		{ID: wtOtherProj, ProjectID: projB, Path: filepath.Join(fakeRoot, "beta-wt1"), Branch: "feat/beta", IsPrimary: 1, OwnerBotID: &botB, KanbanStatus: "in_progress", SleepState: "active", LinkedRefsJSON: "[]", Revision: 1, CreatedAt: nowISO, UpdatedAt: nowISO},
	} {
		if err := pair.WriterQuery.Worktree.WithContext(ctx).Create(wt); err != nil {
			t.Fatalf("seed worktree: %v", err)
		}
	}
	if err := pair.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID: sessActive, BotID: botA, SessionKind: "project", ProjectID: &projA, WorktreeID: &wtActive,
		HarnessID: "claude", Title: "Active work", Revision: 1, CreatedAt: nowISO, UpdatedAt: nowISO,
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if err := pair.WriterQuery.WorktreeLease.WithContext(ctx).Create(&model.WorktreeLease{
		WorktreeID:      wtActive,
		HolderKey:       "session:" + sessActive,
		HolderSessionID: &sessActive,
		Mode:            "exclusive",
		AcquiredAt:      nowISO,
	}); err != nil {
		t.Fatalf("seed worktree lease: %v", err)
	}
	if err := pair.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID: runActive, SessionID: sessActive, BotID: botA, HarnessID: "claude",
		TriggerKind: "user", Status: "running", CreatedAt: nowISO,
	}); err != nil {
		t.Fatalf("seed run: %v", err)
	}

	svc := workspacert.NewInternalWorktreeService(pair, nil)
	svc.SetPortCacheReader(func(worktreeID string) []wsports.ListeningPort {
		if worktreeID != wtActive {
			return nil
		}
		return []wsports.ListeningPort{{
			Port:        5173,
			Host:        "127.0.0.1",
			PID:         4242,
			ProcessName: "vite",
			URL:         "http://127.0.0.1:5173",
		}}
	})

	// 1. Default active-only operator view returns active worktrees (wtActive + wtOtherProj) and excludes stale wtStale.
	activeRes, err := svc.ListWorktreePs(ctx, workspacert.WorktreePsInput{Limit: 20})
	if err != nil {
		t.Fatalf("ListWorktreePs active: %v", err)
	}
	if activeRes.Total != 2 || len(activeRes.Items) != 2 {
		t.Fatalf("expected 2 active worktrees, got total=%d len=%d", activeRes.Total, len(activeRes.Items))
	}
	foundActive := false
	for _, it := range activeRes.Items {
		if it.WorktreeID == wtStale {
			t.Fatal("stale worktree should be hidden unless all=true")
		}
		if it.WorktreeID == wtActive {
			foundActive = true
			if len(it.ActiveLeases) != 1 || len(it.ActiveSessions) != 1 || !it.ActiveSessions[0].HasActiveRun || len(it.ListeningPorts) != 1 || it.ListeningPorts[0].Port != 5173 {
				t.Fatalf("unexpected active worktree details: %+v", it)
			}
			if it.OwnerBotName == nil || *it.OwnerBotName != "developer" {
				t.Fatalf("expected owner_bot_name=developer, got %v", it.OwnerBotName)
			}
		}
	}
	if !foundActive {
		t.Fatal("expected wtActive in active results")
	}

	// 2. all=true + project name filter returns both active and stale alpha-app worktrees.
	allAlpha, err := svc.ListWorktreePs(ctx, workspacert.WorktreePsInput{Project: "alpha-app", All: true, Limit: 20})
	if err != nil {
		t.Fatalf("ListWorktreePs all alpha-app: %v", err)
	}
	if allAlpha.Total != 2 || len(allAlpha.Items) != 2 {
		t.Fatalf("expected 2 alpha-app worktrees with all=true, got total=%d len=%d", allAlpha.Total, len(allAlpha.Items))
	}

	// 3. RoleAgentRun visibility restricts Bot A strictly to alpha-app (never leaks beta-app).
	agentRes, err := svc.ListWorktreePs(ctx, workspacert.WorktreePsInput{
		All:   true,
		Limit: 20,
		Scope: &workspacert.InternalWorktreeScope{BotID: botA},
	})
	if err != nil {
		t.Fatalf("ListWorktreePs agent scope: %v", err)
	}
	if len(agentRes.Items) != 2 {
		t.Fatalf("expected 2 worktrees visible to botA, got %d", len(agentRes.Items))
	}
	for _, it := range agentRes.Items {
		if it.ProjectID != projA {
			t.Fatalf("agent scope leaked unauthorized project %s", it.ProjectID)
		}
	}
}
