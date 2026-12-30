package automation

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gorm.io/gen/field"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/dalfield"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// automationRunUpdate captures mutable columns persisted on an automation_runs row
// as it progresses from queued -> prechecking/running -> terminal status.
type automationRunUpdate struct {
	status         RunStatus
	sessionID      *string
	runID          *string
	precheckExit   *int64
	precheckOutput *string
	deliveryStatus *DeliveryStatus
	deliveryReason *DeliveryReason
	outputSummary  *string
	durationMS     *int64
	errorCode      *string
	errorMessage   *string
	endedAt        *string
}

func (e *Engine) createAutomationRunRow(ctx context.Context, runID, automationID string, source RunSource) (*model.AutomationRun, error) {
	now := e.db.NowISO()
	row := &model.AutomationRun{
		ID:            runID,
		AutomationID:  automationID,
		TriggerSource: string(source),
		Status:        string(RunQueued),
		StartedAt:     now,
	}
	if err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.AutomationRun.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "automation_run",
			Action:   dal.ChangeActionCreated,
			EntityID: runID,
			Scope:    map[string]string{"automation_id": automationID},
			Patch: automationRunOutboxPatch{
				AutomationID:    automationID,
				AutomationRunID: runID,
				TriggerSource:   string(source),
				Status:          string(RunQueued),
			},
		}}, nil
	}); err != nil {
		return nil, err
	}
	return row, nil
}

func (e *Engine) updateAutomationRunRow(ctx context.Context, runID string, u automationRunUpdate) (*model.AutomationRun, error) {
	var updated *model.AutomationRun
	err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, qErr := tx.AutomationRun.WithContext(ctx).Where(tx.AutomationRun.ID.Eq(runID)).First()
		if qErr != nil {
			return nil, qErr
		}
		assigns := []field.AssignExpr{tx.AutomationRun.Status.Value(string(u.status))}
		row.Status = string(u.status)
		if u.sessionID != nil {
			assigns = append(assigns, tx.AutomationRun.SessionID.Value(*u.sessionID))
			row.SessionID = u.sessionID
		}
		if u.runID != nil {
			assigns = append(assigns, tx.AutomationRun.RunID.Value(*u.runID))
			row.RunID = u.runID
		}
		if u.precheckExit != nil {
			assigns = append(assigns, tx.AutomationRun.PrecheckExit.Value(*u.precheckExit))
			row.PrecheckExit = u.precheckExit
		}
		if u.precheckOutput != nil {
			assigns = append(assigns, tx.AutomationRun.PrecheckOutput.Value(*u.precheckOutput))
			row.PrecheckOutput = u.precheckOutput
		}
		if u.deliveryStatus != nil {
			ds := string(*u.deliveryStatus)
			assigns = append(assigns, tx.AutomationRun.DeliveryStatus.Value(ds))
			row.DeliveryStatus = &ds
		}
		if u.deliveryReason != nil {
			dr := string(*u.deliveryReason)
			assigns = append(assigns, tx.AutomationRun.DeliveryReason.Value(dr))
			row.DeliveryReason = &dr
		} else if u.deliveryStatus != nil && *u.deliveryStatus == DeliveryStatusSent {
			assigns = append(assigns, tx.AutomationRun.DeliveryReason.Null())
			row.DeliveryReason = nil
		}
		if u.outputSummary != nil {
			assigns = append(assigns, tx.AutomationRun.OutputSummary.Value(*u.outputSummary))
			row.OutputSummary = u.outputSummary
		}
		if u.durationMS != nil {
			assigns = append(assigns, tx.AutomationRun.DurationMS.Value(*u.durationMS))
			row.DurationMS = u.durationMS
		}
		if u.errorCode != nil {
			assigns = append(assigns, tx.AutomationRun.ErrorCode.Value(*u.errorCode))
			row.ErrorCode = u.errorCode
		}
		if u.errorMessage != nil {
			assigns = append(assigns, tx.AutomationRun.ErrorMessage.Value(*u.errorMessage))
			row.ErrorMessage = u.errorMessage
		}
		if u.status == RunSkippedPrecheck || u.status == RunCompleted || u.status == RunFailed {
			endTS := e.db.NowISO()
			if u.endedAt != nil && *u.endedAt != "" {
				endTS = *u.endedAt
			}
			assigns = append(assigns, tx.AutomationRun.EndedAt.Value(endTS))
			row.EndedAt = &endTS
		}
		if _, uErr := tx.AutomationRun.WithContext(ctx).Where(tx.AutomationRun.ID.Eq(runID)).UpdateSimple(assigns...); uErr != nil {
			return nil, uErr
		}
		updated = row
		scope := map[string]string{"automation_id": row.AutomationID}
		if row.SessionID != nil {
			scope["session_id"] = *row.SessionID
		}
		return []dal.OutboxEvent{{
			Entity:   "automation_run",
			Action:   dal.ChangeActionStateChanged,
			EntityID: runID,
			Scope:    scope,
			Patch: automationRunOutboxPatch{
				AutomationID:    row.AutomationID,
				AutomationRunID: runID,
				SessionID:       row.SessionID,
				RunID:           row.RunID,
				TriggerSource:   row.TriggerSource,
				Status:          row.Status,
				PrecheckExit:    row.PrecheckExit,
				DeliveryStatus:  row.DeliveryStatus,
				DeliveryReason:  row.DeliveryReason,
				DurationMS:      row.DurationMS,
				ErrorCode:       row.ErrorCode,
				ErrorMessage:    row.ErrorMessage,
			},
		}}, nil
	})
	return updated, err
}

func (e *Engine) updateAutomationRuntimeFields(
	ctx context.Context,
	automationID, botID string,
	lastRunID *string,
	lastStatus *LastStatus,
	lastRunAt *string,
	setNextFire bool,
	nextFireAt *string,
) error {
	now := e.db.NowISO()
	patch := automationUpdatedPatch{AutomationID: automationID}
	return e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		assigns := []field.AssignExpr{tx.Automation.UpdatedAt.Value(now)}
		if lastRunID != nil {
			assigns = append(assigns, tx.Automation.LastRunID.Value(*lastRunID))
			patch.LastRunID = lastRunID
		}
		if lastStatus != nil {
			assigns = append(assigns, tx.Automation.LastStatus.Value(string(*lastStatus)))
			patch.LastStatus = string(*lastStatus)
		}
		if lastRunAt != nil {
			assigns = append(assigns, tx.Automation.LastRunAt.Value(*lastRunAt))
			patch.LastRunAt = lastRunAt
		}
		if setNextFire {
			assigns = append(assigns, dalfield.NullableString(tx.Automation.NextFireAt, nextFireAt))
			patch.NextFireAt = nextFireAt
		}
		if _, err := tx.Automation.WithContext(ctx).Where(tx.Automation.ID.Eq(automationID)).UpdateSimple(assigns...); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "automation",
			Action:   dal.ChangeActionStateChanged,
			EntityID: automationID,
			Scope:    map[string]string{"bot_id": botID},
			Patch:    patch,
		}}, nil
	})
}

// claimOnceAutomation atomically disables a one-shot automation using a single
// conditional UPDATE (WHERE id = ? AND enabled = 1) so concurrent event or
// deadline triggers can claim and execute the automation at most once.
func (e *Engine) claimOnceAutomation(ctx context.Context, auto *model.Automation) (bool, error) {
	now := e.db.NowISO()
	disabled := false
	claimed := false
	err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		upd, uErr := tx.Automation.WithContext(ctx).
			Where(tx.Automation.ID.Eq(auto.ID), tx.Automation.Enabled.Eq(1)).
			UpdateSimple(
				tx.Automation.Enabled.Value(0),
				tx.Automation.NextFireAt.Null(),
				tx.Automation.UpdatedAt.Value(now),
			)
		if uErr != nil {
			return nil, uErr
		}
		if upd.RowsAffected != 1 {
			return nil, nil
		}
		claimed = true
		return []dal.OutboxEvent{{
			Entity:   "automation",
			Action:   dal.ChangeActionStateChanged,
			EntityID: auto.ID,
			Scope:    map[string]string{"bot_id": auto.BotID},
			Patch:    automationUpdatedPatch{AutomationID: auto.ID, Enabled: &disabled},
		}}, nil
	})
	return claimed, err
}

// RecoverOrphanRuns converges any persisted automation_runs rows left in
// queued/prechecking/running after a server restart (and not currently tracked
// in memory) to failed so queued overlap runs never remain zombie records.
func (e *Engine) RecoverOrphanRuns(ctx context.Context) ([]string, error) {
	if e == nil || e.db == nil {
		return nil, nil
	}
	ar := e.db.ReaderQuery.AutomationRun
	nonTerminal := []string{string(RunQueued), string(RunPrechecking), string(RunRunning)}
	rows, err := ar.WithContext(ctx).
		Where(ar.Status.In(nonTerminal...)).
		Order(ar.StartedAt.Asc(), ar.ID.Asc()).
		Find()
	if err != nil {
		return nil, fmt.Errorf("scan non-terminal automation runs: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}

	e.mu.Lock()
	inMemory := make(map[string]struct{})
	for _, set := range e.activeRuns {
		for runID := range set {
			inMemory[runID] = struct{}{}
		}
	}
	for _, q := range e.queuedRuns {
		for _, trig := range q {
			inMemory[trig.automationRunID] = struct{}{}
		}
	}
	e.mu.Unlock()

	now := e.db.NowISO()
	errCode := errno.InternalError.Code
	errMsg := "Automation run interrupted by server restart before completion."
	delivStatus := string(DeliveryStatusSkipped)
	delivReason := string(DeliveryReasonRunFailed)
	recovered := make([]string, 0, len(rows))

	for _, r := range rows {
		if _, live := inMemory[r.ID]; live {
			continue
		}
		var converged bool
		if txErr := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			upd, uErr := tx.AutomationRun.WithContext(ctx).
				Where(
					tx.AutomationRun.ID.Eq(r.ID),
					tx.AutomationRun.Status.In(nonTerminal...),
				).
				UpdateSimple(
					tx.AutomationRun.Status.Value(string(RunFailed)),
					tx.AutomationRun.DeliveryStatus.Value(delivStatus),
					tx.AutomationRun.DeliveryReason.Value(delivReason),
					tx.AutomationRun.ErrorCode.Value(errCode),
					tx.AutomationRun.ErrorMessage.Value(errMsg),
					tx.AutomationRun.EndedAt.Value(now),
				)
			if uErr != nil {
				return nil, uErr
			}
			if upd.RowsAffected == 0 {
				return nil, nil
			}
			converged = true
			events := []dal.OutboxEvent{{
				Entity:   "automation_run",
				Action:   dal.ChangeActionStateChanged,
				EntityID: r.ID,
				Scope:    map[string]string{"automation_id": r.AutomationID},
				Patch: automationRunOutboxPatch{
					AutomationID:    r.AutomationID,
					AutomationRunID: r.ID,
					SessionID:       r.SessionID,
					RunID:           r.RunID,
					TriggerSource:   r.TriggerSource,
					Status:          string(RunFailed),
					DeliveryStatus:  &delivStatus,
					DeliveryReason:  &delivReason,
					ErrorCode:       &errCode,
					ErrorMessage:    &errMsg,
				},
			}}

			if auto, aErr := tx.Automation.WithContext(ctx).
				Where(tx.Automation.ID.Eq(r.AutomationID)).
				First(); aErr == nil && auto != nil && auto.LastStatus == string(LastRunning) {
				if _, auErr := tx.Automation.WithContext(ctx).
					Where(tx.Automation.ID.Eq(auto.ID), tx.Automation.LastStatus.Eq(string(LastRunning))).
					UpdateSimple(
						tx.Automation.LastStatus.Value(string(LastFailed)),
						tx.Automation.LastRunAt.Value(now),
						tx.Automation.UpdatedAt.Value(now),
					); auErr != nil {
					return nil, auErr
				}
				events = append(events, dal.OutboxEvent{
					Entity:   "automation",
					Action:   dal.ChangeActionStateChanged,
					EntityID: auto.ID,
					Scope:    map[string]string{"bot_id": auto.BotID},
					Patch: automationUpdatedPatch{
						AutomationID: auto.ID,
						LastStatus:   string(LastFailed),
						LastRunAt:    &now,
					},
				})
			}
			return events, nil
		}); txErr != nil {
			e.logger.Warn("automation: failed to converge orphaned automation_run", "automation_run_id", r.ID, "err", txErr)
			continue
		}
		if converged {
			recovered = append(recovered, r.ID)
		}
	}
	return recovered, nil
}

func (e *Engine) resolvePrecheckCWD(ctx context.Context, auto *model.Automation) string {
	if auto.WorktreeID != nil {
		if wt, err := e.db.ReaderQuery.Worktree.WithContext(ctx).Where(e.db.ReaderQuery.Worktree.ID.Eq(*auto.WorktreeID)).First(); err == nil && wt.Path != "" {
			return wt.Path
		}
	}
	if auto.ProjectID != nil {
		if proj, err := e.db.ReaderQuery.Project.WithContext(ctx).Where(e.db.ReaderQuery.Project.ID.Eq(*auto.ProjectID)).First(); err == nil && proj.RootPath != "" {
			return proj.RootPath
		}
	}
	if e.defaultWorkspaceRoot != "" {
		if err := os.MkdirAll(e.defaultWorkspaceRoot, 0o755); err != nil {
			e.logger.Warn("automation: failed to create default workspace root", "path", e.defaultWorkspaceRoot, "err", err)
		}
		return e.defaultWorkspaceRoot
	}
	tmp := filepath.Join(os.TempDir(), "ello-automation-"+auto.BotID)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		e.logger.Warn("automation: failed to create temp precheck cwd", "path", tmp, "err", err)
	}
	return tmp
}

func (e *Engine) recordInboxFailure(
	ctx context.Context,
	auto *model.Automation,
	refID, harnessID, code, message string,
	sid, rid, connectorID *string,
	retryable bool,
) {
	if e.inboxRecorder == nil {
		return
	}
	h := harnessID
	if err := e.inboxRecorder.RecordFailure(ctx, ports.InboxFailureInput{
		BotID:        auto.BotID,
		RefID:        refID,
		Title:        formatAutomationFailTitle(auto.Name),
		ErrorCode:    code,
		ErrorMessage: message,
		SessionID:    sid,
		RunID:        rid,
		ConnectorID:  connectorID,
		HarnessID:    &h,
		Retryable:    retryable,
	}); err != nil {
		e.logger.Warn("automation: failed to record inbox failure", "automation_id", auto.ID, "ref_id", refID, "err", err)
	}
}

func formatAutomationFailTitle(name string) string {
	clean := strings.Join(strings.Fields(strings.TrimSpace(name)), " ")
	if clean == "" {
		clean = "未命名自动化"
	}
	return "自动化执行异常：" + clean
}

func formatOnceWaitFailTitle(name string) string {
	clean := strings.Join(strings.Fields(strings.TrimSpace(name)), " ")
	if clean == "" {
		clean = "未命名等待任务"
	}
	return "等待任务执行异常：" + clean
}
