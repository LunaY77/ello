package automation

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/handler/agentbridge"
	"github.com/LunaY77/ello/server/biz/middleware"
	bridgemodel "github.com/LunaY77/ello/server/biz/model/automationbridge"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	autoports "github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type internalScopeCtxKey int

const internalScopeKey internalScopeCtxKey = 1

// SetInternalCallerScope attaches the authenticated run token scope to c.
func SetInternalCallerScope(c *app.RequestContext, scope *workitem.InternalCallerScope) {
	if c != nil && scope != nil {
		c.Set(middleware.AgentScopeReqKey, scope)
	}
}

// WithInternalCallerScope attaches the authenticated run token scope to ctx.
func WithInternalCallerScope(ctx context.Context, scope *workitem.InternalCallerScope) context.Context {
	return context.WithValue(ctx, internalScopeKey, scope)
}

// HandleInternalBrowser dispatches POST /internal/v1/browser/:action within the
// authenticated run scope after verifying X-Ello-* anti-forgery headers.
func (h *Handler) HandleInternalBrowser(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	scope, ok := resolveInternalCallerScope(ctx, c)
	if !ok || strings.TrimSpace(scope.BotID) == "" {
		pack.Error(c, errno.Unauthorized.WithMessage("Missing or invalid internal run token scope."))
		return
	}
	if err := agentbridge.AssertScopeHeadersMatch(c, scope); err != nil {
		pack.Error(c, err)
		return
	}
	var pathReq bridgemodel.InternalBrowserDispatchRequest
	if err := pack.Bind(c, &pathReq); err != nil {
		pack.Error(c, err)
		return
	}

	action := strings.TrimSpace(pathReq.GetAction())
	if action == "handoff-resume" {
		action = "handoff_resume"
	}
	data, err := h.dispatchInternalAction(ctx, c, action, scope)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, browser.InternalBrowserResponse{
		OK:     true,
		Action: action,
		Data:   data,
	})
}

// InternalBrowserProfileView is the strictly read-only profile projection
// returned by POST /internal/v1/browser/profiles. It exposes only non-sensitive
// metadata and never returns cookies, credentials, or filesystem paths.
type InternalBrowserProfileView struct {
	ID           string               `json:"id"`
	Name         string               `json:"name"`
	ScopeKind    browser.ProfileScope `json:"scope_kind"`
	OwnerID      *string              `json:"owner_id"`
	PartitionKey string               `json:"partition_key"`
}

// InternalBrowserProfilesData is the data payload returned by
// POST /internal/v1/browser/profiles.
type InternalBrowserProfilesData struct {
	Items []InternalBrowserProfileView `json:"items"`
}

func (h *Handler) dispatchInternalAction(
	ctx context.Context,
	c *app.RequestContext,
	action string,
	scope *workitem.InternalCallerScope,
) (any, error) {
	switch action {
	case "profiles":
		return h.internalProfiles(ctx, c, scope)
	case "tabs":
		return h.internalTabs(ctx, c, scope)
	case "open":
		return h.internalOpen(ctx, c, scope)
	case "snapshot":
		return h.internalSnapshot(ctx, c, scope)
	case "action":
		return h.internalAction(ctx, c, scope)
	case "batch":
		return h.internalBatch(ctx, c, scope)
	case "close":
		return h.internalClose(ctx, c, scope)
	case "handoff_resume", "handoff-resume":
		return h.internalHandoffResume(ctx, c)
	default:
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported internal browser action %q.", action))
	}
}

func (h *Handler) internalProfiles(ctx context.Context, c *app.RequestContext, scope *workitem.InternalCallerScope) (any, error) {
	var req bridgemodel.InternalBrowserProfilesPayload
	if _, err := pack.BindOptional(c, &req); err != nil {
		return nil, err
	}
	var scopeFilter *browser.ProfileScope
	if req.ScopeKind != nil && strings.TrimSpace(*req.ScopeKind) != "" {
		s := browser.ProfileScope(strings.TrimSpace(*req.ScopeKind))
		scopeFilter = &s
	}
	all, err := h.browser.ListProfiles(ctx, scopeFilter)
	if err != nil {
		return nil, err
	}
	items := make([]InternalBrowserProfileView, 0, len(all))
	for _, p := range all {
		if !profileVisibleToScope(p, scope) {
			continue
		}
		items = append(items, InternalBrowserProfileView{
			ID:           p.ID,
			Name:         p.Name,
			ScopeKind:    p.ScopeKind,
			OwnerID:      p.OwnerID,
			PartitionKey: p.PartitionKey,
		})
	}
	return InternalBrowserProfilesData{Items: items}, nil
}

func (h *Handler) internalTabs(ctx context.Context, c *app.RequestContext, scope *workitem.InternalCallerScope) (any, error) {
	var req bridgemodel.InternalBrowserTabsPayload
	if _, err := pack.BindOptional(c, &req); err != nil {
		return nil, err
	}
	if req.SessionId != nil && *req.SessionId != scope.SessionID {
		return nil, errno.SwarmScopeForbidden.WithMessage("Requested session_id does not match authenticated run scope.")
	}
	if req.ProjectId != nil && (scope.ProjectID == nil || *req.ProjectId != *scope.ProjectID) {
		return nil, errno.SwarmScopeForbidden.WithMessage("Requested project_id does not match authenticated run scope.")
	}
	sessionID := scope.SessionID
	items, err := h.browser.ListTabs(ctx, &sessionID, scope.ProjectID)
	if err != nil {
		return nil, err
	}
	return browser.TabListResponse{Items: items}, nil
}

func (h *Handler) internalOpen(ctx context.Context, c *app.RequestContext, scope *workitem.InternalCallerScope) (any, error) {
	var req bridgemodel.InternalBrowserOpenPayload
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		return nil, err
	}
	if err := rejectNullFields(fields, "profile_id", "url", "title", "is_pinned", "is_background_automation"); err != nil {
		return nil, err
	}
	profileID := strings.TrimSpace(req.GetProfileId())
	if profileID == "" {
		resolvedID, resolveErr := h.resolveInternalDefaultProfileID(ctx, scope)
		if resolveErr != nil {
			return nil, resolveErr
		}
		profileID = resolvedID
	}
	computerTarget := req.ComputerTarget
	if (computerTarget == nil || strings.TrimSpace(*computerTarget) == "") && h.resolveInternalExecCtx != nil {
		computerTarget = h.resolveInternalExecCtx(ctx, scope).ComputerTarget
	}
	openExecCtx := h.buildInternalExecCtx(ctx, scope, computerTarget, req.GetIsBackgroundAutomation(), req.PreferredHostId)
	if err := h.browser.CheckOpenURLPolicy(ctx, req.GetUrl(), openExecCtx); err != nil {
		return nil, err
	}
	sessionID := scope.SessionID
	return h.browser.CreateTab(ctx, browser.CreateTabInput{
		ProfileID:              profileID,
		SessionID:              &sessionID,
		ProjectID:              scope.ProjectID,
		URL:                    req.GetUrl(),
		Title:                  req.GetTitle(),
		IsPinned:               req.GetIsPinned(),
		OpenedBy:               "bot:" + scope.BotID,
		ComputerTarget:         computerTarget,
		IsBackgroundAutomation: req.GetIsBackgroundAutomation(),
		PreferredHostID:        req.PreferredHostId,
	})
}

// profileVisibleToScope reports whether p may be exposed to or auto-selected
// by an internal Agent run operating under scope. Global and unowned profiles
// are visible to all runs; bot-scoped and project-scoped profiles with an
// explicit owner_id are restricted to their owning Bot or Project.
func profileVisibleToScope(p browser.ProfileView, scope *workitem.InternalCallerScope) bool {
	if scope == nil {
		return false
	}
	owner := ""
	if p.OwnerID != nil {
		owner = strings.TrimSpace(*p.OwnerID)
	}
	switch p.ScopeKind {
	case browser.ProfileScopeGlobal:
		return true
	case browser.ProfileScopeBot:
		return owner == "" || owner == strings.TrimSpace(scope.BotID)
	case browser.ProfileScopeProject:
		if owner == "" {
			return true
		}
		return scope.ProjectID != nil && owner == strings.TrimSpace(*scope.ProjectID)
	default:
		return false
	}
}

// resolveInternalDefaultProfileID selects a default managed browser profile
// when POST /internal/v1/browser/open omits profile_id. Selection prioritizes:
//  1. A bot-scoped profile owned by the authenticated Bot.
//  2. A project-scoped profile owned by the authenticated Project.
//  3. A global profile (preferring one named or identified as "default").
//  4. The earliest remaining visible profile.
func (h *Handler) resolveInternalDefaultProfileID(ctx context.Context, scope *workitem.InternalCallerScope) (string, error) {
	all, err := h.browser.ListProfiles(ctx, nil)
	if err != nil {
		return "", err
	}
	var (
		botMatches     []browser.ProfileView
		projectMatches []browser.ProfileView
		globalMatches  []browser.ProfileView
		fallback       []browser.ProfileView
	)
	botID := strings.TrimSpace(scope.BotID)
	projectID := ""
	if scope.ProjectID != nil {
		projectID = strings.TrimSpace(*scope.ProjectID)
	}
	for _, p := range all {
		if !profileVisibleToScope(p, scope) {
			continue
		}
		owner := ""
		if p.OwnerID != nil {
			owner = strings.TrimSpace(*p.OwnerID)
		}
		switch {
		case p.ScopeKind == browser.ProfileScopeBot && owner != "" && owner == botID:
			botMatches = append(botMatches, p)
		case p.ScopeKind == browser.ProfileScopeProject && owner != "" && projectID != "" && owner == projectID:
			projectMatches = append(projectMatches, p)
		case p.ScopeKind == browser.ProfileScopeGlobal:
			globalMatches = append(globalMatches, p)
		default:
			fallback = append(fallback, p)
		}
	}
	for _, tier := range [][]browser.ProfileView{botMatches, projectMatches, globalMatches, fallback} {
		if id := pickPreferredProfile(tier); id != "" {
			return id, nil
		}
	}
	return "", errno.ResourceNotFound.WithMessage(
		"No managed browser profiles exist for this run scope; create a browser profile first (e.g. via Settings or POST /v1/browser/profiles) or pass --profile-id explicitly, or use 'ello space browser open <url> --json' for a workspace preview.",
	)
}

func pickPreferredProfile(candidates []browser.ProfileView) string {
	if len(candidates) == 0 {
		return ""
	}
	for _, p := range candidates {
		if strings.EqualFold(strings.TrimSpace(p.Name), "default") || strings.EqualFold(strings.TrimSpace(p.ID), "default") {
			return p.ID
		}
	}
	return candidates[0].ID
}

func (h *Handler) internalSnapshot(ctx context.Context, c *app.RequestContext, scope *workitem.InternalCallerScope) (any, error) {
	var req bridgemodel.InternalBrowserSnapshotPayload
	fields, err := pack.BindOptional(c, &req)
	if err != nil {
		return nil, err
	}
	if err := rejectNullFields(fields, "browser_tab_id", "delta", "interactive_only", "compact", "is_background_automation"); err != nil {
		return nil, err
	}
	tabID := strings.TrimSpace(req.GetBrowserTabId())
	if tabID == "" {
		resolvedID, rErr := h.browser.ResolveLatestOpenTabForSession(ctx, scope.SessionID)
		if rErr != nil {
			return nil, rErr
		}
		tabID = resolvedID
	}
	delta := req.Delta == nil || *req.Delta
	interactiveOnly := req.InteractiveOnly == nil || *req.InteractiveOnly
	compact := req.Compact == nil || *req.Compact
	return h.browser.CaptureSnapshot(
		ctx, tabID, delta, interactiveOnly, compact, req.Selector,
		h.buildInternalExecCtx(ctx, scope, req.ComputerTarget, req.GetIsBackgroundAutomation(), req.PreferredHostId),
	)
}

func (h *Handler) internalAction(ctx context.Context, c *app.RequestContext, scope *workitem.InternalCallerScope) (any, error) {
	if err := browser.ValidateStrictActionPayloadJSON(c.Request.Body()); err != nil {
		return nil, err
	}
	var req bridgemodel.InternalBrowserActionPayload
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		return nil, err
	}
	if err := rejectNullFields(fields, "browser_tab_id", "action", "delta", "interactive_only", "compact", "timeout_ms", "is_background_automation"); err != nil {
		return nil, err
	}
	tabID := strings.TrimSpace(req.GetBrowserTabId())
	actionKind := browser.ActionKind(strings.TrimSpace(req.GetAction()))
	if tabID == "" && (actionKind == browser.ActionScreenshot || actionKind == browser.ActionSnapshot) {
		resolvedID, rErr := h.browser.ResolveLatestOpenTabForSession(ctx, scope.SessionID)
		if rErr != nil {
			return nil, rErr
		}
		tabID = resolvedID
	}
	res, err := h.browser.ExecuteAction(
		ctx,
		tabID,
		browser.ActionRequest{
			Action:          actionKind,
			URL:             req.Url,
			Selector:        req.Selector,
			Ref:             req.Ref,
			Value:           req.Value,
			SecretRef:       internalSecretRefToDomain(req.SecretRef),
			Key:             req.Key,
			ExpectURL:       req.ExpectUrl,
			Delta:           req.Delta,
			InteractiveOnly: req.InteractiveOnly,
			Compact:         req.Compact,
			TimeoutMS:       int(req.GetTimeoutMs()),
			Cursor:          internalCursorToDomain(req.Cursor),
			ExtraArgs:       internalExtraArgsToDomain(req.ExtraArgs),
		},
		h.buildInternalExecCtx(ctx, scope, req.ComputerTarget, req.GetIsBackgroundAutomation(), req.PreferredHostId),
	)
	if err != nil {
		return nil, err
	}
	if res.ErrorCode != nil && *res.ErrorCode == "BROWSER_HANDOFF_ACTIVE" {
		return nil, handoffActiveErr(tabID, res.ErrorMessage, res.HandoffInboxItemID, res.Effects.HandoffDetected)
	}
	return res, nil
}

func (h *Handler) internalBatch(ctx context.Context, c *app.RequestContext, scope *workitem.InternalCallerScope) (any, error) {
	if err := browser.ValidateStrictNestedStepKeys(c.Request.Body()); err != nil {
		return nil, err
	}
	var req bridgemodel.InternalBrowserBatchPayload
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		return nil, err
	}
	if err := rejectNullFields(fields, "browser_tab_id", "steps", "bail", "is_background_automation"); err != nil {
		return nil, err
	}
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
			SecretRef:       internalSecretRefToDomain(st.SecretRef),
			Key:             st.Key,
			ExpectURL:       st.ExpectUrl,
			Delta:           st.Delta,
			InteractiveOnly: st.InteractiveOnly,
			Compact:         st.Compact,
			TimeoutMS:       int(st.GetTimeoutMs()),
			Cursor:          internalCursorToDomain(st.Cursor),
			ExtraArgs:       internalExtraArgsToDomain(st.ExtraArgs),
		})
	}
	tabID := req.GetBrowserTabId()
	res, err := h.browser.ExecuteBatch(
		ctx,
		tabID,
		browser.BatchRequest{
			Steps:     steps,
			Bail:      req.Bail,
			ExpectURL: req.ExpectUrl,
		},
		h.buildInternalExecCtx(ctx, scope, req.ComputerTarget, req.GetIsBackgroundAutomation(), req.PreferredHostId),
	)
	if err != nil {
		return nil, err
	}
	if res.ErrorCode != nil && *res.ErrorCode == "BROWSER_HANDOFF_ACTIVE" {
		return nil, handoffActiveErr(tabID, res.ErrorMessage, res.HandoffInboxItemID, res.FinalEffects.HandoffDetected)
	}
	return res, nil
}

func (h *Handler) internalClose(ctx context.Context, c *app.RequestContext, scope *workitem.InternalCallerScope) (any, error) {
	var req bridgemodel.InternalBrowserClosePayload
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		return nil, err
	}
	if err := rejectNullFields(fields, "browser_tab_id", "force"); err != nil {
		return nil, err
	}
	tabID := req.GetBrowserTabId()
	if err := h.browser.CloseTab(ctx, tabID, "bot:"+scope.BotID, req.GetForce()); err != nil {
		return nil, err
	}
	return browser.InternalBrowserCloseData{BrowserTabID: tabID, Closed: true}, nil
}

func (h *Handler) internalHandoffResume(ctx context.Context, c *app.RequestContext) (any, error) {
	var req bridgemodel.InternalBrowserHandoffResumePayload
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		return nil, err
	}
	if err := rejectNullFields(fields, "browser_tab_id", "action", "decided_via"); err != nil {
		return nil, err
	}
	via := req.GetDecidedVia()
	if strings.TrimSpace(via) == "" {
		via = "agent_cli"
	}
	return h.browser.ResumeHandoff(
		ctx,
		req.GetBrowserTabId(),
		req.GetAction(),
		req.Note,
		req.ExpectedArgsHash,
		via,
		req.ExpectedControlEpoch,
	)
}

func internalSecretRefToDomain(ref *bridgemodel.InternalBrowserSecretRef) *autoports.SecretRef {
	if ref == nil {
		return nil
	}
	return &autoports.SecretRef{SecretRef: ref.GetSecretRef()}
}

func internalCursorToDomain(cur *bridgemodel.InternalBrowserCursorPosition) *browser.CursorPosition {
	if cur == nil {
		return nil
	}
	return &browser.CursorPosition{X: cur.GetX(), Y: cur.GetY(), Label: cur.Label}
}

func internalExtraArgsToDomain(ex *bridgemodel.InternalBrowserActionExtraArgs) *browser.ActionExtraArgs {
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

func (h *Handler) buildInternalExecCtx(
	ctx context.Context,
	scope *workitem.InternalCallerScope,
	computerTarget *string,
	isBackgroundAutomation bool,
	preferredHostID *string,
) browser.ExecutionContext {
	sessionID := scope.SessionID
	runID := scope.RunID
	execCtx := browser.ExecutionContext{
		BotID: scope.BotID,
		// Security invariant: internal Agent bridge requests NEVER obtain host control privileges.
		HostControl:            false,
		SessionID:              &sessionID,
		RunID:                  &runID,
		ComputerTarget:         computerTarget,
		IsBackgroundAutomation: isBackgroundAutomation,
		PreferredHostID:        preferredHostID,
		Actor:                  "bot:" + scope.BotID,
		WaitForApproval:        true,
		ApprovalWaitTimeout:    h.approvalWaitTimeout,
	}
	if h.resolveInternalExecCtx != nil {
		resolved := h.resolveInternalExecCtx(ctx, scope)
		execCtx.SessionPermissionMode = resolved.SessionPermissionMode
		execCtx.BotPermissionMode = resolved.BotPermissionMode
		execCtx.PermissionPolicy = resolved.PermissionPolicy
		if execCtx.ComputerTarget == nil || strings.TrimSpace(*execCtx.ComputerTarget) == "" {
			execCtx.ComputerTarget = resolved.ComputerTarget
		}
	}
	return execCtx
}

func resolveInternalCallerScope(ctx context.Context, c *app.RequestContext) (*workitem.InternalCallerScope, bool) {
	if c != nil {
		if v, ok := c.Get(middleware.AgentScopeReqKey); ok {
			if s, ok2 := v.(*workitem.InternalCallerScope); ok2 && s != nil {
				return s, true
			}
			if a, ok2 := v.(*middleware.AgentScope); ok2 && a != nil {
				return &workitem.InternalCallerScope{
					RunID:      a.RunID,
					SessionID:  a.SessionID,
					BotID:      a.BotID,
					ProjectID:  a.ProjectID,
					WorktreeID: a.WorktreeID,
					SwarmID:    a.SwarmID,
					DispatchID: a.DispatchID,
				}, true
			}
		}
	}
	if ctx != nil {
		if s, ok := ctx.Value(internalScopeKey).(*workitem.InternalCallerScope); ok && s != nil {
			return s, true
		}
	}
	return nil, false
}
