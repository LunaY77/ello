package orchestrate

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/orchestratebridge"
	"github.com/LunaY77/ello/server/biz/pack"
	orchports "github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/workflow"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// InternalGetWorkflowConstraints handles GET /internal/v1/workflows/constraints,
// returning live harness auth modes, 900s safety guardrails, and legal enums
// scoped to the authenticated Bot run.
func (h *Handler) InternalGetWorkflowConstraints(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.workflow == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Workflow engine is not configured.", true, nil)
		return
	}
	var req bridgemodel.InternalGetWorkflowConstraintsRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	view, err := h.workflow.InternalGetWorkflowConstraints(ctx, *scope, workflow.GetConstraintsOptions{
		HarnessID: req.HarnessId,
		BotID:     req.BotId,
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, view)
}

// InternalListWorkflows handles GET /internal/v1/workflows, strictly returning
// workflows owned by scope.BotID (cross-Bot bot_id filters return 403).
func (h *Handler) InternalListWorkflows(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.workflow == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Workflow engine is not configured.", true, nil)
		return
	}
	var req bridgemodel.InternalListWorkflowsRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	limit, err := validatePageLimit32(req.Limit, 50, 200)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	var kindPtr *workflow.TriggerKind
	if req.TriggerKind != nil && strings.TrimSpace(*req.TriggerKind) != "" {
		k := workflow.TriggerKind(strings.TrimSpace(*req.TriggerKind))
		kindPtr = &k
	}
	page, err := h.workflow.InternalListWorkflows(ctx, *scope, workflow.ListWorkflowsOptions{
		BotID:       req.BotId,
		EnabledOnly: req.GetEnabledOnly(),
		TriggerKind: kindPtr,
		Cursor:      req.GetCursor(),
		Limit:       limit,
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, page)
}

// InternalCreateWorkflow handles POST /internal/v1/workflows (201 Created).
// Omitting bot_id binds the workflow to scope.BotID; targeting another Bot or
// an unauthorized project, worktree, work item, or connector returns 403.
func (h *Handler) InternalCreateWorkflow(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.workflow == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Workflow engine is not configured.", true, nil)
		return
	}
	if h.checkDraining() {
		h.writeInternalDomainError(ctx, c, errno.ServerDraining)
		return
	}
	if err := checkBlankIdempotencyHeader(c); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	var req bridgemodel.InternalCreateWorkflowRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError,
		"name", "trigger_kind", "timezone", "overlap_policy",
		"precheck_timeout_s", "prompt", "delivery_policy", "enabled", "once",
	); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	// Reject explicit cross-Bot creation attempts before required-field checks
	// so callers probing another Bot ID always observe 403 FORBIDDEN.
	reqBotID := derefTrimmed(req.BotId)
	if reqBotID != "" && reqBotID != scope.BotID {
		h.writeInternalDomainError(ctx, c, errno.Forbidden.WithMessage(
			"Bot cannot create workflows for another bot.",
		).WithDetails(map[string]string{
			"caller_bot_id":    scope.BotID,
			"requested_bot_id": reqBotID,
		}))
		return
	}
	if !fields.Has("name") || !fields.Has("trigger_kind") || !fields.Has("prompt") {
		h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("Fields 'name', 'trigger_kind', and 'prompt' are required."))
		return
	}
	eventFilter, err := structToRawJSON(req.GetEventFilter())
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	view, err := h.workflow.InternalCreateWorkflow(ctx, *scope, workflow.CreateWorkflowInput{
		Name:              req.GetName(),
		BotID:             reqBotID,
		ProjectID:         req.ProjectId,
		WorktreeID:        req.WorktreeId,
		TriggerKind:       workflow.TriggerKind(strings.TrimSpace(req.GetTriggerKind())),
		ScheduleExpr:      req.ScheduleExpr,
		Timezone:          req.GetTimezone(),
		OverlapPolicy:     workflow.OverlapPolicy(strings.TrimSpace(req.GetOverlapPolicy())),
		PrecheckCmd:       req.PrecheckCmd,
		PrecheckTimeoutS:  req.GetPrecheckTimeoutS(),
		Prompt:            req.GetPrompt(),
		DeliveryPolicy:    workflow.DeliveryPolicy(strings.TrimSpace(req.GetDeliveryPolicy())),
		TargetConnectorID: req.TargetConnectorId,
		TargetPeerID:      req.TargetPeerId,
		Enabled:           req.Enabled,
		EventFilter:       eventFilter,
		Once:              req.GetOnce(),
		DeadlineAt:        req.DeadlineAt,
		WorkItemID:        req.WorkItemId,
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.Created(c, view)
}

// InternalGetWorkflow handles GET /internal/v1/workflows/:wf_id for workflows
// owned by scope.BotID.
func (h *Handler) InternalGetWorkflow(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.workflow == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Workflow engine is not configured.", true, nil)
		return
	}
	var req bridgemodel.InternalGetWorkflowRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	view, err := h.workflow.InternalGetWorkflow(ctx, *scope, req.GetWfId())
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, view)
}

// InternalUpdateWorkflow handles PATCH /internal/v1/workflows/:wf_id under
// optimistic expected_revision and strict Bot ownership + resource ACL checks.
func (h *Handler) InternalUpdateWorkflow(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.workflow == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Workflow engine is not configured.", true, nil)
		return
	}
	if h.checkDraining() {
		h.writeInternalDomainError(ctx, c, errno.ServerDraining)
		return
	}
	var req bridgemodel.InternalUpdateWorkflowRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if !fields.Has("expected_revision") || fields.IsNull("expected_revision") {
		h.writeInternalDomainError(ctx, c, errno.WorkflowValidationError.WithMessage("expected_revision is required and cannot be null."))
		return
	}
	if err := rejectNullFields(fields, errno.WorkflowValidationError,
		"name", "trigger_kind", "timezone", "overlap_policy",
		"precheck_timeout_s", "prompt", "delivery_policy", "enabled",
	); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}

	in := workflow.UpdateWorkflowInput{
		ExpectedRevision:     req.GetExpectedRevision(),
		Name:                 req.Name,
		SetProjectID:         fields.Has("project_id"),
		ProjectID:            req.ProjectId,
		SetWorktreeID:        fields.Has("worktree_id"),
		WorktreeID:           req.WorktreeId,
		SetScheduleExpr:      fields.Has("schedule_expr"),
		ScheduleExpr:         req.ScheduleExpr,
		Timezone:             req.Timezone,
		SetPrecheckCmd:       fields.Has("precheck_cmd"),
		PrecheckCmd:          req.PrecheckCmd,
		PrecheckTimeoutS:     req.PrecheckTimeoutS,
		Prompt:               req.Prompt,
		SetTargetConnectorID: fields.Has("target_connector_id"),
		TargetConnectorID:    req.TargetConnectorId,
		SetTargetPeerID:      fields.Has("target_peer_id"),
		TargetPeerID:         req.TargetPeerId,
		Enabled:              req.Enabled,
	}
	if req.TriggerKind != nil {
		tk := workflow.TriggerKind(strings.TrimSpace(*req.TriggerKind))
		in.TriggerKind = &tk
	}
	if req.OverlapPolicy != nil {
		op := workflow.OverlapPolicy(strings.TrimSpace(*req.OverlapPolicy))
		in.OverlapPolicy = &op
	}
	if req.DeliveryPolicy != nil {
		dp := workflow.DeliveryPolicy(strings.TrimSpace(*req.DeliveryPolicy))
		in.DeliveryPolicy = &dp
	}
	view, err := h.workflow.InternalUpdateWorkflow(ctx, *scope, req.GetWfId(), in)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, view)
}

// InternalDeleteWorkflow handles DELETE /internal/v1/workflows/:wf_id (204 No Content)
// strictly for workflows owned by scope.BotID.
func (h *Handler) InternalDeleteWorkflow(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.workflow == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Workflow engine is not configured.", true, nil)
		return
	}
	if h.checkDraining() {
		h.writeInternalDomainError(ctx, c, errno.ServerDraining)
		return
	}
	var req bridgemodel.InternalDeleteWorkflowRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := h.workflow.InternalDeleteWorkflow(ctx, *scope, req.GetWfId()); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.NoContent(c)
}

// InternalRunWorkflow handles POST /internal/v1/workflows/:wf_id/run (202 Accepted
// or 409 WORKFLOW_OVERLAP_SKIPPED) strictly for workflows owned by scope.BotID.
func (h *Handler) InternalRunWorkflow(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.workflow == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Workflow engine is not configured.", true, nil)
		return
	}
	if h.checkDraining() {
		h.writeInternalDomainError(ctx, c, errno.ServerDraining)
		return
	}
	if err := checkBlankIdempotencyHeader(c); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	var req bridgemodel.InternalRunWorkflowRequest
	fields, err := bindStrictOptionalObject(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if fields.Has("override_prompt") && !fields.IsNull("override_prompt") && (req.OverridePrompt == nil || strings.TrimSpace(*req.OverridePrompt) == "") {
		h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("override_prompt must not be empty."))
		return
	}
	eventPayload, err := structToRawJSON(req.GetEventPayload())
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	tp, ts := extractTraceHeaders(c, nil, nil)
	wfID := req.GetWfId()
	resp, err := h.workflow.InternalRunWorkflow(ctx, *scope, wfID, workflow.TriggerWorkflowInput{
		Source:         orchports.WorkflowSourceManual,
		EventPayload:   eventPayload,
		OverridePrompt: req.OverridePrompt,
		Traceparent:    tp,
		Tracestate:     ts,
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if !resp.Accepted {
		details := map[string]string{"workflow_id": wfID}
		if resp.ActiveWorkflowRunID != nil {
			details["active_workflow_run_id"] = *resp.ActiveWorkflowRunID
		}
		h.writeInternalDomainError(ctx, c, errno.WorkflowOverlapSkipped.WithDetails(details))
		return
	}
	pack.JSON(c, http.StatusAccepted, resp)
}

// InternalListWorkflowRuns handles GET /internal/v1/workflows/:wf_id/runs
// strictly for workflows owned by scope.BotID.
func (h *Handler) InternalListWorkflowRuns(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.workflow == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Workflow engine is not configured.", true, nil)
		return
	}
	var req bridgemodel.InternalListWorkflowRunsRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	limit, err := validatePageLimit32(req.Limit, 50, 200)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	page, err := h.workflow.InternalListWorkflowRuns(ctx, *scope, req.GetWfId(), workflow.ListWorkflowRunsOptions{
		Cursor: req.GetCursor(),
		Limit:  limit,
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, page)
}

// InternalGetWorkflowRun handles GET /internal/v1/workflows/:wf_id/runs/:wfr_id
// strictly for workflows owned by scope.BotID.
func (h *Handler) InternalGetWorkflowRun(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.workflow == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Workflow engine is not configured.", true, nil)
		return
	}
	var req bridgemodel.InternalGetWorkflowRunRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	view, err := h.workflow.InternalGetWorkflowRun(ctx, *scope, req.GetWfId(), req.GetWfrId())
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, view)
}
