package automation

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	automodel "github.com/LunaY77/ello/server/biz/model/public/automation"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	autoports "github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListBrowserTabs handles GET /v1/browser/tabs.
func (h *Handler) ListBrowserTabs(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	if err := rejectUnknownQueryKeys(c, "session_id", "project_id"); err != nil {
		pack.Error(c, err)
		return
	}
	var req automodel.ListBrowserTabsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	items, err := h.browser.ListTabs(ctx, req.SessionId, req.ProjectId)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, browser.TabListResponse{Items: items})
}

// CreateBrowserTab handles POST /v1/browser/tabs.
func (h *Handler) CreateBrowserTab(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req automodel.CreateBrowserTabRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, "profile_id", "url", "title", "is_pinned", "opened_by", "is_background_workflow"); err != nil {
		pack.Error(c, err)
		return
	}
	view, err := h.browser.CreateTab(ctx, browser.CreateTabInput{
		ProfileID:            req.GetProfileId(),
		SessionID:            req.SessionId,
		ProjectID:            req.ProjectId,
		URL:                  req.GetUrl(),
		Title:                req.GetTitle(),
		IsPinned:             req.GetIsPinned(),
		OpenedBy:             req.GetOpenedBy(),
		ComputerTarget:       req.ComputerTarget,
		IsBackgroundWorkflow: req.GetIsBackgroundWorkflow(),
		PreferredHostID:      req.PreferredHostId,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, view)
}

// GetBrowserTab handles GET /v1/browser/tabs/:browser_tab_id.
func (h *Handler) GetBrowserTab(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req automodel.GetBrowserTabRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	view, err := h.browser.GetTab(ctx, req.GetBrowserTabId())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, view)
}

// PatchBrowserTab handles PATCH /v1/browser/tabs/:browser_tab_id, distinguishing
// omitted fields from explicit JSON null for nullable session_id/project_id.
func (h *Handler) PatchBrowserTab(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req automodel.PatchBrowserTabRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, "url", "title", "host_kind", "is_pinned"); err != nil {
		pack.Error(c, err)
		return
	}
	var hostKind *browser.HostKind
	if req.HostKind != nil {
		hk := browser.HostKind(*req.HostKind)
		hostKind = &hk
	}
	view, err := h.browser.UpdateTab(ctx, req.GetBrowserTabId(), browser.UpdateTabInput{
		URL:            req.Url,
		Title:          req.Title,
		HostKind:       hostKind,
		IsPinned:       req.IsPinned,
		SessionID:      req.SessionId,
		ClearSessionID: fields.IsNull("session_id"),
		ProjectID:      req.ProjectId,
		ClearProjectID: fields.IsNull("project_id"),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, view)
}

// DeleteBrowserTab handles DELETE /v1/browser/tabs/:browser_tab_id.
func (h *Handler) DeleteBrowserTab(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	if err := rejectUnknownQueryKeys(c, "actor", "force"); err != nil {
		pack.Error(c, err)
		return
	}
	var req automodel.DeleteBrowserTabRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if err := h.browser.CloseTab(ctx, req.GetBrowserTabId(), req.GetActor(), req.GetForce()); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}

// ExecuteBrowserTabAction handles POST /v1/browser/tabs/:browser_tab_id/action.
func (h *Handler) ExecuteBrowserTabAction(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	if err := browser.ValidateStrictActionPayloadJSON(c.Request.Body()); err != nil {
		pack.Error(c, err)
		return
	}
	var req automodel.ExecuteBrowserTabActionRequest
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
	domainReq, execCtx := publicActionToDomain(&req)
	tabID := req.GetBrowserTabId()
	res, err := h.browser.ExecuteAction(ctx, tabID, domainReq, execCtx)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if res.ErrorCode != nil && *res.ErrorCode == "BROWSER_HANDOFF_ACTIVE" {
		pack.Error(c, handoffActiveErr(tabID, res.ErrorMessage, res.HandoffInboxItemID, res.Effects.HandoffDetected))
		return
	}
	pack.OK(c, res)
}

// ExecuteBrowserTabBatch handles POST /v1/browser/tabs/:browser_tab_id/batch.
func (h *Handler) ExecuteBrowserTabBatch(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	if err := browser.ValidateStrictNestedStepKeys(c.Request.Body()); err != nil {
		pack.Error(c, err)
		return
	}
	var req automodel.ExecuteBrowserTabBatchRequest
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
	batchReq, execCtx := publicBatchToDomain(&req)
	tabID := req.GetBrowserTabId()
	res, err := h.browser.ExecuteBatch(ctx, tabID, batchReq, execCtx)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if res.ErrorCode != nil && *res.ErrorCode == "BROWSER_HANDOFF_ACTIVE" {
		pack.Error(c, handoffActiveErr(tabID, res.ErrorMessage, res.HandoffInboxItemID, res.FinalEffects.HandoffDetected))
		return
	}
	pack.OK(c, res)
}

// GetBrowserTabSnapshot handles GET /v1/browser/tabs/:browser_tab_id/snapshot.
func (h *Handler) GetBrowserTabSnapshot(ctx context.Context, c *app.RequestContext) {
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
	var req automodel.GetBrowserTabSnapshotRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	delta := req.Delta == nil || *req.Delta
	interactiveOnly := req.InteractiveOnly == nil || *req.InteractiveOnly
	compact := req.Compact == nil || *req.Compact
	execCtx := browser.ExecutionContext{
		BotID:                 req.GetBotId(),
		HostControl:           strings.TrimSpace(req.GetBotId()) == "",
		SessionID:             req.SessionId,
		SessionPermissionMode: permission.Mode(req.GetSessionPermissionMode()),
		ComputerTarget:        req.ComputerTarget,
	}
	res, err := h.browser.CaptureSnapshot(ctx, req.GetBrowserTabId(), delta, interactiveOnly, compact, req.Selector, execCtx)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, res)
}

// TakeoverBrowserTabHandoff handles POST /v1/browser/tabs/:browser_tab_id/handoff/takeover.
func (h *Handler) TakeoverBrowserTabHandoff(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req automodel.TakeoverBrowserTabHandoffRequest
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
	tab, err := h.browser.TakeoverHandoff(ctx, req.GetBrowserTabId(), req.Reason, req.Note, req.ExpectedControlEpoch)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, browser.HandoffTakeoverResponse{Tab: tab})
}

// ResumeBrowserTabHandoff handles POST /v1/browser/tabs/:browser_tab_id/handoff/resume.
func (h *Handler) ResumeBrowserTabHandoff(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req automodel.ResumeBrowserTabHandoffRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, "action", "decided_via"); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.browser.ResumeHandoff(
		ctx,
		req.GetBrowserTabId(),
		req.GetAction(),
		req.Note,
		req.ExpectedArgsHash,
		req.GetDecidedVia(),
		req.ExpectedControlEpoch,
	)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

func publicActionToDomain(req *automodel.ExecuteBrowserTabActionRequest) (browser.ActionRequest, browser.ExecutionContext) {
	return browser.ActionRequest{
		Action:          browser.ActionKind(req.GetAction()),
		URL:             req.Url,
		Selector:        req.Selector,
		Ref:             req.Ref,
		Value:           req.Value,
		SecretRef:       publicSecretRefToDomain(req.SecretRef),
		Key:             req.Key,
		ExpectURL:       req.ExpectUrl,
		Delta:           req.Delta,
		InteractiveOnly: req.InteractiveOnly,
		Compact:         req.Compact,
		TimeoutMS:       int(req.GetTimeoutMs()),
		Cursor:          publicCursorToDomain(req.Cursor),
		ExtraArgs:       publicExtraArgsToDomain(req.ExtraArgs),
	}, browser.ExecutionContext{
		BotID:                 req.GetBotId(),
		HostControl:           strings.TrimSpace(req.GetBotId()) == "",
		SessionID:             req.SessionId,
		RunID:                 req.RunId,
		SessionPermissionMode: permission.Mode(req.GetSessionPermissionMode()),
		BotPermissionMode:     permission.Mode(req.GetBotPermissionMode()),
		PermissionPolicy:      permission.Policy{AllowFullAccess: req.GetAllowFullAccess()},
		ComputerTarget:        req.ComputerTarget,
		IsBackgroundWorkflow:  req.GetIsBackgroundWorkflow(),
		PreferredHostID:       req.PreferredHostId,
		Harness:               sse.HarnessID(req.GetHarness()),
		Actor:                 req.GetActor(),
	}
}

func publicBatchToDomain(req *automodel.ExecuteBrowserTabBatchRequest) (browser.BatchRequest, browser.ExecutionContext) {
	steps := make([]browser.ActionRequest, 0, len(req.GetSteps()))
	for _, st := range req.GetSteps() {
		if st == nil {
			continue
		}
		steps = append(steps, browser.ActionRequest{
			Action:          browser.ActionKind(st.GetAction()),
			URL:             st.Url,
			Selector:        st.Selector,
			Ref:             st.Ref,
			Value:           st.Value,
			SecretRef:       publicSecretRefToDomain(st.SecretRef),
			Key:             st.Key,
			ExpectURL:       st.ExpectUrl,
			Delta:           st.Delta,
			InteractiveOnly: st.InteractiveOnly,
			Compact:         st.Compact,
			TimeoutMS:       int(st.GetTimeoutMs()),
			Cursor:          publicCursorToDomain(st.Cursor),
			ExtraArgs:       publicExtraArgsToDomain(st.ExtraArgs),
		})
	}
	return browser.BatchRequest{
		Steps:     steps,
		Bail:      req.Bail,
		ExpectURL: req.ExpectUrl,
	}, browser.ExecutionContext{
		BotID:                 req.GetBotId(),
		HostControl:           strings.TrimSpace(req.GetBotId()) == "",
		SessionID:             req.SessionId,
		RunID:                 req.RunId,
		SessionPermissionMode: permission.Mode(req.GetSessionPermissionMode()),
		BotPermissionMode:     permission.Mode(req.GetBotPermissionMode()),
		PermissionPolicy:      permission.Policy{AllowFullAccess: req.GetAllowFullAccess()},
		ComputerTarget:        req.ComputerTarget,
		IsBackgroundWorkflow:  req.GetIsBackgroundWorkflow(),
		PreferredHostID:       req.PreferredHostId,
		Harness:               sse.HarnessID(req.GetHarness()),
		Actor:                 req.GetActor(),
	}
}

func publicSecretRefToDomain(ref *automodel.BrowserSecretRefPayload) *autoports.SecretRef {
	if ref == nil {
		return nil
	}
	return &autoports.SecretRef{SecretRef: ref.GetSecretRef()}
}

func publicCursorToDomain(cur *automodel.BrowserCursorPosition) *browser.CursorPosition {
	if cur == nil {
		return nil
	}
	return &browser.CursorPosition{X: cur.GetX(), Y: cur.GetY(), Label: cur.Label}
}

func publicExtraArgsToDomain(ex *automodel.BrowserActionExtraArgs) *browser.ActionExtraArgs {
	if ex == nil {
		return nil
	}
	return &browser.ActionExtraArgs{
		Annotate:  ex.GetAnnotate(),
		Direction: ex.GetDirection(),
		Amount:    int(ex.GetAmount()),
		MS:        int(ex.GetMs()),
	}
}
