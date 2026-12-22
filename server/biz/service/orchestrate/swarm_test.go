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
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/pkg/constants"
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

	// Independent review test: pass deterministic gate -> awaiting_verification;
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
	if err != nil || subRes.Verdict != string(swarm.SwarmTaskAwaitingVerification) || subRes.Receipt == nil {
		t.Fatalf("expected awaiting_verification with receipt, got res=%+v err=%v", subRes, err)
	}
	if subRes.Task.Status != swarm.SwarmTaskAwaitingVerification || subRes.Task.ActiveReceiptID == nil || *subRes.Task.ActiveReceiptID != subRes.Receipt.ID {
		t.Fatalf("expected task status=awaiting_verification with active_receipt_id=%s, got %+v", subRes.Receipt.ID, subRes.Task)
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

	// 2. RequireCleanGit without a bound worktree MUST fail preflight at Spawn with 422 + usage_hint,
	//    and VerifierGate.RunDeterministicGate with empty worktreePath still fails closed as defense-in-depth.
	_, spawnNoWTErr := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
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
	if !errors.Is(spawnNoWTErr, errno.ValidationError) {
		t.Fatalf("expected 422 ValidationError when spawning verification_policy without worktree, got %v", spawnNoWTErr)
	}
	if appErr := errno.FromError(spawnNoWTErr); strings.TrimSpace(appErr.Details["usage_hint"]) == "" {
		t.Fatalf("expected actionable usage_hint on unbound verification_policy spawn error, got %+v", appErr.Details)
	}
	directGate := swarm.NewSwarmVerifierGate(db)
	gateOut, gateErr := directGate.RunDeterministicGate(ctx, swarm.DeterministicGateInput{
		TaskID:       task1.Task.ID,
		DispatchID:   task1.Dispatch.ID,
		WorktreePath: "",
		Policy:       swarm.VerificationPolicy{RequireCleanGit: true, TimeoutSeconds: 60},
	})
	if gateErr != nil || gateOut.Passed {
		t.Fatalf("expected RunDeterministicGate with empty worktreePath to fail closed, got out=%+v err=%v", gateOut, gateErr)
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
		" from=lead-hdr from_bot_id=" + coord.BotID +
		" from_session_id=" + coord.SessionID
	if firstLine != wantPrefix {
		t.Fatalf("swarm dispatch header = %q, want %q", firstLine, wantPrefix)
	}
}

func TestSwarmStatusHydratesWaitingForUserApprovalsAndLastProgress(t *testing.T) {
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
		Spec: swarm.SpawnSpec{
			To:    workerBlocked.BotID,
			Title: "Blocked on approval",
		},
	})
	if err != nil {
		t.Fatalf("spawn t1: %v", err)
	}
	t2, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		SwarmID:              &t1.Task.SwarmID,
		Spec: swarm.SpawnSpec{
			To:    workerIdle.BotID,
			Title: "Idle worker task",
		},
	})
	if err != nil {
		t.Fatalf("spawn t2: %v", err)
	}

	// Seed an active run, a pending cmd approval, and a fresh session_node timestamp on t1's assigned session.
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
	if v1.PendingApprovals[0].ID != "inb_swarm_cmd_1" || v1.PendingApprovals[0].Kind != "cmd" || v1.PendingApprovals[0].Title != "Approve run_command: git status" {
		t.Fatalf("unexpected t1 pending approval summary: %+v", v1.PendingApprovals[0])
	}
	gotSummary := v1.PendingApprovals[0].Summary
	if gotSummary == "" || !strings.Contains(gotSummary, "Run command: curl") || !strings.HasSuffix(gotSummary, "...") {
		t.Fatalf("expected bounded command summary with ellipsis, got %q", gotSummary)
	}
	if strings.Contains(gotSummary, "sk-ant-api03-verysecretvalue1234567890abcdef") {
		t.Fatalf("secret leaked into swarm pending approval summary: %q", gotSummary)
	}
	if len([]rune(gotSummary)) > ports.MaxPendingApprovalSummaryRunes {
		t.Fatalf("summary exceeded max rune cap (%d): len=%d summary=%q", ports.MaxPendingApprovalSummaryRunes, len([]rune(gotSummary)), gotSummary)
	}
	if v1.ActiveRunStatus == nil || *v1.ActiveRunStatus != "running" {
		t.Fatalf("expected t1 active_run_status=running, got %v", v1.ActiveRunStatus)
	}
	if v1.LastProgressAt == nil || *v1.LastProgressAt != latestProgressTS {
		t.Fatalf("expected t1 last_progress_at=%s, got %v", latestProgressTS, v1.LastProgressAt)
	}

	v2 := byID[t2.Task.ID]
	if v2.WaitingForUser || v2.PendingApprovalCount != 0 || len(v2.PendingApprovals) != 0 {
		t.Fatalf("expected t2 not waiting_for_user, got %+v", v2)
	}
	if v2.ActiveRunStatus != nil {
		t.Fatalf("expected t2 active_run_status=nil, got %v", *v2.ActiveRunStatus)
	}
	if v2.LastProgressAt == nil || *v2.LastProgressAt == "" {
		t.Fatalf("expected non-empty t2 last_progress_at")
	}
}

func TestSwarmSpawnWithWorkItemAutoGrantsReadShareWithoutDowngradingWrite(t *testing.T) {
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
		Title:      "Audit Swarm WorkItem Read Share",
		SessionID:  &coord.SessionID,
	})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}

	// 1. Spawn a Swarm task linked to item for worker -> auto-grants read share without transferring ownership.
	spawned, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		Spec: swarm.SpawnSpec{
			To:         worker.BotID,
			Title:      "Review item",
			WorkItemID: &item.ID,
		},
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
	if shareRow.AccessLevel != "read" || shareRow.GrantedByBotID == nil || *shareRow.GrantedByBotID != coord.BotID {
		t.Fatalf("unexpected auto share row: %+v", shareRow)
	}

	// Verify ownership remained with coord and worker can READ but NOT WRITE via workitem service.
	workerScope := workitem.InternalCallerScope{
		RunID:     "run_worker_wi_1",
		SessionID: spawned.Target.SessionID,
		BotID:     worker.BotID,
	}
	detail, err := wiSvc.InternalGetItem(ctx, workerScope, item.ID)
	if err != nil || detail.ID != item.ID || detail.OwnerBotID != coord.BotID {
		t.Fatalf("expected worker readonly get with owner=%s, got detail=%+v err=%v", coord.BotID, detail, err)
	}
	if _, err := wiSvc.InternalAddComment(ctx, workerScope, item.ID, "unauthorized write", nil); !errors.Is(err, errno.WorkItemScopeForbidden) {
		t.Fatalf("expected WorkItemScopeForbidden on worker write, got %v", err)
	}

	// 2. Upgrade worker's share to 'write', then spawn a second task with same work_item_id -> must NOT downgrade write -> read.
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
		Spec: swarm.SpawnSpec{
			To:         worker.BotID,
			Title:      "Follow-up review",
			WorkItemID: &item.ID,
		},
	}); err != nil {
		t.Fatalf("second Spawn with work_item_id: %v", err)
	}
	var afterShare model.WorkItemShare
	if err := db.ReaderDB.WithContext(ctx).
		Where("item_id = ? AND bot_id = ?", item.ID, worker.BotID).
		First(&afterShare).Error; err != nil {
		t.Fatalf("reload share row: %v", err)
	}
	if afterShare.AccessLevel != "write" {
		t.Fatalf("expected existing write share to be preserved (never downgraded), got %q", afterShare.AccessLevel)
	}
}

type failingExternalWorktreePort struct {
	failOnDispatch string
}

func (f *failingExternalWorktreePort) CreateChildWorktree(_ context.Context, _ string, _ *string, _, _ string) (string, error) {
	return "wt_child_stub", nil
}

func (f *failingExternalWorktreePort) AcquireLease(_ context.Context, _, holderDispatchID, _, _ string) error {
	if f.failOnDispatch != "" && (f.failOnDispatch == "*" || holderDispatchID == f.failOnDispatch) {
		return errno.WorkspaceConflict.WithMessage("simulated external lease conflict")
	}
	return nil
}

func (f *failingExternalWorktreePort) ReleaseDispatchLeases(_ context.Context, _ string) error {
	return nil
}

func TestSwarmDAGAutoAdvanceCoordinatorWakeStatusProjectionAndReassignRollback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	sched := newStubScheduler()
	wtPort := &failingExternalWorktreePort{}

	coord := seedBotAndSession(t, db, "coord-dag", "native", nil, nil)
	workerA := seedBotAndSession(t, db, "worker-dag-a", "native", nil, nil)
	workerB := seedBotAndSession(t, db, "worker-dag-b", "native", nil, nil)
	reviewer := seedBotAndSession(t, db, "reviewer-dag", "native", nil, nil)

	now := db.NowISO()
	projDir := t.TempDir()
	if err := db.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID: "proj_dag_1", Name: "dag-proj", RootPath: projDir, IsGitRepo: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterQuery.Worktree.WithContext(ctx).Create(&model.Worktree{
		ID: "wt_dag_1", ProjectID: "proj_dag_1", Path: projDir, Branch: "main", IsPrimary: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed worktree: %v", err)
	}

	swarmSvc, err := swarm.NewSwarmService(
		db,
		swarm.WithSwarmScheduler(sched),
		swarm.WithSwarmWorktreePort(wtPort),
	)
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	wtID := "wt_dag_1"
	upTask, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		DispatchRun:          true,
		Spec: swarm.SpawnSpec{
			To:           workerA.BotID,
			Title:        "Upstream task",
			WorktreeID:   &wtID,
			WorktreeMode: swarm.WorktreeModeExistingExclusive,
		},
	})
	if err != nil {
		t.Fatalf("spawn upstream: %v", err)
	}

	downTask, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		SwarmID:              &upTask.Task.SwarmID,
		DispatchRun:          true,
		Spec: swarm.SpawnSpec{
			To:               workerB.BotID,
			Title:            "Downstream auto-advance task",
			DependsOnTaskIDs: []string{upTask.Task.ID},
		},
	})
	if err != nil {
		t.Fatalf("spawn downstream: %v", err)
	}
	if downTask.Task.Status != swarm.SwarmTaskPending {
		t.Fatalf("downstream initial status = %q, want pending", downTask.Task.Status)
	}

	// Reassign external lease conflict must roll back cleanly, keeping upTask on workerA.
	wtPort.failOnDispatch = "*"
	if _, rErr := swarmSvc.Reassign(ctx, swarm.ReassignTaskInput{
		TaskID:          upTask.Task.ID,
		To:              workerB.BotID,
		CallerSessionID: coord.SessionID,
		CallerBotID:     coord.BotID,
		WorktreeID:      &wtID,
		DispatchRun:     true,
	}); !errors.Is(rErr, errno.WorkspaceConflict) {
		t.Fatalf("expected WorkspaceConflict on reassign failure, got %v", rErr)
	}
	wtPort.failOnDispatch = ""
	restoredRow, err := db.ReaderQuery.SwarmTask.WithContext(ctx).
		Where(db.ReaderQuery.SwarmTask.ID.Eq(upTask.Task.ID)).First()
	if err != nil || restoredRow.ActiveDispatchID == nil || *restoredRow.ActiveDispatchID != upTask.Dispatch.ID {
		t.Fatalf("expected active_dispatch_id %q restored after reassign lease rollback, got %+v (%v)", upTask.Dispatch.ID, restoredRow, err)
	}

	// Complete upstream: must auto-dispatch downstream onto scheduler AND wake coordinator!
	if _, err := swarmSvc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          upTask.Task.ID,
		DispatchID:      upTask.Dispatch.ID,
		Status:          swarm.SwarmTaskCompleted,
		CallerSessionID: upTask.Target.SessionID,
		CallerBotID:     workerA.BotID,
	}); err != nil {
		t.Fatalf("Complete upstream: %v", err)
	}

	afterDown, err := db.ReaderQuery.SwarmTask.WithContext(ctx).
		Where(db.ReaderQuery.SwarmTask.ID.Eq(downTask.Task.ID)).First()
	if err != nil || afterDown.Status != string(swarm.SwarmTaskRunning) {
		t.Fatalf("expected downstream auto-advanced to running, got %+v (%v)", afterDown, err)
	}

	sched.mu.Lock()
	var sawDownstreamDispatch, sawCoordSettledWake bool
	for _, sub := range sched.submissions {
		if sub.SessionID == downTask.Target.SessionID && strings.Contains(sub.Text, "task_id="+downTask.Task.ID) {
			sawDownstreamDispatch = true
		}
		if sub.SessionID == coord.SessionID && strings.HasPrefix(sub.Text, "[mail:reply]") && strings.Contains(sub.Text, upTask.Task.ID) {
			sawCoordSettledWake = true
		}
	}
	sched.mu.Unlock()
	if !sawDownstreamDispatch {
		t.Fatal("expected downstream task to be auto-dispatched to scheduler when upstream completed")
	}
	if !sawCoordSettledWake {
		t.Fatal("expected coordinator session to receive [mail:reply] settled wakeup")
	}

	// Verify unified status projection & filtering:
	// awaiting_verification stays first-class "awaiting_verification" (not collapsed to "running")
	// and exposes active_receipt_id + verification_policy in Status.
	revPolicy, _ := json.Marshal(map[string]any{
		"command":                    "echo ok",
		"require_clean_git":          false,
		"require_independent_review": true,
		"reviewer_bot_id":            reviewer.BotID,
	})
	gatedTask, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		SwarmID:              &upTask.Task.SwarmID,
		DispatchRun:          false,
		Spec: swarm.SpawnSpec{
			To:                 workerA.BotID,
			Title:              "Gated review task",
			WorktreeID:         &wtID,
			WorktreeMode:       swarm.WorktreeModeExistingExclusive,
			VerificationPolicy: revPolicy,
		},
	})
	if err != nil {
		t.Fatalf("spawn gatedTask: %v", err)
	}
	handoffRaw, _ := json.Marshal(map[string]any{
		"schema_version":   "1.0",
		"task_id":          gatedTask.Task.ID,
		"dispatch_id":      gatedTask.Dispatch.ID,
		"summary":          "Ready for review",
		"changed_files":    []any{},
		"unresolved_risks": []string{},
	})
	gatedSubmit, err := swarmSvc.Submit(ctx, swarm.SubmitTaskInput{
		TaskID:          gatedTask.Task.ID,
		DispatchID:      gatedTask.Dispatch.ID,
		HandoffPayload:  handoffRaw,
		CallerSessionID: gatedTask.Target.SessionID,
		CallerBotID:     workerA.BotID,
	})
	if err != nil {
		t.Fatalf("Submit gatedTask: %v", err)
	}
	if gatedSubmit.Verdict != string(swarm.SwarmTaskAwaitingVerification) || gatedSubmit.Receipt == nil {
		t.Fatalf("expected awaiting_verification with receipt, got %+v", gatedSubmit)
	}

	awaitingFilter := swarm.SwarmTaskAwaitingVerification
	snapAwaiting, err := swarmSvc.Status(ctx, swarm.StatusInput{
		SwarmID:         &upTask.Task.SwarmID,
		CallerSessionID: coord.SessionID,
		Status:          &awaitingFilter,
	})
	if err != nil {
		t.Fatalf("Status(--status awaiting_verification): %v", err)
	}
	foundAwaiting := false
	for _, tk := range snapAwaiting.Tasks {
		if tk.ID == gatedTask.Task.ID {
			foundAwaiting = true
			if tk.Status != swarm.SwarmTaskAwaitingVerification {
				t.Fatalf("expected task status awaiting_verification, got %s", tk.Status)
			}
			if tk.ActiveReceiptID == nil || *tk.ActiveReceiptID != gatedSubmit.Receipt.ID {
				t.Fatalf("expected active_receipt_id=%s, got %v", gatedSubmit.Receipt.ID, tk.ActiveReceiptID)
			}
			if tk.VerificationPolicy == nil || !tk.VerificationPolicy.RequireIndependentReview {
				t.Fatalf("expected verification_policy hydrated in Status, got %+v", tk.VerificationPolicy)
			}
			if tk.ActiveRunStatus != nil {
				t.Fatalf("expected empty active_run_status in awaiting_verification, got %q", *tk.ActiveRunStatus)
			}
		}
	}
	if !foundAwaiting {
		t.Fatalf("expected awaiting_verification task %s to be returned by --status awaiting_verification, got %+v", gatedTask.Task.ID, snapAwaiting.Tasks)
	}

	runningFilter := swarm.SwarmTaskRunning
	snapRunning, err := swarmSvc.Status(ctx, swarm.StatusInput{
		SwarmID:         &upTask.Task.SwarmID,
		CallerSessionID: coord.SessionID,
		Status:          &runningFilter,
	})
	if err != nil {
		t.Fatalf("Status(--status running): %v", err)
	}
	for _, tk := range snapRunning.Tasks {
		if tk.ID == gatedTask.Task.ID {
			t.Fatalf("awaiting_verification task %s must not be conflated under --status running", gatedTask.Task.ID)
		}
	}
}

type stubRunCanceller struct {
	mu       sync.Mutex
	calls    [][3]string
	retValue bool
	retErr   error
}

func (c *stubRunCanceller) CancelDispatchRun(_ context.Context, sessionID, dispatchID, runID string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, [3]string{sessionID, dispatchID, runID})
	return c.retValue, c.retErr
}

// TestSwarmOrphanRecoveryActiveRunStatusAndReassign verifies startup and runtime
// orphan running task convergence, active_run_status clearing on terminal and
// awaiting_verification states, queued status reporting from run_queue_items,
// and coordinator reassign recovery from failed tasks.
func TestSwarmOrphanRecoveryActiveRunStatusAndReassign(t *testing.T) {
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
			ID:          runInterruptedID,
			SessionID:   spawnOrphan.Target.SessionID,
			BotID:       workerOrphan.BotID,
			HarnessID:   "native",
			Status:      "interrupted",
			TriggerKind: "delegation",
			CreatedAt:   now,
		}); err != nil {
			return nil, err
		}
		if _, err := tx.SwarmDispatch.WithContext(ctx).
			Where(tx.SwarmDispatch.ID.Eq(spawnOrphan.Dispatch.ID)).
			UpdateSimple(tx.SwarmDispatch.RunID.Value(runInterruptedID)); err != nil {
			return nil, err
		}
		if err := tx.Run.WithContext(ctx).Create(&model.Run{
			ID:          runAliveID,
			SessionID:   spawnAlive.Target.SessionID,
			BotID:       workerAlive.BotID,
			HarnessID:   "native",
			Status:      "running",
			TriggerKind: "delegation",
			CreatedAt:   now,
		}); err != nil {
			return nil, err
		}
		if _, err := tx.SwarmDispatch.WithContext(ctx).
			Where(tx.SwarmDispatch.ID.Eq(spawnAlive.Dispatch.ID)).
			UpdateSimple(tx.SwarmDispatch.RunID.Value(runAliveID)); err != nil {
			return nil, err
		}
		if err := tx.RunQueueItem.WithContext(ctx).Create(&model.RunQueueItem{
			ID:           queueItemID,
			SessionID:    spawnQueued.Target.SessionID,
			DeliveryMode: "auto",
			Status:       "queued",
			InputID:      "inp_" + queueItemID,
			PayloadJSON:  `{"text":"Swarm dispatch queued"}`,
			Position:     1,
			CreatedAt:    now,
			UpdatedAt:    now,
			TriggerKind:  "delegation",
			DispatchID:   &spawnQueued.Dispatch.ID,
		}); err != nil {
			return nil, err
		}
		return nil, nil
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
	gotOrphan := byID[spawnOrphan.Task.ID]
	if gotOrphan.Status != swarm.SwarmTaskFailed {
		t.Fatalf("orphan status = %s, want failed", gotOrphan.Status)
	}
	if gotOrphan.ActiveRunStatus != nil {
		t.Fatalf("orphan active_run_status = %v, want nil", *gotOrphan.ActiveRunStatus)
	}
	if !strings.Contains(string(gotOrphan.Result), swarm.OrphanTaskFailureSummary) {
		t.Fatalf("orphan result missing recovery guidance: %s", string(gotOrphan.Result))
	}
	if leases, lErr := db.ReaderQuery.WorktreeLease.WithContext(ctx).Where(db.ReaderQuery.WorktreeLease.WorktreeID.Eq(wtID)).Find(); lErr != nil || len(leases) != 0 {
		t.Fatalf("expected worktree lease released on orphan convergence, got len=%d err=%v", len(leases), lErr)
	}

	gotAlive := byID[spawnAlive.Task.ID]
	if gotAlive.Status != swarm.SwarmTaskRunning || gotAlive.ActiveRunStatus == nil || *gotAlive.ActiveRunStatus != "running" {
		t.Fatalf("alive task = (%s, %v), want (running, running)", gotAlive.Status, gotAlive.ActiveRunStatus)
	}
	gotQueued := byID[spawnQueued.Task.ID]
	if gotQueued.Status != swarm.SwarmTaskRunning || gotQueued.ActiveRunStatus == nil || *gotQueued.ActiveRunStatus != "queued" {
		t.Fatalf("queued task = (%s, %v), want (running, queued)", gotQueued.Status, gotQueued.ActiveRunStatus)
	}

	// Coordinator can revive the failed orphan task via Reassign.
	revived, err := swarmSvc.Reassign(ctx, swarm.ReassignTaskInput{
		TaskID:          spawnOrphan.Task.ID,
		To:              workerOrphan.BotID,
		CallerSessionID: coord.SessionID,
		CallerBotID:     coord.BotID,
		Reason:          strPtr("resume after server restart"),
		DispatchRun:     true,
	})
	if err != nil {
		t.Fatalf("Reassign failed orphan task: %v", err)
	}
	if revived.Task.Status != swarm.SwarmTaskRunning || revived.Dispatch.Attempt != 2 {
		t.Fatalf("revived task = (%s, attempt=%d), want (running, 2)", revived.Task.Status, revived.Dispatch.Attempt)
	}

	// Completing alive task MUST clear active_run_status even while the DB run row is still "running".
	if _, err := swarmSvc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          spawnAlive.Task.ID,
		DispatchID:      spawnAlive.Dispatch.ID,
		Status:          swarm.SwarmTaskCompleted,
		CallerSessionID: spawnAlive.Target.SessionID,
		CallerBotID:     workerAlive.BotID,
	}); err != nil {
		t.Fatalf("Complete alive task: %v", err)
	}
	snapAfterComplete, err := swarmSvc.Status(ctx, swarm.StatusInput{
		SwarmID:         &spawnOrphan.Task.SwarmID,
		CallerSessionID: coord.SessionID,
	})
	if err != nil {
		t.Fatalf("Status after complete: %v", err)
	}
	for _, tk := range snapAfterComplete.Tasks {
		if tk.ID == spawnAlive.Task.ID && tk.ActiveRunStatus != nil {
			t.Fatalf("completed task retained stale active_run_status=%q", *tk.ActiveRunStatus)
		}
	}
}

// TestSwarmAwaitingVerificationCoordinatorWakeupAndResubmission verifies that
// entering awaiting_verification immediately wakes the coordinator with the
// receipt ID and executable review command, and that a round-2 resubmission
// carries previous changes_requested notes and updates active_receipt_id.
func TestSwarmAwaitingVerificationCoordinatorWakeupAndResubmission(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	sched := newStubScheduler()

	projDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projDir, "report.md"), []byte("# Ready\n"), 0o600); err != nil {
		t.Fatalf("write report.md: %v", err)
	}
	projID, wtID, _ := seedProjectWorktreeConnector(t, db, projDir)
	coord := seedBotAndSession(t, db, "coord-rev", "native", &projID, &wtID)
	worker := seedBotAndSession(t, db, "worker-rev", "native", &projID, &wtID)

	swarmSvc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}
	policyRaw, _ := json.Marshal(map[string]any{
		"command":                    "echo ok",
		"expected_outputs":           []string{"report.md"},
		"require_clean_git":          false,
		"require_independent_review": true,
	})
	sp, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		DispatchRun:          true,
		Spec: swarm.SpawnSpec{
			To:                 worker.BotID,
			Title:              "Deliver report with review",
			WorktreeID:         &wtID,
			WorktreeMode:       swarm.WorktreeModeExistingExclusive,
			VerificationPolicy: policyRaw,
		},
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	// Verify dispatch prompt includes authorized workspace boundary and expected_outputs.
	sched.mu.Lock()
	var spawnPrompt string
	for _, sub := range sched.submissions {
		if sub.SessionID == sp.Target.SessionID {
			spawnPrompt = sub.Text
		}
	}
	sched.mu.Unlock()
	if !strings.Contains(spawnPrompt, projDir) || !strings.Contains(spawnPrompt, "report.md") {
		t.Fatalf("worker dispatch prompt missing workspace boundary or expected_outputs:\n%s", spawnPrompt)
	}

	// Round 1 Submit -> awaiting_verification -> immediate coordinator wakeup.
	sub1, err := swarmSvc.Submit(ctx, swarm.SubmitTaskInput{
		TaskID:          sp.Task.ID,
		DispatchID:      sp.Dispatch.ID,
		HandoffPayload:  mustJSONRaw(t, swarm.HandoffPayload{SchemaVersion: "1.0", TaskID: sp.Task.ID, DispatchID: sp.Dispatch.ID, Summary: "Round 1 report completed", ChangedFiles: []swarm.HandoffChangedFile{}, UnresolvedRisks: []string{}}),
		CallerSessionID: sp.Target.SessionID,
		CallerBotID:     worker.BotID,
	})
	if err != nil {
		t.Fatalf("Submit round 1: %v", err)
	}
	if sub1.Verdict != string(swarm.SwarmTaskAwaitingVerification) || sub1.Receipt == nil {
		t.Fatalf("round 1 submit = %+v, want awaiting_verification with receipt", sub1)
	}
	if sub1.Receipt.Cwd != projDir {
		t.Fatalf("round 1 receipt cwd = %q, want %q", sub1.Receipt.Cwd, projDir)
	}

	sched.mu.Lock()
	var wake1 string
	for _, sub := range sched.submissions {
		if sub.SessionID == coord.SessionID && strings.Contains(sub.Text, sub1.Receipt.ID) {
			wake1 = sub.Text
		}
	}
	sched.mu.Unlock()
	for _, want := range []string{sp.Task.ID, sp.Dispatch.ID, sub1.Receipt.ID, "Round 1 report completed", "ello swarm review --task"} {
		if !strings.Contains(wake1, want) {
			t.Fatalf("round 1 coordinator wakeup missing %q:\n%s", want, wake1)
		}
	}

	// Coordinator requests changes with concrete notes -> attempt 2 dispatched.
	const priorNotes = "Add concrete error handling table in section 2"
	rev1, err := swarmSvc.Review(ctx, swarm.ReviewTaskInput{
		TaskID:          sp.Task.ID,
		ReceiptID:       sub1.Receipt.ID,
		Verdict:         swarm.VerdictChangesRequested,
		Notes:           strPtr(priorNotes),
		CallerSessionID: coord.SessionID,
		ReviewerBotID:   coord.BotID,
	})
	if err != nil {
		t.Fatalf("Review changes_requested: %v", err)
	}
	if rev1.Dispatch.Attempt != 2 {
		t.Fatalf("expected attempt 2 after changes_requested, got %d", rev1.Dispatch.Attempt)
	}

	// Round 2 Submit -> new receipt vrc_2, wakeup carries previous changes_requested notes.
	sub2, err := swarmSvc.Submit(ctx, swarm.SubmitTaskInput{
		TaskID:          sp.Task.ID,
		DispatchID:      rev1.Dispatch.ID,
		HandoffPayload:  mustJSONRaw(t, swarm.HandoffPayload{SchemaVersion: "1.0", TaskID: sp.Task.ID, DispatchID: rev1.Dispatch.ID, Summary: "Round 2 added error table", ChangedFiles: []swarm.HandoffChangedFile{}, UnresolvedRisks: []string{}}),
		CallerSessionID: rev1.Dispatch.SessionID,
		CallerBotID:     worker.BotID,
	})
	if err != nil {
		t.Fatalf("Submit round 2: %v", err)
	}
	if sub2.Receipt == nil || sub2.Receipt.ID == sub1.Receipt.ID {
		t.Fatalf("expected fresh round 2 receipt, got %+v", sub2.Receipt)
	}

	sched.mu.Lock()
	var wake2 string
	for _, sub := range sched.submissions {
		if sub.SessionID == coord.SessionID && strings.Contains(sub.Text, sub2.Receipt.ID) {
			wake2 = sub.Text
		}
	}
	sched.mu.Unlock()
	for _, want := range []string{sub2.Receipt.ID, "Round 2 added error table", priorNotes, "ello swarm review --task"} {
		if !strings.Contains(wake2, want) {
			t.Fatalf("round 2 coordinator wakeup missing %q:\n%s", want, wake2)
		}
	}

	// Status exposes round-2 active_receipt_id and non-nil verification_policy.
	snap2, err := swarmSvc.Status(ctx, swarm.StatusInput{
		SwarmID:         &sp.Task.SwarmID,
		CallerSessionID: coord.SessionID,
	})
	if err != nil || len(snap2.Tasks) != 1 {
		t.Fatalf("Status round 2: err=%v tasks=%+v", err, snap2.Tasks)
	}
	if snap2.Tasks[0].ActiveReceiptID == nil || *snap2.Tasks[0].ActiveReceiptID != sub2.Receipt.ID {
		t.Fatalf("Status active_receipt_id = %v, want %q", snap2.Tasks[0].ActiveReceiptID, sub2.Receipt.ID)
	}
	if snap2.Tasks[0].VerificationPolicy == nil || len(snap2.Tasks[0].VerificationPolicy.ExpectedOutputs) != 1 {
		t.Fatalf("Status verification_policy = %+v, want hydrated policy", snap2.Tasks[0].VerificationPolicy)
	}
}

// TestSwarmCancelAuthorizationAndRunStop verifies coordinator-only cancel
// authorization, invocation of RunCancelPort, lease cleanup, and terminal 409.
func TestSwarmCancelAuthorizationAndRunStop(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	canceller := &stubRunCanceller{retValue: true}

	projDir := t.TempDir()
	projID, wtID, _ := seedProjectWorktreeConnector(t, db, projDir)
	coord := seedBotAndSession(t, db, "coord-cancel", "native", &projID, &wtID)
	worker := seedBotAndSession(t, db, "worker-cancel", "native", &projID, &wtID)
	outsider := seedBotAndSession(t, db, "outsider-cancel", "native", &projID, &wtID)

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

	// Worker and outsider are rejected with 403 SWARM_SCOPE_FORBIDDEN.
	if _, err := swarmSvc.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:          sp.Task.ID,
		CallerSessionID: sp.Target.SessionID,
		CallerBotID:     worker.BotID,
	}); !errors.Is(err, errno.SwarmScopeForbidden) {
		t.Fatalf("worker Cancel = %v, want SWARM_SCOPE_FORBIDDEN", err)
	}
	if _, err := swarmSvc.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:          sp.Task.ID,
		CallerSessionID: outsider.SessionID,
		CallerBotID:     outsider.BotID,
	}); !errors.Is(err, errno.SwarmScopeForbidden) {
		t.Fatalf("outsider Cancel = %v, want SWARM_SCOPE_FORBIDDEN", err)
	}

	// Coordinator cancels task -> run stopped, task/dispatch cancelled, lease freed.
	res, err := swarmSvc.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:          sp.Task.ID,
		Reason:          strPtr("Superseded by new architecture"),
		CallerSessionID: coord.SessionID,
		CallerBotID:     coord.BotID,
	})
	if err != nil {
		t.Fatalf("coordinator Cancel: %v", err)
	}
	if res.Status != swarm.SwarmTaskCancelled || !res.RunCancelled || res.DispatchID == nil || *res.DispatchID != sp.Dispatch.ID {
		t.Fatalf("unexpected Cancel result: %+v", res)
	}
	if res.Task.ActiveRunStatus != nil {
		t.Fatalf("cancelled task active_run_status = %q, want nil", *res.Task.ActiveRunStatus)
	}
	canceller.mu.Lock()
	cancelCalls := len(canceller.calls)
	canceller.mu.Unlock()
	if cancelCalls != 1 {
		t.Fatalf("expected 1 RunCancelPort call, got %d", cancelCalls)
	}
	if leases, lErr := db.ReaderQuery.WorktreeLease.WithContext(ctx).Where(db.ReaderQuery.WorktreeLease.WorktreeID.Eq(wtID)).Find(); lErr != nil || len(leases) != 0 {
		t.Fatalf("expected leases released on cancel, got len=%d err=%v", len(leases), lErr)
	}

	// Second Cancel on already-cancelled task returns 409 SWARM_INVALID_STATE.
	if _, err := swarmSvc.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:          sp.Task.ID,
		CallerSessionID: coord.SessionID,
		CallerBotID:     coord.BotID,
	}); !errors.Is(err, errno.SwarmInvalidState) {
		t.Fatalf("duplicate Cancel = %v, want SWARM_INVALID_STATE", err)
	}
}

// TestSwarmVerificationPreflightExpectedOutputsAndDiagnostics verifies spawn
// workspace preflight, expected_outputs path safety and missing/empty-dir
// rejection, concise failure_summary capping, and full legal field lists on
// unknown VerificationPolicy / HandoffPayload JSON fields.
func TestSwarmVerificationPreflightExpectedOutputsAndDiagnostics(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)

	// 1. Unknown JSON fields return 422 ValidationError listing every legal field + usage_hint.
	_, _, vpErr := swarm.ParseVerificationPolicy(json.RawMessage(`{"cmd":"go test ./..."}`))
	if !errors.Is(vpErr, errno.ValidationError) {
		t.Fatalf("unknown VerificationPolicy field err = %v, want ValidationError (422)", vpErr)
	}
	vpAppErr := errno.FromError(vpErr)
	for _, field := range []string{"command", "expected_outputs", "require_clean_git", "require_independent_review", "reviewer_bot_id", "timeout_seconds"} {
		if !strings.Contains(vpAppErr.Message, field) || !strings.Contains(vpAppErr.Details["allowed_fields"], field) {
			t.Fatalf("VerificationPolicy 422 missing field %q: msg=%q details=%+v", field, vpAppErr.Message, vpAppErr.Details)
		}
	}
	if vpAppErr.Details["usage_hint"] == "" {
		t.Fatalf("VerificationPolicy 422 missing usage_hint: %+v", vpAppErr.Details)
	}

	_, _, hpErr := swarm.ValidateHandoffPayload(json.RawMessage(`{"schema_version":"1.0","task_id":"stask_1","dispatch_id":"sdsp_1","summary":"hi","bogus_key":true}`))
	if !errors.Is(hpErr, errno.ValidationError) {
		t.Fatalf("unknown HandoffPayload field err = %v, want ValidationError (422)", hpErr)
	}
	hpAppErr := errno.FromError(hpErr)
	for _, field := range []string{"schema_version", "task_id", "dispatch_id", "summary", "changed_files", "unresolved_risks", "verification_receipt_id"} {
		if !strings.Contains(hpAppErr.Message, field) || !strings.Contains(hpAppErr.Details["allowed_fields"], field) {
			t.Fatalf("HandoffPayload 422 missing field %q: msg=%q details=%+v", field, hpAppErr.Message, hpAppErr.Details)
		}
	}

	// 2. expected_outputs rejects path traversal, absolute, drive-relative, ADS, reserved device names, and trailing dot.
	for _, badPath := range []string{"../secret.txt", "/etc/passwd", "C:rel.txt", "out.txt::$DATA", "CON", "report.md."} {
		raw, _ := json.Marshal(map[string]any{"expected_outputs": []string{badPath}, "require_clean_git": false})
		if _, _, err := swarm.ParseVerificationPolicy(raw); !errors.Is(err, errno.ValidationError) {
			t.Fatalf("ParseVerificationPolicy(expected_outputs=%q) = %v, want ValidationError", badPath, err)
		}
	}

	// 3. Spawn preflight rejects VerificationPolicy when no workspace/worktree is bound.
	coordNoWT := seedBotAndSession(t, db, "coord-nowt", "native", nil, nil)
	workerNoWT := seedBotAndSession(t, db, "worker-nowt", "native", nil, nil)
	swarmSvc, err := swarm.NewSwarmService(db)
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}
	if _, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coordNoWT.SessionID,
		CoordinatorBotID:     coordNoWT.BotID,
		Spec: swarm.SpawnSpec{
			To:                 workerNoWT.BotID,
			Title:              "Missing worktree preflight",
			VerificationPolicy: json.RawMessage(`{"expected_outputs":["out.md"],"require_clean_git":false}`),
		},
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("Spawn without workspace + VerificationPolicy = %v, want ValidationError (422)", err)
	}

	// 4. Deterministic gate fails on missing expected_outputs or empty directory, and caps failure_summary <= 1000 runes.
	projDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(projDir, "empty_dir"), 0o755); err != nil {
		t.Fatalf("mkdir empty_dir: %v", err)
	}
	projID, wtID, _ := seedProjectWorktreeConnector(t, db, projDir)
	coordWT := seedBotAndSession(t, db, "coord-wt", "native", &projID, &wtID)
	workerWT := seedBotAndSession(t, db, "worker-wt", "native", &projID, &wtID)

	bigErr := "HEAD_MARKER_" + strings.Repeat("verbose-error-line-", 120) + "_TAIL_MARKER"
	gate := swarm.NewSwarmVerifierGate(db)
	gate.SetExecFunc(func(_ context.Context, _ []string, _ string, _ time.Duration) (int, string) {
		return 1, bigErr
	})
	swarmSvcWithGate, err := swarm.NewSwarmService(db, swarm.WithSwarmVerifier(gate))
	if err != nil {
		t.Fatalf("NewSwarmService with gate: %v", err)
	}
	spFail, err := swarmSvcWithGate.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coordWT.SessionID,
		CoordinatorBotID:     coordWT.BotID,
		DispatchRun:          false,
		Spec: swarm.SpawnSpec{
			To:                 workerWT.BotID,
			Title:              "Verify failure summary cap",
			WorktreeID:         &wtID,
			WorktreeMode:       swarm.WorktreeModeExistingSharedReadonly,
			VerificationPolicy: json.RawMessage(`{"command":"go test ./...","require_clean_git":false}`),
		},
	})
	if err != nil {
		t.Fatalf("Spawn spFail: %v", err)
	}
	failOut, err := swarmSvcWithGate.Submit(ctx, swarm.SubmitTaskInput{
		TaskID:          spFail.Task.ID,
		DispatchID:      spFail.Dispatch.ID,
		HandoffPayload:  mustJSONRaw(t, swarm.HandoffPayload{SchemaVersion: "1.0", TaskID: spFail.Task.ID, DispatchID: spFail.Dispatch.ID, Summary: "Attempt 1", ChangedFiles: []swarm.HandoffChangedFile{}, UnresolvedRisks: []string{}}),
		CallerSessionID: spFail.Target.SessionID,
		CallerBotID:     workerWT.BotID,
	})
	if err != nil {
		t.Fatalf("Submit spFail: %v", err)
	}
	var resMap map[string]any
	if err := json.Unmarshal(failOut.Task.Result, &resMap); err != nil {
		t.Fatalf("unmarshal fail result: %v", err)
	}
	fs, _ := resMap["failure_summary"].(string)
	if utf8.RuneCountInString(fs) > swarm.MaxFailureSummaryRunes || !strings.Contains(fs, "HEAD_MARKER_") || !strings.Contains(fs, "_TAIL_MARKER") {
		t.Fatalf("expected bounded head+tail failure_summary (<= %d runes), got len=%d: %q", swarm.MaxFailureSummaryRunes, utf8.RuneCountInString(fs), fs)
	}
	if failOut.Receipt == nil || !strings.Contains(failOut.Receipt.StdoutTail, "verbose-error-line-") {
		t.Fatalf("expected full output preserved in receipt stdout_tail: %+v", failOut.Receipt)
	}
	if _, err := swarmSvcWithGate.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:          spFail.Task.ID,
		CallerSessionID: coordWT.SessionID,
		CallerBotID:     coordWT.BotID,
	}); err != nil {
		t.Fatalf("Cancel spFail to release lease: %v", err)
	}

	// Missing expected_outputs and empty directory fail deterministic gate automatically.
	gate.SetExecFunc(func(_ context.Context, _ []string, _ string, _ time.Duration) (int, string) {
		return 0, "tests passed"
	})
	spMissing, err := swarmSvcWithGate.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coordWT.SessionID,
		CoordinatorBotID:     coordWT.BotID,
		DispatchRun:          false,
		Spec: swarm.SpawnSpec{
			To:                 workerWT.BotID,
			Title:              "Check expected outputs",
			WorktreeID:         &wtID,
			WorktreeMode:       swarm.WorktreeModeExistingSharedReadonly,
			VerificationPolicy: json.RawMessage(`{"expected_outputs":["missing.md","empty_dir"],"require_clean_git":false}`),
		},
	})
	if err != nil {
		t.Fatalf("Spawn spMissing: %v", err)
	}
	missOut, err := swarmSvcWithGate.Submit(ctx, swarm.SubmitTaskInput{
		TaskID:          spMissing.Task.ID,
		DispatchID:      spMissing.Dispatch.ID,
		HandoffPayload:  mustJSONRaw(t, swarm.HandoffPayload{SchemaVersion: "1.0", TaskID: spMissing.Task.ID, DispatchID: spMissing.Dispatch.ID, Summary: "Forgot outputs", ChangedFiles: []swarm.HandoffChangedFile{}, UnresolvedRisks: []string{}}),
		CallerSessionID: spMissing.Target.SessionID,
		CallerBotID:     workerWT.BotID,
	})
	if err != nil {
		t.Fatalf("Submit spMissing: %v", err)
	}
	if missOut.Verdict != "rework_dispatched" || missOut.Receipt == nil || missOut.Receipt.ExitCode == 0 {
		t.Fatalf("expected missing/empty expected_outputs to fail gate, got %+v", missOut)
	}
	if !strings.Contains(missOut.Receipt.StderrTail, "missing.md") || !strings.Contains(missOut.Receipt.StderrTail, "empty_dir") {
		t.Fatalf("expected stderr_tail to report missing.md and empty_dir, got %q", missOut.Receipt.StderrTail)
	}
}

// TestSwarmCancelBlocksSelfDelegationAndNestedABASelfCancel verifies that
// neither a self-delegated worker (--to <self>) nor a nested A->B->A worker
// session can cancel its own task or its parent task via OriginBotID fallback,
// while the true root/parent coordinator session retains cancel authority.
func TestSwarmCancelBlocksSelfDelegationAndNestedABASelfCancel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)

	botA := seedBotAndSession(t, db, "bot-a-self", "native", nil, nil)
	botB := seedBotAndSession(t, db, "bot-b-mid", "native", nil, nil)
	swarmSvc, err := swarm.NewSwarmService(db)
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	// 1. Self-delegation: Bot A spawns a task onto itself (dedicated delegation session).
	selfTask, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: botA.SessionID,
		CoordinatorBotID:     botA.BotID,
		DispatchRun:          false,
		Spec:                 swarm.SpawnSpec{To: botA.BotID, Title: "Self-delegated task"},
	})
	if err != nil {
		t.Fatalf("Spawn self-delegated task: %v", err)
	}
	if selfTask.Target.SessionID == botA.SessionID {
		t.Fatalf("expected isolated delegation session for --to <self>, got coordinator session %s", selfTask.Target.SessionID)
	}

	// Self-delegated worker session MUST NOT cancel its own task (with or without CallerDispatchID).
	if _, err := swarmSvc.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:          selfTask.Task.ID,
		CallerSessionID: selfTask.Target.SessionID,
		CallerBotID:     botA.BotID,
	}); !errors.Is(err, errno.SwarmScopeForbidden) {
		t.Fatalf("self-delegated worker Cancel (without dispatch_id) = %v, want SWARM_SCOPE_FORBIDDEN", err)
	}
	if _, err := swarmSvc.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:           selfTask.Task.ID,
		CallerSessionID:  selfTask.Target.SessionID,
		CallerBotID:      botA.BotID,
		CallerDispatchID: &selfTask.Dispatch.ID,
	}); !errors.Is(err, errno.SwarmScopeForbidden) {
		t.Fatalf("self-delegated worker Cancel (with dispatch_id) = %v, want SWARM_SCOPE_FORBIDDEN", err)
	}

	// True coordinator session CAN cancel the self-delegated task.
	if res, err := swarmSvc.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:          selfTask.Task.ID,
		CallerSessionID: botA.SessionID,
		CallerBotID:     botA.BotID,
	}); err != nil || res.Status != swarm.SwarmTaskCancelled {
		t.Fatalf("coordinator Cancel self-delegated task = (%+v, %v), want cancelled", res, err)
	}

	// 2. Nested A -> B -> A delegation: Bot A spawns taskB to Bot B, Bot B spawns taskA2 back to Bot A.
	taskB, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: botA.SessionID,
		CoordinatorBotID:     botA.BotID,
		SwarmID:              &selfTask.Task.SwarmID,
		DispatchRun:          false,
		Spec:                 swarm.SpawnSpec{To: botB.BotID, Title: "Mid task B"},
	})
	if err != nil {
		t.Fatalf("Spawn taskB: %v", err)
	}
	taskA2, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: taskB.Target.SessionID,
		CoordinatorBotID:     botB.BotID,
		SwarmID:              &selfTask.Task.SwarmID,
		DispatchRun:          false,
		Spec:                 swarm.SpawnSpec{To: botA.BotID, Title: "Nested task A2"},
	})
	if err != nil {
		t.Fatalf("Spawn taskA2: %v", err)
	}

	// Nested worker A2 (same BotID as root coordinator A) MUST NOT cancel taskA2 OR parent taskB.
	if _, err := swarmSvc.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:           taskA2.Task.ID,
		CallerSessionID:  taskA2.Target.SessionID,
		CallerBotID:      botA.BotID,
		CallerDispatchID: &taskA2.Dispatch.ID,
	}); !errors.Is(err, errno.SwarmScopeForbidden) {
		t.Fatalf("nested worker A2 Cancel(taskA2) = %v, want SWARM_SCOPE_FORBIDDEN", err)
	}
	if _, err := swarmSvc.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:           taskB.Task.ID,
		CallerSessionID:  taskA2.Target.SessionID,
		CallerBotID:      botA.BotID,
		CallerDispatchID: &taskA2.Dispatch.ID,
	}); !errors.Is(err, errno.SwarmScopeForbidden) {
		t.Fatalf("nested worker A2 Cancel(parent taskB) = %v, want SWARM_SCOPE_FORBIDDEN", err)
	}
	// Mid worker B MUST NOT cancel its own taskB.
	if _, err := swarmSvc.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:           taskB.Task.ID,
		CallerSessionID:  taskB.Target.SessionID,
		CallerBotID:      botB.BotID,
		CallerDispatchID: &taskB.Dispatch.ID,
	}); !errors.Is(err, errno.SwarmScopeForbidden) {
		t.Fatalf("mid worker B Cancel(taskB) = %v, want SWARM_SCOPE_FORBIDDEN", err)
	}
	// Root coordinator session A (ancestor in session lineage) CAN cancel nested taskA2.
	if res, err := swarmSvc.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:          taskA2.Task.ID,
		CallerSessionID: botA.SessionID,
		CallerBotID:     botA.BotID,
	}); err != nil || res.Status != swarm.SwarmTaskCancelled {
		t.Fatalf("root ancestor coordinator Cancel(taskA2) = (%+v, %v), want cancelled", res, err)
	}
}

type blockingRunCanceller struct {
	entered chan struct{}
	release chan struct{}
	retErr  error
	mu      sync.Mutex
	calls   [][3]string
}

func (c *blockingRunCanceller) CancelDispatchRun(_ context.Context, sessionID, dispatchID, runID string) (bool, error) {
	c.mu.Lock()
	c.calls = append(c.calls, [3]string{sessionID, dispatchID, runID})
	c.mu.Unlock()
	if c.entered != nil {
		select {
		case c.entered <- struct{}{}:
		default:
		}
	}
	if c.release != nil {
		<-c.release
	}
	return true, c.retErr
}

type cancelDuringSubmitScheduler struct {
	*stubScheduler
	onSubmit func(req ports.RunSubmissionRequest)
}

func (s *cancelDuringSubmitScheduler) SubmitMessage(ctx context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
	res, err := s.stubScheduler.SubmitMessage(ctx, req)
	if s.onSubmit != nil {
		s.onSubmit(req)
	}
	return res, err
}

// TestSwarmCancelRetainsExclusiveLeaseUntilRunStopsAndGuardsConcurrentDispatch
// verifies that Cancel holds the exclusive worktree lease until CancelDispatchRun
// confirms the worker exited (blocking concurrent exclusive Spawn with 409),
// keeps the lease if cancellation fails/times out, and rolls back a dispatch run
// if Cancel wins concurrently during dispatchToScheduler.
func TestSwarmCancelRetainsExclusiveLeaseUntilRunStopsAndGuardsConcurrentDispatch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)

	projDir := t.TempDir()
	projID, wtID, _ := seedProjectWorktreeConnector(t, db, projDir)
	coord := seedBotAndSession(t, db, "coord-lease-order", "native", &projID, &wtID)
	worker1 := seedBotAndSession(t, db, "worker-lease-1", "native", &projID, &wtID)
	worker2 := seedBotAndSession(t, db, "worker-lease-2", "native", &projID, &wtID)

	blocker := &blockingRunCanceller{
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	swarmSvc, err := swarm.NewSwarmService(db, swarm.WithSwarmRunCanceller(blocker))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	sp1, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		DispatchRun:          false,
		Spec: swarm.SpawnSpec{
			To:           worker1.BotID,
			Title:        "Exclusive writer 1",
			WorktreeID:   &wtID,
			WorktreeMode: swarm.WorktreeModeExistingExclusive,
		},
	})
	if err != nil {
		t.Fatalf("Spawn sp1: %v", err)
	}

	cancelDone := make(chan error, 1)
	go func() {
		_, cErr := swarmSvc.Cancel(ctx, swarm.CancelTaskInput{
			TaskID:          sp1.Task.ID,
			CallerSessionID: coord.SessionID,
			CallerBotID:     coord.BotID,
		})
		cancelDone <- cErr
	}()

	select {
	case <-blocker.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Cancel to enter CancelDispatchRun")
	}

	// While CancelDispatchRun is still waiting for worker 1 to stop, a concurrent
	// exclusive Spawn on the same worktree MUST fail with 409 WORKSPACE_CONFLICT.
	if _, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		SwarmID:              &sp1.Task.SwarmID,
		DispatchRun:          false,
		Spec: swarm.SpawnSpec{
			To:           worker2.BotID,
			Title:        "Concurrent exclusive writer 2",
			WorktreeID:   &wtID,
			WorktreeMode: swarm.WorktreeModeExistingExclusive,
		},
	}); !errors.Is(err, errno.WorkspaceConflict) {
		t.Fatalf("concurrent exclusive Spawn while worker still stopping = %v, want 409 WORKSPACE_CONFLICT", err)
	}

	// Release CancelDispatchRun -> lease is now freed -> exclusive Spawn succeeds.
	close(blocker.release)
	if err := <-cancelDone; err != nil {
		t.Fatalf("Cancel sp1: %v", err)
	}
	sp2, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		SwarmID:              &sp1.Task.SwarmID,
		DispatchRun:          false,
		Spec: swarm.SpawnSpec{
			To:           worker2.BotID,
			Title:        "Exclusive writer 2 after stop",
			WorktreeID:   &wtID,
			WorktreeMode: swarm.WorktreeModeExistingExclusive,
		},
	})
	if err != nil {
		t.Fatalf("exclusive Spawn after worker stopped failed: %v", err)
	}

	// If CancelDispatchRun fails/times out, the worktree lease MUST stay held (fail closed).
	failCanceller := &stubRunCanceller{retValue: true, retErr: context.DeadlineExceeded}
	swarmSvcFail, err := swarm.NewSwarmService(db, swarm.WithSwarmRunCanceller(failCanceller))
	if err != nil {
		t.Fatalf("NewSwarmService failCanceller: %v", err)
	}
	if _, err := swarmSvcFail.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:          sp2.Task.ID,
		CallerSessionID: coord.SessionID,
		CallerBotID:     coord.BotID,
	}); err != nil {
		t.Fatalf("Cancel sp2 with timeout canceller: %v", err)
	}
	if _, err := swarmSvcFail.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		SwarmID:              &sp1.Task.SwarmID,
		DispatchRun:          false,
		Spec: swarm.SpawnSpec{
			To:           worker1.BotID,
			Title:        "Exclusive writer 3 while stop timed out",
			WorktreeID:   &wtID,
			WorktreeMode: swarm.WorktreeModeExistingExclusive,
		},
	}); !errors.Is(err, errno.WorkspaceConflict) {
		t.Fatalf("exclusive Spawn after CancelDispatchRun timeout = %v, want 409 WORKSPACE_CONFLICT", err)
	}

	// Concurrent Cancel winning during dispatchToScheduler triggers post-submit rollback.
	rollbackCanceller := &stubRunCanceller{retValue: true}
	var raceSvc *swarm.Service
	raceSched := &cancelDuringSubmitScheduler{
		stubScheduler: newStubScheduler(),
		onSubmit: func(req ports.RunSubmissionRequest) {
			if req.DispatchID == nil {
				return
			}
			// Simulate Cancel mutating DB to cancelled right as SubmitMessage returns.
			_ = db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
				dRow, dErr := tx.SwarmDispatch.WithContext(ctx).Where(tx.SwarmDispatch.ID.Eq(*req.DispatchID)).First()
				if dErr != nil {
					return nil, dErr
				}
				_, _ = tx.SwarmTask.WithContext(ctx).Where(tx.SwarmTask.ID.Eq(dRow.TaskID)).UpdateSimple(tx.SwarmTask.Status.Value(string(swarm.SwarmTaskCancelled)))
				_, _ = tx.SwarmDispatch.WithContext(ctx).Where(tx.SwarmDispatch.ID.Eq(dRow.ID)).UpdateSimple(tx.SwarmDispatch.Status.Value(string(swarm.SwarmDispatchCancelled)))
				return nil, nil
			})
		},
	}
	raceSvc, err = swarm.NewSwarmService(db, swarm.WithSwarmScheduler(raceSched), swarm.WithSwarmRunCanceller(rollbackCanceller))
	if err != nil {
		t.Fatalf("NewSwarmService raceSvc: %v", err)
	}
	spRace, err := raceSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		DispatchRun:          true,
		Spec:                 swarm.SpawnSpec{To: worker1.BotID, Title: "Race cancel during submit"},
	})
	if err != nil {
		t.Fatalf("Spawn spRace: %v", err)
	}
	if spRace.DeliveryDisposition == nil || *spRace.DeliveryDisposition != "cancelled" {
		t.Fatalf("expected delivery_disposition=cancelled after mid-submit cancel, got %v", spRace.DeliveryDisposition)
	}
	rollbackCanceller.mu.Lock()
	rollbacks := len(rollbackCanceller.calls)
	rollbackCanceller.mu.Unlock()
	if rollbacks != 1 {
		t.Fatalf("expected 1 post-submit rollback CancelDispatchRun call, got %d", rollbacks)
	}
}

// TestSwarmStatusReconcileIgnoresUnrelatedDispatchUserAndSameMsRuns verifies
// that runtime orphan reconciliation on a shared/reused session never falsely
// kills a running task because of another dispatch's cancelled run, a user
// foreground run, or a same-millisecond prior untagged failure.
func TestSwarmStatusReconcileIgnoresUnrelatedDispatchUserAndSameMsRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	sched := newStubScheduler()

	coord := seedBotAndSession(t, db, "coord-reconcile", "native", nil, nil)
	worker := seedBotAndSession(t, db, "worker-reconcile", "native", nil, nil)

	swarmSvc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	// Target the explicit existing session (--to sess_...) to simulate a shared/reused session.
	spA, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		DispatchRun:          true,
		Spec:                 swarm.SpawnSpec{To: worker.SessionID, Title: "Shared session Task A"},
	})
	if err != nil {
		t.Fatalf("Spawn Task A: %v", err)
	}
	spOther, err := swarmSvc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		SwarmID:              &spA.Task.SwarmID,
		DispatchRun:          false,
		Spec:                 swarm.SpawnSpec{To: worker.SessionID, Title: "Unrelated Task B"},
	})
	if err != nil {
		t.Fatalf("Spawn Task B: %v", err)
	}

	dispAStartedAt := spA.Dispatch.StartedAt
	startedT, err := dal.ParseISO(dispAStartedAt)
	if err != nil {
		t.Fatalf("ParseISO(StartedAt): %v", err)
	}
	laterISO := startedT.Add(2 * time.Second).UTC().Format("2006-01-02T15:04:05.000Z")

	// Seed 3 unrelated terminated runs on the SAME worker session:
	// 1) cancelled run for unrelated dispatch B after Task A started
	// 2) failed foreground user run (dispatch_id=nil, trigger_kind="user") after Task A started
	// 3) failed untagged delegation run with created_at == dispA.StartedAt (same millisecond)
	runOtherID, _ := constants.NewPrefixedID(constants.PrefixRun)
	runUserID, _ := constants.NewPrefixedID(constants.PrefixRun)
	runSameMsID, _ := constants.NewPrefixedID(constants.PrefixRun)
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		for _, r := range []*model.Run{
			{ID: runOtherID, SessionID: worker.SessionID, BotID: worker.BotID, HarnessID: "native", Status: "cancelled", TriggerKind: "delegation", DispatchID: &spOther.Dispatch.ID, CreatedAt: laterISO},
			{ID: runUserID, SessionID: worker.SessionID, BotID: worker.BotID, HarnessID: "native", Status: "failed", TriggerKind: "user", CreatedAt: laterISO},
			{ID: runSameMsID, SessionID: worker.SessionID, BotID: worker.BotID, HarnessID: "native", Status: "failed", TriggerKind: "delegation", CreatedAt: dispAStartedAt},
		} {
			if cErr := tx.Run.WithContext(ctx).Create(r); cErr != nil {
				return nil, cErr
			}
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed unrelated runs: %v", err)
	}

	// Status MUST NOT falsely kill Task A.
	snap1, err := swarmSvc.Status(ctx, swarm.StatusInput{
		SwarmID:         &spA.Task.SwarmID,
		CallerSessionID: coord.SessionID,
	})
	if err != nil {
		t.Fatalf("Status 1: %v", err)
	}
	for _, tk := range snap1.Tasks {
		if tk.ID == spA.Task.ID && tk.Status != swarm.SwarmTaskRunning {
			t.Fatalf("Task A falsely converged to %s by unrelated/user/same-ms runs", tk.Status)
		}
	}

	// Now seed an actual interrupted run belonging to Task A's dispatch -> Status MUST converge Task A to failed.
	runOwnID, _ := constants.NewPrefixedID(constants.PrefixRun)
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Run.WithContext(ctx).Create(&model.Run{
			ID:          runOwnID,
			SessionID:   worker.SessionID,
			BotID:       worker.BotID,
			HarnessID:   "native",
			Status:      "interrupted",
			TriggerKind: "delegation",
			DispatchID:  &spA.Dispatch.ID,
			CreatedAt:   laterISO,
		})
	}); err != nil {
		t.Fatalf("seed Task A interrupted run: %v", err)
	}
	snap2, err := swarmSvc.Status(ctx, swarm.StatusInput{
		SwarmID:         &spA.Task.SwarmID,
		CallerSessionID: coord.SessionID,
	})
	if err != nil {
		t.Fatalf("Status 2: %v", err)
	}
	for _, tk := range snap2.Tasks {
		if tk.ID == spA.Task.ID && tk.Status != swarm.SwarmTaskFailed {
			t.Fatalf("Task A status = %s after own dispatch run interrupted, want failed", tk.Status)
		}
	}
}
