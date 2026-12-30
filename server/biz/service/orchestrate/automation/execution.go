package automation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// executeRun drives a single automation_runs lifecycle through precheck,
// executor dispatch, secret-redacted summary persistence, optional connector
// delivery, and synchronized automation runtime metadata updates (last_status,
// last_run_id, and last_run_at == automation_runs.ended_at).
func (e *Engine) executeRun(ctx context.Context, trig queuedAutomationTrigger) {
	started := e.db.Now()
	auto, err := e.getAutomationRow(ctx, trig.automationID)
	if err != nil {
		e.logger.Warn("automation: failed to load automation for execution", "automation_id", trig.automationID, "err", err)
		return
	}
	botRow, err := e.requireBot(ctx, auto.BotID)
	if err != nil {
		errCode, errMsg := e.safeErrorSummary(err, errno.NotFound)
		e.markRunFailed(ctx, auto, trig.automationRunID, "native", errCode, errMsg, started, nil, nil, nil, nil, nil)
		return
	}

	var (
		precheckExit *int64
		precheckOut  *string
	)
	if auto.PrecheckCmd != nil && strings.TrimSpace(*auto.PrecheckCmd) != "" {
		passed, pExit, pOut := e.runPrecheckStage(ctx, auto, botRow, trig.automationRunID, started)
		precheckExit = pExit
		precheckOut = pOut
		if !passed {
			return
		}
	}

	if _, uErr := e.updateAutomationRunRow(ctx, trig.automationRunID, automationRunUpdate{
		status:         RunRunning,
		precheckExit:   precheckExit,
		precheckOutput: precheckOut,
	}); uErr != nil {
		e.logger.Warn("automation: failed to mark automation_run running", "automation_run_id", trig.automationRunID, "err", uErr)
	}
	lsRun := LastRunning
	if uErr := e.updateAutomationRuntimeFields(ctx, auto.ID, auto.BotID, &trig.automationRunID, &lsRun, nil, false, nil); uErr != nil {
		e.logger.Warn("automation: failed to update automation last_status=running", "automation_id", auto.ID, "err", uErr)
	}

	promptBase := auto.Prompt
	if trig.overridePrompt != nil && *trig.overridePrompt != "" {
		promptBase = *trig.overridePrompt
	}
	rendered := RenderAutomationPromptWithRedactor(promptBase, precheckOut, trig.eventName, trig.eventPayload, e.redactor, trig.eventTrust)

	outcome, boundSID, boundRID, execErr := e.invokeAutomationExecutor(ctx, auto, botRow, trig, rendered, precheckOut)
	if execErr != nil {
		execCode, execMsg := e.safeErrorSummary(execErr, errno.HarnessExecutionError)
		e.markRunFailed(ctx, auto, trig.automationRunID, botRow.DefaultHarnessID, execCode, execMsg, started, boundSID, boundRID, precheckExit, precheckOut, nil)
		return
	}
	finalSID := coalescePtr(outcome.SessionID, boundSID)
	finalRID := coalescePtr(outcome.RunID, boundRID)
	persistedSummary := e.formatPersistedOutputSummary(outcome.Summary)
	if outcome.Status != "" && outcome.Status != "completed" {
		code := errno.HarnessExecutionError.Code
		if outcome.ErrorCode != nil && *outcome.ErrorCode != "" {
			if spec, ok := errno.Lookup(strings.TrimSpace(*outcome.ErrorCode)); ok {
				code = spec.Code
			}
		}
		msg := fmt.Sprintf("Automation run ended with status %q.", outcome.Status)
		if outcome.ErrorMessage != nil && *outcome.ErrorMessage != "" {
			msg = *outcome.ErrorMessage
		}
		e.markRunFailed(ctx, auto, trig.automationRunID, botRow.DefaultHarnessID, code, msg, started, finalSID, finalRID, precheckExit, precheckOut, persistedSummary)
		return
	}

	delivStatus, delivReason, delivCode, delivErr := e.dispatchDelivery(ctx, auto, botRow, trig.automationRunID, outcome, finalSID, finalRID)
	endedAt := e.db.NowISO()
	dur := e.db.Now().Sub(started).Milliseconds()
	if _, uErr := e.updateAutomationRunRow(ctx, trig.automationRunID, automationRunUpdate{
		status:         RunCompleted,
		sessionID:      finalSID,
		runID:          finalRID,
		precheckExit:   precheckExit,
		precheckOutput: precheckOut,
		deliveryStatus: &delivStatus,
		deliveryReason: delivReason,
		outputSummary:  persistedSummary,
		durationMS:     &dur,
		errorCode:      delivCode,
		errorMessage:   delivErr,
		endedAt:        &endedAt,
	}); uErr != nil {
		e.logger.Error("automation: failed to persist completed automation_run", "automation_run_id", trig.automationRunID, "err", uErr)
	}
	lsDone := LastCompleted
	if uErr := e.updateAutomationRuntimeFields(ctx, auto.ID, auto.BotID, &trig.automationRunID, &lsDone, &endedAt, false, nil); uErr != nil {
		e.logger.Error("automation: failed to persist automation last_status=completed", "automation_id", auto.ID, "err", uErr)
	}
}

func (e *Engine) runPrecheckStage(
	ctx context.Context,
	auto *model.Automation,
	botRow *model.Bot,
	runID string,
	started time.Time,
) (bool, *int64, *string) {
	if _, uErr := e.updateAutomationRunRow(ctx, runID, automationRunUpdate{status: RunPrechecking}); uErr != nil {
		e.logger.Warn("automation: failed to mark automation_run prechecking", "automation_run_id", runID, "err", uErr)
	}
	cwd := e.resolvePrecheckCWD(ctx, auto)
	res := e.precheck.Run(ctx, *auto.PrecheckCmd, cwd, time.Duration(auto.PrecheckTimeoutS)*time.Second)
	exit64 := int64(res.ExitCode)
	outCopy := res.Output
	if res.TimedOut || res.Error != "" {
		code := errno.InternalError.Code
		if res.TimedOut {
			code = errno.Timeout.Code
		}
		errMsg := res.Error
		if errMsg == "" {
			errMsg = "Precheck execution failed."
		}
		e.markRunFailed(ctx, auto, runID, botRow.DefaultHarnessID, code, errMsg, started, nil, nil, &exit64, &outCopy, nil)
		return false, &exit64, &outCopy
	}
	if res.ShouldSkip(auto.SkipOnEmptyStdout != 0) {
		endedAt := e.db.NowISO()
		dur := max(res.DurationMS, e.db.Now().Sub(started).Milliseconds())
		deliv := DeliveryStatusSkipped
		reason := DeliveryReasonPrecheckSkipped
		if _, uErr := e.updateAutomationRunRow(ctx, runID, automationRunUpdate{
			status:         RunSkippedPrecheck,
			precheckExit:   &exit64,
			precheckOutput: &outCopy,
			deliveryStatus: &deliv,
			deliveryReason: &reason,
			durationMS:     &dur,
			endedAt:        &endedAt,
		}); uErr != nil {
			e.logger.Warn("automation: failed to persist skipped_precheck run", "automation_run_id", runID, "err", uErr)
		}
		ls := LastSkippedPrecheck
		if uErr := e.updateAutomationRuntimeFields(ctx, auto.ID, auto.BotID, &runID, &ls, &endedAt, false, nil); uErr != nil {
			e.logger.Warn("automation: failed to persist automation last_status=skipped_precheck", "automation_id", auto.ID, "err", uErr)
		}
		return false, &exit64, &outCopy
	}
	return true, &exit64, &outCopy
}

// invokeAutomationExecutor dispatches the rendered prompt to the injected
// AutomationExecutorPort. Missing executor fails closed with ServiceUnavailable
// instead of fabricating a completed outcome.
func (e *Engine) invokeAutomationExecutor(
	ctx context.Context,
	auto *model.Automation,
	botRow *model.Bot,
	trig queuedAutomationTrigger,
	rendered string,
	precheckOut *string,
) (ports.AutomationExecutionOutcome, *string, *string, error) {
	if e.executor == nil {
		return ports.AutomationExecutionOutcome{}, nil, nil, errno.ServiceUnavailable.WithMessage("Automation executor is not configured.")
	}
	var boundSID, boundRID *string
	outcome, err := e.executor.Execute(ctx, ports.AutomationExecutionRequest{
		AutomationID:    auto.ID,
		AutomationRunID: trig.automationRunID,
		BotID:           auto.BotID,
		HarnessID:       botRow.DefaultHarnessID,
		Prompt:          rendered,
		TriggerSource:   trig.triggerSource,
		AutomationName:  auto.Name,
		ProjectID:       auto.ProjectID,
		WorktreeID:      auto.WorktreeID,
		PrecheckOutput:  precheckOut,
		EventName:       trig.eventName,
		EventPayload:    trig.eventPayload,
		Traceparent:     trig.traceparent,
		Tracestate:      trig.tracestate,
		OnSessionCreated: func(cbCtx context.Context, sid string, rid *string) error {
			sCopy := sid
			boundSID = &sCopy
			if rid != nil {
				boundRID = rid
			}
			if _, uErr := e.updateAutomationRunRow(cbCtx, trig.automationRunID, automationRunUpdate{
				status:    RunRunning,
				sessionID: boundSID,
				runID:     boundRID,
			}); uErr != nil {
				e.logger.Warn("automation: failed to persist session/run binding", "automation_run_id", trig.automationRunID, "err", uErr)
			}
			return nil
		},
	})
	return outcome, boundSID, boundRID, err
}

func (e *Engine) dispatchDelivery(
	ctx context.Context,
	auto *model.Automation,
	botRow *model.Bot,
	runID string,
	outcome ports.AutomationExecutionOutcome,
	sid, rid *string,
) (DeliveryStatus, *DeliveryReason, *string, *string) {
	cleanedSummary := strings.TrimSpace(stripInvisibleFormatAndControlRunes(outcome.Summary))
	shouldDeliver, skipReason := EvaluateDeliveryDecision(
		DeliveryPolicy(auto.DeliveryPolicy),
		cleanedSummary,
		outcome.IsAlert,
		auto.TargetConnectorID,
		auto.TargetPeerID,
	)
	if !shouldDeliver {
		r := skipReason
		return DeliveryStatusSkipped, &r, nil, nil
	}
	if e.delivery == nil {
		reason := DeliveryReasonDeliveryError
		code := errno.ServiceUnavailable.Code
		errMsg := "Outbound connector delivery service is not configured."
		return DeliveryStatusFailed, &reason, &code, &errMsg
	}
	summary := strings.TrimSpace(e.redactText(cleanedSummary))
	res, err := e.delivery.Deliver(ctx, ports.AutomationDeliveryRequest{
		AutomationID:    auto.ID,
		AutomationRunID: runID,
		BotID:           auto.BotID,
		ConnectorID:     *auto.TargetConnectorID,
		PeerID:          *auto.TargetPeerID,
		Summary:         summary,
		IdemKey:         "automation:" + runID,
		SessionID:       sid,
		RunID:           rid,
		IsAlert:         outcome.IsAlert,
	})
	if err != nil {
		code, safeErr := e.safeErrorSummary(err, errno.UpstreamError)
		e.recordInboxFailure(ctx, auto, runID, botRow.DefaultHarnessID, code, safeErr, sid, rid, auto.TargetConnectorID, true)
		reason := DeliveryReasonDeliveryError
		return DeliveryStatusFailed, &reason, &code, &safeErr
	}
	if res.Delivered {
		return DeliveryStatusSent, nil, nil, nil
	}
	errMsg := "Automation summary delivery failed."
	if res.ErrorMessage != nil && *res.ErrorMessage != "" {
		errMsg = *res.ErrorMessage
	}
	code := errno.UpstreamError.Code
	if res.ErrorCode != nil && *res.ErrorCode != "" {
		if spec, ok := errno.Lookup(strings.TrimSpace(*res.ErrorCode)); ok {
			code = spec.Code
		}
	}
	safeErr := e.redactText(errMsg)
	e.recordInboxFailure(ctx, auto, runID, botRow.DefaultHarnessID, code, safeErr, sid, rid, auto.TargetConnectorID, res.Retryable)
	reason := DeliveryReasonDeliveryError
	return DeliveryStatusFailed, &reason, &code, &safeErr
}

func (e *Engine) markRunFailed(
	ctx context.Context,
	auto *model.Automation,
	runID, harnessID, code, message string,
	started time.Time,
	sid, rid *string,
	precheckExit *int64,
	precheckOut *string,
	outputSummary *string,
) {
	safeMsg := strings.TrimSpace(e.redactText(message))
	if safeMsg == "" {
		safeMsg = "Automation execution failed."
	}
	stableCode := errno.InternalError.Code
	if spec, ok := errno.Lookup(strings.TrimSpace(code)); ok {
		stableCode = spec.Code
	}
	endedAt := e.db.NowISO()
	dur := e.db.Now().Sub(started).Milliseconds()
	deliv := DeliveryStatusSkipped
	reason := DeliveryReasonRunFailed
	if _, uErr := e.updateAutomationRunRow(ctx, runID, automationRunUpdate{
		status:         RunFailed,
		sessionID:      sid,
		runID:          rid,
		precheckExit:   precheckExit,
		precheckOutput: precheckOut,
		deliveryStatus: &deliv,
		deliveryReason: &reason,
		outputSummary:  outputSummary,
		durationMS:     &dur,
		errorCode:      &stableCode,
		errorMessage:   &safeMsg,
		endedAt:        &endedAt,
	}); uErr != nil {
		e.logger.Error("automation: failed to persist failed automation_run", "automation_run_id", runID, "err", uErr)
	}
	lsFail := LastFailed
	if uErr := e.updateAutomationRuntimeFields(ctx, auto.ID, auto.BotID, &runID, &lsFail, &endedAt, false, nil); uErr != nil {
		e.logger.Error("automation: failed to persist automation last_status=failed", "automation_id", auto.ID, "err", uErr)
	}
	e.recordInboxFailure(ctx, auto, runID, harnessID, stableCode, safeMsg, sid, rid, nil, true)
}

func (e *Engine) handleOnceWaitWake(ctx context.Context, wait *model.EventWait, state OnceWaitState, outcome json.RawMessage, trust ...*EventTrustContext) {
	if strings.TrimSpace(wait.PromptNote) == "" || e.IsDraining() {
		return
	}
	if e.executor == nil {
		e.logger.Error("automation: once_wait wake dropped because automation executor is not configured", "wait_id", wait.ID)
		return
	}
	botRow, err := e.requireBot(ctx, wait.TargetBotID)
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
	if wait.TargetSessionID != nil && strings.TrimSpace(*wait.TargetSessionID) != "" {
		ownerSID := strings.TrimSpace(*wait.TargetSessionID)
		if sessRow, sErr := e.db.ReaderQuery.Session.WithContext(ctx).
			Where(e.db.ReaderQuery.Session.ID.Eq(ownerSID)).
			First(); sErr == nil && sessRow != nil && sessRow.ArchivedAt == nil {
			sessionID = &sessRow.ID
			projectID = ports.CleanOptionalText(sessRow.ProjectID)
			worktreeID = ports.CleanOptionalText(sessRow.WorktreeID)
		}
	}
	deadlineStr := ""
	if wait.DeadlineAt != nil {
		deadlineStr = *wait.DeadlineAt
	}
	if state == OnceWaitExpired {
		src = SourceSchedule
		rendered = fmt.Sprintf(
			"[Ello once-wait deadline reached (%s)]\nNo matching event arrived before the deadline; inspect current state now.\n\n%s",
			deadlineStr, wait.PromptNote,
		)
	} else {
		src = SourceEvent
		et := wait.MatchRefID
		evName = &et
		var verifiedTrust *EventTrustContext
		if len(trust) > 0 {
			verifiedTrust = trust[0]
		}
		rendered = RenderAutomationPromptWithRedactor(wait.PromptNote, nil, evName, outcome, e.redactor, verifiedTrust)
	}
	runCtx, cleanup, ok := e.registerAsyncRun(ctx)
	if !ok {
		return
	}
	e.spawn(runCtx, func() {
		defer cleanup()
		execOutcome, execErr := e.executor.Execute(runCtx, ports.AutomationExecutionRequest{
			AutomationID:    wait.ID,
			AutomationRunID: wait.ID,
			BotID:           wait.TargetBotID,
			HarnessID:       botRow.DefaultHarnessID,
			SessionID:       sessionID,
			ProjectID:       projectID,
			WorktreeID:      worktreeID,
			Prompt:          rendered,
			TriggerSource:   src,
			AutomationName:  "once-wait:" + wait.MatchRefID,
			IsOnceWait:      true,
			EventName:       evName,
			EventPayload:    outcome,
		})
		if execErr != nil {
			if e.IsDraining() && (errors.Is(execErr, context.Canceled) || runCtx.Err() != nil) {
				return
			}
			e.logger.Error("automation: once_wait wake execution failed", "wait_id", wait.ID, "event_type", wait.MatchRefID, "err", execErr)
			if e.inboxRecorder != nil {
				h := botRow.DefaultHarnessID
				errCode, safeMsg := e.safeErrorSummary(execErr, errno.HarnessExecutionError)
				_ = e.inboxRecorder.RecordFailure(context.WithoutCancel(runCtx), ports.InboxFailureInput{
					BotID:        wait.TargetBotID,
					RefID:        wait.ID,
					Title:        formatOnceWaitFailTitle(wait.MatchRefID),
					ErrorCode:    errCode,
					ErrorMessage: safeMsg,
					HarnessID:    &h,
					Retryable:    true,
				})
			}
			return
		}
		if execOutcome.Status != "" && execOutcome.Status != "completed" {
			e.logger.Warn("automation: once_wait wake ended non-completed", "wait_id", wait.ID, "status", execOutcome.Status)
		}
	})
}

// formatPersistedOutputSummary redacts secrets from raw model output and
// truncates strictly on UTF-8 rune boundaries to MaxAutomationOutputSummaryRunes
// while keeping [REDACTED] placeholders intact (never splitting multi-byte
// characters or cutting a redaction marker into "[REDA").
func (e *Engine) formatPersistedOutputSummary(raw string) *string {
	cleaned := stripInvisibleFormatAndControlRunes(raw)
	trimmed := strings.TrimSpace(cleaned)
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
	bounded := eventbus.TruncateRunesPreservingPlaceholder(redacted, MaxAutomationOutputSummaryRunes, placeholder)
	return &bounded
}

// safeErrorSummary extracts a canonical domain.reason code and secret-redacted
// public detail message without calling .Error() on *errno.Error values (which
// would include "[code]" prefixes and internal causes). Unclassified bare
// errors degrade to fallback.DefaultDetail so internal causes never persist to
// automation_runs.error_message or inbox failure cards.
func (e *Engine) safeErrorSummary(err error, fallback errno.Spec) (code, detail string) {
	if appErr, ok := errno.AsError(err); ok {
		d := strings.TrimSpace(e.redactText(appErr.Detail()))
		if d == "" {
			d = appErr.Spec().DefaultDetail
		}
		return appErr.Code(), d
	}
	return fallback.Code, fallback.DefaultDetail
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
