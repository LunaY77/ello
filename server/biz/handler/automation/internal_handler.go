package automation

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/handler/agentbridge"
	"github.com/LunaY77/ello/server/biz/pack"
	svc "github.com/LunaY77/ello/server/biz/service/automation"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const internalCallerScopeReqKey = "ello.internal_caller_scope"

type internalScopeCtxKey int

const internalScopeKey internalScopeCtxKey = 1

// SetInternalCallerScope attaches the authenticated run token scope to c.
func SetInternalCallerScope(c *app.RequestContext, scope *botsvc.InternalCallerScope) {
	if c != nil && scope != nil {
		c.Set(internalCallerScopeReqKey, scope)
	}
}

// WithInternalCallerScope attaches the authenticated run token scope to ctx.
func WithInternalCallerScope(ctx context.Context, scope *botsvc.InternalCallerScope) context.Context {
	return context.WithValue(ctx, internalScopeKey, scope)
}

// RegisterInternalRoutes mounts POST /internal/v1/browser/:action onto r with
// strict forbidden-key validation and internal scope header verification.
func (h *Handler) RegisterInternalRoutes(r route.IRouter, extraMW ...app.HandlerFunc) {
	chain := make([]app.HandlerFunc, 0, len(extraMW)+2)
	chain = append(chain, extraMW...)
	chain = append(chain, rejectForbiddenBrowserPageIDMW, h.HandleInternalBrowser)
	r.POST("/internal/v1/browser/:action", chain...)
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
	var pathReq svc.InternalBrowserPathRequest
	if err := pack.Bind(c, &pathReq); err != nil {
		pack.Error(c, err)
		return
	}

	action := strings.TrimSpace(pathReq.Action)
	data, err := h.dispatchInternalAction(ctx, c, action, scope)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, svc.InternalBrowserResponse{
		OK:     true,
		Action: action,
		Data:   data,
	})
}

func (h *Handler) dispatchInternalAction(
	ctx context.Context,
	c *app.RequestContext,
	action string,
	scope *botsvc.InternalCallerScope,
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

func (h *Handler) internalTabs(ctx context.Context, c *app.RequestContext, scope *botsvc.InternalCallerScope) (any, error) {
	var req svc.InternalBrowserTabsRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		return nil, err
	}
	if req.SessionID != nil && *req.SessionID != scope.SessionID {
		return nil, errno.SwarmScopeForbidden.WithMessage("Requested session_id does not match authenticated run scope.")
	}
	if req.ProjectID != nil && (scope.ProjectID == nil || *req.ProjectID != *scope.ProjectID) {
		return nil, errno.SwarmScopeForbidden.WithMessage("Requested project_id does not match authenticated run scope.")
	}
	sessionID := scope.SessionID
	items, err := h.browser.ListTabs(ctx, &sessionID, scope.ProjectID)
	if err != nil {
		return nil, err
	}
	return svc.BrowserTabListResponse{Items: items}, nil
}

func (h *Handler) internalOpen(ctx context.Context, c *app.RequestContext, scope *botsvc.InternalCallerScope) (any, error) {
	var req svc.InternalBrowserOpenRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		return nil, err
	}
	if err := rejectNullFields(fields, "profile_id", "url", "title", "is_pinned", "is_background_workflow"); err != nil {
		return nil, err
	}
	sessionID := scope.SessionID
	return h.browser.CreateTab(ctx, svc.CreateTabInput{
		ProfileID:            req.ProfileID,
		SessionID:            &sessionID,
		ProjectID:            scope.ProjectID,
		URL:                  req.URL,
		Title:                req.Title,
		IsPinned:             req.IsPinned,
		OpenedBy:             "bot:" + scope.BotID,
		ComputerTarget:       req.ComputerTarget,
		IsBackgroundWorkflow: req.IsBackgroundWorkflow,
		PreferredHostID:      req.PreferredHostID,
	})
}

func (h *Handler) internalSnapshot(ctx context.Context, c *app.RequestContext, scope *botsvc.InternalCallerScope) (any, error) {
	var req svc.InternalBrowserSnapshotRequest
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
		ctx, req.BrowserTabID, delta, interactiveOnly, compact, req.Selector,
		buildInternalExecCtx(scope, req.ComputerTarget, req.IsBackgroundWorkflow, req.PreferredHostID),
	)
}

func (h *Handler) internalAction(ctx context.Context, c *app.RequestContext, scope *botsvc.InternalCallerScope) (any, error) {
	if err := svc.ValidateStrictActionPayloadJSON(c.Request.Body()); err != nil {
		return nil, err
	}
	var req svc.InternalBrowserActionRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		return nil, err
	}
	if err := rejectNullFields(fields, "browser_tab_id", "action", "delta", "interactive_only", "compact", "timeout_ms", "is_background_workflow"); err != nil {
		return nil, err
	}
	res, err := h.browser.ExecuteAction(
		ctx,
		req.BrowserTabID,
		svc.BrowserActionRequest{
			Action:          req.Action,
			URL:             req.URL,
			Selector:        req.Selector,
			Ref:             req.Ref,
			Value:           req.Value,
			SecretRef:       req.SecretRef,
			Key:             req.Key,
			ExpectURL:       req.ExpectURL,
			Delta:           req.Delta,
			InteractiveOnly: req.InteractiveOnly,
			Compact:         req.Compact,
			TimeoutMS:       req.TimeoutMS,
			Cursor:          req.Cursor,
			ExtraArgs:       req.ExtraArgs,
		},
		buildInternalExecCtx(scope, req.ComputerTarget, req.IsBackgroundWorkflow, req.PreferredHostID),
	)
	if err != nil {
		return nil, err
	}
	if res.ErrorCode != nil && *res.ErrorCode == "BROWSER_HANDOFF_ACTIVE" {
		return nil, handoffActiveErr(req.BrowserTabID, res.ErrorMessage, res.HandoffInboxItemID)
	}
	return res, nil
}

func (h *Handler) internalBatch(ctx context.Context, c *app.RequestContext, scope *botsvc.InternalCallerScope) (any, error) {
	if err := svc.ValidateStrictNestedStepKeys(c.Request.Body()); err != nil {
		return nil, err
	}
	var req svc.InternalBrowserBatchRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		return nil, err
	}
	if err := rejectNullFields(fields, "browser_tab_id", "steps", "bail", "is_background_workflow"); err != nil {
		return nil, err
	}
	res, err := h.browser.ExecuteBatch(
		ctx,
		req.BrowserTabID,
		svc.BrowserBatchRequest{
			Steps:     req.Steps,
			Bail:      req.Bail,
			ExpectURL: req.ExpectURL,
		},
		buildInternalExecCtx(scope, req.ComputerTarget, req.IsBackgroundWorkflow, req.PreferredHostID),
	)
	if err != nil {
		return nil, err
	}
	if res.ErrorCode != nil && *res.ErrorCode == "BROWSER_HANDOFF_ACTIVE" {
		return nil, handoffActiveErr(req.BrowserTabID, res.ErrorMessage, res.HandoffInboxItemID)
	}
	return res, nil
}

func (h *Handler) internalClose(ctx context.Context, c *app.RequestContext, scope *botsvc.InternalCallerScope) (any, error) {
	var req svc.InternalBrowserCloseRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		return nil, err
	}
	if err := rejectNullFields(fields, "browser_tab_id", "force"); err != nil {
		return nil, err
	}
	if err := h.browser.CloseTab(ctx, req.BrowserTabID, "bot:"+scope.BotID, req.Force); err != nil {
		return nil, err
	}
	return svc.InternalBrowserCloseData{BrowserTabID: req.BrowserTabID, Closed: true}, nil
}

func (h *Handler) internalHandoffResume(ctx context.Context, c *app.RequestContext) (any, error) {
	var req svc.InternalBrowserHandoffResumeRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		return nil, err
	}
	if err := rejectNullFields(fields, "browser_tab_id", "action", "decided_via"); err != nil {
		return nil, err
	}
	via := req.DecidedVia
	if strings.TrimSpace(via) == "" {
		via = "agent_cli"
	}
	tab, resolvedID, err := h.browser.ResumeHandoff(
		ctx, req.BrowserTabID, req.Action, req.Note, req.ExpectedArgsHash, via,
	)
	if err != nil {
		return nil, err
	}
	return svc.HandoffResumeResponse{Tab: tab, ResolvedInboxItemID: resolvedID}, nil
}

func buildInternalExecCtx(
	scope *botsvc.InternalCallerScope,
	computerTarget *string,
	isBackgroundWorkflow bool,
	preferredHostID *string,
) svc.BrowserExecutionContext {
	sessionID := scope.SessionID
	runID := scope.RunID
	return svc.BrowserExecutionContext{
		BotID:                scope.BotID,
		SessionID:            &sessionID,
		RunID:                &runID,
		ComputerTarget:       computerTarget,
		IsBackgroundWorkflow: isBackgroundWorkflow,
		PreferredHostID:      preferredHostID,
		Actor:                "bot:" + scope.BotID,
	}
}

func resolveInternalCallerScope(ctx context.Context, c *app.RequestContext) (*botsvc.InternalCallerScope, bool) {
	if c != nil {
		if v, ok := c.Get(internalCallerScopeReqKey); ok {
			if s, ok2 := v.(*botsvc.InternalCallerScope); ok2 && s != nil {
				return s, true
			}
		}
	}
	if ctx != nil {
		if s, ok := ctx.Value(internalScopeKey).(*botsvc.InternalCallerScope); ok && s != nil {
			return s, true
		}
	}
	return nil, false
}
