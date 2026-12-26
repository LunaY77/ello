package orchestrate_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type stubRunCanceller struct {
	mu       sync.Mutex
	calls    []string
	retValue bool
	retErr   error
}

func (c *stubRunCanceller) CancelDispatchRun(_ context.Context, sessionID, dispatchID, _ string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, sessionID+":"+dispatchID)
	return c.retValue, c.retErr
}

func TestDelegateDispatchHeaderIncludesFromSessionID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	sched := newStubScheduler()

	coord := seedBotAndSession(t, db, "lead-hdr", "native", nil, nil)
	worker := seedBotAndSession(t, db, "worker-hdr", "native", nil, nil)

	swarmSvc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}
	spawned, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		DispatchRun:          true,
		Spec: swarm.SpawnSpec{
			To:    worker.BotID,
			Title: "Header check",
		},
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	sched.mu.Lock()
	defer sched.mu.Unlock()
	if len(sched.submissions) != 1 {
		t.Fatalf("expected 1 dispatch submission, got %d", len(sched.submissions))
	}
	firstLine := strings.SplitN(sched.submissions[0].Text, "\n", 2)[0]
	wantPrefix := "[delegate] task_id=" + spawned.Task.ID +
		" dispatch_id=" + spawned.Dispatch.ID +
		" attempt=1 from_session_id=" + coord.SessionID
	if firstLine != wantPrefix {
		t.Fatalf("dispatch header = %q, want %q", firstLine, wantPrefix)
	}
}

func TestDelegateStatusHydratesWaitingForUserApprovalsAndLastProgress(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)

	coord := seedBotAndSession(t, db, "coord-vis", "native", nil, nil)
	workerBlocked := seedBotAndSession(t, db, "worker-blocked", "native", nil, nil)
	workerIdle := seedBotAndSession(t, db, "worker-idle", "native", nil, nil)

	swarmSvc, err := swarm.NewSwarmService(db)
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	t1, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		Spec:                 swarm.SpawnSpec{To: workerBlocked.BotID, Title: "Blocked on approval"},
	})
	if err != nil {
		t.Fatalf("spawn t1: %v", err)
	}
	t2, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		SwarmID:              &t1.Task.SwarmID,
		Spec:                 swarm.SpawnSpec{To: workerIdle.BotID, Title: "Idle worker task"},
	})
	if err != nil {
		t.Fatalf("spawn t2: %v", err)
	}

	latestProgressTS := "2099-01-02T03:04:05.000Z"
	runID := "run_swarm_blocked_1"
	started := db.NowISO()
	if err := db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID:          runID,
		SessionID:   t1.Target.SessionID,
		BotID:       workerBlocked.BotID,
		HarnessID:   "native",
		Status:      "running",
		TriggerKind: "delegation",
		Priority:    100,
		CreatedAt:   started,
		StartedAt:   &started,
	}); err != nil {
		t.Fatalf("seed active run: %v", err)
	}
	longSecretSummary := "Run command: curl -H 'Authorization: Bearer sk-ant-api03-verysecretvalue1234567890abcdef' https://api.example.com/deploy\n" +
		strings.Repeat("payload-segment-", 20)
	if err := db.WriterQuery.InboxItem.WithContext(ctx).Create(&model.InboxItem{
		ID:          "inb_swarm_cmd_1",
		Kind:        "cmd",
		State:       "pending",
		BotID:       workerBlocked.BotID,
		SessionID:   &t1.Target.SessionID,
		RunID:       &runID,
		Title:       "Approve run_command: git status",
		Summary:     longSecretSummary,
		PayloadJSON: `{"tool":"run_command","command_or_args":"git status"}`,
		Revision:    1,
		CreatedAt:   started,
	}); err != nil {
		t.Fatalf("seed pending approval: %v", err)
	}
	if err := db.WriterQuery.SessionNode.WithContext(ctx).Create(&model.SessionNode{
		NodeID:           "node_swarm_prog_1",
		SessionID:        t1.Target.SessionID,
		Seq:              1,
		Kind:             "item",
		IsOnActiveBranch: 1,
		CreatedAt:        latestProgressTS,
	}); err != nil {
		t.Fatalf("seed session_node: %v", err)
	}

	snap, err := swarmSvc.Status(ctx, swarm.StatusInput{
		SwarmID:         &t1.Task.SwarmID,
		CallerSessionID: coord.SessionID,
		Limit:           50,
	})
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if len(snap.Tasks) != 2 {
		t.Fatalf("expected 2 tasks, got %d", len(snap.Tasks))
	}

	byID := make(map[string]swarm.TaskView, len(snap.Tasks))
	for _, tv := range snap.Tasks {
		byID[tv.ID] = tv
	}
	v1 := byID[t1.Task.ID]
	if !v1.WaitingForUser || v1.PendingApprovalCount != 1 || len(v1.PendingApprovals) != 1 {
		t.Fatalf("expected t1 waiting_for_user=true with 1 pending approval, got %+v", v1)
	}
	gotSummary := v1.PendingApprovals[0].Summary
	if strings.Contains(gotSummary, "sk-ant-api03-verysecretvalue1234567890abcdef") {
		t.Fatalf("secret leaked into pending approval summary: %q", gotSummary)
	}
	if len([]rune(gotSummary)) > ports.MaxPendingApprovalSummaryRunes {
		t.Fatalf("summary exceeded rune cap (%d): %q", ports.MaxPendingApprovalSummaryRunes, gotSummary)
	}
	if v1.ActiveRunStatus == nil || *v1.ActiveRunStatus != "running" {
		t.Fatalf("expected t1 active_run_status=running, got %v", v1.ActiveRunStatus)
	}
	if v1.LastProgressAt == nil || *v1.LastProgressAt != latestProgressTS {
		t.Fatalf("expected t1 last_progress_at=%s, got %v", latestProgressTS, v1.LastProgressAt)
	}
	view2 := byID[t2.Task.ID]
	if view2.WaitingForUser || view2.ActiveRunStatus != nil {
		t.Fatalf("expected t2 idle, got %+v", view2)
	}
}

func TestDelegateSpawnWithWorkItemAutoGrantsReadShareWithoutDowngradingWrite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)

	coord := seedBotAndSession(t, db, "coord-wi", "native", nil, nil)
	worker := seedBotAndSession(t, db, "worker-wi", "native", nil, nil)

	wiSvc, err := workitem.NewService(db, "", nil)
	if err != nil {
		t.Fatalf("workitem.NewService: %v", err)
	}
	swarmSvc, err := swarm.NewSwarmService(db)
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	item, err := wiSvc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: coord.BotID,
		Title:      "Audit WorkItem Read Share",
		SessionID:  &coord.SessionID,
	})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}

	spawned, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		Spec:                 swarm.SpawnSpec{To: worker.BotID, Title: "Review item", WorkItemID: &item.ID},
	})
	if err != nil {
		t.Fatalf("Spawn with work_item_id: %v", err)
	}

	var shareRow model.WorkItemShare
	if err := db.ReaderDB.WithContext(ctx).
		Where("item_id = ? AND bot_id = ?", item.ID, worker.BotID).
		First(&shareRow).Error; err != nil {
		t.Fatalf("expected auto-created work_item_shares row, got err=%v", err)
	}
	if shareRow.AccessLevel != "read" {
		t.Fatalf("expected read share, got %q", shareRow.AccessLevel)
	}

	workerScope := workitem.InternalCallerScope{
		RunID:     "run_worker_wi_1",
		SessionID: spawned.Target.SessionID,
		BotID:     worker.BotID,
	}
	if _, err := wiSvc.InternalGetItem(ctx, workerScope, item.ID); err != nil {
		t.Fatalf("expected worker readonly get to succeed: %v", err)
	}
	if _, err := wiSvc.InternalAddComment(ctx, workerScope, item.ID, "unauthorized write", nil); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("expected WorkItemScopeForbidden on worker write, got %v", err)
	}

	coordScope := workitem.InternalCallerScope{
		RunID:     "run_coord_wi_1",
		SessionID: coord.SessionID,
		BotID:     coord.BotID,
	}
	if _, err := wiSvc.InternalShareItem(ctx, coordScope, item.ID, worker.BotID, workitem.ShareAccessWrite); err != nil {
		t.Fatalf("upgrade share to write: %v", err)
	}
	if _, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		SwarmID:              &spawned.Task.SwarmID,
		Spec:                 swarm.SpawnSpec{To: worker.BotID, Title: "Follow-up review", WorkItemID: &item.ID},
	}); err != nil {
		t.Fatalf("second Spawn with work_item_id: %v", err)
	}
	var afterShare model.WorkItemShare
	if err := db.ReaderDB.WithContext(ctx).Where("item_id = ? AND bot_id = ?", item.ID, worker.BotID).First(&afterShare).Error; err != nil {
		t.Fatalf("reload share row: %v", err)
	}
	if afterShare.AccessLevel != "write" {
		t.Fatalf("expected existing write share preserved, got %q", afterShare.AccessLevel)
	}
}

func TestDelegateOrphanRecoveryActiveRunStatusAndReassign(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	sched := newStubScheduler()

	projDir := t.TempDir()
	projID, wtID, _ := seedProjectWorktreeConnector(t, db, projDir)
	coord := seedBotAndSession(t, db, "coord-orphan", "native", &projID, &wtID)
	workerOrphan := seedBotAndSession(t, db, "worker-orphan", "native", &projID, &wtID)
	workerAlive := seedBotAndSession(t, db, "worker-alive", "native", &projID, &wtID)
	workerQueued := seedBotAndSession(t, db, "worker-queued", "native", &projID, &wtID)

	swarmSvc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	spawnOrphan, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		DispatchRun:          true,
		Spec: swarm.SpawnSpec{
			To:           workerOrphan.BotID,
			Title:        "Orphan after crash",
			WorktreeID:   &wtID,
			WorktreeMode: swarm.WorktreeModeExistingExclusive,
		},
	})
	if err != nil {
		t.Fatalf("spawn orphan: %v", err)
	}
	spawnAlive, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		SwarmID:              &spawnOrphan.Task.SwarmID,
		DispatchRun:          true,
		Spec:                 swarm.SpawnSpec{To: workerAlive.BotID, Title: "Alive worker"},
	})
	if err != nil {
		t.Fatalf("spawn alive: %v", err)
	}
	spawnQueued, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		SwarmID:              &spawnOrphan.Task.SwarmID,
		DispatchRun:          true,
		Spec:                 swarm.SpawnSpec{To: workerQueued.BotID, Title: "Queued worker"},
	})
	if err != nil {
		t.Fatalf("spawn queued: %v", err)
	}

	now := db.NowISO()
	runInterruptedID, _ := constants.NewPrefixedID(constants.PrefixRun)
	runAliveID, _ := constants.NewPrefixedID(constants.PrefixRun)
	queueItemID, _ := constants.NewPrefixedID(constants.PrefixRunQueue)
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Run.WithContext(ctx).Create(&model.Run{
			ID: runInterruptedID, SessionID: spawnOrphan.Target.SessionID, BotID: workerOrphan.BotID,
			HarnessID: "native", Status: "interrupted", TriggerKind: "delegation", CreatedAt: now,
		}); err != nil {
			return nil, err
		}
		if _, err := tx.DelegationDispatch.WithContext(ctx).Where(tx.DelegationDispatch.ID.Eq(spawnOrphan.Dispatch.ID)).
			UpdateSimple(tx.DelegationDispatch.RunID.Value(runInterruptedID)); err != nil {
			return nil, err
		}
		if err := tx.Run.WithContext(ctx).Create(&model.Run{
			ID: runAliveID, SessionID: spawnAlive.Target.SessionID, BotID: workerAlive.BotID,
			HarnessID: "native", Status: "running", TriggerKind: "delegation", CreatedAt: now,
		}); err != nil {
			return nil, err
		}
		if _, err := tx.DelegationDispatch.WithContext(ctx).Where(tx.DelegationDispatch.ID.Eq(spawnAlive.Dispatch.ID)).
			UpdateSimple(tx.DelegationDispatch.RunID.Value(runAliveID)); err != nil {
			return nil, err
		}
		return nil, tx.RunQueueItem.WithContext(ctx).Create(&model.RunQueueItem{
			ID: queueItemID, SessionID: spawnQueued.Target.SessionID, DeliveryMode: "auto", Status: "queued",
			InputID: "inp_" + queueItemID, PayloadJSON: `{"text":"queued"}`, Position: 1,
			CreatedAt: now, UpdatedAt: now, TriggerKind: "delegation", DispatchID: &spawnQueued.Dispatch.ID,
		})
	}); err != nil {
		t.Fatalf("seed runs and queue item: %v", err)
	}

	recovered, err := swarmSvc.RecoverOrphanRunningTasks(ctx)
	if err != nil {
		t.Fatalf("RecoverOrphanRunningTasks: %v", err)
	}
	if len(recovered) != 1 || recovered[0] != spawnOrphan.Task.ID {
		t.Fatalf("RecoverOrphanRunningTasks = %v, want [%s]", recovered, spawnOrphan.Task.ID)
	}

	snap, err := swarmSvc.Status(ctx, swarm.StatusInput{
		SwarmID:         &spawnOrphan.Task.SwarmID,
		CallerSessionID: coord.SessionID,
	})
	if err != nil {
		t.Fatalf("Status after recovery: %v", err)
	}
	byID := make(map[string]swarm.TaskView, len(snap.Tasks))
	for _, tk := range snap.Tasks {
		byID[tk.ID] = tk
	}
	if byID[spawnOrphan.Task.ID].Status != swarm.SwarmTaskFailed {
		t.Fatalf("orphan status = %s, want failed", byID[spawnOrphan.Task.ID].Status)
	}
	if leases, lErr := db.ReaderQuery.WorktreeLease.WithContext(ctx).Where(db.ReaderQuery.WorktreeLease.WorktreeID.Eq(wtID)).Find(); lErr != nil || len(leases) != 0 {
		t.Fatalf("expected worktree lease released on orphan convergence, got len=%d err=%v", len(leases), lErr)
	}
	if byID[spawnAlive.Task.ID].ActiveRunStatus == nil || *byID[spawnAlive.Task.ID].ActiveRunStatus != "running" {
		t.Fatalf("alive task active_run_status mismatch: %+v", byID[spawnAlive.Task.ID])
	}
	if byID[spawnQueued.Task.ID].ActiveRunStatus == nil || *byID[spawnQueued.Task.ID].ActiveRunStatus != "queued" {
		t.Fatalf("queued task active_run_status mismatch: %+v", byID[spawnQueued.Task.ID])
	}

	revived, err := swarmSvc.Reassign(ctx, swarm.ReassignTaskInput{
		TaskID:          spawnOrphan.Task.ID,
		To:              workerOrphan.BotID,
		CallerSessionID: coord.SessionID,
		CallerBotID:     coord.BotID,
		Reason:          strPtr("resume after restart"),
		DispatchRun:     true,
	})
	if err != nil {
		t.Fatalf("Reassign failed orphan task: %v", err)
	}
	if revived.Task.Status != swarm.SwarmTaskRunning || revived.Dispatch.Attempt != 2 {
		t.Fatalf("revived task = (%s, attempt=%d), want (running, 2)", revived.Task.Status, revived.Dispatch.Attempt)
	}
}

func TestDelegateCancelStopsRunAndReleasesLease(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	canceller := &stubRunCanceller{retValue: true}

	projDir := t.TempDir()
	projID, wtID, _ := seedProjectWorktreeConnector(t, db, projDir)
	coord := seedBotAndSession(t, db, "coord-cancel", "native", &projID, &wtID)
	worker := seedBotAndSession(t, db, "worker-cancel", "native", &projID, &wtID)

	swarmSvc, err := swarm.NewSwarmService(db, swarm.WithSwarmRunCanceller(canceller))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}
	sp, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		DispatchRun:          false,
		Spec: swarm.SpawnSpec{
			To:           worker.BotID,
			Title:        "Cancellable work",
			WorktreeID:   &wtID,
			WorktreeMode: swarm.WorktreeModeExistingExclusive,
		},
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	// Assigned worker cannot self-cancel.
	if _, err := swarmSvc.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:          sp.Task.ID,
		CallerSessionID: sp.Target.SessionID,
		CallerBotID:     worker.BotID,
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("worker Cancel = %v, want SWARM_SCOPE_FORBIDDEN", err)
	}

	// Coordinator cancels task -> run stopped, task/dispatch cancelled, lease freed.
	res, err := swarmSvc.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:          sp.Task.ID,
		Reason:          strPtr("No longer needed"),
		CallerSessionID: coord.SessionID,
		CallerBotID:     coord.BotID,
	})
	if err != nil {
		t.Fatalf("coordinator Cancel: %v", err)
	}
	if res.Status != swarm.SwarmTaskCancelled || !res.RunCancelled || res.DispatchID == nil || *res.DispatchID != sp.Dispatch.ID {
		t.Fatalf("unexpected Cancel result: %+v", res)
	}
	if leases, lErr := db.ReaderQuery.WorktreeLease.WithContext(ctx).Where(db.ReaderQuery.WorktreeLease.WorktreeID.Eq(wtID)).Find(); lErr != nil || len(leases) != 0 {
		t.Fatalf("expected leases released on cancel, got len=%d err=%v", len(leases), lErr)
	}

	// Duplicate Cancel returns 409 SWARM_INVALID_STATE.
	if _, err := swarmSvc.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:          sp.Task.ID,
		CallerSessionID: coord.SessionID,
		CallerBotID:     coord.BotID,
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("duplicate Cancel = %v, want SWARM_INVALID_STATE", err)
	}
}
