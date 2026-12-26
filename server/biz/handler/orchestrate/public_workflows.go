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
	if err := h.requireWorkflowWritable(); err != nil {
		pack.Error(c, err)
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
	if err := h.requireWorkflowWritable(); err != nil {
		pack.Error(c, err)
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
	if fields.Has("override_prompt") && !fields.IsNull("override_prompt") && strings.TrimSpace(req.GetOverridePrompt()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("override_prompt must not be empty."))
		return
	}
	eventPayload, err := structToRawJSON(req.GetEventPayload())
	if err != nil {
		pack.Error(c, err)
		return
	}
	scope, _, err := callerPublicAgentScope(ctx, c)
	if err != nil {
		pack.Error(c, err)
		return
	}
	wfID := req.GetWfId()
	tp, ts := extractTraceHeaders(c, nil, nil)
	in := workflow.TriggerWorkflowInput{
		Source:         orchports.WorkflowSourceManual,
		EventPayload:   eventPayload,
		OverridePrompt: req.OverridePrompt,
		Traceparent:    tp,
		Tracestate:     ts,
	}
	var resp *workflow.TriggerWorkflowResponse
	if scope != nil {
		resp, err = h.workflow.InternalRunWorkflow(ctx, *scope, wfID, in)
	} else {
		resp, err = h.workflow.TriggerWorkflow(ctx, wfID, in)
	}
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
	if err := h.requireWorkflow(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.ListWorkflowRunsRequest) (*workflow.RunPage, error) {
		opts := workflow.ListWorkflowRunsOptions{Cursor: req.GetCursor(), Limit: intOrDefault(req.Limit, 50)}
		scope, _, err := callerPublicAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			return h.workflow.InternalListWorkflowRuns(ctx, *scope, req.GetWfId(), opts)
		}
		return h.workflow.ListWorkflowRuns(ctx, req.GetWfId(), opts)
	})
}

// GetWorkflowRun handles GET /v1/workflows/:wf_id/runs/:wfr_id.
func (h *Handler) GetWorkflowRun(ctx context.Context, c *app.RequestContext) {
	if err := h.requireWorkflow(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.GetWorkflowRunRequest) (*workflow.RunView, error) {
		scope, _, err := callerPublicAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			return h.workflow.InternalGetWorkflowRun(ctx, *scope, req.GetWfId(), req.GetWfrId())
		}
		return h.workflow.GetWorkflowRun(ctx, req.GetWfId(), req.GetWfrId())
	})
}

// GetWorkflowConstraints handles GET /v1/workflows/constraints.
func (h *Handler) GetWorkflowConstraints(ctx context.Context, c *app.RequestContext) {
	if err := h.requireWorkflow(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.GetWorkflowConstraintsRequest) (*workflow.ConstraintsView, error) {
		opts := workflow.GetConstraintsOptions{HarnessID: req.HarnessId, BotID: req.BotId}
		scope, _, err := callerPublicAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			return h.workflow.InternalGetWorkflowConstraints(ctx, *scope, opts)
		}
		return h.workflow.GetWorkflowConstraints(ctx, opts)
	})
}

// ListWorkflows handles GET /v1/workflows.
func (h *Handler) ListWorkflows(ctx context.Context, c *app.RequestContext) {
	if err := h.requireWorkflow(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.ListWorkflowsRequest) (*workflow.Page, error) {
		var kindPtr *workflow.TriggerKind
		if k := strings.TrimSpace(req.GetTriggerKind()); k != "" {
			val := workflow.TriggerKind(k)
			kindPtr = &val
		}
		opts := workflow.ListWorkflowsOptions{
			BotID:       req.BotId,
			EnabledOnly: req.GetEnabledOnly(),
			TriggerKind: kindPtr,
			Cursor:      req.GetCursor(),
			Limit:       intOrDefault(req.Limit, 50),
		}
		scope, _, err := callerPublicAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			return h.workflow.InternalListWorkflows(ctx, *scope, opts)
		}
		return h.workflow.ListWorkflows(ctx, opts)
	})
}

// CreateWorkflow handles POST /v1/workflows (201 Created).
func (h *Handler) CreateWorkflow(ctx context.Context, c *app.RequestContext) {
	if err := h.requireWorkflowWritable(); err != nil {
		pack.Error(c, err)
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
	scope, _, err := callerPublicAgentScope(ctx, c)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := validateCreateWorkflowRequiredFields(fields, &req, scope); err != nil {
		pack.Error(c, err)
		return
	}
	eventFilter, err := structToRawJSON(req.GetEventFilter())
	if err != nil {
		pack.Error(c, err)
		return
	}
	in := workflow.CreateWorkflowInput{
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
	}
	var view *workflow.View
	if scope != nil {
		view, err = h.workflow.InternalCreateWorkflow(ctx, *scope, in)
	} else {
		view, err = h.workflow.CreateWorkflow(ctx, in)
	}
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, view)
}

func validateCreateWorkflowRequiredFields(fields pack.FieldSet, req *orchmodel.CreateWorkflowRequest, scope *orchports.CallerScope) error {
	if scope != nil {
		if reqBotID := strings.TrimSpace(req.GetBotId()); reqBotID != "" && reqBotID != scope.BotID {
			return errno.Forbidden.WithMessage("Bot cannot create workflows for another bot.").
				WithDetails(map[string]string{"caller_bot_id": scope.BotID, "requested_bot_id": reqBotID})
		}
		if !fields.Has("name") || !fields.Has("trigger_kind") || !fields.Has("prompt") {
			return errno.ValidationError.WithMessage("Fields 'name', 'trigger_kind', and 'prompt' are required.")
		}
		return nil
	}
	if !fields.Has("name") || !fields.Has("bot_id") || !fields.Has("trigger_kind") || !fields.Has("prompt") {
		return errno.ValidationError.WithMessage("Fields 'name', 'bot_id', 'trigger_kind', and 'prompt' are required.")
	}
	return nil
}

// GetWorkflow handles GET /v1/workflows/:wf_id.
func (h *Handler) GetWorkflow(ctx context.Context, c *app.RequestContext) {
	if err := h.requireWorkflow(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.GetWorkflowRequest) (*workflow.View, error) {
		scope, _, err := callerPublicAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			return h.workflow.InternalGetWorkflow(ctx, *scope, req.GetWfId())
		}
		return h.workflow.GetWorkflow(ctx, req.GetWfId())
	})
}

// UpdateWorkflow handles PATCH /v1/workflows/:wf_id.
func (h *Handler) UpdateWorkflow(ctx context.Context, c *app.RequestContext) {
	if err := h.requireWorkflowWritable(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.UpdateWorkflowRequest, fields pack.FieldSet) (*workflow.View, error) {
		if !fields.Has("expected_revision") || fields.IsNull("expected_revision") {
			return nil, errno.WorkflowValidationError.WithMessage("expected_revision is required and cannot be null.")
		}
		if err := rejectNullFields(fields, errno.WorkflowValidationError,
			"name", "trigger_kind", "timezone", "overlap_policy",
			"precheck_timeout_s", "prompt", "delivery_policy", "enabled",
		); err != nil {
			return nil, err
		}
		in := buildUpdateWorkflowInput(req, fields)
		scope, _, err := callerPublicAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			return h.workflow.InternalUpdateWorkflow(ctx, *scope, req.GetWfId(), in)
		}
		return h.workflow.UpdateWorkflow(ctx, req.GetWfId(), in)
	})
}

func buildUpdateWorkflowInput(req *orchmodel.UpdateWorkflowRequest, fields pack.FieldSet) workflow.UpdateWorkflowInput {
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
	return in
}

// DeleteWorkflow handles DELETE /v1/workflows/:wf_id (204 No Content).
func (h *Handler) DeleteWorkflow(ctx context.Context, c *app.RequestContext) {
	if err := h.requireWorkflowWritable(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunVoid(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.DeleteWorkflowRequest) error {
		scope, _, err := callerPublicAgentScope(ctx, c)
		if err != nil {
			return err
		}
		if scope != nil {
			return h.workflow.InternalDeleteWorkflow(ctx, *scope, req.GetWfId())
		}
		return h.workflow.DeleteWorkflow(ctx, req.GetWfId())
	})
}
