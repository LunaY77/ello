package automation

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	automodel "github.com/LunaY77/ello/server/biz/model/public/automation"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	autoports "github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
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
	sessionID := req.SessionId
	projectID := req.ProjectId
	if isAgent, callerBotID, _, _, callerScope := resolvePublicAgentCaller(ctx, c); isAgent {
		if callerScope == nil || strings.TrimSpace(callerBotID) == "" {
			pack.Error(c, errno.AuthForbidden.WithMessage("Agent run callers require a bound scope to list browser tabs."))
			return
		}
		if sessionID != nil && *sessionID != callerScope.SessionID {
			pack.Error(c, errno.AuthForbidden.WithMessage("Requested session_id does not match authenticated run scope."))
			return
		}
		if projectID != nil && (callerScope.ProjectID == nil || *projectID != *callerScope.ProjectID) {
			pack.Error(c, errno.AuthForbidden.WithMessage("Requested project_id does not match authenticated run scope."))
			return
		}
		sid := callerScope.SessionID
		sessionID = &sid
		projectID = callerScope.ProjectID
	}
	items, err := h.browser.ListTabs(ctx, sessionID, projectID)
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
	if err := rejectNullFields(fields, "profile_id", "url", "title", "is_pinned", "opened_by", "is_background_automation"); err != nil {
		pack.Error(c, err)
		return
	}
	openedBy := req.GetOpenedBy()
	sessionID := req.SessionId
	projectID := req.ProjectId
	profileID := strings.TrimSpace(req.GetProfileId())
	computerTarget := req.ComputerTarget
	isAgent, callerBotID, callerSessionID, _, callerScope := resolvePublicAgentCaller(ctx, c)
	if isAgent {
		boundBotID, aErr := enforceAgentOpenedBy(callerBotID, openedBy)
		if aErr != nil {
			pack.Error(c, aErr)
			return
		}
		openedBy = "bot:" + boundBotID
		if callerSessionID != "" {
			if sessionID != nil && strings.TrimSpace(*sessionID) != "" && strings.TrimSpace(*sessionID) != callerSessionID {
				pack.Error(c, errno.AuthForbidden.WithMessage("Requested session_id does not match authenticated run scope."))
				return
			}
			sid := callerSessionID
			sessionID = &sid
		}
		if callerScope != nil {
			if projectID != nil && (callerScope.ProjectID == nil || strings.TrimSpace(*projectID) != strings.TrimSpace(*callerScope.ProjectID)) {
				pack.Error(c, errno.AuthForbidden.WithMessage("Requested project_id does not match authenticated run scope."))
				return
			}
			if projectID == nil {
				projectID = callerScope.ProjectID
			}
			if profileID == "" {
				resolvedID, rErr := h.resolveAgentDefaultProfileID(ctx, callerScope)
				if rErr != nil {
					pack.Error(c, rErr)
					return
				}
				profileID = resolvedID
			} else if err := h.requireAgentProfileVisible(ctx, profileID, callerScope); err != nil {
				pack.Error(c, err)
				return
			}
			if (computerTarget == nil || strings.TrimSpace(*computerTarget) == "") && h.resolveInternalExecCtx != nil {
				computerTarget = h.resolveInternalExecCtx(ctx, callerScope).ComputerTarget
			}
		}
		openExecCtx := h.buildPublicAgentExecCtx(ctx, callerScope, boundBotID, sessionID, nil, computerTarget, req.GetIsBackgroundAutomation(), req.PreferredHostId)
		if err := h.browser.CheckOpenURLPolicy(ctx, req.GetUrl(), openExecCtx); err != nil {
			pack.Error(c, err)
			return
		}
	}
	view, err := h.browser.CreateTab(ctx, browser.CreateTabInput{
		ProfileID:              profileID,
		SessionID:              sessionID,
		ProjectID:              projectID,
		URL:                    req.GetUrl(),
		Title:                  req.GetTitle(),
		IsPinned:               req.GetIsPinned(),
		OpenedBy:               openedBy,
		ComputerTarget:         computerTarget,
		IsBackgroundAutomation: req.GetIsBackgroundAutomation(),
		PreferredHostID:        req.PreferredHostId,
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
	if isAgent, callerBotID, _, _, _ := resolvePublicAgentCaller(ctx, c); isAgent {
		if err := h.requireAgentOwnsTab(ctx, req.GetBrowserTabId(), callerBotID); err != nil {
			pack.Error(c, err)
			return
		}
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
	isAgent, callerBotID, _, _, _ := resolvePublicAgentCaller(ctx, c)
	if isAgent {
		if err := h.requireAgentOwnsTab(ctx, req.GetBrowserTabId(), callerBotID); err != nil {
			pack.Error(c, err)
			return
		}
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
	actor := req.GetActor()
	isAgent, callerBotID, _, _, _ := resolvePublicAgentCaller(ctx, c)
	if isAgent {
		enforcedActor, aErr := enforceAgentCloseActor(callerBotID, actor)
		if aErr != nil {
			pack.Error(c, aErr)
			return
		}
		actor = enforcedActor
	}
	if err := h.browser.CloseTab(ctx, req.GetBrowserTabId(), actor, req.GetForce()); err != nil {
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
		"allow_full_access", "is_background_automation", "harness", "actor",
	); err != nil {
		pack.Error(c, err)
		return
	}
	domainReq, execCtx := publicActionToDomain(&req)
	tabID := req.GetBrowserTabId()
	execCtx, err = h.applyPublicCallerSecurity(ctx, c, tabID, execCtx)
	if err != nil {
		pack.Error(c, err)
		return
	}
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
		"allow_full_access", "is_background_automation", "harness", "actor",
	); err != nil {
		pack.Error(c, err)
		return
	}
	batchReq, execCtx := publicBatchToDomain(&req)
	tabID := req.GetBrowserTabId()
	execCtx, err = h.applyPublicCallerSecurity(ctx, c, tabID, execCtx)
	if err != nil {
		pack.Error(c, err)
		return
	}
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
	tabID := req.GetBrowserTabId()
	execCtx, err := h.applyPublicCallerSecurity(ctx, c, tabID, execCtx)
	if err != nil {
		pack.Error(c, err)
		return
	}
	res, err := h.browser.CaptureSnapshot(ctx, tabID, delta, interactiveOnly, compact, req.Selector, execCtx)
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
	if isAgent, _, _, _, _ := resolvePublicAgentCaller(ctx, c); isAgent {
		pack.Error(c, errno.AuthForbidden.WithMessage("Agent run callers cannot invoke human handoff takeover."))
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
	if isAgent, _, _, _, _ := resolvePublicAgentCaller(ctx, c); isAgent {
		pack.Error(c, errno.AuthForbidden.WithMessage("Agent run callers cannot invoke human handoff resume on /v1/browser/tabs/:browser_tab_id/handoff/resume; use POST /v1/browser/handoff-resume."))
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
		BotID:                  req.GetBotId(),
		HostControl:            strings.TrimSpace(req.GetBotId()) == "",
		SessionID:              req.SessionId,
		RunID:                  req.RunId,
		SessionPermissionMode:  permission.Mode(req.GetSessionPermissionMode()),
		BotPermissionMode:      permission.Mode(req.GetBotPermissionMode()),
		PermissionPolicy:       permission.Policy{AllowFullAccess: req.GetAllowFullAccess()},
		ComputerTarget:         req.ComputerTarget,
		IsBackgroundAutomation: req.GetIsBackgroundAutomation(),
		PreferredHostID:        req.PreferredHostId,
		Harness:                sse.HarnessID(req.GetHarness()),
		Actor:                  req.GetActor(),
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
		BotID:                  req.GetBotId(),
		HostControl:            strings.TrimSpace(req.GetBotId()) == "",
		SessionID:              req.SessionId,
		RunID:                  req.RunId,
		SessionPermissionMode:  permission.Mode(req.GetSessionPermissionMode()),
		BotPermissionMode:      permission.Mode(req.GetBotPermissionMode()),
		PermissionPolicy:       permission.Policy{AllowFullAccess: req.GetAllowFullAccess()},
		ComputerTarget:         req.ComputerTarget,
		IsBackgroundAutomation: req.GetIsBackgroundAutomation(),
		PreferredHostID:        req.PreferredHostId,
		Harness:                sse.HarnessID(req.GetHarness()),
		Actor:                  req.GetActor(),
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

// requireAgentOwnsTab enforces that a scoped Agent run caller may only inspect
// or mutate browser tabs opened by its own bound bot_id, unconditionally
// blocking access to user-owned (opened_by="user") and other-bot tabs.
func (h *Handler) requireAgentOwnsTab(ctx context.Context, tabID, callerBotID string) error {
	if strings.TrimSpace(callerBotID) == "" {
		return errno.AuthForbidden.WithMessage("Agent run callers require a bound bot_id to access browser tabs.")
	}
	existing, err := h.browser.GetTab(ctx, tabID)
	if err != nil {
		return err
	}
	if existing.OpenedBy != "bot:"+callerBotID {
		return errno.AuthForbidden.WithMessage("Agent run callers cannot access or modify browser tabs owned by the user or another bot.")
	}
	return nil
}

// applyPublicCallerSecurity enforces fail-closed security boundaries whenever a
// RoleAgentRun (ert_) caller invokes public /v1/browser/tabs/* routes:
//   - HostControl is unconditionally forced to false (never promoted when bot_id is empty).
//   - Target tab ownership is verified against opened_by == "bot:<callerBotID>".
//   - Caller bot_id/actor cannot be spoofed as "user" or another bot.
//   - All client-supplied permission modes and escalation flags (including
//     full_access and smart_auto) are zero-trusted and reset to ModeAsk/ModeInherit,
//     adopting live policy only when resolved server-side from callerScope.
func (h *Handler) applyPublicCallerSecurity(
	ctx context.Context,
	c *app.RequestContext,
	tabID string,
	execCtx browser.ExecutionContext,
) (browser.ExecutionContext, error) {
	isAgent, callerBotID, callerSessionID, callerRunID, callerScope := resolvePublicAgentCaller(ctx, c)
	if !isAgent {
		return execCtx, nil
	}
	// Hard security invariant: Agent runs NEVER receive host-control privileges.
	execCtx.HostControl = false

	reqBotID := strings.TrimSpace(execCtx.BotID)
	reqActor := strings.TrimSpace(execCtx.Actor)
	if strings.EqualFold(reqActor, "user") {
		return browser.ExecutionContext{}, errno.AuthForbidden.WithMessage("Agent run callers cannot act as 'user' on browser endpoints.")
	}
	if callerBotID == "" {
		// Fail closed: an Agent run token without a verified bound bot_id cannot
		// self-assert an arbitrary bot_id or act with host privileges.
		return browser.ExecutionContext{}, errno.AuthForbidden.WithMessage("Agent run callers cannot exercise host control or execute browser actions without a bound bot_id.")
	}
	if reqBotID != "" && reqBotID != callerBotID {
		return browser.ExecutionContext{}, errno.AuthForbidden.WithMessage("Requested bot_id does not match authenticated agent run identity.")
	}
	wantActor := "bot:" + callerBotID
	if reqActor != "" && reqActor != wantActor {
		return browser.ExecutionContext{}, errno.AuthForbidden.WithMessage("Requested actor does not match authenticated agent run identity.")
	}
	if err := h.requireAgentOwnsTab(ctx, tabID, callerBotID); err != nil {
		return browser.ExecutionContext{}, err
	}
	execCtx.BotID = callerBotID
	execCtx.Actor = wantActor
	if callerSessionID != "" && (execCtx.SessionID == nil || strings.TrimSpace(*execCtx.SessionID) == "") {
		sid := callerSessionID
		execCtx.SessionID = &sid
	}
	if callerRunID != "" && (execCtx.RunID == nil || strings.TrimSpace(*execCtx.RunID) == "") {
		rid := callerRunID
		execCtx.RunID = &rid
	}
	// Zero-trust client-supplied permission modes (including full_access and
	// smart_auto); default strictly to ModeAsk / ModeInherit and only adopt
	// server-resolved policy when verified callerScope is present.
	execCtx.PermissionPolicy = permission.Policy{}
	execCtx.SessionPermissionMode = permission.ModeAsk
	execCtx.BotPermissionMode = permission.ModeInherit
	execCtx.WaitForApproval = true
	execCtx.ApprovalWaitTimeout = h.approvalWaitTimeout
	if h.resolveInternalExecCtx != nil && callerScope != nil {
		resolved := h.resolveInternalExecCtx(ctx, callerScope)
		execCtx.SessionPermissionMode = resolved.SessionPermissionMode
		execCtx.BotPermissionMode = resolved.BotPermissionMode
		execCtx.PermissionPolicy = resolved.PermissionPolicy
		if execCtx.ComputerTarget == nil || strings.TrimSpace(*execCtx.ComputerTarget) == "" {
			execCtx.ComputerTarget = resolved.ComputerTarget
		}
	}
	return execCtx, nil
}

func (h *Handler) buildPublicAgentExecCtx(
	ctx context.Context,
	callerScope *workitem.InternalCallerScope,
	boundBotID string,
	sessionID, runID, computerTarget *string,
	isBackgroundAutomation bool,
	preferredHostID *string,
) browser.ExecutionContext {
	execCtx := browser.ExecutionContext{
		BotID:                  boundBotID,
		HostControl:            false,
		SessionID:              sessionID,
		RunID:                  runID,
		ComputerTarget:         computerTarget,
		IsBackgroundAutomation: isBackgroundAutomation,
		PreferredHostID:        preferredHostID,
		Actor:                  "bot:" + boundBotID,
		WaitForApproval:        true,
		ApprovalWaitTimeout:    h.approvalWaitTimeout,
	}
	if h.resolveInternalExecCtx != nil && callerScope != nil {
		resolved := h.resolveInternalExecCtx(ctx, callerScope)
		execCtx.SessionPermissionMode = resolved.SessionPermissionMode
		execCtx.BotPermissionMode = resolved.BotPermissionMode
		execCtx.PermissionPolicy = resolved.PermissionPolicy
		if execCtx.ComputerTarget == nil || strings.TrimSpace(*execCtx.ComputerTarget) == "" {
			execCtx.ComputerTarget = resolved.ComputerTarget
		}
	}
	return execCtx
}

func enforceAgentOpenedBy(callerBotID, rawOpenedBy string) (string, error) {
	if callerBotID == "" {
		return "", errno.AuthForbidden.WithMessage("Agent run callers require a bound bot_id to open browser tabs.")
	}
	wantOwner := "bot:" + callerBotID
	trimmed := strings.TrimSpace(rawOpenedBy)
	if trimmed != "" && trimmed != wantOwner {
		return "", errno.AuthForbidden.WithMessage("Agent run callers cannot open browser tabs as 'user' or another bot.")
	}
	return callerBotID, nil
}

func enforceAgentCloseActor(callerBotID, rawActor string) (string, error) {
	if callerBotID == "" {
		return "", errno.AuthForbidden.WithMessage("Agent run callers cannot close browser tabs without a bound bot_id.")
	}
	wantActor := "bot:" + callerBotID
	trimmed := strings.TrimSpace(rawActor)
	if trimmed != "" && trimmed != wantActor {
		return "", errno.AuthForbidden.WithMessage("Agent run callers cannot close browser tabs as 'user' or another bot.")
	}
	return wantActor, nil
}

func publicExtraArgsToDomain(ex *automodel.BrowserActionExtraArgs) *browser.ActionExtraArgs {
	if ex == nil {
		return nil
	}
	return &browser.ActionExtraArgs{
		Annotate:   ex.GetAnnotate(),
		Direction:  ex.GetDirection(),
		Amount:     int(ex.GetAmount()),
		MS:         int(ex.GetMs()),
		PromptText: ex.GetPromptText(),
	}
}
