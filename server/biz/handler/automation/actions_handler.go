package automation

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	automodel "github.com/LunaY77/ello/server/biz/model/public/automation"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// OpenBrowserTab handles POST /v1/browser/open (HTTP 201 Created), supporting
// automatic default profile selection when profile_id is omitted and enforcing
// RoleAgentRun scope and URL policy checks.
func (h *Handler) OpenBrowserTab(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req automodel.OpenBrowserTabRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, "profile_id", "url", "title", "is_pinned", "is_background_automation"); err != nil {
		pack.Error(c, err)
		return
	}

	profileID := strings.TrimSpace(req.GetProfileId())
	computerTarget := req.ComputerTarget
	openedBy := "user"
	var (
		sessionID *string
		projectID *string
	)

	if isAgent, callerBotID, _, _, callerScope := resolvePublicAgentCaller(ctx, c); isAgent {
		if callerScope == nil || strings.TrimSpace(callerBotID) == "" {
			pack.Error(c, errno.Forbidden.WithMessage("Agent run callers require a bound bot_id to open browser tabs."))
			return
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
		sid := callerScope.SessionID
		sessionID = &sid
		projectID = callerScope.ProjectID
		openedBy = "bot:" + callerBotID
		openExecCtx := h.buildPublicAgentExecCtx(
			ctx, callerScope, callerBotID, sessionID, nil,
			computerTarget, req.GetIsBackgroundAutomation(), req.PreferredHostId,
		)
		if err := h.browser.CheckOpenURLPolicy(ctx, req.GetUrl(), openExecCtx); err != nil {
			pack.Error(c, err)
			return
		}
	} else if profileID == "" {
		resolvedID, rErr := h.resolveOperatorDefaultProfileID(ctx)
		if rErr != nil {
			pack.Error(c, rErr)
			return
		}
		profileID = resolvedID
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

// CaptureBrowserSnapshot handles POST /v1/browser/snapshot, defaulting to the
// calling session's latest active open tab when browser_tab_id is omitted in an
// Agent Run.
func (h *Handler) CaptureBrowserSnapshot(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req automodel.CaptureBrowserSnapshotRequest
	fields, err := pack.BindOptional(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, "browser_tab_id", "delta", "interactive_only", "compact", "is_background_automation"); err != nil {
		pack.Error(c, err)
		return
	}

	tabID := strings.TrimSpace(req.GetBrowserTabId())
	isAgent, _, callerSessionID, _, _ := resolvePublicAgentCaller(ctx, c)
	if tabID == "" && isAgent && callerSessionID != "" {
		resolvedID, rErr := h.browser.ResolveLatestOpenTabForSession(ctx, callerSessionID)
		if rErr != nil {
			pack.Error(c, rErr)
			return
		}
		tabID = resolvedID
	}
	delta := req.Delta == nil || *req.Delta
	interactiveOnly := req.InteractiveOnly == nil || *req.InteractiveOnly
	compact := req.Compact == nil || *req.Compact

	execCtx := browser.ExecutionContext{
		HostControl:            !isAgent,
		ComputerTarget:         req.ComputerTarget,
		IsBackgroundAutomation: req.GetIsBackgroundAutomation(),
		PreferredHostID:        req.PreferredHostId,
	}
	execCtx, err = h.applyPublicCallerSecurity(ctx, c, tabID, execCtx)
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

// RunBrowserAction handles POST /v1/browser/action.
func (h *Handler) RunBrowserAction(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	if err := browser.ValidateStrictActionPayloadJSON(c.Request.Body()); err != nil {
		pack.Error(c, err)
		return
	}
	var req automodel.RunBrowserActionRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, "browser_tab_id", "action", "delta", "interactive_only", "compact", "timeout_ms", "is_background_automation"); err != nil {
		pack.Error(c, err)
		return
	}

	tabID := strings.TrimSpace(req.GetBrowserTabId())
	actionKind := browser.ActionKind(strings.TrimSpace(req.GetAction()))
	isAgent, _, callerSessionID, _, _ := resolvePublicAgentCaller(ctx, c)
	if tabID == "" && isAgent && callerSessionID != "" &&
		(actionKind == browser.ActionScreenshot || actionKind == browser.ActionSnapshot) {
		resolvedID, rErr := h.browser.ResolveLatestOpenTabForSession(ctx, callerSessionID)
		if rErr != nil {
			pack.Error(c, rErr)
			return
		}
		tabID = resolvedID
	}

	execCtx := browser.ExecutionContext{
		HostControl:            !isAgent,
		ComputerTarget:         req.ComputerTarget,
		IsBackgroundAutomation: req.GetIsBackgroundAutomation(),
		PreferredHostID:        req.PreferredHostId,
	}
	execCtx, err = h.applyPublicCallerSecurity(ctx, c, tabID, execCtx)
	if err != nil {
		pack.Error(c, err)
		return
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
			SecretRef:       publicSecretRefToDomain(req.SecretRef),
			Key:             req.Key,
			ExpectURL:       req.ExpectUrl,
			Delta:           req.Delta,
			InteractiveOnly: req.InteractiveOnly,
			Compact:         req.Compact,
			TimeoutMS:       int(req.GetTimeoutMs()),
			Cursor:          publicCursorToDomain(req.Cursor),
			ExtraArgs:       publicExtraArgsToDomain(req.ExtraArgs),
		},
		execCtx,
	)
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

// RunBrowserBatch handles POST /v1/browser/batch.
func (h *Handler) RunBrowserBatch(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	if err := browser.ValidateStrictNestedStepKeys(c.Request.Body()); err != nil {
		pack.Error(c, err)
		return
	}
	var req automodel.RunBrowserBatchRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, "browser_tab_id", "steps", "bail", "is_background_automation"); err != nil {
		pack.Error(c, err)
		return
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
	tabID := strings.TrimSpace(req.GetBrowserTabId())
	isAgent, _, _, _, _ := resolvePublicAgentCaller(ctx, c)
	execCtx := browser.ExecutionContext{
		HostControl:            !isAgent,
		ComputerTarget:         req.ComputerTarget,
		IsBackgroundAutomation: req.GetIsBackgroundAutomation(),
		PreferredHostID:        req.PreferredHostId,
	}
	execCtx, err = h.applyPublicCallerSecurity(ctx, c, tabID, execCtx)
	if err != nil {
		pack.Error(c, err)
		return
	}
	res, err := h.browser.ExecuteBatch(
		ctx,
		tabID,
		browser.BatchRequest{
			Steps:     steps,
			Bail:      req.Bail,
			ExpectURL: req.ExpectUrl,
		},
		execCtx,
	)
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

// CloseBrowserTab handles POST /v1/browser/close.
func (h *Handler) CloseBrowserTab(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req automodel.CloseBrowserTabRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, "browser_tab_id", "force"); err != nil {
		pack.Error(c, err)
		return
	}
	tabID := strings.TrimSpace(req.GetBrowserTabId())
	actor := "user"
	if isAgent, callerBotID, _, _, _ := resolvePublicAgentCaller(ctx, c); isAgent {
		enforcedActor, aErr := enforceAgentCloseActor(callerBotID, "")
		if aErr != nil {
			pack.Error(c, aErr)
			return
		}
		if err := h.requireAgentOwnsTab(ctx, tabID, callerBotID); err != nil {
			pack.Error(c, err)
			return
		}
		actor = enforcedActor
	}
	if err := h.browser.CloseTab(ctx, tabID, actor, req.GetForce()); err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, &automodel.CloseBrowserTabResponse{
		Ok:           true,
		BrowserTabId: tabID,
		Closed:       true,
	})
}

// ResumeBrowserHandoff handles POST /v1/browser/handoff-resume for both
// control-plane operators and scoped RoleAgentRun callers (confined to tabs
// owned by the authenticated Bot).
func (h *Handler) ResumeBrowserHandoff(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req automodel.ResumeBrowserHandoffRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, "browser_tab_id", "action", "decided_via"); err != nil {
		pack.Error(c, err)
		return
	}
	tabID := strings.TrimSpace(req.GetBrowserTabId())
	via := strings.TrimSpace(req.GetDecidedVia())
	if isAgent, callerBotID, _, _, _ := resolvePublicAgentCaller(ctx, c); isAgent {
		if err := h.requireAgentOwnsTab(ctx, tabID, callerBotID); err != nil {
			pack.Error(c, err)
			return
		}
		if via == "" {
			via = "agent_cli"
		}
	} else if via == "" {
		via = "cli"
	}
	resp, err := h.browser.ResumeHandoff(
		ctx,
		tabID,
		req.GetAction(),
		req.Note,
		req.ExpectedArgsHash,
		via,
		req.ExpectedControlEpoch,
	)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// profileVisibleToScope reports whether p may be exposed to or auto-selected
// by an Agent run operating under scope. Global and unowned profiles are
// visible to all runs; bot-scoped and project-scoped profiles with an explicit
// owner_id are restricted to their owning Bot or Project.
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

func (h *Handler) requireAgentProfileVisible(ctx context.Context, profileID string, scope *workitem.InternalCallerScope) error {
	profile, err := h.browser.GetProfile(ctx, profileID)
	if err != nil {
		return err
	}
	if !profileVisibleToScope(profile, scope) {
		return errno.Forbidden.WithMessage("Requested browser profile is outside the authenticated agent run scope.")
	}
	return nil
}

// resolveAgentDefaultProfileID selects a default managed browser profile when
// an Agent Run omits profile_id. Selection prioritizes:
//  1. A bot-scoped profile owned by the authenticated Bot.
//  2. A project-scoped profile owned by the authenticated Project.
//  3. A global profile (preferring one named or identified as "default").
//  4. The earliest remaining visible profile.
func (h *Handler) resolveAgentDefaultProfileID(ctx context.Context, scope *workitem.InternalCallerScope) (string, error) {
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
		"No managed browser profiles exist for this run scope; create a browser profile first (e.g. via Settings or POST /v1/browser/profiles) or pass --profile-id explicitly, or use 'ello open url <url>' to open a preview tab.",
	)
}

func (h *Handler) resolveOperatorDefaultProfileID(ctx context.Context) (string, error) {
	all, err := h.browser.ListProfiles(ctx, nil)
	if err != nil {
		return "", err
	}
	var globalMatches []browser.ProfileView
	for _, p := range all {
		if p.ScopeKind == browser.ProfileScopeGlobal {
			globalMatches = append(globalMatches, p)
		}
	}
	if id := pickPreferredProfile(globalMatches); id != "" {
		return id, nil
	}
	if id := pickPreferredProfile(all); id != "" {
		return id, nil
	}
	return "", errno.ResourceNotFound.WithMessage(
		"No managed browser profiles exist; create one via POST /v1/browser/profiles or pass --profile-id explicitly.",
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
