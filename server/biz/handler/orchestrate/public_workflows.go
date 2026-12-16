package orchestrate

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/pack"
	svc "github.com/LunaY77/ello/server/biz/service/orchestrate"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// TriggerEventWorkflows handles POST /v1/workflows/events/:event_name (202 Accepted).
func (h *Handler) TriggerEventWorkflows(ctx context.Context, c *app.RequestContext) {
	if h.workflow == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Workflow engine is not configured."))
		return
	}
	if h.checkDraining() {
		pack.Error(c, errno.ServerDraining)
		return
	}
	var req TriggerEventRequest
	fields, err := bindStrictOptionalObject(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "payload"); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.workflow.TriggerEvent(ctx, req.EventName, req.Payload)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.JSON(c, http.StatusAccepted, resp)
}

// RunWorkflow handles POST /v1/workflows/:wf_id/run (202 Accepted or 409 WORKFLOW_OVERLAP_SKIPPED).
func (h *Handler) RunWorkflow(ctx context.Context, c *app.RequestContext) {
	if h.workflow == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Workflow engine is not configured."))
		return
	}
	if h.checkDraining() {
		pack.Error(c, errno.ServerDraining)
		return
	}
	if err := checkBlankIdempotencyHeader(c); err != nil {
		pack.Error(c, err)
		return
	}
	var req RunWorkflowRequest
	fields, err := bindStrictOptionalObject(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if fields.Has("override_prompt") && !fields.IsNull("override_prompt") && (req.OverridePrompt == nil || strings.TrimSpace(*req.OverridePrompt) == "") {
		pack.Error(c, errno.ValidationError.WithMessage("override_prompt must not be empty."))
		return
	}
	resp, err := h.workflow.TriggerWorkflow(ctx, req.WorkflowID, svc.TriggerWorkflowInput{
		Source:         svc.WorkflowSourceManual,
		EventPayload:   req.EventPayload,
		OverridePrompt: req.OverridePrompt,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !resp.Accepted {
		details := map[string]string{"workflow_id": req.WorkflowID}
		if resp.ActiveWorkflowRunID != nil {
			details["active_workflow_run_id"] = *resp.ActiveWorkflowRunID
		}
		pack.Error(c, errno.WorkflowOverlapSkipped.WithDetails(details))
		return
	}
	pack.JSON(c, http.StatusAccepted, resp)
}

// ListWorkflowRuns handles GET /v1/workflows/:wf_id/runs.
func (h *Handler) ListWorkflowRuns(ctx context.Context, c *app.RequestContext) {
	if h.workflow == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Workflow engine is not configured."))
		return
	}
	var req ListWorkflowRunsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := validatePageLimit(req.Limit, 50, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	page, err := h.workflow.ListWorkflowRuns(ctx, req.WorkflowID, svc.ListWorkflowRunsOptions{
		Cursor: req.Cursor,
		Limit:  limit,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, page)
}

// ListWorkflows handles GET /v1/workflows.
func (h *Handler) ListWorkflows(ctx context.Context, c *app.RequestContext) {
	if h.workflow == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Workflow engine is not configured."))
		return
	}
	var req ListWorkflowsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := validatePageLimit(req.Limit, 50, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	var kindPtr *svc.WorkflowTriggerKind
	if req.TriggerKind != nil && strings.TrimSpace(*req.TriggerKind) != "" {
		k := svc.WorkflowTriggerKind(strings.TrimSpace(*req.TriggerKind))
		kindPtr = &k
	}
	page, err := h.workflow.ListWorkflows(ctx, svc.ListWorkflowsOptions{
		BotID:       req.BotID,
		EnabledOnly: req.EnabledOnly,
		TriggerKind: kindPtr,
		Cursor:      req.Cursor,
		Limit:       limit,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, page)
}

// CreateWorkflow handles POST /v1/workflows (201 Created).
func (h *Handler) CreateWorkflow(ctx context.Context, c *app.RequestContext) {
	if h.workflow == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Workflow engine is not configured."))
		return
	}
	if h.checkDraining() {
		pack.Error(c, errno.ServerDraining)
		return
	}
	if err := checkBlankIdempotencyHeader(c); err != nil {
		pack.Error(c, err)
		return
	}
	var req CreateWorkflowRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError,
		"name", "bot_id", "trigger_kind", "timezone", "overlap_policy",
		"precheck_timeout_s", "prompt", "delivery_policy", "enabled", "once",
	); err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("name") || !fields.Has("bot_id") || !fields.Has("trigger_kind") || !fields.Has("prompt") {
		pack.Error(c, errno.ValidationError.WithMessage("Fields 'name', 'bot_id', 'trigger_kind', and 'prompt' are required."))
		return
	}
	view, err := h.workflow.CreateWorkflow(ctx, svc.CreateWorkflowInput{
		Name:              req.Name,
		BotID:             req.BotID,
		ProjectID:         req.ProjectID,
		WorktreeID:        req.WorktreeID,
		TriggerKind:       svc.WorkflowTriggerKind(strings.TrimSpace(req.TriggerKind)),
		ScheduleExpr:      req.ScheduleExpr,
		Timezone:          req.Timezone,
		OverlapPolicy:     svc.WorkflowOverlapPolicy(strings.TrimSpace(req.OverlapPolicy)),
		PrecheckCmd:       req.PrecheckCmd,
		PrecheckTimeoutS:  req.PrecheckTimeoutS,
		Prompt:            req.Prompt,
		DeliveryPolicy:    svc.WorkflowDeliveryPolicy(strings.TrimSpace(req.DeliveryPolicy)),
		TargetConnectorID: req.TargetConnectorID,
		TargetPeerID:      req.TargetPeerID,
		Enabled:           req.Enabled,
		EventFilter:       req.EventFilter,
		Once:              req.Once,
		DeadlineAt:        req.DeadlineAt,
		WorkItemID:        req.WorkItemID,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, view)
}

// GetWorkflow handles GET /v1/workflows/:wf_id.
func (h *Handler) GetWorkflow(ctx context.Context, c *app.RequestContext) {
	if h.workflow == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Workflow engine is not configured."))
		return
	}
	var req WorkflowIDPathRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	view, err := h.workflow.GetWorkflow(ctx, req.WorkflowID)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, view)
}

// UpdateWorkflow handles PATCH /v1/workflows/:wf_id with explicit FieldSet
// distinction between omitted keys and SQL NULL resets.
func (h *Handler) UpdateWorkflow(ctx context.Context, c *app.RequestContext) {
	if h.workflow == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Workflow engine is not configured."))
		return
	}
	if h.checkDraining() {
		pack.Error(c, errno.ServerDraining)
		return
	}
	var req UpdateWorkflowRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("expected_revision") || fields.IsNull("expected_revision") {
		pack.Error(c, errno.WorkflowValidationError.WithMessage("expected_revision is required and cannot be null."))
		return
	}
	if err := rejectNullFields(fields, errno.WorkflowValidationError,
		"name", "trigger_kind", "timezone", "overlap_policy",
		"precheck_timeout_s", "prompt", "delivery_policy", "enabled",
	); err != nil {
		pack.Error(c, err)
		return
	}

	in := svc.UpdateWorkflowInput{
		ExpectedRevision:     req.ExpectedRevision,
		Name:                 req.Name,
		SetProjectID:         fields.Has("project_id"),
		ProjectID:            req.ProjectID,
		SetWorktreeID:        fields.Has("worktree_id"),
		WorktreeID:           req.WorktreeID,
		SetScheduleExpr:      fields.Has("schedule_expr"),
		ScheduleExpr:         req.ScheduleExpr,
		Timezone:             req.Timezone,
		SetPrecheckCmd:       fields.Has("precheck_cmd"),
		PrecheckCmd:          req.PrecheckCmd,
		PrecheckTimeoutS:     req.PrecheckTimeoutS,
		Prompt:               req.Prompt,
		SetTargetConnectorID: fields.Has("target_connector_id"),
		TargetConnectorID:    req.TargetConnectorID,
		SetTargetPeerID:      fields.Has("target_peer_id"),
		TargetPeerID:         req.TargetPeerID,
		Enabled:              req.Enabled,
	}
	if req.TriggerKind != nil {
		tk := svc.WorkflowTriggerKind(strings.TrimSpace(*req.TriggerKind))
		in.TriggerKind = &tk
	}
	if req.OverlapPolicy != nil {
		op := svc.WorkflowOverlapPolicy(strings.TrimSpace(*req.OverlapPolicy))
		in.OverlapPolicy = &op
	}
	if req.DeliveryPolicy != nil {
		dp := svc.WorkflowDeliveryPolicy(strings.TrimSpace(*req.DeliveryPolicy))
		in.DeliveryPolicy = &dp
	}
	view, err := h.workflow.UpdateWorkflow(ctx, req.WorkflowID, in)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, view)
}

// DeleteWorkflow handles DELETE /v1/workflows/:wf_id (204 No Content).
func (h *Handler) DeleteWorkflow(ctx context.Context, c *app.RequestContext) {
	if h.workflow == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Workflow engine is not configured."))
		return
	}
	if h.checkDraining() {
		pack.Error(c, errno.ServerDraining)
		return
	}
	var req WorkflowIDPathRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if err := h.workflow.DeleteWorkflow(ctx, req.WorkflowID); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}
