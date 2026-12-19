package orchestrate_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestSwarmLifecycleFencingAndScopeIsolation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	pub := &recordingEventPublisher{}
	sched := newStubScheduler()

	coord := seedBotAndSession(t, db, "lead", "native", nil, nil)
	devA := seedBotAndSession(t, db, "dev-a", "native", nil, nil)
	devB := seedBotAndSession(t, db, "dev-b", "native", nil, nil)
	outsider := seedBotAndSession(t, db, "outsider", "native", nil, nil)

	swarmSvc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched), swarm.WithSwarmEvents(pub))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	var committedTasks, committedDispatches int
	db.SetOnCommittedChange(func(ev *model.ChangeEvent) {
		if ev.Entity == "swarm_task" {
			committedTasks++
		}
		if ev.Entity == "swarm_dispatch" {
			committedDispatches++
		}
	})

	// 1. Spawn task 1 -> running, single Outbox commit (no manual double publish).
	sp1, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		Spec: swarm.SpawnSpec{
			To:    "@dev-a",
			Title: "Implement backend API",
			Spec:  json.RawMessage(`{"slice":"api"}`),
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn 1: %v", err)
	}
	if sp1.Task.Status != swarm.SwarmTaskRunning || sp1.Dispatch.Attempt != 1 {
		t.Fatalf("unexpected initial state: task=%s attempt=%d", sp1.Task.Status, sp1.Dispatch.Attempt)
	}
	if countOutboxEvents(t, db, "swarm_task", sp1.Task.ID) != 1 || committedTasks != 1 || committedDispatches != 1 {
		t.Fatalf("expected single SetOnCommittedChange outbox emit for task/dispatch, got tasks=%d dispatches=%d", committedTasks, committedDispatches)
	}
	if pub.hasEvent("swarm.task_updated", sp1.Task.ID) || pub.hasEvent("swarm.dispatch_updated", sp1.Dispatch.ID) {
		t.Fatalf("expected zero manual PublishNamed double-emit after WriteTx Outbox")
	}

	// 2. Spawn dependent task 2 -> pending until task 1 completes.
	sp2, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		SwarmID:              &sp1.Task.SwarmID,
		Spec: swarm.SpawnSpec{
			To:               devB.BotID,
			Title:            "Integration tests",
			DependsOnTaskIDs: []string{sp1.Task.ID},
		},
		DispatchRun: false,
	})
	if err != nil {
		t.Fatalf("Spawn 2: %v", err)
	}
	if sp2.Task.Status != swarm.SwarmTaskPending {
		t.Fatalf("expected dependent task pending, got %s", sp2.Task.Status)
	}

	// 3. Reassign task 1 to dev-b -> dispatch 1 becomes stale, dispatch 2 active.
	reass, err := swarmSvc.Reassign(ctx, swarm.ReassignTaskInput{
		TaskID:          sp1.Task.ID,
		To:              "dev-b",
		CallerSessionID: coord.SessionID,
		CallerBotID:     coord.BotID,
		Reason:          strPtr("load balance"),
		DispatchRun:     true,
	})
	if err != nil {
		t.Fatalf("Reassign: %v", err)
	}
	if reass.Dispatch.Attempt != 2 || reass.Task.ActiveDispatchID == nil || *reass.Task.ActiveDispatchID != reass.Dispatch.ID {
		t.Fatalf("expected attempt=2 active dispatch=%s, got %+v", reass.Dispatch.ID, reass.Task.ActiveDispatchID)
	}

	// 4. Stale dispatch 1 attempts Complete -> 409 STALE_DISPATCH fencing.
	_, err = swarmSvc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          sp1.Task.ID,
		DispatchID:      sp1.Dispatch.ID,
		Status:          swarm.SwarmTaskCompleted,
		CallerSessionID: sp1.Target.SessionID,
		CallerBotID:     devA.BotID,
		Summary:         strPtr("late report"),
	})
	if !errors.Is(err, errno.StaleDispatch) {
		t.Fatalf("expected 409 STALE_DISPATCH for stale dispatch, got %v", err)
	}

	// 5. Outsider in another swarm tries to inspect/mutate -> 403 SWARM_SCOPE_FORBIDDEN.
	otherSwarm := "swm_foreign_001"
	_, err = swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: outsider.SessionID,
		CoordinatorBotID:     outsider.BotID,
		SwarmID:              &otherSwarm,
		Spec:                 swarm.SpawnSpec{To: "dev-a", Title: "Foreign task"},
		DispatchRun:          false,
	})
	if err != nil {
		t.Fatalf("outsider spawn: %v", err)
	}
	if _, err := swarmSvc.Status(ctx, swarm.StatusInput{
		SwarmID:         &sp1.Task.SwarmID,
		CallerSessionID: outsider.SessionID,
	}); !errors.Is(err, errno.SwarmScopeForbidden) {
		t.Fatalf("expected 403 SWARM_SCOPE_FORBIDDEN for cross-swarm status, got %v", err)
	}
	// Cross-swarm Complete/Submit with nonexistent dispatch_id MUST return 403 and NEVER leak active_dispatch_id.
	_, crossCompErr := swarmSvc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          sp1.Task.ID,
		DispatchID:      "sdsp_nonexistent_probe",
		Status:          swarm.SwarmTaskCompleted,
		CallerSessionID: outsider.SessionID,
		CallerBotID:     outsider.BotID,
	})
	if !errors.Is(crossCompErr, errno.SwarmScopeForbidden) {
		t.Fatalf("expected 403 SWARM_SCOPE_FORBIDDEN for cross-swarm Complete(nonexistent dispatch), got %v", crossCompErr)
	}
	if appErr := errno.FromError(crossCompErr); appErr.Details["active_dispatch_id"] != "" {
		t.Fatalf("cross-swarm Complete leaked active_dispatch_id: %+v", appErr.Details)
	}
	_, crossSubErr := swarmSvc.Submit(ctx, swarm.SubmitTaskInput{
		TaskID:          sp1.Task.ID,
		DispatchID:      "sdsp_nonexistent_probe",
		HandoffPayload:  mustJSONRaw(t, swarm.HandoffPayload{SchemaVersion: "1.0", TaskID: sp1.Task.ID, DispatchID: "sdsp_nonexistent_probe", Summary: "probe", ChangedFiles: []swarm.HandoffChangedFile{}, UnresolvedRisks: []string{}}),
		CallerSessionID: outsider.SessionID,
		CallerBotID:     outsider.BotID,
	})
	if !errors.Is(crossSubErr, errno.SwarmScopeForbidden) {
		t.Fatalf("expected 403 SWARM_SCOPE_FORBIDDEN for cross-swarm Submit(nonexistent dispatch), got %v", crossSubErr)
	}
	if appErr := errno.FromError(crossSubErr); appErr.Details["active_dispatch_id"] != "" {
		t.Fatalf("cross-swarm Submit leaked active_dispatch_id: %+v", appErr.Details)
	}

	// 6. Missing target -> 404 SWARM_TARGET_NOT_FOUND.
	if _, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		Spec:                 swarm.SpawnSpec{To: "ghost-bot", Title: "Ghost"},
	}); !errors.Is(err, errno.SwarmTargetNotFound) {
		t.Fatalf("expected 404 SWARM_TARGET_NOT_FOUND, got %v", err)
	}

	// 7. Active dispatch 2 completes task 1 -> promotes dependent task 2 to ready.
	comp, err := swarmSvc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          sp1.Task.ID,
		DispatchID:      reass.Dispatch.ID,
		Status:          swarm.SwarmTaskCompleted,
		CallerSessionID: reass.Target.SessionID,
		CallerBotID:     devB.BotID,
		Summary:         strPtr("done"),
	})
	if err != nil {
		t.Fatalf("Complete active dispatch: %v", err)
	}
	if comp.Task.Status != swarm.SwarmTaskCompleted {
		t.Fatalf("expected completed, got %s", comp.Task.Status)
	}

	// Illegal state transition: reassigning a completed task -> 409 SWARM_INVALID_STATE.
	if _, err := swarmSvc.Reassign(ctx, swarm.ReassignTaskInput{
		TaskID:          sp1.Task.ID,
		To:              "dev-a",
		CallerSessionID: coord.SessionID,
		CallerBotID:     coord.BotID,
	}); !errors.Is(err, errno.SwarmInvalidState) {
		t.Fatalf("expected 409 SWARM_INVALID_STATE on terminal reassign, got %v", err)
	}

	// Verify task 2 promoted in SQLite from pending -> ready, and projects to pending in public view.
	dbTask2, err := db.ReaderQuery.SwarmTask.WithContext(ctx).Where(db.ReaderQuery.SwarmTask.ID.Eq(sp2.Task.ID)).First()
	if err != nil {
		t.Fatalf("read task 2 from db: %v", err)
	}
	if dbTask2.Status != string(swarm.SwarmTaskReady) || dbTask2.Revision != 2 {
		t.Fatalf("expected DB task 2 status=ready rev=2, got status=%s rev=%d", dbTask2.Status, dbTask2.Revision)
	}
	listResp, err := swarmSvc.ListTasks(ctx, swarm.ListSwarmTasksInput{SwarmID: sp1.Task.SwarmID, Limit: 10})
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	foundTask2 := false
	for _, item := range listResp.Items {
		if item.ID == sp2.Task.ID && item.Status == swarm.SwarmTaskPending && item.Revision == 2 {
			foundTask2 = true
		}
	}
	if !foundTask2 {
		t.Fatalf("expected task %s projected in ListTasks, got %+v", sp2.Task.ID, listResp.Items)
	}
}

func TestSwarmReverseCloseGate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)

	coord := seedBotAndSession(t, db, "coord", "native", nil, nil)
	worker := seedBotAndSession(t, db, "worker", "native", nil, nil)
	helper := seedBotAndSession(t, db, "helper", "native", nil, nil)

	swarmSvc, err := swarm.NewSwarmService(db)
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	parent, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		Spec:                 swarm.SpawnSpec{To: worker.BotID, Title: "Parent task"},
	})
	if err != nil {
		t.Fatalf("spawn parent: %v", err)
	}

	// Worker spawns a nested child task inside the same swarm.
	child, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: parent.Target.SessionID,
		CoordinatorBotID:     worker.BotID,
		SwarmID:              &parent.Task.SwarmID,
		Spec:                 swarm.SpawnSpec{To: helper.BotID, Title: "Child task"},
	})
	if err != nil {
		t.Fatalf("spawn child: %v", err)
	}

	// Parent tries to close while child is still running -> 409 SWARM_INVALID_STATE.
	if _, err := swarmSvc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          parent.Task.ID,
		DispatchID:      parent.Dispatch.ID,
		Status:          swarm.SwarmTaskCompleted,
		CallerSessionID: parent.Target.SessionID,
		CallerBotID:     worker.BotID,
	}); !errors.Is(err, errno.SwarmInvalidState) {
		t.Fatalf("expected reverse close gate 409 SWARM_INVALID_STATE, got %v", err)
	}

	// Complete child first, then parent close succeeds.
	if _, err := swarmSvc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          child.Task.ID,
		DispatchID:      child.Dispatch.ID,
		Status:          swarm.SwarmTaskCompleted,
		CallerSessionID: child.Target.SessionID,
		CallerBotID:     helper.BotID,
	}); err != nil {
		t.Fatalf("complete child: %v", err)
	}
	if _, err := swarmSvc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          parent.Task.ID,
		DispatchID:      parent.Dispatch.ID,
		Status:          swarm.SwarmTaskCompleted,
		CallerSessionID: parent.Target.SessionID,
		CallerBotID:     worker.BotID,
	}); err != nil {
		t.Fatalf("parent complete after child settled: %v", err)
	}
}

func TestSwarmVerifierReworkCircuitBreakerAndIndependentReview(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)

	wtDir := t.TempDir()
	projID, wtID, _ := seedProjectWorktreeConnector(t, db, wtDir)
	coord := seedBotAndSession(t, db, "lead", "native", &projID, &wtID)
	worker := seedBotAndSession(t, db, "dev", "native", &projID, &wtID)
	reviewer := seedBotAndSession(t, db, "reviewer", "native", &projID, &wtID)

	// Stub verifier command execution so tests run deterministically in milliseconds.
	failNext := true
	gate := swarm.NewSwarmVerifierGate(db)
	gate.SetExecFunc(func(_ context.Context, argv []string, _ string, _ time.Duration) (int, string) {
		if len(argv) >= 2 && argv[0] == "git" && argv[1] == "rev-parse" {
			return 0, "abc123def456"
		}
		if len(argv) >= 2 && argv[0] == "git" && argv[1] == "status" {
			return 0, ""
		}
		if failNext {
			return 1, "unit test failed"
		}
		return 0, "all tests passed"
	})

	swarmSvc, err := swarm.NewSwarmService(db, swarm.WithSwarmVerifier(gate))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	// Circuit breaker test (max_attempts=2): fail once -> rework_dispatched; fail twice -> circuit_broken.
	cbTask, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		Spec: swarm.SpawnSpec{
			To:                 worker.BotID,
			Title:              "Circuit breaker task",
			WorktreeID:         &wtID,
			WorktreeMode:       swarm.WorktreeModeExistingExclusive,
			MaxAttempts:        2,
			VerificationPolicy: json.RawMessage(`{"command":"go test ./...","require_clean_git":true}`),
		},
	})
	if err != nil {
		t.Fatalf("spawn cbTask: %v", err)
	}

	// Direct Complete must be blocked when verification_policy is set.
	if _, err := swarmSvc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          cbTask.Task.ID,
		DispatchID:      cbTask.Dispatch.ID,
		Status:          swarm.SwarmTaskCompleted,
		CallerSessionID: cbTask.Target.SessionID,
		CallerBotID:     worker.BotID,
	}); !errors.Is(err, errno.SwarmInvalidState) {
		t.Fatalf("expected direct complete blocked when policy set, got %v", err)
	}

	makeHandoff := func(taskID, dispID string) json.RawMessage {
		return mustJSONRaw(t, swarm.HandoffPayload{
			SchemaVersion:   "1.0",
			TaskID:          taskID,
			DispatchID:      dispID,
			Summary:         "Implemented fix and verified locally.",
			ChangedFiles:    []swarm.HandoffChangedFile{{Path: "main.go", Added: 10, Removed: 2}},
			UnresolvedRisks: []string{},
		})
	}

	// Attempt 1 fails deterministic gate -> rework_dispatched with attempt=2.
	out1, err := swarmSvc.Submit(ctx, swarm.SubmitTaskInput{
		TaskID:          cbTask.Task.ID,
		DispatchID:      cbTask.Dispatch.ID,
		HandoffPayload:  makeHandoff(cbTask.Task.ID, cbTask.Dispatch.ID),
		CallerSessionID: cbTask.Target.SessionID,
		CallerBotID:     worker.BotID,
	})
	if err != nil {
		t.Fatalf("Submit attempt 1: %v", err)
	}
	if out1.Verdict != "rework_dispatched" || out1.Dispatch.Attempt != 2 {
		t.Fatalf("expected rework_dispatched attempt=2, got verdict=%s attempt=%d", out1.Verdict, out1.Dispatch.Attempt)
	}

	// Attempt 2 fails deterministic gate -> circuit_broken + task failed.
	out2, err := swarmSvc.Submit(ctx, swarm.SubmitTaskInput{
		TaskID:          cbTask.Task.ID,
		DispatchID:      out1.Dispatch.ID,
		HandoffPayload:  makeHandoff(cbTask.Task.ID, out1.Dispatch.ID),
		CallerSessionID: *out1.Task.AssignedSessionID,
		CallerBotID:     worker.BotID,
	})
	if err != nil {
		t.Fatalf("Submit attempt 2: %v", err)
	}
	if out2.Verdict != "circuit_broken" || out2.Task.Status != swarm.SwarmTaskFailed || out2.Dispatch.Status != swarm.SwarmDispatchCircuitBroken {
		t.Fatalf("expected circuit_broken/failed, got verdict=%s task=%s disp=%s", out2.Verdict, out2.Task.Status, out2.Dispatch.Status)
	}

	// Independent review test: pass deterministic gate -> awaiting_independent_review;
	// worker self-review rejected 403; reviewer approves -> verified_completed.
	failNext = false
	if err := os.WriteFile(filepath.Join(wtDir, "ok.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatalf("write ok.txt: %v", err)
	}
	revTask, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		SwarmID:              &cbTask.Task.SwarmID,
		Spec: swarm.SpawnSpec{
			To:                 worker.BotID,
			Title:              "Independent review task",
			WorktreeID:         &wtID,
			WorktreeMode:       swarm.WorktreeModeExistingExclusive,
			VerificationPolicy: mustJSONRaw(t, swarm.VerificationPolicy{Command: strPtr("go test"), TimeoutSeconds: 60, RequireCleanGit: true, RequireIndependentReview: true, ReviewerBotID: &reviewer.BotID}),
		},
	})
	if err != nil {
		t.Fatalf("spawn revTask: %v", err)
	}
	subRes, err := swarmSvc.Submit(ctx, swarm.SubmitTaskInput{
		TaskID:          revTask.Task.ID,
		DispatchID:      revTask.Dispatch.ID,
		HandoffPayload:  makeHandoff(revTask.Task.ID, revTask.Dispatch.ID),
		CallerSessionID: revTask.Target.SessionID,
		CallerBotID:     worker.BotID,
	})
	if err != nil || subRes.Verdict != "awaiting_independent_review" || subRes.Receipt == nil {
		t.Fatalf("expected awaiting_independent_review with receipt, got res=%+v err=%v", subRes, err)
	}

	// Worker cannot self-review -> 403 SWARM_SCOPE_FORBIDDEN.
	if _, err := swarmSvc.Review(ctx, swarm.ReviewTaskInput{
		TaskID:          revTask.Task.ID,
		ReceiptID:       subRes.Receipt.ID,
		ReviewerBotID:   worker.BotID,
		Verdict:         swarm.VerdictApproved,
		CallerSessionID: revTask.Target.SessionID,
		ExpectedSwarmID: &cbTask.Task.SwarmID,
	}); !errors.Is(err, errno.SwarmScopeForbidden) {
		t.Fatalf("expected 403 on self-review, got %v", err)
	}

	// Designated independent reviewer approves -> verified_completed.
	approved, err := swarmSvc.Review(ctx, swarm.ReviewTaskInput{
		TaskID:          revTask.Task.ID,
		ReceiptID:       subRes.Receipt.ID,
		ReviewerBotID:   reviewer.BotID,
		Verdict:         swarm.VerdictApproved,
		Notes:           strPtr("LGTM"),
		CallerSessionID: reviewer.SessionID,
		ExpectedSwarmID: &cbTask.Task.SwarmID,
	})
	if err != nil || approved.Verdict != "verified_completed" || approved.Task.Status != swarm.SwarmTaskCompleted {
		t.Fatalf("expected verified_completed, got %+v err=%v", approved, err)
	}
}

func TestSwarmFailClosedCorruptedJSONAndCountsConsistency(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	coord := seedBotAndSession(t, db, "coord-fc", "native", nil, nil)
	worker := seedBotAndSession(t, db, "worker-fc", "native", nil, nil)

	swarmSvc, err := swarm.NewSwarmService(db)
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	makeHandoff := func(taskID, dispID string) json.RawMessage {
		return mustJSONRaw(t, swarm.HandoffPayload{
			SchemaVersion:   "1.0",
			TaskID:          taskID,
			DispatchID:      dispID,
			Summary:         "Implemented fix and verified locally.",
			ChangedFiles:    []swarm.HandoffChangedFile{{Path: "main.go", Added: 1, Removed: 0}},
			UnresolvedRisks: []string{},
		})
	}

	// 1. Corrupted verification_policy_json MUST fail closed on Submit (never auto-complete).
	task1, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		Spec: swarm.SpawnSpec{
			To:    worker.BotID,
			Title: "Corrupt policy task",
		},
	})
	if err != nil {
		t.Fatalf("spawn task1: %v", err)
	}
	if _, err := db.WriterQuery.SwarmTask.WithContext(ctx).
		Where(db.WriterQuery.SwarmTask.ID.Eq(task1.Task.ID)).
		Update(db.WriterQuery.SwarmTask.VerificationPolicyJSON, "{corrupt-json"); err != nil {
		t.Fatalf("corrupt verification_policy_json: %v", err)
	}
	if _, err := swarmSvc.Submit(ctx, swarm.SubmitTaskInput{
		TaskID:          task1.Task.ID,
		DispatchID:      task1.Dispatch.ID,
		HandoffPayload:  makeHandoff(task1.Task.ID, task1.Dispatch.ID),
		CallerSessionID: task1.Target.SessionID,
		CallerBotID:     worker.BotID,
	}); err == nil {
		t.Fatal("expected Submit to fail closed on corrupted verification_policy_json, got nil error")
	}

	// 2. RequireCleanGit with empty worktreePath MUST fail closed via Submit.
	task2, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		SwarmID:              &task1.Task.SwarmID,
		Spec: swarm.SpawnSpec{
			To:                 worker.BotID,
			Title:              "Clean git no worktree",
			VerificationPolicy: mustJSONRaw(t, swarm.VerificationPolicy{RequireCleanGit: true, TimeoutSeconds: 60}),
			MaxAttempts:        1,
		},
	})
	if err != nil {
		t.Fatalf("spawn task2: %v", err)
	}
	cleanRes, err := swarmSvc.Submit(ctx, swarm.SubmitTaskInput{
		TaskID:          task2.Task.ID,
		DispatchID:      task2.Dispatch.ID,
		HandoffPayload:  makeHandoff(task2.Task.ID, task2.Dispatch.ID),
		CallerSessionID: task2.Target.SessionID,
		CallerBotID:     worker.BotID,
	})
	if err != nil {
		t.Fatalf("Submit task2 error: %v", err)
	}
	if cleanRes.Verdict == "verified_completed" || cleanRes.Task.Status == swarm.SwarmTaskCompleted {
		t.Fatalf("expected RequireCleanGit with empty worktree path to fail closed, got %+v", cleanRes)
	}

	// 3. Corrupted depends_on_task_ids_json MUST fail closed when completing upstream.
	task3, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		SwarmID:              &task1.Task.SwarmID,
		Spec: swarm.SpawnSpec{
			To:    worker.BotID,
			Title: "Upstream task without policy",
		},
	})
	if err != nil {
		t.Fatalf("spawn task3: %v", err)
	}
	depTask, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		SwarmID:              &task1.Task.SwarmID,
		Spec: swarm.SpawnSpec{
			To:               worker.BotID,
			Title:            "Dependent task",
			DependsOnTaskIDs: []string{task3.Task.ID},
		},
	})
	if err != nil {
		t.Fatalf("spawn depTask: %v", err)
	}

	// Status().CountsByStatus MUST match projected Status().Tasks statuses 1:1.
	snap, err := swarmSvc.Status(ctx, swarm.StatusInput{
		SwarmID:         &task1.Task.SwarmID,
		CallerSessionID: coord.SessionID,
	})
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	projectedCounts := make(map[string]int)
	for _, tv := range snap.Tasks {
		projectedCounts[string(tv.Status)]++
	}
	for statusKey, want := range projectedCounts {
		if snap.CountsByStatus[statusKey] != want {
			t.Fatalf("CountsByStatus[%q]=%d mismatches projected task count=%d", statusKey, snap.CountsByStatus[statusKey], want)
		}
	}

	if _, err := db.WriterQuery.SwarmTask.WithContext(ctx).
		Where(db.WriterQuery.SwarmTask.ID.Eq(depTask.Task.ID)).
		Update(db.WriterQuery.SwarmTask.DependsOnTaskIDsJSON, "{bad-array"); err != nil {
		t.Fatalf("corrupt depends_on_task_ids_json: %v", err)
	}
	if _, err := swarmSvc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          task3.Task.ID,
		DispatchID:      task3.Dispatch.ID,
		Status:          swarm.SwarmTaskCompleted,
		CallerSessionID: task3.Target.SessionID,
		CallerBotID:     worker.BotID,
	}); err == nil {
		t.Fatal("expected Complete to fail closed when dependent task has corrupted depends_on_task_ids_json")
	}
}

func TestSwarmVerifierTimeoutKillsGrandchildPromptly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell grandchild timeout test")
	}
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)

	wtDir := t.TempDir()
	for _, args := range [][]string{
		{"init"},
		{"config", "user.email", "test@ello.local"},
		{"config", "user.name", "Ello Test"},
		{"commit", "--allow-empty", "-m", "init"},
	} {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = wtDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}

	scriptDir := t.TempDir()
	scriptPath := filepath.Join(scriptDir, "hang.sh")
	if err := os.WriteFile(scriptPath, []byte("#!/bin/sh\nsleep 10 &\nwait\n"), 0o700); err != nil {
		t.Fatalf("write script: %v", err)
	}

	projID, wtID, _ := seedProjectWorktreeConnector(t, db, wtDir)
	coord := seedBotAndSession(t, db, "lead", "native", &projID, &wtID)
	worker := seedBotAndSession(t, db, "dev", "native", &projID, &wtID)

	swarmSvc, err := swarm.NewSwarmService(db)
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}
	policyJSON := mustJSONRaw(t, swarm.VerificationPolicy{
		Command:         &scriptPath,
		TimeoutSeconds:  1,
		RequireCleanGit: true,
	})
	spawned, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		Spec: swarm.SpawnSpec{
			To:                 worker.BotID,
			Title:              "Grandchild timeout test",
			WorktreeID:         &wtID,
			WorktreeMode:       swarm.WorktreeModeExistingExclusive,
			MaxAttempts:        1,
			VerificationPolicy: policyJSON,
		},
	})
	if err != nil {
		t.Fatalf("spawn task: %v", err)
	}

	handoff := mustJSONRaw(t, swarm.HandoffPayload{
		SchemaVersion:   "1.0",
		TaskID:          spawned.Task.ID,
		DispatchID:      spawned.Dispatch.ID,
		Summary:         "Trigger deterministic verifier timeout.",
		ChangedFiles:    []swarm.HandoffChangedFile{},
		UnresolvedRisks: []string{},
	})
	start := time.Now()
	out, err := swarmSvc.Submit(ctx, swarm.SubmitTaskInput{
		TaskID:          spawned.Task.ID,
		DispatchID:      spawned.Dispatch.ID,
		HandoffPayload:  handoff,
		CallerSessionID: spawned.Target.SessionID,
		CallerBotID:     worker.BotID,
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if out.Receipt == nil || out.Receipt.ExitCode != 124 {
		t.Fatalf("expected timeout receipt exit_code=124, got %+v", out.Receipt)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("expected verifier timeout to reap grandchild promptly (<4s), took %s", elapsed)
	}
}

func TestSwarmTaskDispatchHeaderIncludesFromSessionID(t *testing.T) {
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
		t.Fatalf("expected 1 swarm dispatch submission, got %d", len(sched.submissions))
	}
	firstLine := strings.SplitN(sched.submissions[0].Text, "\n", 2)[0]
	wantPrefix := "[swarm:task] task_id=" + spawned.Task.ID +
		" dispatch_id=" + spawned.Dispatch.ID +
		" attempt=1 swarm_id=" + spawned.Task.SwarmID +
		" from_session_id=" + coord.SessionID
	if firstLine != wantPrefix {
		t.Fatalf("swarm dispatch header = %q, want %q", firstLine, wantPrefix)
	}
}
