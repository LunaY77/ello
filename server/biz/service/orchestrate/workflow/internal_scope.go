package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// InternalGetWorkflowConstraints returns harness safety constraints for an
// authenticated Bot run over the Internal Agent Bridge.
//
// Scope invariants:
//   - Explicitly passing bot_id != scope.BotID is rejected with 403 FORBIDDEN.
//   - When both bot_id and harness_id are omitted, all canonical harnesses are
//     returned and bot_id/resolved_harness_id are populated from scope.BotID.
//   - When harness_id is explicitly provided without bot_id, only that harness
//     is returned without conflicting against scope.BotID's default harness.
func (e *Engine) InternalGetWorkflowConstraints(
	ctx context.Context,
	scope ports.CallerScope,
	opts GetConstraintsOptions,
) (*ConstraintsView, error) {
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return nil, err
	}
	reqBotID := cleanOptionalTrimmed(opts.BotID)
	if reqBotID != "" && reqBotID != callerBotID {
		return nil, errno.Forbidden.WithMessage(
			fmt.Sprintf("Bot %q cannot inspect workflow constraints for another bot %q.", callerBotID, reqBotID),
		).WithDetails(map[string]string{
			"caller_bot_id":    callerBotID,
			"requested_bot_id": reqBotID,
		})
	}
	reqHarnessID := cleanOptionalTrimmed(opts.HarnessID)
	if reqBotID != "" || reqHarnessID != "" {
		return e.GetWorkflowConstraints(ctx, opts)
	}

	view, err := e.GetWorkflowConstraints(ctx, GetConstraintsOptions{})
	if err != nil {
		return nil, err
	}
	if botRow, bErr := e.requireBot(ctx, callerBotID); bErr == nil && botRow != nil {
		botCopy := botRow.ID
		hNorm, ok := normalizeCanonicalHarnessID(botRow.DefaultHarnessID)
		if !ok {
			hNorm = strings.TrimSpace(botRow.DefaultHarnessID)
		}
		view.BotID = &botCopy
		if hNorm != "" {
			view.ResolvedHarnessID = &hNorm
		}
	}
	return view, nil
}

// InternalListWorkflows lists workflows strictly owned by scope.BotID.
// Passing an explicit bot_id query parameter targeting another Bot is rejected
// with 403 FORBIDDEN.
func (e *Engine) InternalListWorkflows(
	ctx context.Context,
	scope ports.CallerScope,
	opts ListWorkflowsOptions,
) (*Page, error) {
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return nil, err
	}
	if reqBotID := cleanOptionalTrimmed(opts.BotID); reqBotID != "" && reqBotID != callerBotID {
		return nil, errno.Forbidden.WithMessage(
			fmt.Sprintf("Bot %q cannot list workflows belonging to another bot %q.", callerBotID, reqBotID),
		).WithDetails(map[string]string{
			"caller_bot_id":    callerBotID,
			"requested_bot_id": reqBotID,
		})
	}
	opts.BotID = &callerBotID
	return e.ListWorkflows(ctx, opts)
}

// InternalCreateWorkflow creates a workflow strictly owned by scope.BotID after
// validating caller access to every referenced project, worktree, work item,
// and outbound connector.
func (e *Engine) InternalCreateWorkflow(
	ctx context.Context,
	scope ports.CallerScope,
	in CreateWorkflowInput,
) (*View, error) {
	if e.IsDraining() {
		return nil, errno.ServerDraining
	}
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return nil, err
	}
	if reqBotID := strings.TrimSpace(in.BotID); reqBotID != "" && reqBotID != callerBotID {
		return nil, errno.Forbidden.WithMessage(
			fmt.Sprintf("Bot %q cannot create workflows for another bot %q.", callerBotID, reqBotID),
		).WithDetails(map[string]string{
			"caller_bot_id":    callerBotID,
			"requested_bot_id": reqBotID,
		})
	}
	in.BotID = callerBotID

	projID := ports.CleanOptionalText(in.ProjectID)
	wtID := ports.CleanOptionalText(in.WorktreeID)
	workItemID := ports.CleanOptionalText(in.WorkItemID)
	connID := ports.CleanOptionalText(in.TargetConnectorID)
	peerID := ports.CleanOptionalText(in.TargetPeerID)
	if err := e.validateInternalResourceACLs(ctx, scope, projID, wtID, workItemID, connID, peerID); err != nil {
		return nil, err
	}
	return e.CreateWorkflow(ctx, in)
}

// InternalGetWorkflow fetches a workflow definition owned by scope.BotID.
// Missing workflows return 404 RESOURCE_NOT_FOUND; workflows owned by another
// Bot return 403 FORBIDDEN.
func (e *Engine) InternalGetWorkflow(
	ctx context.Context,
	scope ports.CallerScope,
	workflowID string,
) (*View, error) {
	row, err := e.requireOwnedWorkflow(ctx, scope, workflowID)
	if err != nil {
		return nil, err
	}
	v := rowToWorkflowView(row)
	return &v, nil
}

// InternalUpdateWorkflow applies an optimistic-locked partial update to a
// workflow owned by scope.BotID inside a single serialized WriteTx so reading
// the target row, verifying ownership and expected_revision, validating full
// merged-field resource ACLs, and applying UPDATE ... WHERE id=? AND revision=?
// AND bot_id=? execute atomically with zero TOCTOU window.
func (e *Engine) InternalUpdateWorkflow(
	ctx context.Context,
	scope ports.CallerScope,
	workflowID string,
	in UpdateWorkflowInput,
) (*View, error) {
	if e.IsDraining() {
		return nil, errno.ServerDraining
	}
	if in.ExpectedRevision < 1 {
		return nil, errno.WorkflowValidationError.WithMessage("expected_revision must be >= 1.")
	}
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return nil, err
	}
	cleanWFID := strings.TrimSpace(workflowID)

	// Resolve harness auth mode outside WriteTx so external CLI probes never
	// hold SQLite's BEGIN IMMEDIATE writer lock; fail fast on 404/403/409.
	preRow, err := e.requireOwnedWorkflow(ctx, scope, cleanWFID)
	if err != nil {
		return nil, err
	}
	if preRow.Revision != in.ExpectedRevision {
		return nil, workflowRevisionConflictErr(cleanWFID, in.ExpectedRevision, preRow.Revision)
	}
	preBot, err := e.requireBot(ctx, preRow.BotID)
	if err != nil {
		return nil, err
	}
	authMode := e.resolveAuthMode(ctx, preBot.DefaultHarnessID)

	now := e.db.NowISO()
	nextRev := in.ExpectedRevision + 1
	var updated *model.Workflow
	if err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		cur, qErr := tx.Workflow.WithContext(ctx).Where(tx.Workflow.ID.Eq(cleanWFID)).First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, workflowNotFoundErr(cleanWFID)
			}
			return nil, qErr
		}
		if cur.BotID != callerBotID {
			return nil, workflowOwnershipForbiddenErr(callerBotID, cur.ID)
		}
		if cur.Revision != in.ExpectedRevision {
			return nil, workflowRevisionConflictErr(cleanWFID, in.ExpectedRevision, cur.Revision)
		}

		botRow, bErr := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(cur.BotID)).First()
		if bErr != nil {
			if errors.Is(bErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", cur.BotID))
			}
			return nil, bErr
		}
		if aclErr := e.validateMergedInternalUpdateACLs(ctx, tx, scope, cur, in); aclErr != nil {
			return nil, aclErr
		}
		merged, mErr := e.mergeAndValidateWorkflowUpdateOnQuery(ctx, tx, cur, botRow, authMode, in)
		if mErr != nil {
			return nil, mErr
		}

		assigns := buildWorkflowUpdateAssigns(tx, merged, nextRev, now)
		upd, uErr := tx.Workflow.WithContext(ctx).
			Where(
				tx.Workflow.ID.Eq(cleanWFID),
				tx.Workflow.Revision.Eq(in.ExpectedRevision),
				tx.Workflow.BotID.Eq(callerBotID),
			).
			UpdateSimple(assigns...)
		if uErr != nil {
			return nil, uErr
		}
		if upd.RowsAffected == 0 {
			return nil, classifyInternalUpdateMiss(ctx, tx, cleanWFID, callerBotID, in.ExpectedRevision)
		}
		row, rErr := tx.Workflow.WithContext(ctx).Where(tx.Workflow.ID.Eq(cleanWFID)).First()
		if rErr != nil {
			return nil, rErr
		}
		updated = row
		en := row.Enabled != 0
		return []dal.OutboxEvent{{
			Entity:   "workflow",
			Action:   dal.ChangeActionUpdated,
			EntityID: cleanWFID,
			Scope:    map[string]string{"bot_id": row.BotID},
			Revision: &nextRev,
			Patch: workflowUpdatedPatch{
				WorkflowID:  cleanWFID,
				Name:        row.Name,
				TriggerKind: row.TriggerKind,
				Enabled:     &en,
				LastStatus:  row.LastStatus,
				LastRunAt:   row.LastRunAt,
				NextFireAt:  row.NextFireAt,
			},
		}}, nil
	}); err != nil {
		return nil, err
	}

	view := rowToWorkflowView(updated)
	e.wakeScheduler()
	return &view, nil
}

// InternalDeleteWorkflow atomically verifies ownership and removes a workflow
// owned by scope.BotID inside WriteTx using WHERE id = ? AND bot_id = ?.
func (e *Engine) InternalDeleteWorkflow(
	ctx context.Context,
	scope ports.CallerScope,
	workflowID string,
) error {
	if e.IsDraining() {
		return errno.ServerDraining
	}
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return err
	}
	cleanWFID := strings.TrimSpace(workflowID)
	if err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, qErr := tx.Workflow.WithContext(ctx).Where(tx.Workflow.ID.Eq(cleanWFID)).First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, workflowNotFoundErr(cleanWFID)
			}
			return nil, qErr
		}
		if existing.BotID != callerBotID {
			return nil, workflowOwnershipForbiddenErr(callerBotID, existing.ID)
		}
		res, dErr := tx.Workflow.WithContext(ctx).
			Where(tx.Workflow.ID.Eq(cleanWFID), tx.Workflow.BotID.Eq(callerBotID)).
			Delete()
		if dErr != nil {
			return nil, dErr
		}
		if res.RowsAffected == 0 {
			cur, rErr := tx.Workflow.WithContext(ctx).Where(tx.Workflow.ID.Eq(cleanWFID)).First()
			if errors.Is(rErr, gorm.ErrRecordNotFound) {
				return nil, workflowNotFoundErr(cleanWFID)
			}
			if rErr != nil {
				return nil, rErr
			}
			return nil, workflowOwnershipForbiddenErr(callerBotID, cur.ID)
		}
		return []dal.OutboxEvent{{
			Entity:   "workflow",
			Action:   dal.ChangeActionDeleted,
			EntityID: cleanWFID,
			Scope:    map[string]string{"bot_id": callerBotID},
			Patch:    workflowDeletedPatch{WorkflowID: cleanWFID},
		}}, nil
	}); err != nil {
		return err
	}
	e.mu.Lock()
	delete(e.queuedRuns, cleanWFID)
	e.mu.Unlock()
	e.wakeScheduler()
	return nil
}

// InternalRunWorkflow manually triggers a workflow owned by scope.BotID.
func (e *Engine) InternalRunWorkflow(
	ctx context.Context,
	scope ports.CallerScope,
	workflowID string,
	in TriggerWorkflowInput,
) (*TriggerWorkflowResponse, error) {
	if e.IsDraining() {
		return nil, errno.ServerDraining
	}
	if _, err := e.requireOwnedWorkflow(ctx, scope, workflowID); err != nil {
		return nil, err
	}
	return e.TriggerWorkflow(ctx, workflowID, in)
}

// InternalListWorkflowRuns lists execution history for a workflow owned by
// scope.BotID.
func (e *Engine) InternalListWorkflowRuns(
	ctx context.Context,
	scope ports.CallerScope,
	workflowID string,
	opts ListWorkflowRunsOptions,
) (*RunPage, error) {
	if _, err := e.requireOwnedWorkflow(ctx, scope, workflowID); err != nil {
		return nil, err
	}
	return e.ListWorkflowRuns(ctx, workflowID, opts)
}

// InternalGetWorkflowRun fetches a single execution run belonging to a workflow
// owned by scope.BotID. Cross-Bot workflow access returns 403 FORBIDDEN before
// probing workflow_runs; missing or cross-workflow run IDs return 404.
func (e *Engine) InternalGetWorkflowRun(
	ctx context.Context,
	scope ports.CallerScope,
	workflowID, workflowRunID string,
) (*RunView, error) {
	if _, err := e.requireOwnedWorkflow(ctx, scope, workflowID); err != nil {
		return nil, err
	}
	return e.GetWorkflowRun(ctx, workflowID, workflowRunID)
}

func (e *Engine) validateMergedInternalUpdateACLs(
	ctx context.Context,
	tx *query.Query,
	scope ports.CallerScope,
	cur *model.Workflow,
	in UpdateWorkflowInput,
) error {
	effProj := ports.CleanOptionalText(cur.ProjectID)
	if in.SetProjectID {
		effProj = ports.CleanOptionalText(in.ProjectID)
	}
	effWT := ports.CleanOptionalText(cur.WorktreeID)
	if in.SetWorktreeID {
		effWT = ports.CleanOptionalText(in.WorktreeID)
	}
	effWorkItem := ports.CleanOptionalText(cur.WorkItemID)
	effConn := ports.CleanOptionalText(cur.TargetConnectorID)
	if in.SetTargetConnectorID {
		effConn = ports.CleanOptionalText(in.TargetConnectorID)
	}
	effPeer := ports.CleanOptionalText(cur.TargetPeerID)
	if in.SetTargetPeerID {
		effPeer = ports.CleanOptionalText(in.TargetPeerID)
	}
	effDelivery := DeliveryPolicy(cur.DeliveryPolicy)
	if in.DeliveryPolicy != nil {
		effDelivery = *in.DeliveryPolicy
	}

	var connForACL, peerForACL *string
	if effConn != nil && (effDelivery != WorkflowDeliveryNever || in.SetTargetConnectorID || in.SetTargetPeerID) {
		connForACL = effConn
		peerForACL = effPeer
	}
	return e.validateInternalResourceACLsOnQuery(ctx, tx, scope, effProj, effWT, effWorkItem, connForACL, peerForACL)
}

func classifyInternalUpdateMiss(ctx context.Context, tx *query.Query, workflowID, callerBotID string, expectedRev int64) error {
	cur, qErr := tx.Workflow.WithContext(ctx).Where(tx.Workflow.ID.Eq(workflowID)).First()
	if errors.Is(qErr, gorm.ErrRecordNotFound) {
		return workflowNotFoundErr(workflowID)
	}
	if qErr != nil {
		return qErr
	}
	if cur.BotID != callerBotID {
		return workflowOwnershipForbiddenErr(callerBotID, cur.ID)
	}
	return workflowRevisionConflictErr(workflowID, expectedRev, cur.Revision)
}

func requireCallerBotID(scope ports.CallerScope) (string, error) {
	botID := strings.TrimSpace(scope.BotID)
	if botID == "" {
		return "", errno.Forbidden.WithMessage("Authenticated run token scope is missing bot_id.")
	}
	return botID, nil
}

func cleanOptionalTrimmed(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func workflowNotFoundErr(workflowID string) error {
	return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Workflow %q was not found.", workflowID))
}

func workflowOwnershipForbiddenErr(callerBotID, workflowID string) error {
	return errno.Forbidden.WithMessage(
		fmt.Sprintf("Bot %q is not authorized to access workflow %q.", callerBotID, workflowID),
	).WithDetails(map[string]string{
		"caller_bot_id": callerBotID,
		"workflow_id":   workflowID,
	})
}

func workflowRevisionConflictErr(workflowID string, expected, current int64) error {
	return errno.RevisionConflict.WithMessage(
		fmt.Sprintf("Workflow %q revision mismatch: expected %d, current %d.", workflowID, expected, current),
	)
}

func (e *Engine) requireOwnedWorkflow(
	ctx context.Context,
	scope ports.CallerScope,
	workflowID string,
) (*model.Workflow, error) {
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return nil, err
	}
	row, err := e.getWorkflowRow(ctx, strings.TrimSpace(workflowID))
	if err != nil {
		return nil, err
	}
	if row.BotID != callerBotID {
		return nil, workflowOwnershipForbiddenErr(callerBotID, row.ID)
	}
	return row, nil
}
