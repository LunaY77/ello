package automation

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/handler/agentbridge"
	bridgemodel "github.com/LunaY77/ello/server/biz/model/automationbridge"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	autoports "github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const internalCallerScopeReqKey = "ello.internal_caller_scope"

type internalScopeCtxKey int

const internalScopeKey internalScopeCtxKey = 1

// SetInternalCallerScope attaches the authenticated run token scope to c.
func SetInternalCallerScope(c *app.RequestContext, scope *workitem.InternalCallerScope) {
	if c != nil && scope != nil {
		c.Set(internalCallerScopeReqKey, scope)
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
	if !ok {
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

func (h *Handler) dispatchInternalAction(
	ctx context.Context,
	c *app.RequestContext,
	action string,
	scope *workitem.InternalCallerScope,
) (any, error) {
	switch action {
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
	case "handoff_resume":
		return h.internalHandoffResume(ctx, c)
	default:
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported internal browser action %q.", action))
	}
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
	if err := rejectNullFields(fields, "profile_id", "url", "title", "is_pinned", "is_background_workflow"); err != nil {
		return nil, err
	}
	sessionID := scope.SessionID
	return h.browser.CreateTab(ctx, browser.CreateTabInput{
		ProfileID:            req.GetProfileId(),
		SessionID:            &sessionID,
		ProjectID:            scope.ProjectID,
		URL:                  req.GetUrl(),
		Title:                req.GetTitle(),
		IsPinned:             req.GetIsPinned(),
		OpenedBy:             "bot:" + scope.BotID,
		ComputerTarget:       req.ComputerTarget,
		IsBackgroundWorkflow: req.GetIsBackgroundWorkflow(),
		PreferredHostID:      req.PreferredHostId,
	})
}

func (h *Handler) internalSnapshot(ctx context.Context, c *app.RequestContext, scope *workitem.InternalCallerScope) (any, error) {
	var req bridgemodel.InternalBrowserSnapshotPayload
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		return nil, err
	}
	if err := rejectNullFields(fields, "browser_tab_id", "delta", "interactive_only", "compact", "is_background_workflow"); err != nil {
		return nil, err
	}
	delta := req.Delta == nil || *req.Delta
	interactiveOnly := req.InteractiveOnly == nil || *req.InteractiveOnly
	compact := req.Compact == nil || *req.Compact
	return h.browser.CaptureSnapshot(
		ctx, req.GetBrowserTabId(), delta, interactiveOnly, compact, req.Selector,
		buildInternalExecCtx(scope, req.ComputerTarget, req.GetIsBackgroundWorkflow(), req.PreferredHostId),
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
	if err := rejectNullFields(fields, "browser_tab_id", "action", "delta", "interactive_only", "compact", "timeout_ms", "is_background_workflow"); err != nil {
		return nil, err
	}
	tabID := req.GetBrowserTabId()
	res, err := h.browser.ExecuteAction(
		ctx,
		tabID,
		browser.ActionRequest{
			Action:          browser.ActionKind(req.GetAction()),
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
		buildInternalExecCtx(scope, req.ComputerTarget, req.GetIsBackgroundWorkflow(), req.PreferredHostId),
	)
	if err != nil {
		return nil, err
	}
	if res.ErrorCode != nil && *res.ErrorCode == "BROWSER_HANDOFF_ACTIVE" {
		return nil, handoffActiveErr(tabID, res.ErrorMessage, res.HandoffInboxItemID)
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
	if err := rejectNullFields(fields, "browser_tab_id", "steps", "bail", "is_background_workflow"); err != nil {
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
		buildInternalExecCtx(scope, req.ComputerTarget, req.GetIsBackgroundWorkflow(), req.PreferredHostId),
	)
	if err != nil {
		return nil, err
	}
	if res.ErrorCode != nil && *res.ErrorCode == "BROWSER_HANDOFF_ACTIVE" {
		return nil, handoffActiveErr(tabID, res.ErrorMessage, res.HandoffInboxItemID)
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
	tab, resolvedID, err := h.browser.ResumeHandoff(
		ctx, req.GetBrowserTabId(), req.GetAction(), req.Note, req.ExpectedArgsHash, via,
	)
	if err != nil {
		return nil, err
	}
	return browser.HandoffResumeResponse{Tab: tab, ResolvedInboxItemID: resolvedID}, nil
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
		Annotate:  ex.GetAnnotate(),
		Direction: ex.GetDirection(),
		Amount:    int(ex.GetAmount()),
		MS:        int(ex.GetMs()),
	}
}

func buildInternalExecCtx(
	scope *workitem.InternalCallerScope,
	computerTarget *string,
	isBackgroundWorkflow bool,
	preferredHostID *string,
) browser.ExecutionContext {
	sessionID := scope.SessionID
	runID := scope.RunID
	return browser.ExecutionContext{
		BotID:                scope.BotID,
		SessionID:            &sessionID,
		RunID:                &runID,
		ComputerTarget:       computerTarget,
		IsBackgroundWorkflow: isBackgroundWorkflow,
		PreferredHostID:      preferredHostID,
		Actor:                "bot:" + scope.BotID,
	}
}

func resolveInternalCallerScope(ctx context.Context, c *app.RequestContext) (*workitem.InternalCallerScope, bool) {
	if c != nil {
		if v, ok := c.Get(internalCallerScopeReqKey); ok {
			if s, ok2 := v.(*workitem.InternalCallerScope); ok2 && s != nil {
				return s, true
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
