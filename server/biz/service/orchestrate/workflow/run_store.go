package workflow

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"gorm.io/gen/field"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
)

// workflowRunUpdate captures mutable columns persisted on a workflow_runs row
// as it progresses from queued -> prechecking/running -> terminal status.
type workflowRunUpdate struct {
	status         RunStatus
	sessionID      *string
	runID          *string
	precheckExit   *int64
	precheckOutput *string
	deliveryStatus *DeliveryStatus
	deliveryReason *DeliveryReason
	outputSummary  *string
	durationMS     *int64
	errorMessage   *string
	endedAt        *string
}

func (e *Engine) createWorkflowRunRow(ctx context.Context, runID, workflowID string, source RunSource) (*model.WorkflowRun, error) {
	now := e.db.NowISO()
	row := &model.WorkflowRun{
		ID:            runID,
		WorkflowID:    workflowID,
		TriggerSource: string(source),
		Status:        string(WorkflowRunQueued),
		StartedAt:     now,
	}
	if err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.WorkflowRun.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "workflow_run",
			Action:   dal.ChangeActionCreated,
			EntityID: runID,
			Scope:    map[string]string{"workflow_id": workflowID},
			Patch: workflowRunOutboxPatch{
				WorkflowID:    workflowID,
				WorkflowRunID: runID,
				TriggerSource: string(source),
				Status:        string(WorkflowRunQueued),
			},
		}}, nil
	}); err != nil {
		return nil, err
	}
	return row, nil
}

func (e *Engine) updateWorkflowRunRow(ctx context.Context, runID string, u workflowRunUpdate) (*model.WorkflowRun, error) {
	var updated *model.WorkflowRun
	err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, qErr := tx.WorkflowRun.WithContext(ctx).Where(tx.WorkflowRun.ID.Eq(runID)).First()
		if qErr != nil {
			return nil, qErr
		}
		assigns := []field.AssignExpr{tx.WorkflowRun.Status.Value(string(u.status))}
		row.Status = string(u.status)
		if u.sessionID != nil {
			assigns = append(assigns, tx.WorkflowRun.SessionID.Value(*u.sessionID))
			row.SessionID = u.sessionID
		}
		if u.runID != nil {
			assigns = append(assigns, tx.WorkflowRun.RunID.Value(*u.runID))
			row.RunID = u.runID
		}
		if u.precheckExit != nil {
			assigns = append(assigns, tx.WorkflowRun.PrecheckExit.Value(*u.precheckExit))
			row.PrecheckExit = u.precheckExit
		}
		if u.precheckOutput != nil {
			assigns = append(assigns, tx.WorkflowRun.PrecheckOutput.Value(*u.precheckOutput))
			row.PrecheckOutput = u.precheckOutput
		}
		if u.deliveryStatus != nil {
			ds := string(*u.deliveryStatus)
			assigns = append(assigns, tx.WorkflowRun.DeliveryStatus.Value(ds))
			row.DeliveryStatus = &ds
		}
		if u.deliveryReason != nil {
			dr := string(*u.deliveryReason)
			assigns = append(assigns, tx.WorkflowRun.DeliveryReason.Value(dr))
			row.DeliveryReason = &dr
		} else if u.deliveryStatus != nil && *u.deliveryStatus == WorkflowDeliveryStatusSent {
			assigns = append(assigns, tx.WorkflowRun.DeliveryReason.Null())
			row.DeliveryReason = nil
		}
		if u.outputSummary != nil {
			assigns = append(assigns, tx.WorkflowRun.OutputSummary.Value(*u.outputSummary))
			row.OutputSummary = u.outputSummary
		}
		if u.durationMS != nil {
			assigns = append(assigns, tx.WorkflowRun.DurationMS.Value(*u.durationMS))
			row.DurationMS = u.durationMS
		}
		if u.errorMessage != nil {
			assigns = append(assigns, tx.WorkflowRun.ErrorMessage.Value(*u.errorMessage))
			row.ErrorMessage = u.errorMessage
		}
		if u.status == WorkflowRunSkippedPrecheck || u.status == WorkflowRunCompleted || u.status == WorkflowRunFailed {
			endTS := e.db.NowISO()
			if u.endedAt != nil && *u.endedAt != "" {
				endTS = *u.endedAt
			}
			assigns = append(assigns, tx.WorkflowRun.EndedAt.Value(endTS))
			row.EndedAt = &endTS
		}
		if _, uErr := tx.WorkflowRun.WithContext(ctx).Where(tx.WorkflowRun.ID.Eq(runID)).UpdateSimple(assigns...); uErr != nil {
			return nil, uErr
		}
		updated = row
		scope := map[string]string{"workflow_id": row.WorkflowID}
		if row.SessionID != nil {
			scope["session_id"] = *row.SessionID
		}
		return []dal.OutboxEvent{{
			Entity:   "workflow_run",
			Action:   dal.ChangeActionStateChanged,
			EntityID: runID,
			Scope:    scope,
			Patch: workflowRunOutboxPatch{
				WorkflowID:     row.WorkflowID,
				WorkflowRunID:  runID,
				SessionID:      row.SessionID,
				RunID:          row.RunID,
				TriggerSource:  row.TriggerSource,
				Status:         row.Status,
				PrecheckExit:   row.PrecheckExit,
				DeliveryStatus: row.DeliveryStatus,
				DeliveryReason: row.DeliveryReason,
				DurationMS:     row.DurationMS,
				ErrorMessage:   row.ErrorMessage,
			},
		}}, nil
	})
	return updated, err
}

func (e *Engine) updateWorkflowRuntimeFields(
	ctx context.Context,
	workflowID, botID string,
	lastRunID *string,
	lastStatus *LastStatus,
	lastRunAt *string,
	setNextFire bool,
	nextFireAt *string,
) error {
	now := e.db.NowISO()
	patch := workflowUpdatedPatch{WorkflowID: workflowID}
	return e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		assigns := []field.AssignExpr{tx.Workflow.UpdatedAt.Value(now)}
		if lastRunID != nil {
			assigns = append(assigns, tx.Workflow.LastRunID.Value(*lastRunID))
			patch.LastRunID = lastRunID
		}
		if lastStatus != nil {
			assigns = append(assigns, tx.Workflow.LastStatus.Value(string(*lastStatus)))
			patch.LastStatus = string(*lastStatus)
		}
		if lastRunAt != nil {
			assigns = append(assigns, tx.Workflow.LastRunAt.Value(*lastRunAt))
			patch.LastRunAt = lastRunAt
		}
		if setNextFire {
			assigns = append(assigns, ports.NullableStringAssign(tx.Workflow.NextFireAt, nextFireAt))
			patch.NextFireAt = nextFireAt
		}
		if _, err := tx.Workflow.WithContext(ctx).Where(tx.Workflow.ID.Eq(workflowID)).UpdateSimple(assigns...); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "workflow",
			Action:   dal.ChangeActionStateChanged,
			EntityID: workflowID,
			Scope:    map[string]string{"bot_id": botID},
			Patch:    patch,
		}}, nil
	})
}

// claimOnceWorkflow atomically disables a one-shot workflow using a single
// conditional UPDATE (WHERE id = ? AND enabled = 1) so concurrent event or
// deadline triggers can claim and execute the workflow at most once.
func (e *Engine) claimOnceWorkflow(ctx context.Context, wf *model.Workflow) (bool, error) {
	now := e.db.NowISO()
	disabled := false
	claimed := false
	err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		upd, uErr := tx.Workflow.WithContext(ctx).
			Where(tx.Workflow.ID.Eq(wf.ID), tx.Workflow.Enabled.Eq(1)).
			UpdateSimple(
				tx.Workflow.Enabled.Value(0),
				tx.Workflow.NextFireAt.Null(),
				tx.Workflow.UpdatedAt.Value(now),
			)
		if uErr != nil {
			return nil, uErr
		}
		if upd.RowsAffected != 1 {
			return nil, nil
		}
		claimed = true
		return []dal.OutboxEvent{{
			Entity:   "workflow",
			Action:   dal.ChangeActionStateChanged,
			EntityID: wf.ID,
			Scope:    map[string]string{"bot_id": wf.BotID},
			Patch:    workflowUpdatedPatch{WorkflowID: wf.ID, Enabled: &disabled},
		}}, nil
	})
	return claimed, err
}

func (e *Engine) resolvePrecheckCWD(ctx context.Context, wf *model.Workflow) string {
	if wf.WorktreeID != nil {
		if wt, err := e.db.ReaderQuery.Worktree.WithContext(ctx).Where(e.db.ReaderQuery.Worktree.ID.Eq(*wf.WorktreeID)).First(); err == nil && wt.Path != "" {
			return wt.Path
		}
	}
	if wf.ProjectID != nil {
		if proj, err := e.db.ReaderQuery.Project.WithContext(ctx).Where(e.db.ReaderQuery.Project.ID.Eq(*wf.ProjectID)).First(); err == nil && proj.RootPath != "" {
			return proj.RootPath
		}
	}
	if e.defaultWorkspaceRoot != "" {
		if err := os.MkdirAll(e.defaultWorkspaceRoot, 0o755); err != nil {
			e.logger.Warn("workflow: failed to create default workspace root", "path", e.defaultWorkspaceRoot, "err", err)
		}
		return e.defaultWorkspaceRoot
	}
	tmp := filepath.Join(os.TempDir(), "ello-workflow-"+wf.BotID)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		e.logger.Warn("workflow: failed to create temp precheck cwd", "path", tmp, "err", err)
	}
	return tmp
}

func (e *Engine) recordInboxFailure(
	ctx context.Context,
	wf *model.Workflow,
	refID, harnessID, code, message string,
	sid, rid, connectorID *string,
	retryable bool,
) {
	if e.inboxRecorder == nil {
		return
	}
	h := harnessID
	if err := e.inboxRecorder.RecordFailure(ctx, ports.InboxFailureInput{
		BotID:        wf.BotID,
		RefID:        refID,
		Title:        fmt.Sprintf("Workflow %q failed", wf.Name),
		ErrorCode:    code,
		ErrorMessage: message,
		SessionID:    sid,
		RunID:        rid,
		ConnectorID:  connectorID,
		HarnessID:    &h,
		Retryable:    retryable,
	}); err != nil {
		e.logger.Warn("workflow: failed to record inbox failure", "workflow_id", wf.ID, "ref_id", refID, "err", err)
	}
}
