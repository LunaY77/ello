package orchestrate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type workflowRunUpdate struct {
	status         WorkflowRunStatus
	sessionID      *string
	runID          *string
	precheckExit   *int64
	precheckOutput *string
	deliveryStatus *WorkflowDeliveryStatus
	durationMS     *int64
	errorMessage   *string
}

func (e *WorkflowEngine) requireBot(ctx context.Context, botID string) (*model.Bot, error) {
	if botID == "" {
		return nil, errno.WorkflowValidationError.WithMessage("bot_id must not be empty.")
	}
	row, err := e.db.ReaderQuery.Bot.WithContext(ctx).Where(e.db.ReaderQuery.Bot.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
		}
		return nil, err
	}
	return row, nil
}

func (e *WorkflowEngine) getWorkflowRow(ctx context.Context, workflowID string) (*model.Workflow, error) {
	row, err := e.db.ReaderQuery.Workflow.WithContext(ctx).
		Where(e.db.ReaderQuery.Workflow.ID.Eq(workflowID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Workflow %q was not found.", workflowID))
		}
		return nil, err
	}
	return row, nil
}

func (e *WorkflowEngine) validateWorkflowReferences(ctx context.Context, projectID, worktreeID, connectorID *string) error {
	if err := e.requireProjectRef(ctx, projectID); err != nil {
		return err
	}
	if err := e.requireWorktreeRef(ctx, worktreeID, projectID); err != nil {
		return err
	}
	return e.requireConnectorRef(ctx, connectorID)
}

func (e *WorkflowEngine) requireProjectRef(ctx context.Context, projectID *string) error {
	if projectID == nil {
		return nil
	}
	if _, err := e.db.ReaderQuery.Project.WithContext(ctx).Where(e.db.ReaderQuery.Project.ID.Eq(*projectID)).First(); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Project %q was not found.", *projectID))
		}
		return err
	}
	return nil
}

func (e *WorkflowEngine) requireWorktreeRef(ctx context.Context, worktreeID, projectID *string) error {
	if worktreeID == nil {
		return nil
	}
	wt, err := e.db.ReaderQuery.Worktree.WithContext(ctx).Where(e.db.ReaderQuery.Worktree.ID.Eq(*worktreeID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Worktree %q was not found.", *worktreeID))
		}
		return err
	}
	if projectID != nil && wt.ProjectID != *projectID {
		return errno.WorkflowValidationError.WithMessage(
			fmt.Sprintf("Worktree %q does not belong to project %q.", *worktreeID, *projectID),
		)
	}
	return nil
}

func (e *WorkflowEngine) requireConnectorRef(ctx context.Context, connectorID *string) error {
	if connectorID == nil {
		return nil
	}
	if _, err := e.db.ReaderQuery.Connector.WithContext(ctx).Where(e.db.ReaderQuery.Connector.ID.Eq(*connectorID)).First(); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Connector %q was not found.", *connectorID))
		}
		return err
	}
	return nil
}

func (e *WorkflowEngine) resolveAuthMode(ctx context.Context, harnessID string) AuthMode {
	if strings.EqualFold(strings.TrimSpace(harnessID), "native") {
		return AuthModeAPIKey
	}
	if e.authResolver != nil {
		if mode, err := e.authResolver.ResolveAuthMode(ctx, harnessID); err == nil && mode != "" {
			return mode
		}
	}
	return AuthModeUnknown
}

func (e *WorkflowEngine) createWorkflowRunRow(ctx context.Context, runID, workflowID string, source WorkflowRunSource) (*model.WorkflowRun, error) {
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

func (e *WorkflowEngine) updateWorkflowRunRow(ctx context.Context, runID string, u workflowRunUpdate) (*model.WorkflowRun, error) {
	now := e.db.NowISO()
	var updated *model.WorkflowRun
	err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, qErr := tx.WorkflowRun.WithContext(ctx).Where(tx.WorkflowRun.ID.Eq(runID)).First()
		if qErr != nil {
			return nil, qErr
		}
		assigns := applyWorkflowRunUpdateFields(tx, row, u, now)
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
				DurationMS:     row.DurationMS,
				ErrorMessage:   row.ErrorMessage,
			},
		}}, nil
	})
	return updated, err
}

func applyWorkflowRunUpdateFields(tx *query.Query, row *model.WorkflowRun, u workflowRunUpdate, now string) []field.AssignExpr {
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
	if u.durationMS != nil {
		assigns = append(assigns, tx.WorkflowRun.DurationMS.Value(*u.durationMS))
		row.DurationMS = u.durationMS
	}
	if u.errorMessage != nil {
		assigns = append(assigns, tx.WorkflowRun.ErrorMessage.Value(*u.errorMessage))
		row.ErrorMessage = u.errorMessage
	}
	if u.status == WorkflowRunSkippedPrecheck || u.status == WorkflowRunCompleted || u.status == WorkflowRunFailed {
		assigns = append(assigns, tx.WorkflowRun.EndedAt.Value(now))
		row.EndedAt = &now
	}
	return assigns
}

func (e *WorkflowEngine) updateWorkflowRuntimeFields(
	ctx context.Context,
	workflowID, botID string,
	lastRunID *string,
	lastStatus *WorkflowLastStatus,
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
		if setNextFire {
			assigns = append(assigns, nullableStringAssign(tx.Workflow.NextFireAt, nextFireAt))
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

func (e *WorkflowEngine) disableOnceWorkflow(ctx context.Context, wf *model.Workflow) error {
	now := e.db.NowISO()
	disabled := false
	return e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		upd, err := tx.Workflow.WithContext(ctx).
			Where(tx.Workflow.ID.Eq(wf.ID), tx.Workflow.Enabled.Eq(1)).
			UpdateSimple(
				tx.Workflow.Enabled.Value(0),
				tx.Workflow.NextFireAt.Null(),
				tx.Workflow.UpdatedAt.Value(now),
			)
		if err != nil {
			return nil, err
		}
		if upd.RowsAffected == 0 {
			return nil, nil
		}
		return []dal.OutboxEvent{{
			Entity:   "workflow",
			Action:   dal.ChangeActionStateChanged,
			EntityID: wf.ID,
			Scope:    map[string]string{"bot_id": wf.BotID},
			Patch:    workflowUpdatedPatch{WorkflowID: wf.ID, Enabled: &disabled},
		}}, nil
	})
}

func (e *WorkflowEngine) resolvePrecheckCWD(ctx context.Context, wf *model.Workflow) string {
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
		_ = os.MkdirAll(e.defaultWorkspaceRoot, 0o755)
		return e.defaultWorkspaceRoot
	}
	tmp := filepath.Join(os.TempDir(), "ello-workflow-"+wf.BotID)
	_ = os.MkdirAll(tmp, 0o755)
	return tmp
}

func (e *WorkflowEngine) emitWorkflowEvent(view WorkflowView, op string) {
	if e.events == nil {
		return
	}
	en := view.Enabled
	rev := view.Revision
	e.events.PublishNamed(
		"entity.changed",
		"workflow",
		view.ID,
		op,
		&rev,
		workflowUpdatedPatch{
			WorkflowID:  view.ID,
			Name:        view.Name,
			TriggerKind: string(view.TriggerKind),
			Enabled:     &en,
			LastStatus:  string(view.LastStatus),
			NextFireAt:  view.NextFireAt,
		},
		map[string]string{"bot_id": view.BotID},
		0,
	)
}

func (e *WorkflowEngine) emitWorkflowRunEvent(botID string, view WorkflowRunView, op string) {
	if e.events == nil {
		return
	}
	scope := map[string]string{"bot_id": botID, "workflow_id": view.WorkflowID}
	if view.SessionID != nil {
		scope["session_id"] = *view.SessionID
	}
	var delivStr *string
	if view.DeliveryStatus != nil {
		s := string(*view.DeliveryStatus)
		delivStr = &s
	}
	e.events.PublishNamed(
		"workflow_run.updated",
		"workflow_run",
		view.ID,
		op,
		nil,
		workflowRunOutboxPatch{
			WorkflowID:     view.WorkflowID,
			WorkflowRunID:  view.ID,
			SessionID:      view.SessionID,
			RunID:          view.RunID,
			TriggerSource:  string(view.TriggerSource),
			Status:         string(view.Status),
			PrecheckExit:   view.PrecheckExit,
			DeliveryStatus: delivStr,
			DurationMS:     view.DurationMS,
			ErrorMessage:   view.ErrorMessage,
		},
		scope,
		0,
	)
}

func (e *WorkflowEngine) recordInboxFailure(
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
	_ = e.inboxRecorder.RecordFailure(ctx, InboxFailureInput{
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
	})
}

func (e *WorkflowEngine) redactText(s string) string {
	if e.redactor == nil || s == "" {
		return s
	}
	return e.redactor.RedactText(s)
}

func boolToInt64(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
