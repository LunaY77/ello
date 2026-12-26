package automation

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

// TriggerAutomation persists a queued automation_runs record and dispatches it
// asynchronously according to overlap_policy (skip, queue, or parallel).
func (e *Engine) TriggerAutomation(ctx context.Context, automationID string, in TriggerAutomationInput) (*TriggerAutomationResponse, error) {
	if e.IsDraining() {
		return nil, errno.ServiceUnavailable
	}
	auto, err := e.getAutomationRow(ctx, automationID)
	if err != nil {
		return nil, err
	}
	botRow, err := e.requireBot(ctx, auto.BotID)
	if err != nil {
		return nil, err
	}
	if err := EnforceAutomationCLICompliance(
		botRow.DefaultHarnessID,
		e.resolveAuthMode(ctx, botRow.DefaultHarnessID),
		TriggerKind(auto.TriggerKind),
		auto.ScheduleExpr,
		OverlapPolicy(auto.OverlapPolicy),
	); err != nil {
		return nil, err
	}
	source := in.Source
	if source == "" {
		source = SourceManual
	}
	payloadJSON, err := ports.NormalizeJSONObject(in.EventPayload, false)
	if err != nil {
		return nil, err
	}
	runID, shouldQueue, skippedResp, err := e.reserveAutomationRunSlot(automationID, OverlapPolicy(auto.OverlapPolicy))
	if err != nil || skippedResp != nil {
		return skippedResp, err
	}
	runRow, err := e.createAutomationRunRow(ctx, runID, auto.ID, source)
	if err != nil {
		if !shouldQueue {
			e.releaseActiveSlot(automationID, runID)
		}
		return nil, err
	}

	trig := queuedAutomationTrigger{
		automationID:    auto.ID,
		automationRunID: runRow.ID,
		triggerSource:   source,
		eventName:       ports.CleanOptionalText(in.EventName),
		eventPayload:    payloadJSON,
		eventTrust:      in.EventTrust,
		overridePrompt:  ports.CleanOptionalText(in.OverridePrompt),
		traceparent:     ports.CleanOptionalText(in.Traceparent),
		tracestate:      ports.CleanOptionalText(in.Tracestate),
	}
	e.dispatchOrQueueTrigger(ctx, automationID, shouldQueue, trig)

	st := RunQueued
	return &TriggerAutomationResponse{
		AutomationID:    auto.ID,
		AutomationRunID: &runRow.ID,
		SessionID:       runRow.SessionID,
		Status:          &st,
		Accepted:        true,
		Disposition:     TriggerDispositionQueued,
	}, nil
}

// TriggerEvent dispatches eventName to armed OnceWaits and all enabled event
// automations matching eventName. Optional server-verified trust metadata may be
// supplied via trust; untrusted payload fields are never promoted to trust headers.
func (e *Engine) TriggerEvent(ctx context.Context, eventName string, payload json.RawMessage, trust ...*EventTrustContext) (*TriggerEventResponse, error) {
	if e.IsDraining() {
		return nil, errno.ServiceUnavailable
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
		e.logger.Warn("automation: once_wait event dispatch failed", "event_name", normalized, "err", wErr)
	}
	if extWaits := e.getExternalEventWaits(); extWaits != nil {
		refs := []string{normalized}
		if verifiedTrust != nil && strings.TrimSpace(verifiedTrust.Subject) != "" {
			refs = append(refs, normalized+":"+strings.TrimSpace(verifiedTrust.Subject))
		}
		summary := e.buildExternalEventSummary(normalized, normPayload, verifiedTrust)
		if _, ewErr := extWaits.ResolveExternalEvent(ctx, refs, summary); ewErr != nil {
			e.logger.Warn("automation: external_event wait resolution failed", "event_name", normalized, "err", ewErr)
		}
	}

	candidates, err := e.db.ReaderQuery.Automation.WithContext(ctx).
		Where(
			e.db.ReaderQuery.Automation.Enabled.Eq(1),
			e.db.ReaderQuery.Automation.TriggerKind.Eq(string(TriggerEvent)),
		).
		Order(e.db.ReaderQuery.Automation.CreatedAt.Asc(), e.db.ReaderQuery.Automation.ID.Asc()).
		Find()
	if err != nil {
		return nil, err
	}
	triggered := make([]TriggerAutomationResponse, 0)
	for _, auto := range candidates {
		if auto.ScheduleExpr == nil || !MatchesEventPattern(*auto.ScheduleExpr, normalized) {
			continue
		}
		if auto.EventFilterJSON != nil && !MatchesEventFilter(ports.ParseStoredJSONObject(*auto.EventFilterJSON), normPayload, normalized) {
			continue
		}
		// Check Bot eligibility BEFORE claiming a one-shot automation so a
		// temporarily paused Bot never silently consumes and disables it.
		botRow, bErr := e.requireBot(ctx, auto.BotID)
		if bErr != nil {
			e.logger.Warn("automation: skipping event trigger for unavailable bot",
				"automation_id", auto.ID, "bot_id", auto.BotID, "event_name", normalized, "err", bErr)
			continue
		}
		if botRow.Enabled == 0 || botRow.Paused != 0 || botRow.ArchivedAt != nil {
			continue
		}
		if auto.Once != 0 {
			claimed, cErr := e.claimOnceAutomation(ctx, auto)
			if cErr != nil {
				e.logger.Warn("automation: failed to claim once event automation",
					"automation_id", auto.ID, "event_name", normalized, "err", cErr)
				continue
			}
			if !claimed {
				continue
			}
		}
		res, tErr := e.TriggerAutomation(ctx, auto.ID, TriggerAutomationInput{
			Source:       SourceEvent,
			EventName:    &normalized,
			EventPayload: normPayload,
			EventTrust:   verifiedTrust,
		})
		if tErr != nil {
			e.logger.Warn("automation: event trigger failed; continuing remaining matched automations",
				"automation_id", auto.ID, "event_name", normalized, "err", tErr)
			continue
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
// automations whose next_fire_at <= now, advancing next_fire_at atomically.
func (e *Engine) TickDue(ctx context.Context) ([]TriggerAutomationResponse, error) {
	if e.IsDraining() {
		return []TriggerAutomationResponse{}, nil
	}
	now := e.db.Now()
	if _, sErr := e.onceWaits.SweepExpired(ctx, now); sErr != nil {
		e.logger.Warn("automation: once_wait expiry sweep failed", "err", sErr)
	}
	if sw := e.getEventWaitSweeper(); sw != nil {
		if _, sErr := sw.SweepDueTimeouts(ctx, now); sErr != nil {
			e.logger.Warn("automation: event_waits timeout sweep failed", "err", sErr)
		}
	}

	enabledRows, err := e.db.ReaderQuery.Automation.WithContext(ctx).
		Where(e.db.ReaderQuery.Automation.Enabled.Eq(1)).
		Order(e.db.ReaderQuery.Automation.NextFireAt.Asc(), e.db.ReaderQuery.Automation.ID.Asc()).
		Find()
	if err != nil {
		return nil, err
	}
	results := make([]TriggerAutomationResponse, 0)
	for _, auto := range enabledRows {
		if res, fired := e.evaluateDueAutomation(ctx, auto, now); fired {
			results = append(results, res)
		}
	}
	return results, nil
}

func (e *Engine) evaluateDueAutomation(ctx context.Context, auto *model.Automation, now time.Time) (TriggerAutomationResponse, bool) {
	if auto.Once != 0 && auto.DeadlineAt != nil {
		if dl, pErr := dal.ParseISO(*auto.DeadlineAt); pErr == nil && !dl.After(now) {
			return e.fireOnceDeadlineAutomation(ctx, auto)
		}
	}
	if auto.NextFireAt == nil {
		return TriggerAutomationResponse{}, false
	}
	dueAt, pErr := dal.ParseISO(*auto.NextFireAt)
	if pErr != nil || dueAt.After(now) {
		return TriggerAutomationResponse{}, false
	}
	return e.fireScheduledAutomation(ctx, auto, now)
}

func (e *Engine) fireOnceDeadlineAutomation(ctx context.Context, auto *model.Automation) (TriggerAutomationResponse, bool) {
	botRow, err := e.requireBot(ctx, auto.BotID)
	if err != nil || botRow.Enabled == 0 || botRow.Paused != 0 || botRow.ArchivedAt != nil {
		return TriggerAutomationResponse{}, false
	}
	claimed, err := e.claimOnceAutomation(ctx, auto)
	if err != nil {
		e.logger.Warn("automation: failed to claim once-deadline automation", "automation_id", auto.ID, "err", err)
		return TriggerAutomationResponse{}, false
	}
	if !claimed {
		return TriggerAutomationResponse{}, false
	}
	res, err := e.TriggerAutomation(ctx, auto.ID, TriggerAutomationInput{Source: SourceSchedule})
	if err != nil {
		e.logger.Warn("automation: failed to trigger claimed once-deadline automation", "automation_id", auto.ID, "err", err)
		return TriggerAutomationResponse{}, false
	}
	return *res, true
}

func (e *Engine) fireScheduledAutomation(ctx context.Context, auto *model.Automation, now time.Time) (TriggerAutomationResponse, bool) {
	botRow, botErr := e.requireBot(ctx, auto.BotID)
	botActive := botErr == nil && botRow.Enabled != 0 && botRow.Paused == 0 && botRow.ArchivedAt == nil

	if auto.Once != 0 {
		if !botActive {
			return TriggerAutomationResponse{}, false
		}
		claimed, err := e.claimOnceAutomation(ctx, auto)
		if err != nil {
			e.logger.Warn("automation: failed to claim once scheduled automation", "automation_id", auto.ID, "err", err)
			return TriggerAutomationResponse{}, false
		}
		if !claimed {
			return TriggerAutomationResponse{}, false
		}
	} else {
		nextFire, hasNext, err := ComputeNextFireAt(TriggerKind(auto.TriggerKind), auto.ScheduleExpr, auto.Timezone, now, auto.Enabled != 0)
		var nextISO *string
		if err != nil {
			e.logger.Error("automation: failed to compute next_fire_at; skipping trigger to prevent retry storm",
				"automation_id", auto.ID, "err", err)
			return TriggerAutomationResponse{}, false
		}
		if hasNext {
			s := dal.FormatISO(nextFire)
			nextISO = &s
		}
		// Advance next_fire_at BEFORE launching the run; if SQLite cannot
		// persist the new timestamp, abort this tick to avoid an infinite
		// fire storm on every scheduler iteration.
		if uErr := e.updateAutomationRuntimeFields(ctx, auto.ID, auto.BotID, nil, nil, nil, true, nextISO); uErr != nil {
			e.logger.Error("automation: failed to persist next_fire_at; skipping trigger to prevent fire storm",
				"automation_id", auto.ID, "err", uErr)
			return TriggerAutomationResponse{}, false
		}
		if !botActive {
			return TriggerAutomationResponse{}, false
		}
	}
	res, err := e.TriggerAutomation(ctx, auto.ID, TriggerAutomationInput{Source: SourceSchedule})
	if err != nil {
		if !errors.Is(err, errno.ServiceUnavailable) && e.inboxRecorder != nil {
			appErr := errno.FromError(err)
			if rErr := e.inboxRecorder.RecordFailure(ctx, ports.InboxFailureInput{
				BotID:        auto.BotID,
				RefID:        auto.ID,
				Title:        fmt.Sprintf("Automation %q blocked at schedule trigger", auto.Name),
				ErrorCode:    appErr.Code(),
				ErrorMessage: appErr.Detail(),
				HarnessID:    &botRow.DefaultHarnessID,
				Retryable:    false,
			}); rErr != nil {
				e.logger.Warn("automation: failed to record blocked schedule trigger in inbox", "automation_id", auto.ID, "err", rErr)
			}
		}
		return TriggerAutomationResponse{}, false
	}
	return *res, true
}

func (e *Engine) reserveAutomationRunSlot(
	automationID string,
	policy OverlapPolicy,
) (runID string, shouldQueue bool, skipped *TriggerAutomationResponse, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	active := e.activeRuns[automationID]
	if len(active) > 0 && policy == OverlapSkip {
		var activeID string
		for id := range active {
			activeID = id
			break
		}
		return "", false, &TriggerAutomationResponse{
			AutomationID:          automationID,
			Accepted:              false,
			Disposition:           TriggerDispositionSkippedOverlap,
			ActiveAutomationRunID: &activeID,
		}, nil
	}
	runID, err = constants.NewPrefixedID(constants.PrefixAutomationRun)
	if err != nil {
		return "", false, nil, err
	}
	shouldQueue = len(active) > 0 && policy == OverlapQueue
	if !shouldQueue {
		if active == nil {
			active = make(map[string]struct{})
			e.activeRuns[automationID] = active
		}
		active[runID] = struct{}{}
	}
	return runID, shouldQueue, nil, nil
}

func (e *Engine) dispatchOrQueueTrigger(ctx context.Context, automationID string, shouldQueue bool, trig queuedAutomationTrigger) {
	if !shouldQueue {
		e.spawnRun(ctx, trig)
		return
	}
	e.mu.Lock()
	if len(e.activeRuns[automationID]) == 0 {
		if e.activeRuns[automationID] == nil {
			e.activeRuns[automationID] = make(map[string]struct{})
		}
		e.activeRuns[automationID][trig.automationRunID] = struct{}{}
		e.mu.Unlock()
		e.spawnRun(ctx, trig)
		return
	}
	e.queuedRuns[automationID] = append(e.queuedRuns[automationID], trig)
	e.mu.Unlock()
}
