package orchestrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Start launches the gopool-managed background Cron and OnceWait scheduler loop.
// Calling Start on an already-started engine is an idempotent no-op.
func (e *WorkflowEngine) Start(ctx context.Context) error {
	if e.IsDraining() {
		return errno.ServerDraining
	}
	e.mu.Lock()
	if e.started {
		e.mu.Unlock()
		return nil
	}
	e.started = true
	e.stopped.Store(false)
	e.stopCh = make(chan struct{})
	loopCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	e.schedCancel = cancel
	e.schedWG.Add(1)
	e.mu.Unlock()

	e.spawn(loopCtx, func() {
		defer e.schedWG.Done()
		e.schedulerLoop(loopCtx)
	})
	return nil
}

// Close gracefully stops the background scheduler and waits for all in-flight
// workflow run goroutines to finish, ensuring zero goroutine leaks.
func (e *WorkflowEngine) Close() {
	e.stopped.Store(true)
	e.mu.Lock()
	wasStarted := e.started
	e.started = false
	schedCancel := e.schedCancel
	e.schedCancel = nil
	stopCh := e.stopCh
	cancels := make([]context.CancelFunc, 0, len(e.runCancels))
	for k, fn := range e.runCancels {
		cancels = append(cancels, fn)
		delete(e.runCancels, k)
	}
	e.mu.Unlock()

	if wasStarted {
		select {
		case <-stopCh:
		default:
			close(stopCh)
		}
	}
	e.wakeScheduler()
	if schedCancel != nil {
		schedCancel()
	}
	e.schedWG.Wait()
	for _, fn := range cancels {
		fn()
	}
	e.wg.Wait()
}

// WaitIdle blocks until all currently spawned workflow runs finish or ctx ends.
func (e *WorkflowEngine) WaitIdle(ctx context.Context) error {
	done := make(chan struct{})
	e.spawn(ctx, func() {
		e.wg.Wait()
		close(done)
	})
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// TriggerWorkflow persists a queued workflow_runs record and dispatches it
// asynchronously according to overlap_policy (skip, queue, or parallel).
func (e *WorkflowEngine) TriggerWorkflow(ctx context.Context, workflowID string, in TriggerWorkflowInput) (*TriggerWorkflowResponse, error) {
	if e.IsDraining() {
		return nil, errno.ServerDraining
	}
	wf, err := e.getWorkflowRow(ctx, workflowID)
	if err != nil {
		return nil, err
	}
	botRow, err := e.requireBot(ctx, wf.BotID)
	if err != nil {
		return nil, err
	}
	authMode := e.resolveAuthMode(ctx, botRow.DefaultHarnessID)
	if err := EnforceWorkflowCLICompliance(
		botRow.DefaultHarnessID,
		authMode,
		WorkflowTriggerKind(wf.TriggerKind),
		wf.ScheduleExpr,
		WorkflowOverlapPolicy(wf.OverlapPolicy),
	); err != nil {
		return nil, err
	}
	source := in.Source
	if source == "" {
		source = WorkflowSourceManual
	}
	payloadJSON, err := normalizeJSONObject(in.EventPayload, false)
	if err != nil {
		return nil, err
	}
	runID, shouldQueue, skippedResp, err := e.reserveWorkflowRunSlot(workflowID, WorkflowOverlapPolicy(wf.OverlapPolicy))
	if err != nil || skippedResp != nil {
		return skippedResp, err
	}
	runRow, err := e.createWorkflowRunRow(ctx, runID, wf.ID, source)
	if err != nil {
		if !shouldQueue {
			e.releaseActiveSlot(workflowID, runID)
		}
		return nil, err
	}
	e.emitWorkflowRunEvent(wf.BotID, rowToWorkflowRunView(runRow), dal.ChangeActionCreated)

	trig := queuedWorkflowTrigger{
		workflowID:     wf.ID,
		workflowRunID:  runRow.ID,
		triggerSource:  source,
		eventName:      cleanOptionalText(in.EventName),
		eventPayload:   payloadJSON,
		overridePrompt: cleanOptionalText(in.OverridePrompt),
		traceparent:    cleanOptionalText(in.Traceparent),
		tracestate:     cleanOptionalText(in.Tracestate),
	}
	e.dispatchOrQueueTrigger(ctx, workflowID, shouldQueue, trig)

	st := WorkflowRunQueued
	return &TriggerWorkflowResponse{
		WorkflowID:    wf.ID,
		WorkflowRunID: &runRow.ID,
		SessionID:     runRow.SessionID,
		Status:        &st,
		Accepted:      true,
		Disposition:   TriggerDispositionQueued,
	}, nil
}

func (e *WorkflowEngine) reserveWorkflowRunSlot(
	workflowID string,
	policy WorkflowOverlapPolicy,
) (runID string, shouldQueue bool, skipped *TriggerWorkflowResponse, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	active := e.activeRuns[workflowID]
	if len(active) > 0 && policy == WorkflowOverlapSkip {
		var activeID string
		for id := range active {
			activeID = id
			break
		}
		return "", false, &TriggerWorkflowResponse{
			WorkflowID:          workflowID,
			Accepted:            false,
			Disposition:         TriggerDispositionSkippedOverlap,
			ActiveWorkflowRunID: &activeID,
		}, nil
	}
	// Reserve the slot before unlocking if we will launch immediately so two
	// concurrent TriggerWorkflow calls under overlap_policy="skip" cannot race.
	runID, err = constants.NewPrefixedID(constants.PrefixWorkflowRun)
	if err != nil {
		return "", false, nil, err
	}
	shouldQueue = len(active) > 0 && policy == WorkflowOverlapQueue
	if !shouldQueue {
		if active == nil {
			active = make(map[string]struct{})
			e.activeRuns[workflowID] = active
		}
		active[runID] = struct{}{}
	}
	return runID, shouldQueue, nil, nil
}

func (e *WorkflowEngine) dispatchOrQueueTrigger(ctx context.Context, workflowID string, shouldQueue bool, trig queuedWorkflowTrigger) {
	if !shouldQueue {
		e.spawnRun(ctx, trig)
		return
	}
	e.mu.Lock()
	if len(e.activeRuns[workflowID]) == 0 {
		if e.activeRuns[workflowID] == nil {
			e.activeRuns[workflowID] = make(map[string]struct{})
		}
		e.activeRuns[workflowID][trig.workflowRunID] = struct{}{}
		e.mu.Unlock()
		e.spawnRun(ctx, trig)
		return
	}
	e.queuedRuns[workflowID] = append(e.queuedRuns[workflowID], trig)
	e.mu.Unlock()
}

// TriggerEvent dispatches eventName to armed OnceWaits and all enabled event
// workflows matching eventName.
func (e *WorkflowEngine) TriggerEvent(ctx context.Context, eventName string, payload json.RawMessage) (*TriggerEventResponse, error) {
	if e.IsDraining() {
		return nil, errno.ServerDraining
	}
	normalized, err := ValidateEventPattern(eventName)
	if err != nil {
		return nil, err
	}
	normPayload, err := normalizeJSONObject(payload, false)
	if err != nil {
		return nil, err
	}
	_, _ = e.onceWaits.DispatchEvent(ctx, normalized, normPayload)

	candidates, err := e.db.ReaderQuery.Workflow.WithContext(ctx).
		Where(
			e.db.ReaderQuery.Workflow.Enabled.Eq(1),
			e.db.ReaderQuery.Workflow.TriggerKind.Eq(string(WorkflowTriggerEvent)),
		).
		Order(e.db.ReaderQuery.Workflow.CreatedAt.Asc(), e.db.ReaderQuery.Workflow.ID.Asc()).
		Find()
	if err != nil {
		return nil, err
	}
	triggered := make([]TriggerWorkflowResponse, 0)
	for _, wf := range candidates {
		if wf.ScheduleExpr == nil || !MatchesEventPattern(*wf.ScheduleExpr, normalized) {
			continue
		}
		if wf.EventFilterJSON != nil && !MatchesEventFilter(parseStoredJSONObject(*wf.EventFilterJSON), normPayload, normalized) {
			continue
		}
		res, tErr := e.TriggerWorkflow(ctx, wf.ID, TriggerWorkflowInput{
			Source:       WorkflowSourceEvent,
			EventName:    &normalized,
			EventPayload: normPayload,
		})
		if tErr != nil {
			return nil, tErr
		}
		if wf.Once != 0 && res.Accepted {
			_ = e.disableOnceWorkflow(ctx, wf)
		}
		triggered = append(triggered, *res)
	}
	return &TriggerEventResponse{
		EventName:    normalized,
		MatchedCount: len(triggered),
		Triggered:    triggered,
	}, nil
}

// TickDue sweeps expired OnceWaits and fires all enabled cron/interval
// workflows whose next_fire_at <= now, advancing next_fire_at atomically.
func (e *WorkflowEngine) TickDue(ctx context.Context) ([]TriggerWorkflowResponse, error) {
	if e.IsDraining() {
		return []TriggerWorkflowResponse{}, nil
	}
	now := e.db.Now()
	_, _ = e.onceWaits.SweepExpired(ctx, now)

	enabledRows, err := e.db.ReaderQuery.Workflow.WithContext(ctx).
		Where(e.db.ReaderQuery.Workflow.Enabled.Eq(1)).
		Order(e.db.ReaderQuery.Workflow.NextFireAt.Asc(), e.db.ReaderQuery.Workflow.ID.Asc()).
		Find()
	if err != nil {
		return nil, err
	}
	results := make([]TriggerWorkflowResponse, 0)
	for _, wf := range enabledRows {
		if res, fired := e.evaluateDueWorkflow(ctx, wf, now); fired {
			results = append(results, res)
		}
	}
	return results, nil
}

func (e *WorkflowEngine) evaluateDueWorkflow(ctx context.Context, wf *model.Workflow, now time.Time) (TriggerWorkflowResponse, bool) {
	if wf.Once != 0 && wf.DeadlineAt != nil {
		if dl, pErr := dal.ParseISO(*wf.DeadlineAt); pErr == nil && !dl.After(now) {
			return e.fireOnceDeadlineWorkflow(ctx, wf)
		}
	}
	if wf.NextFireAt == nil {
		return TriggerWorkflowResponse{}, false
	}
	dueAt, pErr := dal.ParseISO(*wf.NextFireAt)
	if pErr != nil || dueAt.After(now) {
		return TriggerWorkflowResponse{}, false
	}
	return e.fireScheduledWorkflow(ctx, wf, now)
}

func (e *WorkflowEngine) fireOnceDeadlineWorkflow(ctx context.Context, wf *model.Workflow) (TriggerWorkflowResponse, bool) {
	if err := e.disableOnceWorkflow(ctx, wf); err != nil {
		return TriggerWorkflowResponse{}, false
	}
	botRow, err := e.requireBot(ctx, wf.BotID)
	if err != nil || botRow.Enabled == 0 || botRow.Paused != 0 || botRow.ArchivedAt != nil {
		return TriggerWorkflowResponse{}, false
	}
	res, err := e.TriggerWorkflow(ctx, wf.ID, TriggerWorkflowInput{Source: WorkflowSourceSchedule})
	if err != nil {
		return TriggerWorkflowResponse{}, false
	}
	return *res, true
}

func (e *WorkflowEngine) fireScheduledWorkflow(ctx context.Context, wf *model.Workflow, now time.Time) (TriggerWorkflowResponse, bool) {
	if wf.Once != 0 {
		_ = e.disableOnceWorkflow(ctx, wf)
	} else {
		nextFire, hasNext, err := ComputeNextFireAt(WorkflowTriggerKind(wf.TriggerKind), wf.ScheduleExpr, wf.Timezone, now, wf.Enabled != 0)
		var nextISO *string
		if err == nil && hasNext {
			s := dal.FormatISO(nextFire)
			nextISO = &s
		}
		_ = e.updateWorkflowRuntimeFields(ctx, wf.ID, wf.BotID, nil, nil, true, nextISO)
	}
	botRow, err := e.requireBot(ctx, wf.BotID)
	if err != nil || botRow.Enabled == 0 || botRow.Paused != 0 || botRow.ArchivedAt != nil {
		return TriggerWorkflowResponse{}, false
	}
	res, err := e.TriggerWorkflow(ctx, wf.ID, TriggerWorkflowInput{Source: WorkflowSourceSchedule})
	if err != nil {
		if !errors.Is(err, errno.ServerDraining) && e.inboxRecorder != nil {
			appErr := errno.FromError(err)
			_ = e.inboxRecorder.RecordFailure(ctx, InboxFailureInput{
				BotID:        wf.BotID,
				RefID:        wf.ID,
				Title:        fmt.Sprintf("Workflow %q blocked at schedule trigger", wf.Name),
				ErrorCode:    appErr.Key,
				ErrorMessage: appErr.Message,
				HarnessID:    &botRow.DefaultHarnessID,
				Retryable:    false,
			})
		}
		return TriggerWorkflowResponse{}, false
	}
	return *res, true
}

func (e *WorkflowEngine) schedulerLoop(ctx context.Context) {
	for !e.IsDraining() {
		_, _ = e.TickDue(ctx)
		waitDur := e.computeNextSleepDuration(ctx)
		timer := time.NewTimer(waitDur)
		select {
		case <-e.stopCh:
			timer.Stop()
			return
		case <-ctx.Done():
			timer.Stop()
			return
		case <-e.wakeCh:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (e *WorkflowEngine) computeNextSleepDuration(ctx context.Context) time.Duration {
	now := e.db.Now()
	best := e.pollInterval

	rows, err := e.db.ReaderQuery.Workflow.WithContext(ctx).
		Select(e.db.ReaderQuery.Workflow.NextFireAt, e.db.ReaderQuery.Workflow.DeadlineAt, e.db.ReaderQuery.Workflow.Once).
		Where(e.db.ReaderQuery.Workflow.Enabled.Eq(1)).
		Find()
	if err == nil {
		for _, r := range rows {
			if r.NextFireAt != nil {
				if t, pErr := dal.ParseISO(*r.NextFireAt); pErr == nil {
					best = minPositiveDuration(best, t.Sub(now))
				}
			}
			if r.Once != 0 && r.DeadlineAt != nil {
				if t, pErr := dal.ParseISO(*r.DeadlineAt); pErr == nil {
					best = minPositiveDuration(best, t.Sub(now))
				}
			}
		}
	}
	if dl, err := e.onceWaits.EarliestDeadline(ctx); err == nil && dl != nil {
		best = minPositiveDuration(best, dl.Sub(now))
	}
	return best
}

func minPositiveDuration(cur, candidate time.Duration) time.Duration {
	if candidate <= 0 {
		return 10 * time.Millisecond
	}
	if candidate < cur {
		return candidate
	}
	return cur
}

func (e *WorkflowEngine) wakeScheduler() {
	select {
	case e.wakeCh <- struct{}{}:
	default:
	}
}

func (e *WorkflowEngine) registerAsyncRun(parentCtx context.Context) (context.Context, func()) {
	runCtx, cancel := context.WithCancel(context.WithoutCancel(parentCtx))
	e.mu.Lock()
	e.nextCancel++
	id := e.nextCancel
	e.runCancels[id] = cancel
	e.wg.Add(1)
	e.mu.Unlock()
	cleanup := func() {
		cancel()
		e.mu.Lock()
		delete(e.runCancels, id)
		e.mu.Unlock()
		e.wg.Done()
	}
	return runCtx, cleanup
}

func (e *WorkflowEngine) spawnRun(ctx context.Context, trig queuedWorkflowTrigger) {
	runCtx, cleanup := e.registerAsyncRun(ctx)
	e.spawn(runCtx, func() {
		defer cleanup()
		defer e.releaseAndDrainQueue(runCtx, trig.workflowID, trig.workflowRunID)
		e.executeRun(runCtx, trig)
	})
}

func (e *WorkflowEngine) releaseActiveSlot(workflowID, runID string) {
	e.mu.Lock()
	if set, ok := e.activeRuns[workflowID]; ok {
		delete(set, runID)
		if len(set) == 0 {
			delete(e.activeRuns, workflowID)
		}
	}
	e.mu.Unlock()
}

func (e *WorkflowEngine) releaseAndDrainQueue(ctx context.Context, workflowID, runID string) {
	e.mu.Lock()
	if set, ok := e.activeRuns[workflowID]; ok {
		delete(set, runID)
		if len(set) == 0 {
			delete(e.activeRuns, workflowID)
		}
	}
	if e.IsDraining() {
		e.mu.Unlock()
		return
	}
	queue := e.queuedRuns[workflowID]
	if len(queue) > 0 && len(e.activeRuns[workflowID]) == 0 {
		next := queue[0]
		if len(queue) == 1 {
			delete(e.queuedRuns, workflowID)
		} else {
			e.queuedRuns[workflowID] = queue[1:]
		}
		e.activeRuns[workflowID] = map[string]struct{}{next.workflowRunID: {}}
		e.mu.Unlock()
		e.spawnRun(ctx, next)
		return
	}
	e.mu.Unlock()
}
