package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Transactional invariants for Workflow & OnceWait storage:
//
//  1. Optimistic locking: UpdateWorkflow filters by (id = ? AND revision = ?)
//     and distinguishes missing rows (404) from stale revisions (409).
//  2. Explicit SQL NULL resets: PATCH updates use GORM Gen col.Null() via
//     ports.NullableStringAssign so explicit JSON null clears nullable columns.
//  3. Single-shot atomic CAS: claimOnceWorkflow (`WHERE id = ? AND enabled = 1`)
//     and OnceWaitService.claimWait (`WHERE id = ? AND state = 'armed'`) ensure
//     concurrent events and deadline sweeps execute at most once.

type workflowRunUpdate struct {
	status         RunStatus
	sessionID      *string
	runID          *string
	precheckExit   *int64
	precheckOutput *string
	deliveryStatus *DeliveryStatus
	durationMS     *int64
	errorMessage   *string
}

type workflowMergedUpdate struct {
	name                 *string
	setProjectID         bool
	projectID            *string
	setWorktreeID        bool
	worktreeID           *string
	triggerKind          *TriggerKind
	setScheduleExpr      bool
	scheduleExpr         *string
	timezone             *string
	overlapPolicy        *OverlapPolicy
	setPrecheckCmd       bool
	precheckCmd          *string
	precheckTimeoutS     *int64
	prompt               *string
	deliveryPolicy       *DeliveryPolicy
	setTargetConnectorID bool
	targetConnectorID    *string
	setTargetPeerID      bool
	targetPeerID         *string
	enabled              *bool
	setNextFireAt        bool
	nextFireAt           *string
}

func (e *Engine) buildNewWorkflowRow(ctx context.Context, in CreateWorkflowInput) (*model.Workflow, bool, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > 120 {
		return nil, false, errno.WorkflowValidationError.WithMessage("name length must be between 1 and 120 characters.")
	}
	if strings.TrimSpace(in.Prompt) == "" {
		return nil, false, errno.WorkflowValidationError.WithMessage("prompt must not be empty.")
	}
	overlap := in.OverlapPolicy
	if overlap == "" {
		overlap = WorkflowOverlapSkip
	}
	if !isValidWorkflowOverlapPolicy(overlap) {
		return nil, false, errno.WorkflowValidationError.WithMessage(fmt.Sprintf("Invalid overlap_policy %q.", overlap))
	}
	deliv := in.DeliveryPolicy
	if deliv == "" {
		deliv = WorkflowDeliveryOnNonEmpty
	}
	if !isValidWorkflowDeliveryPolicy(deliv) {
		return nil, false, errno.WorkflowValidationError.WithMessage(fmt.Sprintf("Invalid delivery_policy %q.", deliv))
	}
	precheckTimeout := in.PrecheckTimeoutS
	if precheckTimeout == 0 {
		precheckTimeout = DefaultPrecheckTimeoutS
	}
	if precheckTimeout < 1 || precheckTimeout > 300 {
		return nil, false, errno.WorkflowValidationError.WithMessage("precheck_timeout_s must be between 1 and 300.")
	}

	botRow, err := e.requireBot(ctx, strings.TrimSpace(in.BotID))
	if err != nil {
		return nil, false, err
	}
	projID := ports.CleanOptionalText(in.ProjectID)
	wtID := ports.CleanOptionalText(in.WorktreeID)
	connID := ports.CleanOptionalText(in.TargetConnectorID)
	if err := e.validateWorkflowReferences(ctx, projID, wtID, connID); err != nil {
		return nil, false, err
	}
	tz := strings.TrimSpace(in.Timezone)
	if tz == "" {
		tz = "UTC"
	}
	schedExpr, normTZ, err := ValidateScheduleForTrigger(in.TriggerKind, in.ScheduleExpr, tz)
	if err != nil {
		return nil, false, err
	}
	precheckCmd := ports.CleanOptionalText(in.PrecheckCmd)
	if precheckCmd != nil {
		if _, pErr := ParsePrecheckPipeline(*precheckCmd); pErr != nil {
			return nil, false, pErr
		}
	}
	if err := EnforceWorkflowCLICompliance(botRow.DefaultHarnessID, e.resolveAuthMode(ctx, botRow.DefaultHarnessID), in.TriggerKind, schedExpr, overlap); err != nil {
		return nil, false, err
	}
	enabled := in.Enabled == nil || *in.Enabled
	nextFire, hasNext, err := ComputeNextFireAt(in.TriggerKind, schedExpr, normTZ, e.db.Now(), enabled)
	if err != nil {
		return nil, false, err
	}
	var nextFireISO *string
	if hasNext {
		s := dal.FormatISO(nextFire)
		nextFireISO = &s
	}
	deadlineAt := ports.CleanOptionalText(in.DeadlineAt)
	if deadlineAt != nil {
		if _, pErr := dal.ParseISO(*deadlineAt); pErr != nil {
			return nil, false, errno.WorkflowInvalidSchedule.WithMessage("deadline_at must be a valid RFC3339 timestamp.")
		}
	}
	normFilter, fErr := ports.NormalizeJSONObject(in.EventFilter, true)
	if fErr != nil {
		return nil, false, fErr
	}
	var eventFilterStr *string
	if normFilter != nil {
		s := string(normFilter)
		eventFilterStr = &s
	}
	wfID, err := constants.NewPrefixedID(constants.PrefixWorkflow)
	if err != nil {
		return nil, false, err
	}
	now := e.db.NowISO()
	return &model.Workflow{
		ID:                wfID,
		Name:              name,
		BotID:             botRow.ID,
		ProjectID:         projID,
		WorktreeID:        wtID,
		TriggerKind:       string(in.TriggerKind),
		ScheduleExpr:      schedExpr,
		Timezone:          normTZ,
		OverlapPolicy:     string(overlap),
		PrecheckCmd:       precheckCmd,
		PrecheckTimeoutS:  precheckTimeout,
		Prompt:            in.Prompt,
		DeliveryPolicy:    string(deliv),
		TargetConnectorID: connID,
		TargetPeerID:      ports.CleanOptionalText(in.TargetPeerID),
		Enabled:           ports.BoolToInt64(enabled),
		NextFireAt:        nextFireISO,
		LastStatus:        string(WorkflowLastIdle),
		Revision:          1,
		CreatedAt:         now,
		UpdatedAt:         now,
		EventFilterJSON:   eventFilterStr,
		Once:              ports.BoolToInt64(in.Once),
		DeadlineAt:        deadlineAt,
		WorkItemID:        ports.CleanOptionalText(in.WorkItemID),
	}, enabled, nil
}

func (e *Engine) mergeAndValidateWorkflowUpdate(
	ctx context.Context,
	existing *model.Workflow,
	botRow *model.Bot,
	in UpdateWorkflowInput,
) (workflowMergedUpdate, error) {
	out := workflowMergedUpdate{
		setProjectID:         in.SetProjectID,
		projectID:            ports.CleanOptionalText(in.ProjectID),
		setWorktreeID:        in.SetWorktreeID,
		worktreeID:           ports.CleanOptionalText(in.WorktreeID),
		setPrecheckCmd:       in.SetPrecheckCmd,
		precheckCmd:          ports.CleanOptionalText(in.PrecheckCmd),
		setTargetConnectorID: in.SetTargetConnectorID,
		targetConnectorID:    ports.CleanOptionalText(in.TargetConnectorID),
		setTargetPeerID:      in.SetTargetPeerID,
		targetPeerID:         ports.CleanOptionalText(in.TargetPeerID),
	}
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if trimmed == "" || utf8.RuneCountInString(trimmed) > 120 {
			return out, errno.WorkflowValidationError.WithMessage("name length must be between 1 and 120 characters.")
		}
		out.name = &trimmed
	}
	if in.Prompt != nil {
		if strings.TrimSpace(*in.Prompt) == "" {
			return out, errno.WorkflowValidationError.WithMessage("prompt must not be empty.")
		}
		out.prompt = in.Prompt
	}
	if in.PrecheckTimeoutS != nil {
		if *in.PrecheckTimeoutS < 1 || *in.PrecheckTimeoutS > 300 {
			return out, errno.WorkflowValidationError.WithMessage("precheck_timeout_s must be between 1 and 300.")
		}
		out.precheckTimeoutS = in.PrecheckTimeoutS
	}
	if in.DeliveryPolicy != nil {
		if !isValidWorkflowDeliveryPolicy(*in.DeliveryPolicy) {
			return out, errno.WorkflowValidationError.WithMessage(fmt.Sprintf("Invalid delivery_policy %q.", *in.DeliveryPolicy))
		}
		out.deliveryPolicy = in.DeliveryPolicy
	}

	effProj := existing.ProjectID
	if out.setProjectID {
		effProj = out.projectID
	}
	effWT := existing.WorktreeID
	if out.setWorktreeID {
		effWT = out.worktreeID
	}
	effConn := existing.TargetConnectorID
	if out.setTargetConnectorID {
		effConn = out.targetConnectorID
	}
	if err := e.validateWorkflowReferences(ctx, effProj, effWT, effConn); err != nil {
		return out, err
	}

	effTrigger := TriggerKind(existing.TriggerKind)
	if in.TriggerKind != nil {
		effTrigger = *in.TriggerKind
		out.triggerKind = in.TriggerKind
	}
	rawSched := existing.ScheduleExpr
	if in.SetScheduleExpr {
		rawSched = in.ScheduleExpr
	} else if in.TriggerKind != nil && effTrigger == WorkflowTriggerManual {
		rawSched = nil
	}
	effTZRaw := existing.Timezone
	if in.Timezone != nil {
		effTZRaw = *in.Timezone
	}
	effSched, effTZ, err := ValidateScheduleForTrigger(effTrigger, rawSched, effTZRaw)
	if err != nil {
		return out, err
	}
	if in.SetScheduleExpr || in.TriggerKind != nil {
		out.setScheduleExpr = true
		out.scheduleExpr = effSched
	}
	if in.Timezone != nil {
		out.timezone = &effTZ
	}

	effOverlap := OverlapPolicy(existing.OverlapPolicy)
	if in.OverlapPolicy != nil {
		if !isValidWorkflowOverlapPolicy(*in.OverlapPolicy) {
			return out, errno.WorkflowValidationError.WithMessage(fmt.Sprintf("Invalid overlap_policy %q.", *in.OverlapPolicy))
		}
		out.overlapPolicy = in.OverlapPolicy
		effOverlap = *in.OverlapPolicy
	}

	effPrecheck := existing.PrecheckCmd
	if out.setPrecheckCmd {
		effPrecheck = out.precheckCmd
	}
	if effPrecheck != nil {
		if _, pErr := ParsePrecheckPipeline(*effPrecheck); pErr != nil {
			return out, pErr
		}
	}
	if err := EnforceWorkflowCLICompliance(botRow.DefaultHarnessID, e.resolveAuthMode(ctx, botRow.DefaultHarnessID), effTrigger, effSched, effOverlap); err != nil {
		return out, err
	}

	effEnabled := existing.Enabled != 0
	if in.Enabled != nil {
		effEnabled = *in.Enabled
		out.enabled = in.Enabled
	}
	if in.TriggerKind != nil || in.SetScheduleExpr || in.Timezone != nil || in.Enabled != nil {
		nextFire, hasNext, nErr := ComputeNextFireAt(effTrigger, effSched, effTZ, e.db.Now(), effEnabled)
		if nErr != nil {
			return out, nErr
		}
		out.setNextFireAt = true
		if hasNext {
			s := dal.FormatISO(nextFire)
			out.nextFireAt = &s
		}
	}
	return out, nil
}

func buildWorkflowUpdateAssigns(tx *query.Query, m workflowMergedUpdate, nextRev int64, now string) []field.AssignExpr {
	assigns := []field.AssignExpr{
		tx.Workflow.Revision.Value(nextRev),
		tx.Workflow.UpdatedAt.Value(now),
	}
	if m.name != nil {
		assigns = append(assigns, tx.Workflow.Name.Value(*m.name))
	}
	if m.setProjectID {
		assigns = append(assigns, ports.NullableStringAssign(tx.Workflow.ProjectID, m.projectID))
	}
	if m.setWorktreeID {
		assigns = append(assigns, ports.NullableStringAssign(tx.Workflow.WorktreeID, m.worktreeID))
	}
	if m.triggerKind != nil {
		assigns = append(assigns, tx.Workflow.TriggerKind.Value(string(*m.triggerKind)))
	}
	if m.setScheduleExpr {
		assigns = append(assigns, ports.NullableStringAssign(tx.Workflow.ScheduleExpr, m.scheduleExpr))
	}
	if m.timezone != nil {
		assigns = append(assigns, tx.Workflow.Timezone.Value(*m.timezone))
	}
	if m.overlapPolicy != nil {
		assigns = append(assigns, tx.Workflow.OverlapPolicy.Value(string(*m.overlapPolicy)))
	}
	if m.setPrecheckCmd {
		assigns = append(assigns, ports.NullableStringAssign(tx.Workflow.PrecheckCmd, m.precheckCmd))
	}
	if m.precheckTimeoutS != nil {
		assigns = append(assigns, tx.Workflow.PrecheckTimeoutS.Value(*m.precheckTimeoutS))
	}
	if m.prompt != nil {
		assigns = append(assigns, tx.Workflow.Prompt.Value(*m.prompt))
	}
	if m.deliveryPolicy != nil {
		assigns = append(assigns, tx.Workflow.DeliveryPolicy.Value(string(*m.deliveryPolicy)))
	}
	if m.setTargetConnectorID {
		assigns = append(assigns, ports.NullableStringAssign(tx.Workflow.TargetConnectorID, m.targetConnectorID))
	}
	if m.setTargetPeerID {
		assigns = append(assigns, ports.NullableStringAssign(tx.Workflow.TargetPeerID, m.targetPeerID))
	}
	if m.enabled != nil {
		assigns = append(assigns, tx.Workflow.Enabled.Value(ports.BoolToInt64(*m.enabled)))
	}
	if m.setNextFireAt {
		assigns = append(assigns, ports.NullableStringAssign(tx.Workflow.NextFireAt, m.nextFireAt))
	}
	return assigns
}

func (e *Engine) requireBot(ctx context.Context, botID string) (*model.Bot, error) {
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

func (e *Engine) getWorkflowRow(ctx context.Context, workflowID string) (*model.Workflow, error) {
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

func (e *Engine) validateWorkflowReferences(ctx context.Context, projectID, worktreeID, connectorID *string) error {
	if projectID != nil {
		if _, err := e.db.ReaderQuery.Project.WithContext(ctx).Where(e.db.ReaderQuery.Project.ID.Eq(*projectID)).First(); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Project %q was not found.", *projectID))
			}
			return err
		}
	}
	if worktreeID != nil {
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
	}
	if connectorID != nil {
		if _, err := e.db.ReaderQuery.Connector.WithContext(ctx).Where(e.db.ReaderQuery.Connector.ID.Eq(*connectorID)).First(); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Connector %q was not found.", *connectorID))
			}
			return err
		}
	}
	return nil
}

func (e *Engine) resolveAuthMode(ctx context.Context, harnessID string) ports.AuthMode {
	if strings.EqualFold(strings.TrimSpace(harnessID), "native") {
		return ports.AuthModeAPIKey
	}
	if e.authResolver != nil {
		if mode, err := e.authResolver.ResolveAuthMode(ctx, harnessID); err == nil && mode != "" {
			return mode
		}
	}
	return ports.AuthModeUnknown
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
	now := e.db.NowISO()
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

func (e *Engine) updateWorkflowRuntimeFields(
	ctx context.Context,
	workflowID, botID string,
	lastRunID *string,
	lastStatus *LastStatus,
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

// OnceWaitWakeFunc is invoked when a once_wait transitions atomically out of
// the armed state due to a matching event or deadline expiration.
type OnceWaitWakeFunc func(ctx context.Context, wait *model.OnceWait, state OnceWaitState, outcome json.RawMessage, trust ...*EventTrustContext)

// OnceWaitService manages one-shot event/deadline waits with single-row CAS
// consumption so an arriving event and deadline expiry can never double-fire.
type OnceWaitService struct {
	db     *dal.DBPair
	onWake OnceWaitWakeFunc
}

// NewOnceWaitService constructs a OnceWaitService backed by db.
func NewOnceWaitService(db *dal.DBPair, onWake OnceWaitWakeFunc) *OnceWaitService {
	return &OnceWaitService{db: db, onWake: onWake}
}

// CreateWait arms a new one-shot event/deadline wait row.
func (s *OnceWaitService) CreateWait(ctx context.Context, in CreateOnceWaitInput) (*OnceWaitView, error) {
	eventType := strings.TrimSpace(in.EventType)
	if eventType == "" {
		return nil, errno.WorkflowValidationError.WithMessage("once_wait event_type must not be empty.")
	}
	if _, err := dal.ParseISO(strings.TrimSpace(in.DeadlineAt)); err != nil {
		return nil, errno.WorkflowInvalidSchedule.WithMessage("once_wait deadline_at must be a valid RFC3339 timestamp.")
	}
	filterJSON, err := ports.NormalizeJSONObject(in.EventFilter, false)
	if err != nil {
		return nil, err
	}
	wid, err := constants.NewPrefixedID(constants.PrefixOnceWait)
	if err != nil {
		return nil, err
	}
	now := s.db.NowISO()
	row := &model.OnceWait{
		ID:              wid,
		OwnerBotID:      in.OwnerBotID,
		OwnerSessionID:  ports.CleanOptionalText(in.OwnerSessionID),
		WorkItemID:      ports.CleanOptionalText(in.WorkItemID),
		EventType:       eventType,
		EventFilterJSON: string(filterJSON),
		Prompt:          in.Prompt,
		DeadlineAt:      strings.TrimSpace(in.DeadlineAt),
		State:           string(OnceWaitArmed),
		CreatedAt:       now,
	}
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.OnceWait.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "once_wait",
			Action:   dal.ChangeActionCreated,
			EntityID: wid,
			Scope:    map[string]string{"bot_id": row.OwnerBotID},
			Patch:    onceWaitOutboxPatch{WaitID: wid, State: string(OnceWaitArmed), EventType: eventType, WorkItemID: row.WorkItemID},
		}}, nil
	}); err != nil {
		return nil, err
	}
	v := rowToOnceWaitView(row)
	return &v, nil
}

// ListArmed returns currently armed waits ordered by creation time.
func (s *OnceWaitService) ListArmed(ctx context.Context, eventTypePrefix string) ([]OnceWaitView, error) {
	q := s.db.ReaderQuery.OnceWait.WithContext(ctx).
		Where(s.db.ReaderQuery.OnceWait.State.Eq(string(OnceWaitArmed)))
	if strings.TrimSpace(eventTypePrefix) != "" {
		q = q.Where(s.db.ReaderQuery.OnceWait.EventType.Like(strings.TrimSpace(eventTypePrefix) + "%"))
	}
	rows, err := q.Order(s.db.ReaderQuery.OnceWait.CreatedAt.Asc(), s.db.ReaderQuery.OnceWait.ID.Asc()).Find()
	if err != nil {
		return nil, err
	}
	views := make([]OnceWaitView, len(rows))
	for i, r := range rows {
		views[i] = rowToOnceWaitView(r)
	}
	return views, nil
}

// DispatchEvent matches armed waits against eventType and payload and
// atomically claims each matching row via WHERE id = ? AND state = 'armed'.
func (s *OnceWaitService) DispatchEvent(ctx context.Context, eventType string, payload json.RawMessage, trust ...*EventTrustContext) ([]OnceWaitView, error) {
	normPayload, err := ports.NormalizeJSONObject(payload, false)
	if err != nil {
		return nil, err
	}
	var verifiedTrust *EventTrustContext
	if len(trust) > 0 {
		verifiedTrust = trust[0]
	}
	candidates, err := s.db.ReaderQuery.OnceWait.WithContext(ctx).
		Where(s.db.ReaderQuery.OnceWait.State.Eq(string(OnceWaitArmed))).
		Find()
	if err != nil {
		return nil, err
	}
	outcomeBytes, err := ports.MarshalJSONNoEscape(struct {
		EventType string          `json:"event_type"`
		Payload   json.RawMessage `json:"payload"`
	}{
		EventType: eventType,
		Payload:   normPayload,
	})
	if err != nil {
		return nil, err
	}
	var fired []OnceWaitView
	for _, cand := range candidates {
		if !matchesWaitEventType(cand.EventType, eventType) {
			continue
		}
		if !MatchesEventFilter(ports.ParseStoredJSONObject(cand.EventFilterJSON), normPayload, eventType) {
			continue
		}
		claimed, cErr := s.claimWait(ctx, cand.ID, OnceWaitFired, json.RawMessage(outcomeBytes))
		if cErr != nil {
			return nil, cErr
		}
		if claimed == nil {
			continue
		}
		fired = append(fired, rowToOnceWaitView(claimed))
		if s.onWake != nil {
			s.onWake(ctx, claimed, OnceWaitFired, normPayload, verifiedTrust)
		}
	}
	return fired, nil
}

// SweepExpired atomically expires all armed waits whose deadline_at <= now.
func (s *OnceWaitService) SweepExpired(ctx context.Context, now time.Time) ([]OnceWaitView, error) {
	cutoff := now.UTC()
	candidates, err := s.db.ReaderQuery.OnceWait.WithContext(ctx).
		Where(s.db.ReaderQuery.OnceWait.State.Eq(string(OnceWaitArmed))).
		Find()
	if err != nil {
		return nil, err
	}
	var expired []OnceWaitView
	for _, cand := range candidates {
		dl, pErr := dal.ParseISO(cand.DeadlineAt)
		if pErr != nil || dl.After(cutoff) {
			continue
		}
		outcomeBytes, mErr := ports.MarshalJSONNoEscape(struct {
			Reason     string `json:"reason"`
			DeadlineAt string `json:"deadline_at"`
		}{
			Reason:     "deadline_expired",
			DeadlineAt: cand.DeadlineAt,
		})
		if mErr != nil {
			return nil, mErr
		}
		claimed, cErr := s.claimWait(ctx, cand.ID, OnceWaitExpired, json.RawMessage(outcomeBytes))
		if cErr != nil {
			return nil, cErr
		}
		if claimed == nil {
			continue
		}
		expired = append(expired, rowToOnceWaitView(claimed))
		if s.onWake != nil {
			s.onWake(ctx, claimed, OnceWaitExpired, json.RawMessage(outcomeBytes))
		}
	}
	return expired, nil
}

// CancelWait cancels an armed wait or returns the existing wait if already terminal.
func (s *OnceWaitService) CancelWait(ctx context.Context, waitID string) (*OnceWaitView, error) {
	outcomeBytes, _ := ports.MarshalJSONNoEscape(struct {
		Reason string `json:"reason"`
	}{Reason: "cancelled"})
	claimed, err := s.claimWait(ctx, waitID, OnceWaitCancelled, json.RawMessage(outcomeBytes))
	if err != nil {
		return nil, err
	}
	if claimed != nil {
		v := rowToOnceWaitView(claimed)
		return &v, nil
	}
	existing, err := s.db.ReaderQuery.OnceWait.WithContext(ctx).
		Where(s.db.ReaderQuery.OnceWait.ID.Eq(waitID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Once wait %q was not found.", waitID))
		}
		return nil, err
	}
	v := rowToOnceWaitView(existing)
	return &v, nil
}

// EarliestDeadline returns the soonest deadline among armed waits, if any.
func (s *OnceWaitService) EarliestDeadline(ctx context.Context) (*time.Time, error) {
	rows, err := s.db.ReaderQuery.OnceWait.WithContext(ctx).
		Select(s.db.ReaderQuery.OnceWait.DeadlineAt).
		Where(s.db.ReaderQuery.OnceWait.State.Eq(string(OnceWaitArmed))).
		Find()
	if err != nil {
		return nil, err
	}
	var earliest *time.Time
	for _, r := range rows {
		t, pErr := dal.ParseISO(r.DeadlineAt)
		if pErr != nil {
			continue
		}
		if earliest == nil || t.Before(*earliest) {
			tc := t
			earliest = &tc
		}
	}
	return earliest, nil
}

func (s *OnceWaitService) claimWait(ctx context.Context, waitID string, newState OnceWaitState, outcome json.RawMessage) (*model.OnceWait, error) {
	now := s.db.NowISO()
	outcomeStr := string(outcome)
	var claimed *model.OnceWait
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		upd, uErr := tx.OnceWait.WithContext(ctx).
			Where(tx.OnceWait.ID.Eq(waitID), tx.OnceWait.State.Eq(string(OnceWaitArmed))).
			UpdateSimple(
				tx.OnceWait.State.Value(string(newState)),
				tx.OnceWait.OutcomeJSON.Value(outcomeStr),
				tx.OnceWait.ConsumedAt.Value(now),
			)
		if uErr != nil {
			return nil, uErr
		}
		if upd.RowsAffected == 0 {
			return nil, nil
		}
		row, qErr := tx.OnceWait.WithContext(ctx).Where(tx.OnceWait.ID.Eq(waitID)).First()
		if qErr != nil {
			return nil, qErr
		}
		claimed = row
		return []dal.OutboxEvent{{
			Entity:   "once_wait",
			Action:   dal.ChangeActionStateChanged,
			EntityID: row.ID,
			Scope:    map[string]string{"bot_id": row.OwnerBotID},
			Patch:    onceWaitOutboxPatch{WaitID: row.ID, State: string(newState), EventType: row.EventType, WorkItemID: row.WorkItemID},
		}}, nil
	})
	return claimed, err
}

func matchesWaitEventType(pattern, eventType string) bool {
	cleaned := strings.TrimSpace(pattern)
	if cleaned == eventType {
		return true
	}
	if strings.ContainsAny(cleaned, "*?") {
		return MatchesEventPattern(cleaned, eventType)
	}
	if strings.Contains(cleaned, ",") {
		for _, part := range strings.Split(cleaned, ",") {
			if strings.TrimSpace(part) == eventType {
				return true
			}
		}
	}
	return false
}

// MatchesEventFilter checks whether payload satisfies all filter criteria
// (flat JSON value equality, "events" array membership, and "contains" substring).
func MatchesEventFilter(filterRaw, payloadRaw json.RawMessage, eventType string) bool {
	var filter map[string]json.RawMessage
	if err := json.Unmarshal(filterRaw, &filter); err != nil || len(filter) == 0 {
		return true
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(payloadRaw, &payload); err != nil {
		payload = map[string]json.RawMessage{}
	}
	for k, expected := range filter {
		if !matchFilterEntry(k, expected, payload, payloadRaw, eventType) {
			return false
		}
	}
	return true
}

func matchFilterEntry(key string, expected json.RawMessage, payload map[string]json.RawMessage, rawPayload json.RawMessage, eventType string) bool {
	if key == "contains" {
		var substr string
		if err := json.Unmarshal(expected, &substr); err != nil {
			substr = strings.TrimSpace(string(expected))
		}
		return strings.Contains(string(rawPayload), substr)
	}
	if key == "events" {
		var list []string
		if err := json.Unmarshal(expected, &list); err == nil {
			for _, item := range list {
				if item == eventType {
					return true
				}
			}
			return false
		}
	}
	actual, ok := payload[key]
	if !ok {
		return false
	}
	var ba, bb bytes.Buffer
	if json.Compact(&ba, actual) != nil || json.Compact(&bb, expected) != nil {
		return bytes.Equal(bytes.TrimSpace(actual), bytes.TrimSpace(expected))
	}
	return bytes.Equal(ba.Bytes(), bb.Bytes())
}
