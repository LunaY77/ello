package automation

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/pack"
	svc "github.com/LunaY77/ello/server/biz/service/automation"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListTabs handles GET /v1/browser/tabs.
func (h *Handler) ListTabs(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	if err := rejectUnknownQueryKeys(c, "session_id", "project_id"); err != nil {
		pack.Error(c, err)
		return
	}
	var req svc.ListTabsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	items, err := h.browser.ListTabs(ctx, req.SessionID, req.ProjectID)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, svc.BrowserTabListResponse{Items: items})
}

// CreateTab handles POST /v1/browser/tabs.
func (h *Handler) CreateTab(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req svc.CreateTabRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, "profile_id", "url", "title", "is_pinned", "opened_by", "is_background_workflow"); err != nil {
		pack.Error(c, err)
		return
	}
	view, err := h.browser.CreateTab(ctx, svc.CreateTabInput{
		ProfileID:            req.ProfileID,
		SessionID:            req.SessionID,
		ProjectID:            req.ProjectID,
		URL:                  req.URL,
		Title:                req.Title,
		IsPinned:             req.IsPinned,
		OpenedBy:             req.OpenedBy,
		ComputerTarget:       req.ComputerTarget,
		IsBackgroundWorkflow: req.IsBackgroundWorkflow,
		PreferredHostID:      req.PreferredHostID,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, view)
}

// GetTab handles GET /v1/browser/tabs/:browser_tab_id.
func (h *Handler) GetTab(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req svc.TabPathRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	view, err := h.browser.GetTab(ctx, req.BrowserTabID)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, view)
}

// PatchTab handles PATCH /v1/browser/tabs/:browser_tab_id, distinguishing
// omitted fields from explicit JSON null for nullable session_id/project_id.
func (h *Handler) PatchTab(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req svc.PatchTabRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, "url", "title", "host_kind", "is_pinned"); err != nil {
		pack.Error(c, err)
		return
	}
	view, err := h.browser.UpdateTab(ctx, req.BrowserTabID, svc.UpdateTabInput{
		URL:            req.URL,
		Title:          req.Title,
		HostKind:       req.HostKind,
		IsPinned:       req.IsPinned,
		SessionID:      req.SessionID,
		ClearSessionID: fields.IsNull("session_id"),
		ProjectID:      req.ProjectID,
		ClearProjectID: fields.IsNull("project_id"),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, view)
}

// DeleteTab handles DELETE /v1/browser/tabs/:browser_tab_id.
func (h *Handler) DeleteTab(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	if err := rejectUnknownQueryKeys(c, "actor", "force"); err != nil {
		pack.Error(c, err)
		return
	}
	var req svc.DeleteTabRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if err := h.browser.CloseTab(ctx, req.BrowserTabID, req.Actor, req.Force); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}

// ExecuteTabAction handles POST /v1/browser/tabs/:browser_tab_id/action.
func (h *Handler) ExecuteTabAction(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	if err := svc.ValidateStrictActionPayloadJSON(c.Request.Body()); err != nil {
		pack.Error(c, err)
		return
	}
	var req svc.TabActionHTTPRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(
		fields,
		"action", "delta", "interactive_only", "compact", "timeout_ms",
		"bot_id", "session_permission_mode", "bot_permission_mode",
		"allow_full_access", "is_background_workflow", "harness", "actor",
	); err != nil {
		pack.Error(c, err)
		return
	}
	domainReq, execCtx := req.ToDomain()
	res, err := h.browser.ExecuteAction(ctx, req.BrowserTabID, domainReq, execCtx)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if res.ErrorCode != nil && *res.ErrorCode == "BROWSER_HANDOFF_ACTIVE" {
		pack.Error(c, handoffActiveErr(req.BrowserTabID, res.ErrorMessage, res.HandoffInboxItemID))
		return
	}
	pack.OK(c, res)
}

// ExecuteTabBatch handles POST /v1/browser/tabs/:browser_tab_id/batch.
func (h *Handler) ExecuteTabBatch(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	if err := svc.ValidateStrictNestedStepKeys(c.Request.Body()); err != nil {
		pack.Error(c, err)
		return
	}
	var req svc.TabBatchHTTPRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(
		fields,
		"steps", "bail", "bot_id", "session_permission_mode", "bot_permission_mode",
		"allow_full_access", "is_background_workflow", "harness", "actor",
	); err != nil {
		pack.Error(c, err)
		return
	}
	batchReq, execCtx := req.ToDomain()
	res, err := h.browser.ExecuteBatch(ctx, req.BrowserTabID, batchReq, execCtx)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if res.ErrorCode != nil && *res.ErrorCode == "BROWSER_HANDOFF_ACTIVE" {
		pack.Error(c, handoffActiveErr(req.BrowserTabID, res.ErrorMessage, res.HandoffInboxItemID))
		return
	}
	pack.OK(c, res)
}

// GetTabSnapshot handles GET /v1/browser/tabs/:browser_tab_id/snapshot.
func (h *Handler) GetTabSnapshot(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	if err := rejectUnknownQueryKeys(
		c, "delta", "interactive_only", "compact", "selector",
		"bot_id", "session_id", "session_permission_mode", "computer_target",
	); err != nil {
		pack.Error(c, err)
		return
	}
	var req svc.TabSnapshotQueryRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	delta := req.Delta == nil || *req.Delta
	interactiveOnly := req.InteractiveOnly == nil || *req.InteractiveOnly
	compact := req.Compact == nil || *req.Compact
	execCtx := svc.BrowserExecutionContext{
		BotID:                 req.BotID,
		SessionID:             req.SessionID,
		SessionPermissionMode: permission.Mode(req.SessionPermissionMode),
		ComputerTarget:        req.ComputerTarget,
	}
	res, err := h.browser.CaptureSnapshot(ctx, req.BrowserTabID, delta, interactiveOnly, compact, req.Selector, execCtx)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, res)
}

// TakeoverTabHandoff handles POST /v1/browser/tabs/:browser_tab_id/handoff/takeover.
func (h *Handler) TakeoverTabHandoff(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req svc.HandoffTakeoverRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if req.Reason != nil && len(*req.Reason) > 200 {
		pack.Error(c, errno.ValidationError.WithMessage("reason exceeds maximum length of 200."))
		return
	}
	if req.Note != nil && len(*req.Note) > 1000 {
		pack.Error(c, errno.ValidationError.WithMessage("note exceeds maximum length of 1000."))
		return
	}
	tab, err := h.browser.TakeoverHandoff(ctx, req.BrowserTabID, req.Reason, req.Note)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, svc.HandoffTakeoverResponse{Tab: tab})
}

// ResumeTabHandoff handles POST /v1/browser/tabs/:browser_tab_id/handoff/resume.
func (h *Handler) ResumeTabHandoff(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req svc.HandoffResumeRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, "action", "decided_via"); err != nil {
		pack.Error(c, err)
		return
	}
	tab, resolvedID, err := h.browser.ResumeHandoff(
		ctx, req.BrowserTabID, req.Action, req.Note, req.ExpectedArgsHash, req.DecidedVia,
	)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, svc.HandoffResumeResponse{Tab: tab, ResolvedInboxItemID: resolvedID})
}
