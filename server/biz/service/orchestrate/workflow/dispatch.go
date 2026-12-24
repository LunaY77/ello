package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// TriggerWorkflow persists a queued workflow_runs record and dispatches it
// asynchronously according to overlap_policy (skip, queue, or parallel).
func (e *Engine) TriggerWorkflow(ctx context.Context, workflowID string, in TriggerWorkflowInput) (*TriggerWorkflowResponse, error) {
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
	if err := EnforceWorkflowCLICompliance(
		botRow.DefaultHarnessID,
		e.resolveAuthMode(ctx, botRow.DefaultHarnessID),
		TriggerKind(wf.TriggerKind),
		wf.ScheduleExpr,
		OverlapPolicy(wf.OverlapPolicy),
	); err != nil {
		return nil, err
	}
	source := in.Source
	if source == "" {
		source = WorkflowSourceManual
	}
	payloadJSON, err := ports.NormalizeJSONObject(in.EventPayload, false)
	if err != nil {
		return nil, err
	}
	runID, shouldQueue, skippedResp, err := e.reserveWorkflowRunSlot(workflowID, OverlapPolicy(wf.OverlapPolicy))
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

	trig := queuedWorkflowTrigger{
		workflowID:     wf.ID,
		workflowRunID:  runRow.ID,
		triggerSource:  source,
		eventName:      ports.CleanOptionalText(in.EventName),
		eventPayload:   payloadJSON,
		eventTrust:     in.EventTrust,
		overridePrompt: ports.CleanOptionalText(in.OverridePrompt),
		traceparent:    ports.CleanOptionalText(in.Traceparent),
		tracestate:     ports.CleanOptionalText(in.Tracestate),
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

// TriggerEvent dispatches eventName to armed OnceWaits and all enabled event
// workflows matching eventName. Optional server-verified trust metadata may be
// supplied via trust; untrusted payload fields are never promoted to trust headers.
func (e *Engine) TriggerEvent(ctx context.Context, eventName string, payload json.RawMessage, trust ...*EventTrustContext) (*TriggerEventResponse, error) {
	if e.IsDraining() {
		return nil, errno.ServerDraining
	}
	normalized, err := ValidateEventPattern(eventName)
	if err != nil {
		return nil, err
	}
	normPayload, err := ports.NormalizeJSONObject(payload, false)
	if err != nil {
		return nil, err
	}
	var verifiedTrust *EventTrustContext
	if len(trust) > 0 {
		verifiedTrust = trust[0]
	}
	if _, wErr := e.onceWaits.DispatchEvent(ctx, normalized, normPayload, verifiedTrust); wErr != nil {
		e.logger.Warn("workflow: once_wait event dispatch failed", "event_name", normalized, "err", wErr)
	}
	if e.externalEventWaits != nil {
		refs := []string{normalized}
		if verifiedTrust != nil && strings.TrimSpace(verifiedTrust.Subject) != "" {
			refs = append(refs, normalized+":"+strings.TrimSpace(verifiedTrust.Subject))
		}
		summary := fmt.Sprintf("External event %q matched.", normalized)
		if len(normPayload) > 0 && string(normPayload) != "{}" {
			summary = fmt.Sprintf("External event %q matched: %s", normalized, string(normPayload))
		}
		if _, ewErr := e.externalEventWaits.ResolveExternalEvent(ctx, refs, summary); ewErr != nil {
			e.logger.Warn("workflow: external_event wait resolution failed", "event_name", normalized, "err", ewErr)
		}
	}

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
		if wf.EventFilterJSON != nil && !MatchesEventFilter(ports.ParseStoredJSONObject(*wf.EventFilterJSON), normPayload, normalized) {
			continue
		}
		if wf.Once != 0 {
			claimed, cErr := e.claimOnceWorkflow(ctx, wf)
			if cErr != nil {
				return nil, cErr
			}
			if !claimed {
				continue
			}
		}
		res, tErr := e.TriggerWorkflow(ctx, wf.ID, TriggerWorkflowInput{
			Source:       WorkflowSourceEvent,
			EventName:    &normalized,
			EventPayload: normPayload,
			EventTrust:   verifiedTrust,
		})
		if tErr != nil {
			return nil, tErr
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
func (e *Engine) TickDue(ctx context.Context) ([]TriggerWorkflowResponse, error) {
	if e.IsDraining() {
		return []TriggerWorkflowResponse{}, nil
	}
	now := e.db.Now()
	if _, sErr := e.onceWaits.SweepExpired(ctx, now); sErr != nil {
		e.logger.Warn("workflow: once_wait expiry sweep failed", "err", sErr)
	}
	if sw := e.getEventWaitSweeper(); sw != nil {
		if _, sErr := sw.SweepDueTimeouts(ctx, now); sErr != nil {
			e.logger.Warn("workflow: event_waits timeout sweep failed", "err", sErr)
		}
	}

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

func (e *Engine) evaluateDueWorkflow(ctx context.Context, wf *model.Workflow, now time.Time) (TriggerWorkflowResponse, bool) {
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

func (e *Engine) fireOnceDeadlineWorkflow(ctx context.Context, wf *model.Workflow) (TriggerWorkflowResponse, bool) {
	claimed, err := e.claimOnceWorkflow(ctx, wf)
	if err != nil {
		e.logger.Warn("workflow: failed to claim once-deadline workflow", "workflow_id", wf.ID, "err", err)
		return TriggerWorkflowResponse{}, false
	}
	if !claimed {
		return TriggerWorkflowResponse{}, false
	}
	botRow, err := e.requireBot(ctx, wf.BotID)
	if err != nil || botRow.Enabled == 0 || botRow.Paused != 0 || botRow.ArchivedAt != nil {
		return TriggerWorkflowResponse{}, false
	}
	res, err := e.TriggerWorkflow(ctx, wf.ID, TriggerWorkflowInput{Source: WorkflowSourceSchedule})
	if err != nil {
		e.logger.Warn("workflow: failed to trigger claimed once-deadline workflow", "workflow_id", wf.ID, "err", err)
		return TriggerWorkflowResponse{}, false
	}
	return *res, true
}

func (e *Engine) fireScheduledWorkflow(ctx context.Context, wf *model.Workflow, now time.Time) (TriggerWorkflowResponse, bool) {
	if wf.Once != 0 {
		claimed, err := e.claimOnceWorkflow(ctx, wf)
		if err != nil {
			e.logger.Warn("workflow: failed to claim once scheduled workflow", "workflow_id", wf.ID, "err", err)
			return TriggerWorkflowResponse{}, false
		}
		if !claimed {
			return TriggerWorkflowResponse{}, false
		}
	} else {
		nextFire, hasNext, err := ComputeNextFireAt(TriggerKind(wf.TriggerKind), wf.ScheduleExpr, wf.Timezone, now, wf.Enabled != 0)
		var nextISO *string
		if err != nil {
			e.logger.Error("workflow: failed to compute next_fire_at; skipping trigger to prevent retry storm",
				"workflow_id", wf.ID, "err", err)
			return TriggerWorkflowResponse{}, false
		}
		if hasNext {
			s := dal.FormatISO(nextFire)
			nextISO = &s
		}
		// Advance next_fire_at BEFORE launching the run; if SQLite cannot
		// persist the new timestamp, abort this tick to avoid an infinite
		// fire storm on every scheduler iteration.
		if uErr := e.updateWorkflowRuntimeFields(ctx, wf.ID, wf.BotID, nil, nil, nil, true, nextISO); uErr != nil {
			e.logger.Error("workflow: failed to persist next_fire_at; skipping trigger to prevent fire storm",
				"workflow_id", wf.ID, "err", uErr)
			return TriggerWorkflowResponse{}, false
		}
	}

	botRow, err := e.requireBot(ctx, wf.BotID)
	if err != nil || botRow.Enabled == 0 || botRow.Paused != 0 || botRow.ArchivedAt != nil {
		return TriggerWorkflowResponse{}, false
	}
	res, err := e.TriggerWorkflow(ctx, wf.ID, TriggerWorkflowInput{Source: WorkflowSourceSchedule})
	if err != nil {
		if !errors.Is(err, errno.ServerDraining) && e.inboxRecorder != nil {
			appErr := errno.FromError(err)
			if rErr := e.inboxRecorder.RecordFailure(ctx, ports.InboxFailureInput{
				BotID:        wf.BotID,
				RefID:        wf.ID,
				Title:        fmt.Sprintf("Workflow %q blocked at schedule trigger", wf.Name),
				ErrorCode:    appErr.Key,
				ErrorMessage: appErr.Message,
				HarnessID:    &botRow.DefaultHarnessID,
				Retryable:    false,
			}); rErr != nil {
				e.logger.Warn("workflow: failed to record blocked schedule trigger in inbox", "workflow_id", wf.ID, "err", rErr)
			}
		}
		return TriggerWorkflowResponse{}, false
	}
	return *res, true
}

func (e *Engine) reserveWorkflowRunSlot(
	workflowID string,
	policy OverlapPolicy,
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

func (e *Engine) dispatchOrQueueTrigger(ctx context.Context, workflowID string, shouldQueue bool, trig queuedWorkflowTrigger) {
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
