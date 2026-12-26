package orchestrate

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	orchmodel "github.com/LunaY77/ello/server/biz/model/public/orchestrate"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/automation"
	orchports "github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// TriggerEventAutomations handles POST /v1/automations/events/:event_name (202 Accepted).
func (h *Handler) TriggerEventAutomations(ctx context.Context, c *app.RequestContext) {
	if err := h.requireAutomationWritable(); err != nil {
		pack.Error(c, err)
		return
	}
	var req orchmodel.TriggerEventAutomationsRequest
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
	resp, err := h.automation.TriggerEvent(ctx, req.GetEventName(), payloadRaw)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.JSON(c, http.StatusAccepted, resp)
}

// RunAutomation handles POST /v1/automations/:automation_id/run (202 Accepted or 409 overlap skipped).
func (h *Handler) RunAutomation(ctx context.Context, c *app.RequestContext) {
	if err := h.requireAutomationWritable(); err != nil {
		pack.Error(c, err)
		return
	}
	if err := checkBlankIdempotencyHeader(c); err != nil {
		pack.Error(c, err)
		return
	}
	var req orchmodel.RunAutomationRequest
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
	autoID := req.GetAutomationId()
	tp, ts := extractTraceHeaders(c, nil, nil)
	in := automation.TriggerAutomationInput{
		Source:         orchports.AutomationSourceManual,
		EventPayload:   eventPayload,
		OverridePrompt: req.OverridePrompt,
		Traceparent:    tp,
		Tracestate:     ts,
	}
	var resp *automation.TriggerAutomationResponse
	if scope != nil {
		resp, err = h.automation.InternalRunAutomation(ctx, *scope, autoID, in)
	} else {
		resp, err = h.automation.TriggerAutomation(ctx, autoID, in)
	}
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !resp.Accepted {
		details := map[string]string{"automation_id": autoID}
		if resp.ActiveAutomationRunID != nil {
			details["active_automation_run_id"] = *resp.ActiveAutomationRunID
		}
		pack.Error(c, errno.WorkflowOverlapSkipped.WithDetails(details))
		return
	}
	pack.JSON(c, http.StatusAccepted, resp)
}

// ListAutomationRuns handles GET /v1/automations/:automation_id/runs.
func (h *Handler) ListAutomationRuns(ctx context.Context, c *app.RequestContext) {
	if err := h.requireAutomation(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.ListAutomationRunsRequest) (*automation.RunPage, error) {
		opts := automation.ListAutomationRunsOptions{Cursor: req.GetCursor(), Limit: intOrDefault(req.Limit, 50)}
		scope, _, err := callerPublicAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			return h.automation.InternalListAutomationRuns(ctx, *scope, req.GetAutomationId(), opts)
		}
		return h.automation.ListAutomationRuns(ctx, req.GetAutomationId(), opts)
	})
}

// GetAutomationRun handles GET /v1/automations/:automation_id/runs/:run_id.
func (h *Handler) GetAutomationRun(ctx context.Context, c *app.RequestContext) {
	if err := h.requireAutomation(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.GetAutomationRunRequest) (*automation.RunView, error) {
		scope, _, err := callerPublicAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			return h.automation.InternalGetAutomationRun(ctx, *scope, req.GetAutomationId(), req.GetRunId())
		}
		return h.automation.GetAutomationRun(ctx, req.GetAutomationId(), req.GetRunId())
	})
}

// GetAutomationConstraints handles GET /v1/automations/constraints.
func (h *Handler) GetAutomationConstraints(ctx context.Context, c *app.RequestContext) {
	if err := h.requireAutomation(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.GetAutomationConstraintsRequest) (*automation.ConstraintsView, error) {
		opts := automation.GetConstraintsOptions{HarnessID: req.HarnessId, BotID: req.BotId}
		scope, _, err := callerPublicAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			return h.automation.InternalGetAutomationConstraints(ctx, *scope, opts)
		}
		return h.automation.GetAutomationConstraints(ctx, opts)
	})
}

// ListAutomations handles GET /v1/automations.
func (h *Handler) ListAutomations(ctx context.Context, c *app.RequestContext) {
	if err := h.requireAutomation(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.ListAutomationsRequest) (*automation.Page, error) {
		var kindPtr *automation.TriggerKind
		if k := strings.TrimSpace(req.GetTriggerKind()); k != "" {
			val := automation.TriggerKind(k)
			kindPtr = &val
		}
		opts := automation.ListAutomationsOptions{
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
			return h.automation.InternalListAutomations(ctx, *scope, opts)
		}
		return h.automation.ListAutomations(ctx, opts)
	})
}

// CreateAutomation handles POST /v1/automations (201 Created).
func (h *Handler) CreateAutomation(ctx context.Context, c *app.RequestContext) {
	if err := h.requireAutomationWritable(); err != nil {
		pack.Error(c, err)
		return
	}
	if err := checkBlankIdempotencyHeader(c); err != nil {
		pack.Error(c, err)
		return
	}
	var req orchmodel.CreateAutomationRequest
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
	if err := validateCreateAutomationRequiredFields(fields, &req, scope); err != nil {
		pack.Error(c, err)
		return
	}
	eventFilter, err := structToRawJSON(req.GetEventFilter())
	if err != nil {
		pack.Error(c, err)
		return
	}
	in := automation.CreateAutomationInput{
		Name:              req.GetName(),
		BotID:             req.GetBotId(),
		ProjectID:         req.ProjectId,
		WorktreeID:        req.WorktreeId,
		TriggerKind:       automation.TriggerKind(strings.TrimSpace(req.GetTriggerKind())),
		ScheduleExpr:      req.ScheduleExpr,
		Timezone:          req.GetTimezone(),
		OverlapPolicy:     automation.OverlapPolicy(strings.TrimSpace(req.GetOverlapPolicy())),
		PrecheckCmd:       req.PrecheckCmd,
		PrecheckTimeoutS:  req.GetPrecheckTimeoutS(),
		Prompt:            req.GetPrompt(),
		DeliveryPolicy:    automation.DeliveryPolicy(strings.TrimSpace(req.GetDeliveryPolicy())),
		TargetConnectorID: req.TargetConnectorId,
		TargetPeerID:      req.TargetPeerId,
		Enabled:           req.Enabled,
		EventFilter:       eventFilter,
		Once:              req.GetOnce(),
		DeadlineAt:        req.DeadlineAt,
		WorkItemID:        req.WorkItemId,
	}
	var view *automation.View
	if scope != nil {
		view, err = h.automation.InternalCreateAutomation(ctx, *scope, in)
	} else {
		view, err = h.automation.CreateAutomation(ctx, in)
	}
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, view)
}

func validateCreateAutomationRequiredFields(fields pack.FieldSet, req *orchmodel.CreateAutomationRequest, scope *orchports.CallerScope) error {
	if scope != nil {
		if reqBotID := strings.TrimSpace(req.GetBotId()); reqBotID != "" && reqBotID != scope.BotID {
			return errno.Forbidden.WithMessage("Bot cannot create automations for another bot.").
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

// GetAutomation handles GET /v1/automations/:automation_id.
func (h *Handler) GetAutomation(ctx context.Context, c *app.RequestContext) {
	if err := h.requireAutomation(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.GetAutomationRequest) (*automation.View, error) {
		scope, _, err := callerPublicAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			return h.automation.InternalGetAutomation(ctx, *scope, req.GetAutomationId())
		}
		return h.automation.GetAutomation(ctx, req.GetAutomationId())
	})
}

// UpdateAutomation handles PATCH /v1/automations/:automation_id.
func (h *Handler) UpdateAutomation(ctx context.Context, c *app.RequestContext) {
	if err := h.requireAutomationWritable(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.UpdateAutomationRequest, fields pack.FieldSet) (*automation.View, error) {
		if !fields.Has("expected_revision") || fields.IsNull("expected_revision") {
			return nil, errno.WorkflowValidationError.WithMessage("expected_revision is required and cannot be null.")
		}
		if err := rejectNullFields(fields, errno.WorkflowValidationError,
			"name", "trigger_kind", "timezone", "overlap_policy",
			"precheck_timeout_s", "prompt", "delivery_policy", "enabled",
		); err != nil {
			return nil, err
		}
		in := buildUpdateAutomationInput(req, fields)
		scope, _, err := callerPublicAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			return h.automation.InternalUpdateAutomation(ctx, *scope, req.GetAutomationId(), in)
		}
		return h.automation.UpdateAutomation(ctx, req.GetAutomationId(), in)
	})
}

// EnableAutomation handles POST /v1/automations/:automation_id/enable.
func (h *Handler) EnableAutomation(ctx context.Context, c *app.RequestContext) {
	h.toggleAutomation(ctx, c, true)
}

// DisableAutomation handles POST /v1/automations/:automation_id/disable.
func (h *Handler) DisableAutomation(ctx context.Context, c *app.RequestContext) {
	h.toggleAutomation(ctx, c, false)
}

func (h *Handler) toggleAutomation(ctx context.Context, c *app.RequestContext, enabled bool) {
	if err := h.requireAutomationWritable(); err != nil {
		pack.Error(c, err)
		return
	}
	var req orchmodel.ToggleAutomationRequest
	fields, err := bindStrictOptionalObject(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if fields.IsNull("expected_revision") {
		pack.Error(c, errno.WorkflowValidationError.WithMessage("expected_revision cannot be null."))
		return
	}
	scope, _, err := callerPublicAgentScope(ctx, c)
	if err != nil {
		pack.Error(c, err)
		return
	}
	var view *automation.View
	if scope != nil {
		view, err = h.automation.InternalSetAutomationEnabled(ctx, *scope, req.GetAutomationId(), enabled, req.ExpectedRevision)
	} else {
		view, err = h.automation.SetAutomationEnabled(ctx, req.GetAutomationId(), enabled, req.ExpectedRevision)
	}
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, view)
}

func buildUpdateAutomationInput(req *orchmodel.UpdateAutomationRequest, fields pack.FieldSet) automation.UpdateAutomationInput {
	in := automation.UpdateAutomationInput{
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
		tk := automation.TriggerKind(strings.TrimSpace(*req.TriggerKind))
		in.TriggerKind = &tk
	}
	if req.OverlapPolicy != nil {
		op := automation.OverlapPolicy(strings.TrimSpace(*req.OverlapPolicy))
		in.OverlapPolicy = &op
	}
	if req.DeliveryPolicy != nil {
		dp := automation.DeliveryPolicy(strings.TrimSpace(*req.DeliveryPolicy))
		in.DeliveryPolicy = &dp
	}
	return in
}

// DeleteAutomation handles DELETE /v1/automations/:automation_id (204 No Content).
func (h *Handler) DeleteAutomation(ctx context.Context, c *app.RequestContext) {
	if err := h.requireAutomationWritable(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunVoid(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.DeleteAutomationRequest) error {
		scope, _, err := callerPublicAgentScope(ctx, c)
		if err != nil {
			return err
		}
		if scope != nil {
			return h.automation.InternalDeleteAutomation(ctx, *scope, req.GetAutomationId())
		}
		return h.automation.DeleteAutomation(ctx, req.GetAutomationId())
	})
}
