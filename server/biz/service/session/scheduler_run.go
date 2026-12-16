package session

import (
	"context"
	"fmt"
	"strings"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
)

func (s *RunScheduler) spawnManagedRunLocked(
	ctx context.Context,
	sessRow *model.Session,
	inputs []RunInputItem,
	triggerKind string,
	priority int64,
	runID string,
	dispatchID *string,
) error {
	return s.spawnManagedRunWithHandoffLocked(ctx, sessRow, inputs, triggerKind, priority, runID, dispatchID, "")
}

func (s *RunScheduler) spawnManagedRunWithHandoffLocked(
	ctx context.Context,
	sessRow *model.Session,
	inputs []RunInputItem,
	triggerKind string,
	priority int64,
	runID string,
	dispatchID *string,
	handoffContext string,
) error {
	freshSess, switchHandoff, err := s.applyPendingHarnessSwitch(ctx, sessRow, runID)
	if err != nil {
		return err
	}
	sessRow = freshSess
	mergedHandoff := joinNonEmpty("\n\n", switchHandoff, handoffContext)

	now := s.db.NowISO()
	runRow := &model.Run{
		ID:          runID,
		SessionID:   sessRow.ID,
		BotID:       sessRow.BotID,
		HarnessID:   sessRow.HarnessID,
		Status:      string(RunStatusQueued),
		TriggerKind: triggerKind,
		Priority:    priority,
		CreatedAt:   now,
		DispatchID:  cloneStringPtr(dispatchID),
	}
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.Run.WithContext(ctx).Create(runRow); cErr != nil {
			return nil, fmt.Errorf("insert run %q: %w", runID, cErr)
		}
		return []dal.OutboxEvent{{
			Entity:   "run",
			Action:   dal.ChangeActionCreated,
			EntityID: runID,
			Scope:    map[string]string{"bot_id": sessRow.BotID, "session_id": sessRow.ID, "run_id": runID},
			Patch:    runStatusPatch{Status: string(RunStatusQueued)},
		}}, nil
	})
	if err != nil {
		return err
	}

	harnessID := NormalizeHarnessID(sessRow.HarnessID)
	s.publishRunState(sessRow.ID, harnessID, runID, RunStatusQueued)

	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	active := &activeRunState{
		runID:            runID,
		sessionID:        sessRow.ID,
		botID:            sessRow.BotID,
		harnessID:        harnessID,
		dispatchID:       cloneStringPtr(dispatchID),
		cancelFunc:       cancel,
		drainQueueOnExit: true,
		done:             make(chan struct{}),
	}
	s.activeMu.Lock()
	s.activeBySession[sessRow.ID] = active
	s.activeByRun[runID] = active
	s.activeMu.Unlock()

	sessCopy := *sessRow
	gopool.CtxGo(runCtx, func() {
		s.executeRun(runCtx, &sessCopy, active, inputs, triggerKind, priority, mergedHandoff)
	})
	return nil
}

func joinNonEmpty(sep string, parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, sep)
}

func (s *RunScheduler) executeRun(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	inputs []RunInputItem,
	triggerKind string,
	priority int64,
	handoffMarkdown string,
) {
	defer s.finalizeActiveRun(ctx, active)

	persistCtx := context.WithoutCancel(ctx)
	permit, err := s.gate.Acquire(ctx, active.runID, active.botID, active.harnessID, priority, IsBackgroundTrigger(triggerKind))
	if err != nil {
		s.persistTerminalOutcome(persistCtx, sessRow, active, RunOutcome{Status: RunStatusCancelled})
		return
	}
	defer s.gate.Release(permit)

	if _, staggerErr := s.gate.ApplyLaunchStagger(ctx, active.harnessID); staggerErr != nil {
		s.persistTerminalOutcome(persistCtx, sessRow, active, RunOutcome{Status: RunStatusCancelled})
		return
	}

	if _, uErr := s.updateRunStatus(ctx, active.runID, sessRow.ID, sessRow.BotID, RunStatusRunning, nil, nil); uErr != nil {
		s.logger.WarnContext(ctx, "failed to mark run running", "run_id", active.runID, "error", uErr)
	}
	s.publishRunState(sessRow.ID, active.harnessID, active.runID, RunStatusRunning)

	outcome := s.invokeRunner(ctx, sessRow, active, inputs, handoffMarkdown)
	s.persistTerminalOutcome(persistCtx, sessRow, active, outcome)
}

func (s *RunScheduler) invokeRunner(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	inputs []RunInputItem,
	handoffMarkdown string,
) RunOutcome {
	if s.runner == nil {
		return RunOutcome{
			Status:        RunStatusCompleted,
			AssistantText: "",
		}
	}
	req := s.buildRunExecRequest(ctx, sessRow, active, inputs, handoffMarkdown)
	handle, err := s.runner.StartRun(ctx, req)
	if err != nil {
		if ctx.Err() != nil {
			return RunOutcome{Status: RunStatusCancelled}
		}
		msg := err.Error()
		code := "HARNESS_PROCESS_ERROR"
		return RunOutcome{Status: RunStatusFailed, ErrorCode: &code, ErrorMessage: &msg}
	}

	active.mu.Lock()
	active.handle = handle
	cancelled := active.cancelRequested
	active.mu.Unlock()
	if cancelled {
		_ = handle.Cancel(context.WithoutCancel(ctx))
	}
	if pid := handle.PID(); pid > 0 {
		s.recordRunPID(ctx, active.runID, int64(pid))
	}

	outcome, waitErr := handle.Wait(ctx)
	if waitErr != nil {
		if ctx.Err() != nil {
			return RunOutcome{Status: RunStatusCancelled}
		}
		msg := waitErr.Error()
		code := "HARNESS_PROCESS_ERROR"
		return RunOutcome{Status: RunStatusFailed, ErrorCode: &code, ErrorMessage: &msg}
	}
	if outcome.Status == "" {
		outcome.Status = RunStatusCompleted
	}
	return outcome
}

func (s *RunScheduler) buildRunExecRequest(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	inputs []RunInputItem,
	handoffMarkdown string,
) RunExecRequest {
	var botRow *model.Bot
	if b, err := s.db.ReaderQuery.Bot.WithContext(ctx).Where(s.db.ReaderQuery.Bot.ID.Eq(sessRow.BotID)).First(); err == nil {
		botRow = b
	}
	eff := resolveEffectiveConfig(sessRow, botRow)
	modelName := ""
	if eff.Model != nil {
		modelName = *eff.Model
	}
	cwd := ""
	if sessRow.WorktreeID != nil {
		if wt, err := s.db.ReaderQuery.Worktree.WithContext(ctx).Where(s.db.ReaderQuery.Worktree.ID.Eq(*sessRow.WorktreeID)).First(); err == nil {
			cwd = wt.Path
		}
	}
	var harnessRef *string
	if sessRow.HarnessRefStale == 0 {
		harnessRef = cloneStringPtr(sessRow.HarnessRef)
	}
	return RunExecRequest{
		RunID:           active.runID,
		SessionID:       sessRow.ID,
		BotID:           sessRow.BotID,
		HarnessID:       active.harnessID,
		HarnessRef:      harnessRef,
		Model:           modelName,
		Effort:          eff.Effort,
		Fast:            eff.Fast,
		PermissionMode:  eff.PermissionMode,
		CWD:             cwd,
		HandoffMarkdown: handoffMarkdown,
		Inputs:          inputs,
		EventBus:        s.bus,
	}
}

func (s *RunScheduler) finalizeActiveRun(ctx context.Context, active *activeRunState) {
	s.activeMu.Lock()
	if s.activeBySession[active.sessionID] == active {
		delete(s.activeBySession, active.sessionID)
	}
	if s.activeByRun[active.runID] == active {
		delete(s.activeByRun, active.runID)
	}
	s.activeMu.Unlock()

	active.mu.Lock()
	shouldDrain := active.drainQueueOnExit
	cancelFn := active.cancelFunc
	active.mu.Unlock()
	if cancelFn != nil {
		cancelFn()
	}
	close(active.done)

	if shouldDrain {
		s.scheduleQueueDrain(ctx, active.sessionID)
	}
}

func (s *RunScheduler) drainNextQueuedItem(ctx context.Context, sessionID string) {
	mu := s.SessionLock(sessionID)
	mu.Lock()
	defer mu.Unlock()

	s.activeMu.Lock()
	busy := s.activeBySession[sessionID] != nil
	s.activeMu.Unlock()
	if busy {
		return
	}
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return
	}
	rq := s.db.ReaderQuery.RunQueueItem
	rows, err := rq.WithContext(ctx).
		Where(rq.SessionID.Eq(sessionID), rq.Status.Eq(string(QueueStatusQueued))).
		Order(rq.Position.Asc(), rq.CreatedAt.Asc()).
		Find()
	if err != nil {
		return
	}
	now := s.db.NowISO()
	var nextRow *model.RunQueueItem
	for _, row := range rows {
		if row.NotBeforeAt == nil || *row.NotBeforeAt <= now {
			nextRow = row
			break
		}
	}
	if nextRow == nil {
		return
	}
	consumed, runID, err := s.consumeQueuedItemLocked(ctx, sessRow, nextRow)
	if err != nil {
		return
	}
	nextInput := deserializeQueueInput(consumed)
	_ = s.spawnManagedRunLocked(ctx, sessRow, []RunInputItem{nextInput}, consumed.TriggerKind, consumed.Priority, runID, consumed.DispatchID)
}

func (s *RunScheduler) consumeQueuedItemLocked(
	ctx context.Context,
	sessRow *model.Session,
	qRow *model.RunQueueItem,
) (*model.RunQueueItem, string, error) {
	consumedStatus := string(QueueStatusConsumed)
	consumed, err := s.applyQueueItemUpdates(ctx, sessRow, qRow.ID, queueItemUpdateSpec{
		status:    &consumedStatus,
		updatedAt: s.db.NowISO(),
	}, dal.ChangeActionStateChanged)
	if err != nil {
		return nil, "", err
	}
	s.publishQueueUpdated(sessRow, consumed)
	runID := constants.MustNewPrefixedID(constants.PrefixRun)
	nextInput := deserializeQueueInput(consumed)
	if _, err := s.appendUserTurnNode(ctx, sessRow, nextInput, &runID); err != nil {
		return nil, "", err
	}
	return consumed, runID, nil
}
