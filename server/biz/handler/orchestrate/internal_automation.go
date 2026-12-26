package orchestrate

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/orchestratebridge"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/automation"
	orchports "github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// InternalGetAutomationConstraints handles GET /internal/v1/automations/constraints,
// returning live harness auth modes, 900s safety guardrails, and legal enums
// scoped to the authenticated Bot run.
func (h *Handler) InternalGetAutomationConstraints(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.automation == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Automation engine is not configured.", true, nil)
		return
	}
	var req bridgemodel.InternalGetAutomationConstraintsRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	view, err := h.automation.InternalGetAutomationConstraints(ctx, *scope, automation.GetConstraintsOptions{
		HarnessID: req.HarnessId,
		BotID:     req.BotId,
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, view)
}

// InternalListAutomations handles GET /internal/v1/automations, strictly returning
// automations owned by scope.BotID (cross-Bot bot_id filters return 403).
func (h *Handler) InternalListAutomations(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.automation == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Automation engine is not configured.", true, nil)
		return
	}
	var req bridgemodel.InternalListAutomationsRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	limit, err := validatePageLimit32(req.Limit, 50, 200)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	var kindPtr *automation.TriggerKind
	if req.TriggerKind != nil && strings.TrimSpace(*req.TriggerKind) != "" {
		k := automation.TriggerKind(strings.TrimSpace(*req.TriggerKind))
		kindPtr = &k
	}
	page, err := h.automation.InternalListAutomations(ctx, *scope, automation.ListAutomationsOptions{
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

// InternalCreateAutomation handles POST /internal/v1/automations (201 Created).
// Omitting bot_id binds the automation to scope.BotID; targeting another Bot or
// an unauthorized project, worktree, work item, or connector returns 403.
func (h *Handler) InternalCreateAutomation(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.automation == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Automation engine is not configured.", true, nil)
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
	var req bridgemodel.InternalCreateAutomationRequest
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
			"Bot cannot create automations for another bot.",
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
	view, err := h.automation.InternalCreateAutomation(ctx, *scope, automation.CreateAutomationInput{
		Name:              req.GetName(),
		BotID:             reqBotID,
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
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.Created(c, view)
}

// InternalGetAutomation handles GET /internal/v1/automations/:automation_id for
// automations owned by scope.BotID.
func (h *Handler) InternalGetAutomation(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.automation == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Automation engine is not configured.", true, nil)
		return
	}
	var req bridgemodel.InternalGetAutomationRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	view, err := h.automation.InternalGetAutomation(ctx, *scope, req.GetAutomationId())
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, view)
}

// InternalUpdateAutomation handles PATCH /internal/v1/automations/:automation_id
// under optimistic expected_revision and strict Bot ownership + resource ACL checks.
func (h *Handler) InternalUpdateAutomation(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.automation == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Automation engine is not configured.", true, nil)
		return
	}
	if h.checkDraining() {
		h.writeInternalDomainError(ctx, c, errno.ServerDraining)
		return
	}
	var req bridgemodel.InternalUpdateAutomationRequest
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
	view, err := h.automation.InternalUpdateAutomation(ctx, *scope, req.GetAutomationId(), in)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, view)
}

// InternalDeleteAutomation handles DELETE /internal/v1/automations/:automation_id
// (204 No Content) strictly for automations owned by scope.BotID.
func (h *Handler) InternalDeleteAutomation(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.automation == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Automation engine is not configured.", true, nil)
		return
	}
	if h.checkDraining() {
		h.writeInternalDomainError(ctx, c, errno.ServerDraining)
		return
	}
	var req bridgemodel.InternalDeleteAutomationRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := h.automation.InternalDeleteAutomation(ctx, *scope, req.GetAutomationId()); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.NoContent(c)
}

// InternalRunAutomation handles POST /internal/v1/automations/:automation_id/run
// (202 Accepted or 409 overlap skipped) strictly for automations owned by scope.BotID.
func (h *Handler) InternalRunAutomation(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.automation == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Automation engine is not configured.", true, nil)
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
	var req bridgemodel.InternalRunAutomationRequest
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
	autoID := req.GetAutomationId()
	resp, err := h.automation.InternalRunAutomation(ctx, *scope, autoID, automation.TriggerAutomationInput{
		Source:         orchports.AutomationSourceManual,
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
		details := map[string]string{"automation_id": autoID}
		if resp.ActiveAutomationRunID != nil {
			details["active_automation_run_id"] = *resp.ActiveAutomationRunID
		}
		h.writeInternalDomainError(ctx, c, errno.WorkflowOverlapSkipped.WithDetails(details))
		return
	}
	pack.JSON(c, http.StatusAccepted, resp)
}

// InternalListAutomationRuns handles GET /internal/v1/automations/:automation_id/runs
// strictly for automations owned by scope.BotID.
func (h *Handler) InternalListAutomationRuns(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.automation == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Automation engine is not configured.", true, nil)
		return
	}
	var req bridgemodel.InternalListAutomationRunsRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	limit, err := validatePageLimit32(req.Limit, 50, 200)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	page, err := h.automation.InternalListAutomationRuns(ctx, *scope, req.GetAutomationId(), automation.ListAutomationRunsOptions{
		Cursor: req.GetCursor(),
		Limit:  limit,
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, page)
}

// InternalGetAutomationRun handles GET /internal/v1/automations/:automation_id/runs/:run_id
// strictly for automations owned by scope.BotID.
func (h *Handler) InternalGetAutomationRun(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.automation == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Automation engine is not configured.", true, nil)
		return
	}
	var req bridgemodel.InternalGetAutomationRunRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	view, err := h.automation.InternalGetAutomationRun(ctx, *scope, req.GetAutomationId(), req.GetRunId())
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, view)
}
