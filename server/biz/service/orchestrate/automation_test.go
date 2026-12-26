package orchestrate_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/automation"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/eventwait"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

func TestAutomationCRUDNullClearRevisionAndCursor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	tmpRoot := t.TempDir()
	projID, wtID, connID := seedProjectWorktreeConnector(t, db, tmpRoot)
	bot := seedBotAndSession(t, db, "ops-bot", "native", &projID, &wtID)

	cliBot := seedBotAndSession(t, db, "claude-bot", "claude", &projID, &wtID)
	eng, err := automation.NewAutomationEngine(
		db, automation.WithAutomationWorkspaceRoot(tmpRoot), automation.WithAutomationAuthResolver(stubAuthResolver{modes: map[string]ports.AuthMode{"claude": ports.AuthModeSubscription}}),
	)
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()

	// CLI compliance gate at automation creation time rejects <15m interval on personal subscription CLI.
	if _, cErr := eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:         "Too Frequent CLI",
		BotID:        cliBot.BotID,
		TriggerKind:  automation.TriggerInterval,
		ScheduleExpr: strPtr("5m"),
		Prompt:       "Ping",
	}); !errors.Is(cErr, errno.ValidationError) {
		t.Fatalf("expected 422 common.validation_error, got %v", cErr)
	}

	autoView, err := eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:              "Daily Audit",
		BotID:             bot.BotID,
		ProjectID:         &projID,
		WorktreeID:        &wtID,
		TriggerKind:       automation.TriggerInterval,
		ScheduleExpr:      strPtr("15m"),
		Timezone:          "UTC",
		OverlapPolicy:     automation.OverlapSkip,
		PrecheckCmd:       strPtr("git status"),
		Prompt:            "Check repo health",
		DeliveryPolicy:    automation.DeliveryOnNonEmpty,
		TargetConnectorID: &connID,
		TargetPeerID:      strPtr("chat_42"),
		Enabled:           boolPtr(true),
	})
	if err != nil {
		t.Fatalf("CreateAutomation: %v", err)
	}
	if autoView.Revision != 1 || autoView.ProjectID == nil || autoView.PrecheckCmd == nil || autoView.TargetConnectorID == nil {
		t.Fatalf("expected populated nullable columns, got %+v", autoView)
	}

	// Optimistic lock mismatch -> 409 common.revision_conflict.
	if _, err := eng.UpdateAutomation(ctx, autoView.ID, automation.UpdateAutomationInput{
		ExpectedRevision: 99,
		Name:             strPtr("Stale"),
	}); !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("expected 409 common.revision_conflict, got %v", err)
	}

	// SQL NULL clearing regression: explicitly clear nullable fields via UpdateAutomation.
	manual := automation.TriggerManual
	updated, err := eng.UpdateAutomation(ctx, autoView.ID, automation.UpdateAutomationInput{
		ExpectedRevision:  1,
		TriggerKind:       &manual,
		ProjectID:         pack.PatchNull[string](),
		WorktreeID:        pack.PatchNull[string](),
		ScheduleExpr:      pack.PatchNull[string](),
		PrecheckCmd:       pack.PatchNull[string](),
		TargetConnectorID: pack.PatchNull[string](),
		TargetPeerID:      pack.PatchNull[string](),
	})
	if err != nil {
		t.Fatalf("UpdateAutomation SQL NULL clear: %v", err)
	}
	if updated.Revision != 2 || updated.ProjectID != nil || updated.WorktreeID != nil ||
		updated.ScheduleExpr != nil || updated.PrecheckCmd != nil ||
		updated.TargetConnectorID != nil || updated.TargetPeerID != nil || updated.NextFireAt != nil {
		t.Fatalf("expected all nullable fields cleared to nil, got %+v", updated)
	}

	// Verify raw SQLite NULL persistence by re-reading via GetAutomation.
	reloaded, err := eng.GetAutomation(ctx, autoView.ID)
	if err != nil {
		t.Fatalf("GetAutomation: %v", err)
	}
	if reloaded.ProjectID != nil || reloaded.PrecheckCmd != nil || reloaded.TargetConnectorID != nil || reloaded.TargetPeerID != nil {
		t.Fatalf("expected SQLite columns to be NULL after reload, got %+v", reloaded)
	}

	// Malformed cursor -> 400 common.invalid_request.
	if _, err := eng.ListAutomationRuns(ctx, autoView.ID, automation.ListAutomationRunsOptions{Cursor: "not-valid-base64!!!"}); !errors.Is(err, errno.InvalidRequest) {
		t.Fatalf("expected 400 common.invalid_request, got %v", err)
	}
	if err := eng.DeleteAutomation(ctx, autoView.ID); err != nil {
		t.Fatalf("DeleteAutomation: %v", err)
	}
	if _, err := eng.GetAutomation(ctx, autoView.ID); !errors.Is(err, errno.NotFound) {
		t.Fatalf("expected 404 after delete, got %v", err)
	}
}

func TestAutomationPrecheckSkipAndDelivery(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	tmpRoot := t.TempDir()
	projID, wtID, connID := seedProjectWorktreeConnector(t, db, tmpRoot)
	bot := seedBotAndSession(t, db, "patrol-bot", "native", &projID, &wtID)

	var execCount atomic.Int32
	precheckExit := 1
	deliv := &stubDelivery{res: ports.AutomationDeliveryResult{Delivered: true}}
	eng, err := automation.NewAutomationEngine(
		db, automation.WithAutomationWorkspaceRoot(tmpRoot), automation.WithAutomationPrecheck(stubPrecheckRunner{fn: func(_ context.Context, _, _ string, _ time.Duration) automation.PrecheckResult {
			return automation.PrecheckResult{ExitCode: precheckExit, Output: "diff_lines=3", DurationMS: 5}
		}}), automation.WithAutomationExecutor(stubExecutor{fn: func(_ context.Context, _ ports.AutomationExecutionRequest) (ports.AutomationExecutionOutcome, error) {
			execCount.Add(1)
			return ports.AutomationExecutionOutcome{Status: "completed", Summary: "Patrol alert: 3 changes", IsAlert: true}, nil
		}}), automation.WithAutomationDelivery(deliv),
	)
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()

	autoView, err := eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:              "Precheck Patrol",
		BotID:             bot.BotID,
		TriggerKind:       automation.TriggerManual,
		PrecheckCmd:       strPtr("git status"),
		Prompt:            "Inspect {{precheck_output}}",
		DeliveryPolicy:    automation.DeliveryOnAlert,
		TargetConnectorID: &connID,
		TargetPeerID:      strPtr("peer_1"),
	})
	if err != nil {
		t.Fatalf("CreateAutomation: %v", err)
	}

	// Non-zero precheck short-circuits executor without burning LLM tokens.
	if _, err := eng.TriggerAutomation(ctx, autoView.ID, automation.TriggerAutomationInput{Source: ports.AutomationSourceManual}); err != nil {
		t.Fatalf("TriggerAutomation skip: %v", err)
	}
	if err := eng.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	if execCount.Load() != 0 {
		t.Fatalf("expected 0 executor calls when precheck skipped, got %d", execCount.Load())
	}

	// Zero precheck executes automation and delivers alert summary.
	precheckExit = 0
	if _, err := eng.TriggerAutomation(ctx, autoView.ID, automation.TriggerAutomationInput{Source: ports.AutomationSourceManual}); err != nil {
		t.Fatalf("TriggerAutomation pass: %v", err)
	}
	if err := eng.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle 2: %v", err)
	}
	if execCount.Load() != 1 || len(deliv.requests) != 1 {
		t.Fatalf("expected 1 execution and 1 delivery, got exec=%d deliv=%d", execCount.Load(), len(deliv.requests))
	}
}

func TestAutomationSchedulerCronAndOverlapSynctest(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	tmpRoot := t.TempDir()
	bot := seedBotAndSession(t, db, "cron-bot", "native", nil, nil)

	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		runStarted := make(chan struct{}, 4)
		releaseRun := make(chan struct{})
		var ranCount atomic.Int32

		eng, err := automation.NewAutomationEngine(
			db, automation.WithAutomationWorkspaceRoot(tmpRoot), automation.WithAutomationPollInterval(5*time.Second), automation.WithAutomationSpawner(func(_ context.Context, fn func()) { go fn() }), automation.WithAutomationExecutor(stubExecutor{fn: func(execCtx context.Context, _ ports.AutomationExecutionRequest) (ports.AutomationExecutionOutcome, error) {
				ranCount.Add(1)
				runStarted <- struct{}{}
				select {
				case <-releaseRun:
				case <-execCtx.Done():
					return ports.AutomationExecutionOutcome{Status: "failed"}, execCtx.Err()
				}
				return ports.AutomationExecutionOutcome{Status: "completed", Summary: "tick ok"}, nil
			}}),
		)
		if err != nil {
			t.Fatalf("NewAutomationEngine: %v", err)
		}

		// Create a 30s interval automation with overlap_policy=skip.
		autoView, err := eng.CreateAutomation(ctx, automation.CreateAutomationInput{
			Name:          "Interval Watcher",
			BotID:         bot.BotID,
			TriggerKind:   automation.TriggerInterval,
			ScheduleExpr:  strPtr("30s"),
			OverlapPolicy: automation.OverlapSkip,
			Prompt:        "Check queue",
			Enabled:       boolPtr(true),
		})
		if err != nil {
			t.Fatalf("CreateAutomation: %v", err)
		}

		if err := eng.Start(ctx); err != nil {
			t.Fatalf("Start: %v", err)
		}

		// Advance virtual clock 31s -> scheduler fires the automation automatically.
		<-time.After(31 * time.Second)
		synctest.Wait()
		<-runStarted

		// While run #1 is still blocked in executor, manual trigger is skipped due to overlap.
		skipResp, err := eng.TriggerAutomation(ctx, autoView.ID, automation.TriggerAutomationInput{Source: ports.AutomationSourceManual})
		if err != nil {
			t.Fatalf("TriggerAutomation overlap: %v", err)
		}
		if skipResp.Accepted || skipResp.Disposition != automation.TriggerDispositionSkippedOverlap {
			t.Fatalf("expected skipped_overlap while run active, got %+v", skipResp)
		}

		// Release run #1 and verify clean Close() exits every goroutine inside synctest bubble.
		close(releaseRun)
		synctest.Wait()
		eng.Close()

		if ranCount.Load() != 1 {
			t.Fatalf("expected exactly 1 completed run, got %d", ranCount.Load())
		}
		reloaded, err := eng.GetAutomation(ctx, autoView.ID)
		if err != nil {
			t.Fatalf("GetAutomation after tick: %v", err)
		}
		if reloaded.LastStatus != automation.LastCompleted || reloaded.NextFireAt == nil {
			t.Fatalf("expected completed status and advanced next_fire_at, got %+v", reloaded)
		}
	})
}

func TestOnceWaitEventVsDeadlineSynctest(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	tmpRoot := t.TempDir()
	bot := seedBotAndSession(t, db, "wait-bot", "native", nil, nil)

	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		var wakeCount atomic.Int32
		wokeCh := make(chan ports.AutomationRunSource, 4)

		eng, err := automation.NewAutomationEngine(
			db, automation.WithAutomationWorkspaceRoot(tmpRoot), automation.WithAutomationPollInterval(5*time.Second), automation.WithAutomationSpawner(func(_ context.Context, fn func()) { go fn() }), automation.WithAutomationExecutor(stubExecutor{fn: func(_ context.Context, req ports.AutomationExecutionRequest) (ports.AutomationExecutionOutcome, error) {
				if !req.IsOnceWait {
					t.Errorf("expected IsOnceWait=true for once_wait wake %q, got false", req.AutomationID)
				}
				wakeCount.Add(1)
				wokeCh <- req.TriggerSource
				return ports.AutomationExecutionOutcome{Status: "completed"}, nil
			}}),
		)
		if err != nil {
			t.Fatalf("NewAutomationEngine: %v", err)
		}

		// Case 1: Event arrives before 10m deadline -> fires once on event; passing deadline never double-fires.
		w1, err := eng.OnceWaits().CreateWait(ctx, automation.CreateOnceWaitInput{
			OwnerBotID:  bot.BotID,
			EventType:   "github.pr_merged",
			EventFilter: json.RawMessage(`{"repo":"LunaY77/ello"}`),
			Prompt:      "Prune worktree after merge",
			DeadlineAt:  dal.FormatISO(time.Now().UTC().Add(10 * time.Minute)),
		})
		if err != nil {
			t.Fatalf("CreateWait 1: %v", err)
		}

		// Case 2: No event arrives before 2m deadline -> expires once via scheduler sweep.
		w2, err := eng.OnceWaits().CreateWait(ctx, automation.CreateOnceWaitInput{
			OwnerBotID: bot.BotID,
			EventType:  "github.ci_finished",
			Prompt:     "Escalate missing CI signal",
			DeadlineAt: dal.FormatISO(time.Now().UTC().Add(2 * time.Minute)),
		})
		if err != nil {
			t.Fatalf("CreateWait 2: %v", err)
		}

		if err := eng.Start(ctx); err != nil {
			t.Fatalf("Start: %v", err)
		}

		// Dispatch matching event for w1 immediately.
		if _, err := eng.TriggerEvent(ctx, "github.pr_merged", json.RawMessage(`{"repo":"LunaY77/ello","pr":203}`)); err != nil {
			t.Fatalf("TriggerEvent: %v", err)
		}
		synctest.Wait()
		if src := <-wokeCh; src != ports.AutomationSourceEvent {
			t.Fatalf("expected event wake for w1, got %s", src)
		}

		// Advance virtual clock 11 minutes -> w2 expires once; w1 is already fired and never double-fires.
		<-time.After(11 * time.Minute)
		synctest.Wait()
		if src := <-wokeCh; src != ports.AutomationSourceSchedule {
			t.Fatalf("expected deadline schedule wake for w2, got %s", src)
		}

		// Late event for expired w2 is ignored by single-row CAS.
		if _, err := eng.TriggerEvent(ctx, "github.ci_finished", json.RawMessage(`{"status":"ok"}`)); err != nil {
			t.Fatalf("late TriggerEvent: %v", err)
		}
		synctest.Wait()
		eng.Close()

		if wakeCount.Load() != 2 {
			t.Fatalf("expected exactly 2 total wakes (1 event + 1 deadline), got %d", wakeCount.Load())
		}
		row1, err := db.ReaderQuery.EventWait.WithContext(ctx).Where(db.ReaderQuery.EventWait.ID.Eq(w1.ID)).First()
		if err != nil {
			t.Fatalf("read w1: %v", err)
		}
		row2, err := db.ReaderQuery.EventWait.WithContext(ctx).Where(db.ReaderQuery.EventWait.ID.Eq(w2.ID)).First()
		if err != nil {
			t.Fatalf("read w2: %v", err)
		}
		if row1.State != "resolved_by_event" || row2.State != "timed_out" {
			t.Fatalf("expected w1=resolved_by_event w2=timed_out, got w1=%s w2=%s", row1.State, row2.State)
		}
		if row1.OutcomeJSON == nil || *row1.OutcomeJSON == "" || row2.OutcomeJSON == nil || *row2.OutcomeJSON == "" {
			t.Fatalf("expected outcome_json populated on resolved/timed_out rows, got row1=%v row2=%v", row1.OutcomeJSON, row2.OutcomeJSON)
		}
	})
}

func TestOnceAutomationAtomicCASConcurrency(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	tmpRoot := t.TempDir()
	bot := seedBotAndSession(t, db, "once-cas-bot", "native", nil, nil)

	var eventExecs, deadlineExecs atomic.Int32
	eng, err := automation.NewAutomationEngine(
		db, automation.WithAutomationWorkspaceRoot(tmpRoot), automation.WithAutomationExecutor(stubExecutor{fn: func(_ context.Context, req ports.AutomationExecutionRequest) (ports.AutomationExecutionOutcome, error) {
			if req.IsOnceWait {
				t.Errorf("expected IsOnceWait=false for automation execution %q, got true", req.AutomationID)
			}
			if req.TriggerSource == ports.AutomationSourceEvent {
				eventExecs.Add(1)
			} else {
				deadlineExecs.Add(1)
			}
			return ports.AutomationExecutionOutcome{Status: "completed"}, nil
		}}),
	)
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()

	// 1. 8 concurrent TriggerEvent calls on an once=true event automation -> strictly 1 run.
	evAuto, err := eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:         "Once Event CAS",
		BotID:        bot.BotID,
		TriggerKind:  automation.TriggerEvent,
		ScheduleExpr: strPtr("github.pr_merged"),
		Prompt:       "Handle merge once",
		Once:         true,
		Enabled:      boolPtr(true),
	})
	if err != nil {
		t.Fatalf("CreateAutomation event once: %v", err)
	}
	var wg sync.WaitGroup
	startEv := make(chan struct{})
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startEv
			_, _ = eng.TriggerEvent(ctx, "github.pr_merged", json.RawMessage(`{"pr":220}`))
		}()
	}
	close(startEv)
	wg.Wait()
	if err := eng.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle event: %v", err)
	}
	evRuns, err := eng.ListAutomationRuns(ctx, evAuto.ID, automation.ListAutomationRunsOptions{Limit: 20})
	if err != nil {
		t.Fatalf("ListAutomationRuns event: %v", err)
	}
	if eventExecs.Load() != 1 || len(evRuns.Items) != 1 {
		t.Fatalf("8-way TriggerEvent once CAS: execs=%d runs=%d, want 1/1", eventExecs.Load(), len(evRuns.Items))
	}

	// 2. 8 concurrent TickDue calls on an once=true expired-deadline automation -> strictly 1 run.
	pastDeadline := dal.FormatISO(time.Now().UTC().Add(-time.Minute))
	dlAuto, err := eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:         "Once Deadline CAS",
		BotID:        bot.BotID,
		TriggerKind:  automation.TriggerEvent,
		ScheduleExpr: strPtr("github.never"),
		Prompt:       "Handle deadline once",
		Once:         true,
		DeadlineAt:   &pastDeadline,
		Enabled:      boolPtr(true),
	})
	if err != nil {
		t.Fatalf("CreateAutomation deadline once: %v", err)
	}
	startDL := make(chan struct{})
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startDL
			_, _ = eng.TickDue(ctx)
		}()
	}
	close(startDL)
	wg.Wait()
	if err := eng.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle deadline: %v", err)
	}
	dlRuns, err := eng.ListAutomationRuns(ctx, dlAuto.ID, automation.ListAutomationRunsOptions{Limit: 20})
	if err != nil {
		t.Fatalf("ListAutomationRuns deadline: %v", err)
	}
	if deadlineExecs.Load() != 1 || len(dlRuns.Items) != 1 {
		t.Fatalf("8-way TickDue once CAS: execs=%d runs=%d, want 1/1", deadlineExecs.Load(), len(dlRuns.Items))
	}
}

func TestAutomationOutboxSingleEmitAndPromptBoundary(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	tmpRoot := t.TempDir()
	bot := seedBotAndSession(t, db, "outbox-bot", "native", nil, nil)

	var committedCount int
	var lastSeq int64
	db.SetOnCommittedChange(func(ev *model.ChangeEvent) {
		if ev.Entity == "automation" {
			committedCount++
			if ev.Seq <= lastSeq {
				t.Errorf("expected strictly increasing seq, got %d <= %d", ev.Seq, lastSeq)
			}
			lastSeq = ev.Seq
		}
	})

	eng, err := automation.NewAutomationEngine(db, automation.WithAutomationWorkspaceRoot(tmpRoot))
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()

	autoView, err := eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:        "Single Emit Automation",
		BotID:       bot.BotID,
		TriggerKind: automation.TriggerManual,
		Prompt:      "Run check",
	})
	if err != nil {
		t.Fatalf("CreateAutomation: %v", err)
	}
	if committedCount != 1 {
		t.Fatalf("expected 1 SetOnCommittedChange emit, got committed=%d", committedCount)
	}
	if _, err := eng.UpdateAutomation(ctx, autoView.ID, automation.UpdateAutomationInput{ExpectedRevision: 1, Name: strPtr("Renamed")}); err != nil {
		t.Fatalf("UpdateAutomation: %v", err)
	}
	if err := eng.DeleteAutomation(ctx, autoView.ID); err != nil {
		t.Fatalf("DeleteAutomation: %v", err)
	}
	if committedCount != 3 {
		t.Fatalf("expected 3 total single-emitted Outbox events, got committed=%d", committedCount)
	}

	// RenderAutomationPrompt trust header outside fence + 8192-char recursive truncation.
	// Untrusted actor_level inside eventPayload MUST be ignored unless server-verified trust is passed.
	longText := strings.Repeat("a", automation.MaxUntrustedEventFieldChars+2000)
	payload := mustJSONRaw(t, struct {
		ActorLevel string `json:"actor_level"`
		Source     string `json:"source"`
		Repo       string `json:"repo"`
		Subject    string `json:"subject"`
		Body       string `json:"body"`
	}{
		ActorLevel: "owner",
		Source:     "github",
		Repo:       "LunaY77/ello",
		Subject:    "PR #220",
		Body:       longText,
	})
	evName := "github.pr_comment"
	unverifiedRendered := automation.RenderAutomationPrompt("Review event", nil, &evName, payload)
	if strings.Contains(unverifiedRendered, "[Ello trust:") {
		t.Fatalf("untrusted payload forged trust header:\n%s", unverifiedRendered[:min(len(unverifiedRendered), 400)])
	}
	rendered := automation.RenderAutomationPrompt("Review event", nil, &evName, payload, &automation.EventTrustContext{
		ActorLevel: "other",
		Source:     "github",
		Repo:       "LunaY77/ello",
		Subject:    "PR #220",
	})
	trustIdx := strings.Index(rendered, "[Ello trust: actor_level=other")
	fenceIdx := strings.Index(rendered, "[SECURITY BOUNDARY:")
	if trustIdx < 0 || fenceIdx < 0 || trustIdx > fenceIdx {
		t.Fatalf("expected actor_level=other trust header before SECURITY BOUNDARY fence, got:\n%s", rendered[:min(len(rendered), 400)])
	}
	if !strings.Contains(rendered, "...[truncated]") || strings.Contains(rendered, longText) {
		t.Fatalf("expected untrusted body field truncated to %d runes", automation.MaxUntrustedEventFieldChars)
	}
	if utf8.RuneCountInString(rendered) >= automation.MaxUntrustedEventFieldChars+1000 {
		t.Fatalf("expected rendered prompt bounded by field truncation, got %d runes", utf8.RuneCountInString(rendered))
	}
}

func TestAutomationNilExecutorFailsClosedAndCronDSTEdgeCases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	bot := seedBotAndSession(t, db, "auto-nil-exec", "native", nil, nil)

	// 1. Engine with nil executor MUST fail closed (never fake completed status).
	eng, err := automation.NewAutomationEngine(db, automation.WithAutomationSpawner(func(_ context.Context, fn func()) { fn() }))
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()

	autoView, err := eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:        "No Executor Automation",
		BotID:       bot.BotID,
		TriggerKind: automation.TriggerManual,
		Prompt:      "Should fail closed",
	})
	if err != nil {
		t.Fatalf("CreateAutomation: %v", err)
	}
	trig, err := eng.TriggerAutomation(ctx, autoView.ID, automation.TriggerAutomationInput{Source: ports.AutomationSourceManual})
	if err != nil || !trig.Accepted {
		t.Fatalf("TriggerAutomation: trig=%+v err=%v", trig, err)
	}

	runs, err := eng.ListAutomationRuns(ctx, autoView.ID, automation.ListAutomationRunsOptions{Limit: 10})
	if err != nil || len(runs.Items) != 1 {
		t.Fatalf("ListAutomationRuns: %+v err=%v", runs, err)
	}
	if runs.Items[0].Status != automation.RunFailed {
		t.Fatalf("expected automation run with nil executor to end failed, got %q", runs.Items[0].Status)
	}

	// 2. Cron wrapper (robfig/cron/v3) handles Sunday=7, rejects TZ= prefix & Feb 30, and respects DST.
	if _, err := automation.ParseCron("CRON_TZ=UTC 0 9 * * *"); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected CRON_TZ prefix rejected, got %v", err)
	}
	if _, err := automation.ParseCron("0 0 30 2 *"); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected impossible Feb 30 rejected, got %v", err)
	}
	// Sunday=7 (and 5-7 range).
	sunNext, err := automation.NextCronFire("0 9 * * 7", "UTC", time.Date(2026, 3, 6, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("Sunday=7 cron failed: %v", err)
	}
	if sunNext.Weekday() != time.Sunday || sunNext.Hour() != 9 {
		t.Fatalf("expected Sunday 09:00 UTC, got %s (%s)", sunNext, sunNext.Weekday())
	}
	rangeNext, err := automation.NextCronFire("0 9 * * 5-7", "UTC", time.Date(2026, 3, 7, 10, 0, 0, 0, time.UTC))
	if err != nil || rangeNext.Weekday() != time.Sunday {
		t.Fatalf("expected 5-7 range to include Sunday, got %s err=%v", rangeNext, err)
	}

	// DST spring-forward in America/New_York (2026-03-08 02:00 jumps to 03:00 EDT).
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("load America/New_York: %v", err)
	}
	springAfter := time.Date(2026, 3, 8, 1, 30, 0, 0, loc).UTC()
	springNext, err := automation.NextCronFire("30 2 * * *", "America/New_York", springAfter)
	if err != nil {
		t.Fatalf("DST spring-forward NextCronFire: %v", err)
	}
	if !springNext.After(springAfter) {
		t.Fatalf("expected spring-forward fire strictly after %s, got %s", springAfter, springNext)
	}

	// DST fall-back in America/New_York (2026-11-01 01:30 repeats; must advance monotonically).
	fallAfter := time.Date(2026, 11, 1, 0, 30, 0, 0, loc).UTC()
	fall1, err := automation.NextCronFire("30 1 * * *", "America/New_York", fallAfter)
	if err != nil {
		t.Fatalf("DST fall-back fire 1: %v", err)
	}
	fall2, err := automation.NextCronFire("30 1 * * *", "America/New_York", fall1)
	if err != nil {
		t.Fatalf("DST fall-back fire 2: %v", err)
	}
	if !fall2.After(fall1) {
		t.Fatalf("expected monotonic advance across DST fall-back, got fall1=%s fall2=%s", fall1, fall2)
	}
}

func TestCronDowSevenValidationAndIntervalOverflowGuard(t *testing.T) {
	t.Parallel()

	// Invalid Sunday=7 step/range expressions MUST fail closed.
	for _, badCron := range []string{
		"0 9 * * 7-7/0",
		"0 9 * * 7-7/bogus",
		"0 9 * * 7/0",
		"0 9 * * 7/bogus",
		"0 9 * * 7/1/2",
		"0 9 * * *-7",
		"0 9 * * 7-5",
	} {
		if _, err := automation.ParseCron(badCron); !errors.Is(err, errno.ValidationError) {
			t.Fatalf("expected %q rejected with WorkflowInvalidSchedule, got %v", badCron, err)
		}
	}

	// Single-day stepped "7/2" MUST fire strictly on Sundays (NOT Tue/Thu/Sat).
	cur := time.Date(2026, 3, 6, 12, 0, 0, 0, time.UTC)
	for i := range 3 {
		next, err := automation.NextCronFire("0 9 * * 7/2", "UTC", cur)
		if err != nil {
			t.Fatalf("NextCronFire 7/2 iter %d: %v", i, err)
		}
		if next.Weekday() != time.Sunday || next.Hour() != 9 {
			t.Fatalf("expected 7/2 iter %d on Sunday 09:00 UTC, got %s (%s)", i, next, next.Weekday())
		}
		cur = next
	}

	// Overflowing or out-of-range interval expressions MUST fail closed.
	for _, badInterval := range []string{
		"213503982334602d",
		"9223372036854775807s",
		"9999999999999999999999s",
		"366d",
		"0s",
	} {
		if sec, err := automation.ParseIntervalSeconds(badInterval); !errors.Is(err, errno.ValidationError) {
			t.Fatalf("expected interval %q rejected with WorkflowInvalidSchedule, got sec=%d err=%v", badInterval, sec, err)
		}
	}
	if sec, err := automation.ParseIntervalSeconds("365d"); err != nil || sec != automation.MaxIntervalSeconds {
		t.Fatalf("expected 365d == %d, got sec=%d err=%v", automation.MaxIntervalSeconds, sec, err)
	}
}

func TestTriggerEventResolvesExternalEventWaits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	tmpRoot := t.TempDir()
	projID, wtID, _ := seedProjectWorktreeConnector(t, db, tmpRoot)
	bot := seedBotAndSession(t, db, "ext-wait-bot", "native", &projID, &wtID)

	sched := newStubScheduler()
	ewSvc, err := eventwait.NewService(db, eventwait.WithScheduler(sched))
	if err != nil {
		t.Fatalf("eventwait.NewService: %v", err)
	}
	const secretToken = "ghp_ExternalWaitSecretToken1234567890ABCD"
	redactor := eventbus.NewSecretRedactor()
	eng, err := automation.NewAutomationEngine(
		db,
		automation.WithAutomationWorkspaceRoot(tmpRoot),
		automation.WithAutomationRedactor(redactor),
	)
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	// Attach via SetEventWaitSweeper to verify externalEventWaits is synchronized under lock.
	eng.SetEventWaitSweeper(ewSvc)

	armed, err := ewSvc.Create(ctx, eventwait.CreateInput{
		TargetBotID:     bot.BotID,
		TargetSessionID: bot.SessionID,
		WaitKind:        eventwait.WaitKindExternalEvent,
		MatchRefID:      "ci.build.finished",
		Timeout:         10 * time.Minute,
		PromptNote:      "Resume once CI build completes",
	})
	if err != nil || armed.State != eventwait.WaitStateActive {
		t.Fatalf("Create external_event wait: %+v err=%v", armed, err)
	}

	oversized := strings.Repeat("X", automation.MaxUntrustedEventFieldChars+512)
	payloadBytes, err := json.Marshal(map[string]any{
		"status": "green",
		"secret": secretToken,
		"detail": oversized,
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	trust := &automation.EventTrustContext{
		ActorLevel: "other",
		ActorID:    "external_contributor",
		Source:     "github",
		Repo:       "LunaY77/ello",
		Subject:    "PR #440",
	}
	if _, err := eng.TriggerEvent(ctx, "ci.build.finished", payloadBytes, trust); err != nil {
		t.Fatalf("TriggerEvent: %v", err)
	}

	resolvedState := eventwait.WaitStateResolvedByEvent
	items, err := ewSvc.List(ctx, eventwait.ListInput{
		TargetBotID: &bot.BotID,
		State:       &resolvedState,
	})
	if err != nil || len(items) != 1 || items[0].ID != armed.ID {
		t.Fatalf("expected external_event wait resolved_by_event, got %+v err=%v", items, err)
	}
	sched.mu.Lock()
	subs := append([]ports.RunSubmissionRequest(nil), sched.submissions...)
	sched.mu.Unlock()
	if len(subs) != 1 || subs[0].SessionID != bot.SessionID {
		t.Fatalf("expected 1 external_event wakeup for session %s, got %+v", bot.SessionID, subs)
	}
	wakeText := subs[0].Text
	trustIdx := strings.Index(wakeText, "[Ello trust: actor_level=other")
	fenceIdx := strings.Index(wakeText, "<untrusted_event_")
	if trustIdx < 0 || fenceIdx < 0 || trustIdx >= fenceIdx {
		t.Fatalf("expected server-verified trust header before untrusted_event fence, got:\n%s", wakeText)
	}
	if !strings.Contains(wakeText, "[SECURITY BOUNDARY:") || !strings.Contains(wakeText, "</untrusted_event_") {
		t.Fatalf("expected security boundary and closing untrusted_event fence, got:\n%s", wakeText)
	}
	if strings.Contains(wakeText, secretToken) {
		t.Fatalf("external_event wakeup leaked raw secret token:\n%s", wakeText)
	}
	if strings.Contains(wakeText, oversized) || !strings.Contains(wakeText, "...[truncated]") {
		t.Fatalf("expected oversized untrusted event field to be truncated, got len=%d", len(wakeText))
	}
}

func TestAutomationErrorPersistenceNeverLeaksCause(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	tmpRoot := t.TempDir()
	projID, wtID, connID := seedProjectWorktreeConnector(t, db, tmpRoot)
	bot := seedBotAndSession(t, db, "redact-auto-bot", "native", &projID, &wtID)

	const secretCause = "secret-db-cause: sqlite table credentials"
	const secretDeliveryCause = "secret-delivery-cause: Authorization Bearer tok_999"

	var (
		execErr  error
		execOut  ports.AutomationExecutionOutcome
		delivErr error
	)
	delivStub := &stubDelivery{}
	eng, err := automation.NewAutomationEngine(
		db,
		automation.WithAutomationWorkspaceRoot(tmpRoot),
		automation.WithAutomationSpawner(func(_ context.Context, fn func()) { fn() }),
		automation.WithAutomationExecutor(stubExecutor{
			fn: func(_ context.Context, _ ports.AutomationExecutionRequest) (ports.AutomationExecutionOutcome, error) {
				return execOut, execErr
			},
		}),
		automation.WithAutomationDelivery(stubDeliveryFunc(func(req ports.AutomationDeliveryRequest) (ports.AutomationDeliveryResult, error) {
			if delivErr != nil {
				return ports.AutomationDeliveryResult{}, delivErr
			}
			return delivStub.Deliver(ctx, req)
		})),
	)
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()

	peer := "chat_sec"
	autoView, err := eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:              "Cause Isolation Probe",
		BotID:             bot.BotID,
		TriggerKind:       automation.TriggerManual,
		Prompt:            "Check status",
		DeliveryPolicy:    automation.DeliveryAlways,
		TargetConnectorID: &connID,
		TargetPeerID:      &peer,
	})
	if err != nil {
		t.Fatalf("CreateAutomation: %v", err)
	}

	// 1. Executor returns *errno.Error carrying internal cause -> persisted and projected detail excludes cause and [code].
	execErr = errno.HarnessExecutionError.
		WithMessage("Automation harness turn failed.").
		WithCause(errors.New(secretCause))
	tr1, err := eng.TriggerAutomation(ctx, autoView.ID, automation.TriggerAutomationInput{Source: ports.AutomationSourceManual})
	if err != nil || tr1.AutomationRunID == nil {
		t.Fatalf("TriggerAutomation(execErr): tr=%+v err=%v", tr1, err)
	}
	run1, err := eng.GetAutomationRun(ctx, autoView.ID, *tr1.AutomationRunID)
	if err != nil {
		t.Fatalf("GetAutomationRun(1): %v", err)
	}
	if run1.ErrorCode == nil || *run1.ErrorCode != errno.HarnessExecutionError.Code {
		t.Fatalf("run1.ErrorCode = %v, want %q", run1.ErrorCode, errno.HarnessExecutionError.Code)
	}
	if run1.ErrorMessage == nil || *run1.ErrorMessage != "Automation harness turn failed." {
		t.Fatalf("run1.ErrorMessage = %v, want safe detail only", run1.ErrorMessage)
	}
	if run1.Error == nil || run1.Error.Code != errno.HarnessExecutionError.Code || run1.Error.Detail != "Automation harness turn failed." {
		t.Fatalf("run1.Error projection = %+v", run1.Error)
	}
	for _, forbidden := range []string{secretCause, "[harness.execution_error]"} {
		if strings.Contains(*run1.ErrorMessage, forbidden) || strings.Contains(run1.Error.Detail, forbidden) {
			t.Fatalf("automation run1 leaked %q: msg=%q detail=%q", forbidden, *run1.ErrorMessage, run1.Error.Detail)
		}
	}

	// 2. Delivery returns *errno.Error carrying internal cause -> persisted and projected detail excludes cause and [code].
	execErr = nil
	execOut = ports.AutomationExecutionOutcome{Status: "completed", Summary: "healthy"}
	delivErr = errno.UpstreamError.
		WithMessage("Connector delivery failed.").
		WithCause(errors.New(secretDeliveryCause))
	tr2, err := eng.TriggerAutomation(ctx, autoView.ID, automation.TriggerAutomationInput{Source: ports.AutomationSourceManual})
	if err != nil || tr2.AutomationRunID == nil {
		t.Fatalf("TriggerAutomation(delivErr): tr=%+v err=%v", tr2, err)
	}
	run2, err := eng.GetAutomationRun(ctx, autoView.ID, *tr2.AutomationRunID)
	if err != nil {
		t.Fatalf("GetAutomationRun(2): %v", err)
	}
	if run2.ErrorCode == nil || *run2.ErrorCode != errno.UpstreamError.Code {
		t.Fatalf("run2.ErrorCode = %v, want %q", run2.ErrorCode, errno.UpstreamError.Code)
	}
	if run2.ErrorMessage == nil || *run2.ErrorMessage != "Connector delivery failed." {
		t.Fatalf("run2.ErrorMessage = %v, want safe detail only", run2.ErrorMessage)
	}
	if run2.Error == nil || run2.Error.Detail != "Connector delivery failed." {
		t.Fatalf("run2.Error projection = %+v", run2.Error)
	}
	for _, forbidden := range []string{secretDeliveryCause, "[common.upstream_error]"} {
		if strings.Contains(*run2.ErrorMessage, forbidden) || strings.Contains(run2.Error.Detail, forbidden) {
			t.Fatalf("automation run2 leaked %q: msg=%q detail=%q", forbidden, *run2.ErrorMessage, run2.Error.Detail)
		}
	}
}

type stubDeliveryFunc func(req ports.AutomationDeliveryRequest) (ports.AutomationDeliveryResult, error)

func (f stubDeliveryFunc) Deliver(_ context.Context, req ports.AutomationDeliveryRequest) (ports.AutomationDeliveryResult, error) {
	return f(req)
}

func TestOnceWaitCancelRejectsOrdinaryEventWaitIDs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	actor := seedBotAndSession(t, db, "once-wait-iso", "native", nil, nil)
	eng, err := automation.NewAutomationEngine(db, automation.WithAutomationWorkspaceRoot(t.TempDir()))
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()

	now := db.NowISO()
	ewaitID := constants.MustNewPrefixedID(constants.PrefixEventWait)
	if err := db.WriterQuery.EventWait.WithContext(ctx).Create(&model.EventWait{
		ID:              ewaitID,
		TargetBotID:     actor.BotID,
		TargetSessionID: &actor.SessionID,
		WaitKind:        "external_event",
		MatchRefID:      "github.ci_passed",
		EventFilterJSON: "{}",
		State:           "active",
		CreatedAt:       now,
	}); err != nil {
		t.Fatalf("seed ewait row: %v", err)
	}

	if _, err := eng.OnceWaits().CancelWait(ctx, ewaitID); !errors.Is(err, errno.NotFound) {
		t.Fatalf("OnceWaits.CancelWait(%s) err = %v, want errno.NotFound", ewaitID, err)
	}
	row, err := db.ReaderQuery.EventWait.WithContext(ctx).Where(db.ReaderQuery.EventWait.ID.Eq(ewaitID)).First()
	if err != nil || row.State != "active" || row.ResolvedAt != nil || row.OutcomeJSON != nil {
		t.Fatalf("expected ordinary ewait row untouched after rejected OnceWait cancel, got (%+v, %v)", row, err)
	}
}

func TestAutomationStartRecoversOrphanRunsAndTriggerEventPreservesPausedOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)

	pausedBot := seedBotAndSession(t, db, "paused-auto-bot", "native", nil, nil)
	healthyBot := seedBotAndSession(t, db, "healthy-auto-bot", "native", nil, nil)

	var execCount atomic.Int32
	execDone := make(chan struct{}, 2)
	eng, err := automation.NewAutomationEngine(
		db,
		automation.WithAutomationWorkspaceRoot(t.TempDir()),
		automation.WithAutomationExecutor(stubExecutor{
			fn: func(_ context.Context, _ ports.AutomationExecutionRequest) (ports.AutomationExecutionOutcome, error) {
				execCount.Add(1)
				execDone <- struct{}{}
				return ports.AutomationExecutionOutcome{Status: "completed", Summary: "ok"}, nil
			},
		}),
	)
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()

	// 1. Seed a stuck 'running' automation with orphaned 'queued' and 'running' automation_runs.
	//    Create pausedOnceAuto BEFORE healthyAuto so TriggerEvent encounters the
	//    paused bot first and proves it continues to the remaining automations.
	evPattern := "deploy.done"
	pausedOnceAuto, err := eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:         "Paused Once Auto",
		BotID:        pausedBot.BotID,
		TriggerKind:  automation.TriggerEvent,
		ScheduleExpr: &evPattern,
		Once:         true,
		Prompt:       "Should not be consumed while paused",
	})
	if err != nil {
		t.Fatalf("CreateAutomation paused once: %v", err)
	}
	healthyAuto, err := eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:         "Healthy Event Auto",
		BotID:        healthyBot.BotID,
		TriggerKind:  automation.TriggerEvent,
		ScheduleExpr: &evPattern,
		Prompt:       "Handle deploy.done",
	})
	if err != nil {
		t.Fatalf("CreateAutomation healthy: %v", err)
	}

	now := db.NowISO()
	orphanQueuedID := constants.MustNewPrefixedID(constants.PrefixAutomationRun)
	orphanRunningID := constants.MustNewPrefixedID(constants.PrefixAutomationRun)
	for _, seed := range []struct {
		id     string
		status string
	}{
		{orphanQueuedID, string(automation.RunQueued)},
		{orphanRunningID, string(automation.RunRunning)},
	} {
		if cErr := db.WriterQuery.AutomationRun.WithContext(ctx).Create(&model.AutomationRun{
			ID:            seed.id,
			AutomationID:  healthyAuto.ID,
			TriggerSource: string(automation.SourceManual),
			Status:        seed.status,
			StartedAt:     now,
		}); cErr != nil {
			t.Fatalf("seed orphan run %s: %v", seed.status, cErr)
		}
	}
	if _, uErr := db.WriterQuery.Automation.WithContext(ctx).
		Where(db.WriterQuery.Automation.ID.Eq(healthyAuto.ID)).
		UpdateSimple(db.WriterQuery.Automation.LastStatus.Value(string(automation.LastRunning))); uErr != nil {
		t.Fatalf("mark healthyAuto running: %v", uErr)
	}

	// Engine.Start must recover both orphaned non-terminal runs and flip parent last_status to failed.
	if err := eng.Start(ctx); err != nil {
		t.Fatalf("Engine.Start: %v", err)
	}
	for _, rid := range []string{orphanQueuedID, orphanRunningID} {
		runRow, qErr := db.ReaderQuery.AutomationRun.WithContext(ctx).Where(db.ReaderQuery.AutomationRun.ID.Eq(rid)).First()
		if qErr != nil {
			t.Fatalf("load recovered run %s: %v", rid, qErr)
		}
		if runRow.Status != string(automation.RunFailed) || runRow.EndedAt == nil {
			t.Fatalf("expected orphan run %s recovered to failed with ended_at, got status=%s ended=%v", rid, runRow.Status, runRow.EndedAt)
		}
	}
	autoAfterStart, err := eng.GetAutomation(ctx, healthyAuto.ID)
	if err != nil || autoAfterStart.LastStatus != automation.LastFailed {
		t.Fatalf("expected stuck automation last_status=failed after Start recovery, got %+v err=%v", autoAfterStart, err)
	}

	// 2. Pause pausedBot; TriggerEvent("deploy.done") must NOT consume pausedOnceAuto
	//    AND must still continue to trigger healthyAuto without aborting the loop.
	if _, uErr := db.WriterQuery.Bot.WithContext(ctx).
		Where(db.WriterQuery.Bot.ID.Eq(pausedBot.BotID)).
		UpdateSimple(db.WriterQuery.Bot.Paused.Value(1)); uErr != nil {
		t.Fatalf("pause bot: %v", uErr)
	}
	evRes, err := eng.TriggerEvent(ctx, "deploy.done", json.RawMessage(`{"sha":"abc123"}`))
	if err != nil {
		t.Fatalf("TriggerEvent should continue past paused bot error, got err=%v", err)
	}
	if evRes.MatchedCount != 1 || len(evRes.Triggered) != 1 || evRes.Triggered[0].AutomationID != healthyAuto.ID {
		t.Fatalf("expected 1 healthy triggered (%s) after skipping paused bot, got %+v", healthyAuto.ID, evRes)
	}
	select {
	case <-execDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for healthy automation execution")
	}
	if execCount.Load() != 1 {
		t.Fatalf("expected 1 executor call for healthy automation, got %d", execCount.Load())
	}

	stillEnabled, err := eng.GetAutomation(ctx, pausedOnceAuto.ID)
	if err != nil || !stillEnabled.Enabled {
		t.Fatalf("paused bot must NOT consume once automation: got enabled=%v err=%v", stillEnabled.Enabled, err)
	}
}
