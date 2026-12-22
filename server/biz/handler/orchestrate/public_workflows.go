package orchestrate

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	orchmodel "github.com/LunaY77/ello/server/biz/model/public/orchestrate"
	"github.com/LunaY77/ello/server/biz/pack"
	orchports "github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/workflow"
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
	var req orchmodel.TriggerEventWorkflowsRequest
	fields, err := bindStrictOptionalObject(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "payload"); err != nil {
		pack.Error(c, err)
		return
	}
	payloadRaw, err := structToRawJSON(req.GetPayload())
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.workflow.TriggerEvent(ctx, req.GetEventName(), payloadRaw)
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
	var req orchmodel.RunWorkflowRequest
	fields, err := bindStrictOptionalObject(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if fields.Has("override_prompt") && !fields.IsNull("override_prompt") && (req.OverridePrompt == nil || strings.TrimSpace(*req.OverridePrompt) == "") {
		pack.Error(c, errno.ValidationError.WithMessage("override_prompt must not be empty."))
		return
	}
	eventPayload, err := structToRawJSON(req.GetEventPayload())
	if err != nil {
		pack.Error(c, err)
		return
	}
	wfID := req.GetWfId()
	resp, err := h.workflow.TriggerWorkflow(ctx, wfID, workflow.TriggerWorkflowInput{
		Source:         orchports.WorkflowSourceManual,
		EventPayload:   eventPayload,
		OverridePrompt: req.OverridePrompt,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !resp.Accepted {
		details := map[string]string{"workflow_id": wfID}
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
	var req orchmodel.ListWorkflowRunsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := validatePageLimit32(req.Limit, 50, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	page, err := h.workflow.ListWorkflowRuns(ctx, req.GetWfId(), workflow.ListWorkflowRunsOptions{
		Cursor: req.GetCursor(),
		Limit:  limit,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, page)
}

// GetWorkflowRun handles GET /v1/workflows/:wf_id/runs/:wfr_id, returning the
// complete redacted WorkflowRunView (including output_summary and delivery_reason)
// or 404 RESOURCE_NOT_FOUND when missing or belonging to another workflow.
func (h *Handler) GetWorkflowRun(ctx context.Context, c *app.RequestContext) {
	if h.workflow == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Workflow engine is not configured."))
		return
	}
	var req orchmodel.GetWorkflowRunRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	view, err := h.workflow.GetWorkflowRun(ctx, req.GetWfId(), req.GetWfrId())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, view)
}

// GetWorkflowConstraints handles GET /v1/workflows/constraints, exposing active
// harness auth modes, Ello workflow safety guardrails, and legal validation enums.
func (h *Handler) GetWorkflowConstraints(ctx context.Context, c *app.RequestContext) {
	if h.workflow == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Workflow engine is not configured."))
		return
	}
	var req orchmodel.GetWorkflowConstraintsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	view, err := h.workflow.GetWorkflowConstraints(ctx, workflow.GetConstraintsOptions{
		HarnessID: req.HarnessId,
		BotID:     req.BotId,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, view)
}

// ListWorkflows handles GET /v1/workflows.
func (h *Handler) ListWorkflows(ctx context.Context, c *app.RequestContext) {
	if h.workflow == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Workflow engine is not configured."))
		return
	}
	var req orchmodel.ListWorkflowsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := validatePageLimit32(req.Limit, 50, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	var kindPtr *workflow.TriggerKind
	if req.TriggerKind != nil && strings.TrimSpace(*req.TriggerKind) != "" {
		k := workflow.TriggerKind(strings.TrimSpace(*req.TriggerKind))
		kindPtr = &k
	}
	page, err := h.workflow.ListWorkflows(ctx, workflow.ListWorkflowsOptions{
		BotID:       req.BotId,
		EnabledOnly: req.GetEnabledOnly(),
		TriggerKind: kindPtr,
		Cursor:      req.GetCursor(),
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
	var req orchmodel.CreateWorkflowRequest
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
	eventFilter, err := structToRawJSON(req.GetEventFilter())
	if err != nil {
		pack.Error(c, err)
		return
	}
	view, err := h.workflow.CreateWorkflow(ctx, workflow.CreateWorkflowInput{
		Name:              req.GetName(),
		BotID:             req.GetBotId(),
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
	var req orchmodel.GetWorkflowRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	view, err := h.workflow.GetWorkflow(ctx, req.GetWfId())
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
	var req orchmodel.UpdateWorkflowRequest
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
	view, err := h.workflow.UpdateWorkflow(ctx, req.GetWfId(), in)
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
	var req orchmodel.DeleteWorkflowRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if err := h.workflow.DeleteWorkflow(ctx, req.GetWfId()); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}
