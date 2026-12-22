package workflow

import (
	"context"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal/model"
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
// workflow owned by scope.BotID after validating ACLs for any newly specified
// project, worktree, or connector binding.
func (e *Engine) InternalUpdateWorkflow(
	ctx context.Context,
	scope ports.CallerScope,
	workflowID string,
	in UpdateWorkflowInput,
) (*View, error) {
	if e.IsDraining() {
		return nil, errno.ServerDraining
	}
	existing, err := e.requireOwnedWorkflow(ctx, scope, workflowID)
	if err != nil {
		return nil, err
	}

	effProj := existing.ProjectID
	if in.SetProjectID {
		effProj = ports.CleanOptionalText(in.ProjectID)
	}
	effWT := existing.WorktreeID
	if in.SetWorktreeID {
		effWT = ports.CleanOptionalText(in.WorktreeID)
	}
	effConn := existing.TargetConnectorID
	if in.SetTargetConnectorID {
		effConn = ports.CleanOptionalText(in.TargetConnectorID)
	}
	effPeer := existing.TargetPeerID
	if in.SetTargetPeerID {
		effPeer = ports.CleanOptionalText(in.TargetPeerID)
	}

	if in.SetProjectID && effProj != nil {
		if err := e.assertInternalProjectAccess(ctx, scope, *effProj); err != nil {
			return nil, err
		}
	}
	if in.SetWorktreeID && effWT != nil {
		if err := e.assertInternalWorktreeAccess(ctx, scope, effProj, *effWT); err != nil {
			return nil, err
		}
	}
	if (in.SetTargetConnectorID && effConn != nil) || (in.SetTargetPeerID && effPeer != nil && effConn != nil) {
		if err := e.assertInternalConnectorAccess(ctx, scope, *effConn, effPeer); err != nil {
			return nil, err
		}
	}
	return e.UpdateWorkflow(ctx, workflowID, in)
}

// InternalDeleteWorkflow removes a workflow owned by scope.BotID.
func (e *Engine) InternalDeleteWorkflow(
	ctx context.Context,
	scope ports.CallerScope,
	workflowID string,
) error {
	if e.IsDraining() {
		return errno.ServerDraining
	}
	if _, err := e.requireOwnedWorkflow(ctx, scope, workflowID); err != nil {
		return err
	}
	return e.DeleteWorkflow(ctx, workflowID)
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
		return nil, errno.Forbidden.WithMessage(
			fmt.Sprintf("Bot %q is not authorized to access workflow %q.", callerBotID, row.ID),
		).WithDetails(map[string]string{
			"caller_bot_id": callerBotID,
			"workflow_id":   row.ID,
		})
	}
	return row, nil
}
