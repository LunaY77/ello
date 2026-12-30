package swarm_test

import (
	"context"
	"errors"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestSpawnWorktreeLeaseConflictZeroOrphanSessions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openSwarmTestDB(t)
	sched := &stubSwarmScheduler{}

	lead := seedSwarmActor(t, db, "LeadAtomic")
	workerA := seedSwarmActor(t, db, "WorkerAtomicA")
	workerB := seedSwarmActor(t, db, "WorkerAtomicB")

	now := db.NowISO()
	projID := constants.MustNewPrefixedID(constants.PrefixProject)
	wtID := constants.MustNewPrefixedID(constants.PrefixWorktree)
	if err := db.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID: projID, Name: "AtomicProj", RootPath: t.TempDir(), HostID: "local",
		NestedReposJSON: "[]", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterQuery.Worktree.WithContext(ctx).Create(&model.Worktree{
		ID: wtID, ProjectID: projID, Path: t.TempDir(), Branch: "feat/atomic",
		KanbanStatus: "in_progress", SleepState: "active", LinkedRefsJSON: "[]",
		Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed worktree: %v", err)
	}

	svc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	// First spawn acquires the exclusive worktree lease cleanly.
	first, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:           workerA.BotName,
			Title:        "First Exclusive Owner",
			WorktreeID:   &wtID,
			WorktreeMode: "existing_exclusive",
		},
		DispatchRun: false,
	})
	if err != nil {
		t.Fatalf("first Spawn: %v", err)
	}

	sessionsBefore, err := db.ReaderQuery.Session.WithContext(ctx).Count()
	if err != nil {
		t.Fatalf("count sessions before: %v", err)
	}
	tasksBefore, err := db.ReaderQuery.DelegationTask.WithContext(ctx).Count()
	if err != nil {
		t.Fatalf("count tasks before: %v", err)
	}
	dispatchesBefore, err := db.ReaderQuery.DelegationDispatch.WithContext(ctx).Count()
	if err != nil {
		t.Fatalf("count dispatches before: %v", err)
	}

	// Second spawn requesting the same exclusive worktree MUST fail with 409 and roll back atomically.
	_, err = svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:           workerB.BotName,
			Title:        "Conflicting Exclusive Spawn",
			WorktreeID:   &wtID,
			WorktreeMode: "existing_exclusive",
		},
		DispatchRun: false,
	})
	if !errors.Is(err, errno.Conflict) {
		t.Fatalf("conflicting exclusive Spawn error = %v, want errno.Conflict (409)", err)
	}

	sessionsAfter, _ := db.ReaderQuery.Session.WithContext(ctx).Count()
	tasksAfter, _ := db.ReaderQuery.DelegationTask.WithContext(ctx).Count()
	dispatchesAfter, _ := db.ReaderQuery.DelegationDispatch.WithContext(ctx).Count()
	if sessionsAfter != sessionsBefore {
		t.Fatalf("409 lease conflict left orphan session(s): before=%d after=%d", sessionsBefore, sessionsAfter)
	}
	if tasksAfter != tasksBefore {
		t.Fatalf("409 lease conflict left orphan delegation_task(s): before=%d after=%d", tasksBefore, tasksAfter)
	}
	if dispatchesAfter != dispatchesBefore {
		t.Fatalf("409 lease conflict left orphan delegation_dispatch(s): before=%d after=%d", dispatchesBefore, dispatchesAfter)
	}

	// Verify the first task and lease remain intact.
	firstList, err := svc.ListTasks(ctx, swarm.ListSwarmTasksInput{SwarmID: first.Task.SwarmID, Limit: 10})
	if err != nil || len(firstList.Items) != 1 || firstList.Items[0].Status != first.Task.Status {
		t.Fatalf("first task corrupted after conflicting spawn: %+v err=%v", firstList, err)
	}
}

func TestTerminalSwarmTaskPreservesStatusAndCountsPendingChildAsks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openSwarmTestDB(t)
	sched := &stubSwarmScheduler{}

	lead := seedSwarmActor(t, db, "LeadTerm")
	worker := seedSwarmActor(t, db, "WorkerTerm")

	svc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	spawned, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:    worker.BotName,
			Title: "一级委派任务",
		},
		DispatchRun: false,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	// Complete the level-1 task (terminal state).
	summary := "一级交付已完成"
	completed, err := svc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          spawned.Task.ID,
		DispatchID:      spawned.Dispatch.ID,
		CallerSessionID: spawned.Target.SessionID,
		CallerBotID:     worker.BotID,
		Status:          swarm.SwarmTaskCompleted,
		Summary:         &summary,
	})
	if err != nil || completed.Task.Status != swarm.SwarmTaskCompleted {
		t.Fatalf("Complete: %+v err=%v", completed, err)
	}

	// Seed a depth=2 child session underneath the level-1 worker session with a pending choice ask.
	now := db.NowISO()
	grandchildSessID := constants.MustNewPrefixedID(constants.PrefixSession)
	if err := db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID:              grandchildSessID,
		SessionKind:     "delegation",
		BotID:           worker.BotID,
		ParentSessionID: &spawned.Target.SessionID,
		HarnessID:       "native",
		Title:           "Depth-2 Grandchild",
		Revision:        1,
		CreatedAt:       now,
		UpdatedAt:       now,
	}); err != nil {
		t.Fatalf("seed grandchild session: %v", err)
	}
	inbID := constants.MustNewPrefixedID(constants.PrefixInboxItem)
	if err := db.WriterQuery.InboxItem.WithContext(ctx).Create(&model.InboxItem{
		ID:          inbID,
		Kind:        "choice",
		BotID:       worker.BotID,
		SessionID:   &grandchildSessID,
		Title:       "二级子任务需要确认",
		PayloadJSON: `{"question":"二级子任务需要确认"}`,
		State:       "pending",
		Revision:    1,
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("seed grandchild pending choice ask: %v", err)
	}

	// Task status remains terminal completed while pending_child_asks_count reports 1.
	page, err := svc.ListTasks(ctx, swarm.ListSwarmTasksInput{SwarmID: spawned.Task.SwarmID, Limit: 20})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("ListTasks: %+v err=%v", page, err)
	}
	if page.Items[0].Status != swarm.SwarmTaskCompleted {
		t.Fatalf("terminal task status = %q, want completed", page.Items[0].Status)
	}
	if page.Items[0].PendingChildAsksCount != 1 {
		t.Fatalf("ListTasks pending_child_asks_count = %d, want 1", page.Items[0].PendingChildAsksCount)
	}
}
