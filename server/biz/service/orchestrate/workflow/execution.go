package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// executeRun drives a single workflow_runs lifecycle through precheck,
// executor dispatch, secret-redacted summary persistence, optional connector
// delivery, and synchronized workflow runtime metadata updates (last_status,
// last_run_id, and last_run_at == workflow_runs.ended_at).
func (e *Engine) executeRun(ctx context.Context, trig queuedWorkflowTrigger) {
	started := e.db.Now()
	wf, err := e.getWorkflowRow(ctx, trig.workflowID)
	if err != nil {
		e.logger.Warn("workflow: failed to load workflow for execution", "workflow_id", trig.workflowID, "err", err)
		return
	}
	botRow, err := e.requireBot(ctx, wf.BotID)
	if err != nil {
		e.markRunFailed(ctx, wf, trig.workflowRunID, "native", "BOT_NOT_FOUND", err.Error(), started, nil, nil, nil, nil, nil)
		return
	}

	var (
		precheckExit *int64
		precheckOut  *string
	)
	if wf.PrecheckCmd != nil && strings.TrimSpace(*wf.PrecheckCmd) != "" {
		passed, pExit, pOut := e.runPrecheckStage(ctx, wf, botRow, trig.workflowRunID, started)
		precheckExit = pExit
		precheckOut = pOut
		if !passed {
			return
		}
	}

	if _, uErr := e.updateWorkflowRunRow(ctx, trig.workflowRunID, workflowRunUpdate{
		status:         WorkflowRunRunning,
		precheckExit:   precheckExit,
		precheckOutput: precheckOut,
	}); uErr != nil {
		e.logger.Warn("workflow: failed to mark workflow_run running", "workflow_run_id", trig.workflowRunID, "err", uErr)
	}
	lsRun := WorkflowLastRunning
	if uErr := e.updateWorkflowRuntimeFields(ctx, wf.ID, wf.BotID, &trig.workflowRunID, &lsRun, nil, false, nil); uErr != nil {
		e.logger.Warn("workflow: failed to update workflow last_status=running", "workflow_id", wf.ID, "err", uErr)
	}

	promptBase := wf.Prompt
	if trig.overridePrompt != nil && *trig.overridePrompt != "" {
		promptBase = *trig.overridePrompt
	}
	rendered := RenderWorkflowPrompt(promptBase, precheckOut, trig.eventName, trig.eventPayload, trig.eventTrust)

	outcome, boundSID, boundRID, execErr := e.invokeWorkflowExecutor(ctx, wf, botRow, trig, rendered, precheckOut)
	if execErr != nil {
		e.markRunFailed(ctx, wf, trig.workflowRunID, botRow.DefaultHarnessID, "WORKFLOW_EXECUTION_ERROR", execErr.Error(), started, boundSID, boundRID, precheckExit, precheckOut, nil)
		return
	}
	finalSID := coalescePtr(outcome.SessionID, boundSID)
	finalRID := coalescePtr(outcome.RunID, boundRID)
	persistedSummary := e.formatPersistedOutputSummary(outcome.Summary)
	if outcome.Status != "" && outcome.Status != "completed" {
		code := "WORKFLOW_RUN_FAILED"
		if outcome.ErrorCode != nil && *outcome.ErrorCode != "" {
			code = *outcome.ErrorCode
		}
		msg := fmt.Sprintf("Workflow run ended with status %q.", outcome.Status)
		if outcome.ErrorMessage != nil && *outcome.ErrorMessage != "" {
			msg = *outcome.ErrorMessage
		}
		e.markRunFailed(ctx, wf, trig.workflowRunID, botRow.DefaultHarnessID, code, msg, started, finalSID, finalRID, precheckExit, precheckOut, persistedSummary)
		return
	}

	delivStatus, delivReason, delivErr := e.dispatchDelivery(ctx, wf, botRow, trig.workflowRunID, outcome, finalSID, finalRID)
	endedAt := e.db.NowISO()
	dur := e.db.Now().Sub(started).Milliseconds()
	if _, uErr := e.updateWorkflowRunRow(ctx, trig.workflowRunID, workflowRunUpdate{
		status:         WorkflowRunCompleted,
		sessionID:      finalSID,
		runID:          finalRID,
		precheckExit:   precheckExit,
		precheckOutput: precheckOut,
		deliveryStatus: &delivStatus,
		deliveryReason: delivReason,
		outputSummary:  persistedSummary,
		durationMS:     &dur,
		errorMessage:   delivErr,
		endedAt:        &endedAt,
	}); uErr != nil {
		e.logger.Error("workflow: failed to persist completed workflow_run", "workflow_run_id", trig.workflowRunID, "err", uErr)
	}
	lsDone := WorkflowLastCompleted
	if uErr := e.updateWorkflowRuntimeFields(ctx, wf.ID, wf.BotID, &trig.workflowRunID, &lsDone, &endedAt, false, nil); uErr != nil {
		e.logger.Error("workflow: failed to persist workflow last_status=completed", "workflow_id", wf.ID, "err", uErr)
	}
}

func (e *Engine) runPrecheckStage(
	ctx context.Context,
	wf *model.Workflow,
	botRow *model.Bot,
	wfrID string,
	started time.Time,
) (bool, *int64, *string) {
	if _, uErr := e.updateWorkflowRunRow(ctx, wfrID, workflowRunUpdate{status: WorkflowRunPrechecking}); uErr != nil {
		e.logger.Warn("workflow: failed to mark workflow_run prechecking", "workflow_run_id", wfrID, "err", uErr)
	}
	cwd := e.resolvePrecheckCWD(ctx, wf)
	res := e.precheck.Run(ctx, *wf.PrecheckCmd, cwd, time.Duration(wf.PrecheckTimeoutS)*time.Second)
	exit64 := int64(res.ExitCode)
	outCopy := res.Output
	if res.TimedOut || res.Error != "" {
		code := "PRECHECK_ERROR"
		if res.TimedOut {
			code = "PRECHECK_TIMEOUT"
		}
		errMsg := res.Error
		if errMsg == "" {
			errMsg = "Precheck execution failed."
		}
		e.markRunFailed(ctx, wf, wfrID, botRow.DefaultHarnessID, code, errMsg, started, nil, nil, &exit64, &outCopy, nil)
		return false, &exit64, &outCopy
	}
	if res.Skipped() {
		endedAt := e.db.NowISO()
		dur := max(res.DurationMS, e.db.Now().Sub(started).Milliseconds())
		deliv := WorkflowDeliveryStatusSkipped
		reason := DeliveryReasonPrecheckSkipped
		if _, uErr := e.updateWorkflowRunRow(ctx, wfrID, workflowRunUpdate{
			status:         WorkflowRunSkippedPrecheck,
			precheckExit:   &exit64,
			precheckOutput: &outCopy,
			deliveryStatus: &deliv,
			deliveryReason: &reason,
			durationMS:     &dur,
			endedAt:        &endedAt,
		}); uErr != nil {
			e.logger.Warn("workflow: failed to persist skipped_precheck run", "workflow_run_id", wfrID, "err", uErr)
		}
		ls := WorkflowLastSkippedPrecheck
		if uErr := e.updateWorkflowRuntimeFields(ctx, wf.ID, wf.BotID, &wfrID, &ls, &endedAt, false, nil); uErr != nil {
			e.logger.Warn("workflow: failed to persist workflow last_status=skipped_precheck", "workflow_id", wf.ID, "err", uErr)
		}
		return false, &exit64, &outCopy
	}
	return true, &exit64, &outCopy
}

// invokeWorkflowExecutor dispatches the rendered prompt to the injected
// WorkflowExecutorPort. Missing executor fails closed with ServiceUnavailable
// instead of fabricating a completed outcome.
func (e *Engine) invokeWorkflowExecutor(
	ctx context.Context,
	wf *model.Workflow,
	botRow *model.Bot,
	trig queuedWorkflowTrigger,
	rendered string,
	precheckOut *string,
) (ports.WorkflowExecutionOutcome, *string, *string, error) {
	if e.executor == nil {
		return ports.WorkflowExecutionOutcome{}, nil, nil, errno.ServiceUnavailable.WithMessage("Workflow executor is not configured.")
	}
	var boundSID, boundRID *string
	outcome, err := e.executor.Execute(ctx, ports.WorkflowExecutionRequest{
		WorkflowID:     wf.ID,
		WorkflowRunID:  trig.workflowRunID,
		BotID:          wf.BotID,
		HarnessID:      botRow.DefaultHarnessID,
		Prompt:         rendered,
		TriggerSource:  trig.triggerSource,
		WorkflowName:   wf.Name,
		ProjectID:      wf.ProjectID,
		WorktreeID:     wf.WorktreeID,
		PrecheckOutput: precheckOut,
		EventName:      trig.eventName,
		EventPayload:   trig.eventPayload,
		Traceparent:    trig.traceparent,
		Tracestate:     trig.tracestate,
		OnSessionCreated: func(cbCtx context.Context, sid string, rid *string) error {
			sCopy := sid
			boundSID = &sCopy
			if rid != nil {
				boundRID = rid
			}
			if _, uErr := e.updateWorkflowRunRow(cbCtx, trig.workflowRunID, workflowRunUpdate{
				status:    WorkflowRunRunning,
				sessionID: boundSID,
				runID:     boundRID,
			}); uErr != nil {
				e.logger.Warn("workflow: failed to persist session/run binding", "workflow_run_id", trig.workflowRunID, "err", uErr)
			}
			return nil
		},
	})
	return outcome, boundSID, boundRID, err
}

func (e *Engine) dispatchDelivery(
	ctx context.Context,
	wf *model.Workflow,
	botRow *model.Bot,
	wfrID string,
	outcome ports.WorkflowExecutionOutcome,
	sid, rid *string,
) (DeliveryStatus, *DeliveryReason, *string) {
	shouldDeliver, skipReason := EvaluateDeliveryDecision(
		DeliveryPolicy(wf.DeliveryPolicy),
		outcome.Summary,
		outcome.IsAlert,
		wf.TargetConnectorID,
		wf.TargetPeerID,
	)
	if !shouldDeliver {
		r := skipReason
		return WorkflowDeliveryStatusSkipped, &r, nil
	}
	if e.delivery == nil {
		reason := DeliveryReasonDeliveryError
		errMsg := "Outbound connector delivery service is not configured."
		return WorkflowDeliveryStatusFailed, &reason, &errMsg
	}
	summary := e.redactText(outcome.Summary)
	res, err := e.delivery.Deliver(ctx, ports.WorkflowDeliveryRequest{
		WorkflowID:    wf.ID,
		WorkflowRunID: wfrID,
		BotID:         wf.BotID,
		ConnectorID:   *wf.TargetConnectorID,
		PeerID:        *wf.TargetPeerID,
		Summary:       summary,
		IdemKey:       "workflow:" + wfrID,
		SessionID:     sid,
		RunID:         rid,
		IsAlert:       outcome.IsAlert,
	})
	if err != nil {
		safeErr := e.redactText(err.Error())
		e.recordInboxFailure(ctx, wf, wfrID, botRow.DefaultHarnessID, "WORKFLOW_DELIVERY_FAILED", safeErr, sid, rid, wf.TargetConnectorID, true)
		reason := DeliveryReasonDeliveryError
		return WorkflowDeliveryStatusFailed, &reason, &safeErr
	}
	if res.Delivered {
		return WorkflowDeliveryStatusSent, nil, nil
	}
	errMsg := "Workflow summary delivery failed."
	if res.ErrorMessage != nil && *res.ErrorMessage != "" {
		errMsg = *res.ErrorMessage
	}
	code := "WORKFLOW_DELIVERY_FAILED"
	if res.ErrorCode != nil && *res.ErrorCode != "" {
		code = *res.ErrorCode
	}
	safeErr := e.redactText(errMsg)
	e.recordInboxFailure(ctx, wf, wfrID, botRow.DefaultHarnessID, code, safeErr, sid, rid, wf.TargetConnectorID, res.Retryable)
	reason := DeliveryReasonDeliveryError
	return WorkflowDeliveryStatusFailed, &reason, &safeErr
}

func (e *Engine) markRunFailed(
	ctx context.Context,
	wf *model.Workflow,
	wfrID, harnessID, code, message string,
	started time.Time,
	sid, rid *string,
	precheckExit *int64,
	precheckOut *string,
	outputSummary *string,
) {
	safeMsg := strings.TrimSpace(e.redactText(message))
	if safeMsg == "" {
		safeMsg = "Workflow execution failed."
	}
	endedAt := e.db.NowISO()
	dur := e.db.Now().Sub(started).Milliseconds()
	deliv := WorkflowDeliveryStatusSkipped
	reason := DeliveryReasonRunFailed
	if _, uErr := e.updateWorkflowRunRow(ctx, wfrID, workflowRunUpdate{
		status:         WorkflowRunFailed,
		sessionID:      sid,
		runID:          rid,
		precheckExit:   precheckExit,
		precheckOutput: precheckOut,
		deliveryStatus: &deliv,
		deliveryReason: &reason,
		outputSummary:  outputSummary,
		durationMS:     &dur,
		errorMessage:   &safeMsg,
		endedAt:        &endedAt,
	}); uErr != nil {
		e.logger.Error("workflow: failed to persist failed workflow_run", "workflow_run_id", wfrID, "err", uErr)
	}
	lsFail := WorkflowLastFailed
	if uErr := e.updateWorkflowRuntimeFields(ctx, wf.ID, wf.BotID, &wfrID, &lsFail, &endedAt, false, nil); uErr != nil {
		e.logger.Error("workflow: failed to persist workflow last_status=failed", "workflow_id", wf.ID, "err", uErr)
	}
	e.recordInboxFailure(ctx, wf, wfrID, harnessID, code, safeMsg, sid, rid, nil, true)
}

func (e *Engine) handleOnceWaitWake(ctx context.Context, wait *model.OnceWait, state OnceWaitState, outcome json.RawMessage, trust ...*EventTrustContext) {
	if strings.TrimSpace(wait.Prompt) == "" || e.IsDraining() {
		return
	}
	if e.executor == nil {
		e.logger.Error("workflow: once_wait wake dropped because workflow executor is not configured", "wait_id", wait.ID)
		return
	}
	botRow, err := e.requireBot(ctx, wait.OwnerBotID)
	if err != nil || botRow.Enabled == 0 || botRow.Paused != 0 || botRow.ArchivedAt != nil {
		return
	}
	var (
		rendered   string
		src        RunSource
		evName     *string
		sessionID  *string
		projectID  *string
		worktreeID *string
	)
	if wait.OwnerSessionID != nil && strings.TrimSpace(*wait.OwnerSessionID) != "" {
		ownerSID := strings.TrimSpace(*wait.OwnerSessionID)
		if sessRow, sErr := e.db.ReaderQuery.Session.WithContext(ctx).
			Where(e.db.ReaderQuery.Session.ID.Eq(ownerSID)).
			First(); sErr == nil && sessRow != nil && sessRow.ArchivedAt == nil {
			sessionID = &sessRow.ID
			projectID = ports.CleanOptionalText(sessRow.ProjectID)
			worktreeID = ports.CleanOptionalText(sessRow.WorktreeID)
		}
	}
	if state == OnceWaitExpired {
		src = WorkflowSourceSchedule
		rendered = fmt.Sprintf(
			"[Ello once-wait deadline reached (%s)]\nNo matching event arrived before the deadline; inspect current state now.\n\n%s",
			wait.DeadlineAt, wait.Prompt,
		)
	} else {
		src = WorkflowSourceEvent
		et := wait.EventType
		evName = &et
		var verifiedTrust *EventTrustContext
		if len(trust) > 0 {
			verifiedTrust = trust[0]
		}
		rendered = RenderWorkflowPrompt(wait.Prompt, nil, evName, outcome, verifiedTrust)
	}
	runCtx, cleanup := e.registerAsyncRun(ctx)
	e.spawn(runCtx, func() {
		defer cleanup()
		execOutcome, execErr := e.executor.Execute(runCtx, ports.WorkflowExecutionRequest{
			WorkflowID:    wait.ID,
			WorkflowRunID: wait.ID,
			BotID:         wait.OwnerBotID,
			HarnessID:     botRow.DefaultHarnessID,
			SessionID:     sessionID,
			ProjectID:     projectID,
			WorktreeID:    worktreeID,
			Prompt:        rendered,
			TriggerSource: src,
			WorkflowName:  "once-wait:" + wait.EventType,
			EventName:     evName,
			EventPayload:  outcome,
		})
		if execErr != nil {
			e.logger.Error("workflow: once_wait wake execution failed", "wait_id", wait.ID, "event_type", wait.EventType, "err", execErr)
			if e.inboxRecorder != nil {
				h := botRow.DefaultHarnessID
				_ = e.inboxRecorder.RecordFailure(context.WithoutCancel(runCtx), ports.InboxFailureInput{
					BotID:        wait.OwnerBotID,
					RefID:        wait.ID,
					Title:        fmt.Sprintf("Once-wait %q execution failed", wait.EventType),
					ErrorCode:    "ONCE_WAIT_EXECUTION_ERROR",
					ErrorMessage: e.redactText(execErr.Error()),
					HarnessID:    &h,
					Retryable:    true,
				})
			}
			return
		}
		if execOutcome.Status != "" && execOutcome.Status != "completed" {
			e.logger.Warn("workflow: once_wait wake ended non-completed", "wait_id", wait.ID, "status", execOutcome.Status)
		}
	})
}

// formatPersistedOutputSummary redacts secrets from raw model output and
// truncates strictly on UTF-8 rune boundaries to MaxWorkflowOutputSummaryRunes
// while keeping [REDACTED] placeholders intact (never splitting multi-byte
// characters or cutting a redaction marker into "[REDA").
func (e *Engine) formatPersistedOutputSummary(raw string) *string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	redacted := strings.TrimSpace(e.redactText(trimmed))
	if redacted == "" {
		return nil
	}
	placeholder := eventbus.DefaultReplacement
	if rp, ok := e.redactor.(interface{ Replacement() string }); ok && rp.Replacement() != "" {
		placeholder = rp.Replacement()
	}
	bounded := eventbus.TruncateRunesPreservingPlaceholder(redacted, MaxWorkflowOutputSummaryRunes, placeholder)
	return &bounded
}

func (e *Engine) redactText(s string) string {
	if e.redactor == nil || s == "" {
		return s
	}
	return e.redactor.RedactText(s)
}

func coalescePtr(primary, fallback *string) *string {
	if primary != nil {
		return primary
	}
	return fallback
}
