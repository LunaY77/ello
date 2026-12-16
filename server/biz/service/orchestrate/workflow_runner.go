package orchestrate

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
)

func (e *WorkflowEngine) executeRun(ctx context.Context, trig queuedWorkflowTrigger) {
	started := e.db.Now()
	wf, err := e.getWorkflowRow(ctx, trig.workflowID)
	if err != nil {
		return
	}
	botRow, err := e.requireBot(ctx, wf.BotID)
	if err != nil {
		e.markRunFailed(ctx, wf, trig.workflowRunID, "native", "BOT_NOT_FOUND", err.Error(), started, nil, nil, nil, nil)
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

	e.runExecutorAndDeliverStage(ctx, wf, botRow, trig, precheckExit, precheckOut, started)
}

func (e *WorkflowEngine) runPrecheckStage(
	ctx context.Context,
	wf *model.Workflow,
	botRow *model.Bot,
	wfrID string,
	started time.Time,
) (bool, *int64, *string) {
	if row, err := e.updateWorkflowRunRow(ctx, wfrID, workflowRunUpdate{status: WorkflowRunPrechecking}); err == nil {
		e.emitWorkflowRunEvent(wf.BotID, rowToWorkflowRunView(row), dal.ChangeActionUpdated)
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
		e.markRunFailed(ctx, wf, wfrID, botRow.DefaultHarnessID, code, errMsg, started, nil, nil, &exit64, &outCopy)
		return false, &exit64, &outCopy
	}
	if res.Skipped() {
		dur := max(res.DurationMS, e.db.Now().Sub(started).Milliseconds())
		deliv := WorkflowDeliveryStatusSkipped
		if row, err := e.updateWorkflowRunRow(ctx, wfrID, workflowRunUpdate{
			status:         WorkflowRunSkippedPrecheck,
			precheckExit:   &exit64,
			precheckOutput: &outCopy,
			deliveryStatus: &deliv,
			durationMS:     &dur,
		}); err == nil {
			e.emitWorkflowRunEvent(wf.BotID, rowToWorkflowRunView(row), dal.ChangeActionUpdated)
		}
		ls := WorkflowLastSkippedPrecheck
		_ = e.updateWorkflowRuntimeFields(ctx, wf.ID, wf.BotID, &wfrID, &ls, false, nil)
		return false, &exit64, &outCopy
	}
	return true, &exit64, &outCopy
}

func (e *WorkflowEngine) runExecutorAndDeliverStage(
	ctx context.Context,
	wf *model.Workflow,
	botRow *model.Bot,
	trig queuedWorkflowTrigger,
	precheckExit *int64,
	precheckOut *string,
	started time.Time,
) {
	if row, err := e.updateWorkflowRunRow(ctx, trig.workflowRunID, workflowRunUpdate{
		status:         WorkflowRunRunning,
		precheckExit:   precheckExit,
		precheckOutput: precheckOut,
	}); err == nil {
		e.emitWorkflowRunEvent(wf.BotID, rowToWorkflowRunView(row), dal.ChangeActionUpdated)
	}
	lsRun := WorkflowLastRunning
	_ = e.updateWorkflowRuntimeFields(ctx, wf.ID, wf.BotID, &trig.workflowRunID, &lsRun, false, nil)

	promptBase := wf.Prompt
	if trig.overridePrompt != nil && *trig.overridePrompt != "" {
		promptBase = *trig.overridePrompt
	}
	rendered := RenderWorkflowPrompt(promptBase, precheckOut, trig.eventName, trig.eventPayload)

	outcome, boundSID, boundRID, execErr := e.invokeWorkflowExecutor(ctx, wf, botRow, trig, rendered, precheckOut)
	if execErr != nil {
		e.markRunFailed(ctx, wf, trig.workflowRunID, botRow.DefaultHarnessID, "WORKFLOW_EXECUTION_ERROR", execErr.Error(), started, boundSID, boundRID, precheckExit, precheckOut)
		return
	}
	finalSID := coalescePtr(outcome.SessionID, boundSID)
	finalRID := coalescePtr(outcome.RunID, boundRID)
	if outcome.Status != "" && outcome.Status != "completed" {
		code, msg := resolveOutcomeFailure(outcome)
		e.markRunFailed(ctx, wf, trig.workflowRunID, botRow.DefaultHarnessID, code, msg, started, finalSID, finalRID, precheckExit, precheckOut)
		return
	}

	delivStatus, delivErr := e.dispatchDelivery(ctx, wf, botRow, trig.workflowRunID, outcome, finalSID, finalRID)
	dur := e.db.Now().Sub(started).Milliseconds()
	if row, err := e.updateWorkflowRunRow(ctx, trig.workflowRunID, workflowRunUpdate{
		status:         WorkflowRunCompleted,
		sessionID:      finalSID,
		runID:          finalRID,
		precheckExit:   precheckExit,
		precheckOutput: precheckOut,
		deliveryStatus: &delivStatus,
		durationMS:     &dur,
		errorMessage:   delivErr,
	}); err == nil {
		e.emitWorkflowRunEvent(wf.BotID, rowToWorkflowRunView(row), dal.ChangeActionUpdated)
	}
	lsDone := WorkflowLastCompleted
	_ = e.updateWorkflowRuntimeFields(ctx, wf.ID, wf.BotID, &trig.workflowRunID, &lsDone, false, nil)
}

func (e *WorkflowEngine) invokeWorkflowExecutor(
	ctx context.Context,
	wf *model.Workflow,
	botRow *model.Bot,
	trig queuedWorkflowTrigger,
	rendered string,
	precheckOut *string,
) (WorkflowExecutionOutcome, *string, *string, error) {
	if e.executor == nil {
		return WorkflowExecutionOutcome{Status: "completed"}, nil, nil, nil
	}
	var boundSID, boundRID *string
	outcome, err := e.executor.Execute(ctx, WorkflowExecutionRequest{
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
			if r, uErr := e.updateWorkflowRunRow(cbCtx, trig.workflowRunID, workflowRunUpdate{
				status:    WorkflowRunRunning,
				sessionID: boundSID,
				runID:     boundRID,
			}); uErr == nil {
				e.emitWorkflowRunEvent(wf.BotID, rowToWorkflowRunView(r), dal.ChangeActionUpdated)
			}
			return nil
		},
	})
	return outcome, boundSID, boundRID, err
}

func coalescePtr(primary, fallback *string) *string {
	if primary != nil {
		return primary
	}
	return fallback
}

func resolveOutcomeFailure(outcome WorkflowExecutionOutcome) (string, string) {
	code := "WORKFLOW_RUN_FAILED"
	if outcome.ErrorCode != nil && *outcome.ErrorCode != "" {
		code = *outcome.ErrorCode
	}
	msg := fmt.Sprintf("Workflow run ended with status %q.", outcome.Status)
	if outcome.ErrorMessage != nil && *outcome.ErrorMessage != "" {
		msg = *outcome.ErrorMessage
	}
	return code, msg
}

func (e *WorkflowEngine) dispatchDelivery(
	ctx context.Context,
	wf *model.Workflow,
	botRow *model.Bot,
	wfrID string,
	outcome WorkflowExecutionOutcome,
	sid, rid *string,
) (WorkflowDeliveryStatus, *string) {
	if e.delivery == nil || !ShouldDeliverSummary(WorkflowDeliveryPolicy(wf.DeliveryPolicy), outcome.Summary, outcome.IsAlert, wf.TargetConnectorID, wf.TargetPeerID) {
		return WorkflowDeliveryStatusSkipped, nil
	}
	summary := outcome.Summary
	if e.redactor != nil {
		summary = e.redactor.RedactText(summary)
	}
	res, err := e.delivery.Deliver(ctx, WorkflowDeliveryRequest{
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
		return WorkflowDeliveryStatusFailed, &safeErr
	}
	if res.Delivered {
		return WorkflowDeliveryStatusSent, nil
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
	return WorkflowDeliveryStatusFailed, &safeErr
}

func (e *WorkflowEngine) markRunFailed(
	ctx context.Context,
	wf *model.Workflow,
	wfrID, harnessID, code, message string,
	started time.Time,
	sid, rid *string,
	precheckExit *int64,
	precheckOut *string,
) {
	safeMsg := strings.TrimSpace(e.redactText(message))
	if safeMsg == "" {
		safeMsg = "Workflow execution failed."
	}
	dur := e.db.Now().Sub(started).Milliseconds()
	deliv := WorkflowDeliveryStatusSkipped
	if row, err := e.updateWorkflowRunRow(ctx, wfrID, workflowRunUpdate{
		status:         WorkflowRunFailed,
		sessionID:      sid,
		runID:          rid,
		precheckExit:   precheckExit,
		precheckOutput: precheckOut,
		deliveryStatus: &deliv,
		durationMS:     &dur,
		errorMessage:   &safeMsg,
	}); err == nil {
		e.emitWorkflowRunEvent(wf.BotID, rowToWorkflowRunView(row), dal.ChangeActionUpdated)
	}
	lsFail := WorkflowLastFailed
	_ = e.updateWorkflowRuntimeFields(ctx, wf.ID, wf.BotID, &wfrID, &lsFail, false, nil)
	e.recordInboxFailure(ctx, wf, wfrID, harnessID, code, safeMsg, sid, rid, nil, true)
}

func (e *WorkflowEngine) handleOnceWaitWake(ctx context.Context, wait *model.OnceWait, state OnceWaitState, outcome json.RawMessage) {
	if e.events != nil {
		e.events.PublishNamed(
			"once_wait.woken",
			"once_wait",
			wait.ID,
			dal.ChangeActionUpdated,
			nil,
			onceWaitOutboxPatch{WaitID: wait.ID, State: string(state), EventType: wait.EventType, WorkItemID: wait.WorkItemID},
			map[string]string{"bot_id": wait.OwnerBotID},
			0,
		)
	}
	if strings.TrimSpace(wait.Prompt) == "" || e.IsDraining() || e.executor == nil {
		return
	}
	botRow, err := e.requireBot(ctx, wait.OwnerBotID)
	if err != nil || botRow.Enabled == 0 || botRow.Paused != 0 || botRow.ArchivedAt != nil {
		return
	}
	var (
		rendered string
		src      WorkflowRunSource
		evName   *string
	)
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
		rendered = RenderWorkflowPrompt(wait.Prompt, nil, evName, outcome)
	}
	runCtx, cleanup := e.registerAsyncRun(ctx)
	e.spawn(runCtx, func() {
		defer cleanup()
		_, _ = e.executor.Execute(runCtx, WorkflowExecutionRequest{
			WorkflowID:    wait.ID,
			WorkflowRunID: wait.ID,
			BotID:         wait.OwnerBotID,
			HarnessID:     botRow.DefaultHarnessID,
			Prompt:        rendered,
			TriggerSource: src,
			WorkflowName:  "once-wait:" + wait.EventType,
			EventName:     evName,
			EventPayload:  outcome,
		})
	})
}
