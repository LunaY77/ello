// Package automation provides thin Hertz HTTP handlers for the unified browser
// automation control plane (/v1/browser/*).
package automation

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/middleware"
	automodel "github.com/LunaY77/ello/server/biz/model/public/automation"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	"github.com/LunaY77/ello/server/biz/service/automation/computer"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// InternalExecContextResolved captures live Session > Bot > Global permission
// settings and routing defaults resolved for an authenticated internal run.
type InternalExecContextResolved struct {
	SessionPermissionMode permission.Mode
	BotPermissionMode     permission.Mode
	PermissionPolicy      permission.Policy
	ComputerTarget        *string
}

// InternalExecContextResolver looks up the live 3-tier permission and routing
// policy for an authenticated internal Agent Bridge caller scope.
type InternalExecContextResolver func(ctx context.Context, scope *workitem.InternalCallerScope) InternalExecContextResolved

// defaultInternalApprovalWaitTimeout bounds how long an internal Agent Bridge
// browser action/batch blocks waiting for a human Inbox approval decision before
// discarding its waiter and returning structured APPROVAL_REQUIRED. It stays
// strictly shorter than the CLI bridge HTTP timeout so the caller always receives
// a structured JSON response instead of a raw transport timeout.
const defaultInternalApprovalWaitTimeout = 5 * time.Minute

// Config configures the automation Hertz Handler via explicit dependency injection.
type Config struct {
	Browser                    *browser.Service
	Computer                   *computer.Service
	ResolveInternalExecContext InternalExecContextResolver
	ApprovalWaitTimeout        time.Duration
}

// Handler wires the unified /v1/browser/* routes to the automation domain services.
type Handler struct {
	browser                *browser.Service
	computer               *computer.Service
	resolveInternalExecCtx InternalExecContextResolver
	approvalWaitTimeout    time.Duration
}

// NewHandler constructs a thin automation Hertz Handler.
func NewHandler(cfg Config) *Handler {
	waitTimeout := cfg.ApprovalWaitTimeout
	if waitTimeout <= 0 {
		waitTimeout = defaultInternalApprovalWaitTimeout
	}
	return &Handler{
		browser:                cfg.Browser,
		computer:               cfg.Computer,
		resolveInternalExecCtx: cfg.ResolveInternalExecContext,
		approvalWaitTimeout:    waitTimeout,
	}
}

// ListBrowserProfiles handles GET /v1/browser/profiles.
func (h *Handler) ListBrowserProfiles(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	if err := rejectUnknownQueryKeys(c, "scope_kind"); err != nil {
		pack.Error(c, err)
		return
	}
	var req automodel.ListBrowserProfilesRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	var scope *browser.ProfileScope
	if req.ScopeKind != nil && strings.TrimSpace(*req.ScopeKind) != "" {
		s := browser.ProfileScope(strings.TrimSpace(*req.ScopeKind))
		switch s {
		case browser.ProfileScopeGlobal, browser.ProfileScopeBot, browser.ProfileScopeProject:
			scope = &s
		default:
			pack.Error(c, errno.ValidationError.WithMessage("scope_kind must be one of global, bot, project."))
			return
		}
	}
	items, err := h.browser.ListProfiles(ctx, scope)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if isAgent, callerBotID, _, _, callerScope := resolvePublicAgentCaller(ctx, c); isAgent {
		if callerScope == nil || strings.TrimSpace(callerBotID) == "" {
			pack.Error(c, errno.Forbidden.WithMessage("Agent run callers require a bound scope to list browser profiles."))
			return
		}
		visible := make([]browser.ProfileView, 0, len(items))
		for _, p := range items {
			if profileVisibleToScope(p, callerScope) {
				visible = append(visible, p)
			}
		}
		items = visible
	}
	pack.OK(c, browser.ProfileListResponse{Items: items})
}

// CreateBrowserProfile handles POST /v1/browser/profiles.
func (h *Handler) CreateBrowserProfile(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	if isAgent, _, _, _, _ := resolvePublicAgentCaller(ctx, c); isAgent {
		pack.Error(c, errno.Forbidden.WithMessage("Agent run callers cannot create browser profiles via public control-plane endpoints."))
		return
	}
	var req automodel.CreateBrowserProfileRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, "name", "scope_kind"); err != nil {
		pack.Error(c, err)
		return
	}
	view, err := h.browser.CreateProfile(ctx, browser.CreateProfileInput{
		Name:         req.GetName(),
		ScopeKind:    browser.ProfileScope(req.GetScopeKind()),
		OwnerID:      req.OwnerId,
		PartitionKey: req.PartitionKey,
		ProfileID:    req.ProfileId,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, view)
}

// GetBrowserProfile handles GET /v1/browser/profiles/:profile_id.
func (h *Handler) GetBrowserProfile(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req automodel.GetBrowserProfileRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	view, err := h.browser.GetProfile(ctx, req.GetProfileId())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, view)
}

// DeleteBrowserProfile handles DELETE /v1/browser/profiles/:profile_id.
func (h *Handler) DeleteBrowserProfile(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	if isAgent, _, _, _, _ := resolvePublicAgentCaller(ctx, c); isAgent {
		pack.Error(c, errno.Forbidden.WithMessage("Agent run callers cannot delete browser profiles via public control-plane endpoints."))
		return
	}
	var req automodel.DeleteBrowserProfileRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if err := h.browser.DeleteProfile(ctx, req.GetProfileId()); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}

// resolvePublicAgentCaller detects whether the incoming public /v1/browser/*
// request originates from a scoped Agent run (RoleAgentRun principal, attached
// AgentScope / InternalCallerScope, or Bearer ert_ run token). Such callers are
// NEVER granted HostControl privileges or user-tab ownership on public routes.
func resolvePublicAgentCaller(
	ctx context.Context,
	c *app.RequestContext,
) (isAgentRun bool, botID, sessionID, runID string, scope *workitem.InternalCallerScope) {
	var principal *middleware.Principal
	if p, ok := middleware.PrincipalFromRequest(c); ok && p != nil {
		principal = p
	} else if p, ok := middleware.PrincipalFromContext(ctx); ok && p != nil {
		principal = p
	}
	if principal != nil && principal.IsAgentRun() {
		isAgentRun = true
		if principal.AgentScope != nil {
			scope = internalScopeFromAgentScope(principal.AgentScope)
			botID = strings.TrimSpace(principal.AgentScope.BotID)
			sessionID = strings.TrimSpace(principal.AgentScope.SessionID)
			runID = strings.TrimSpace(principal.AgentScope.RunID)
		}
	}
	if sc, ok := resolveInternalCallerScope(ctx, c); ok && sc != nil {
		isAgentRun = true
		if scope == nil {
			scope = sc
		}
		if botID == "" {
			botID = strings.TrimSpace(sc.BotID)
		}
		if sessionID == "" {
			sessionID = strings.TrimSpace(sc.SessionID)
		}
		if runID == "" {
			runID = strings.TrimSpace(sc.RunID)
		}
	}
	if c != nil {
		rawAuth := strings.TrimSpace(string(c.Request.Header.Peek("Authorization")))
		if parts := strings.SplitN(rawAuth, " ", 2); len(parts) == 2 &&
			strings.EqualFold(parts[0], "Bearer") &&
			strings.HasPrefix(strings.TrimSpace(parts[1]), middleware.AgentRunTokenPrefix) {
			isAgentRun = true
		}
	}
	return isAgentRun, botID, sessionID, runID, scope
}

func internalScopeFromAgentScope(a *middleware.AgentScope) *workitem.InternalCallerScope {
	if a == nil {
		return nil
	}
	return &workitem.InternalCallerScope{
		RunID:      a.RunID,
		SessionID:  a.SessionID,
		BotID:      a.BotID,
		ProjectID:  a.ProjectID,
		WorktreeID: a.WorktreeID,
		SwarmID:    a.SwarmID,
		DispatchID: a.DispatchID,
	}
}

type callerScopeCtxKey int

const callerScopeKey callerScopeCtxKey = 1

func resolveInternalCallerScope(ctx context.Context, c *app.RequestContext) (*workitem.InternalCallerScope, bool) {
	if c != nil {
		if v, ok := c.Get(middleware.AgentScopeReqKey); ok {
			if s, ok2 := v.(*workitem.InternalCallerScope); ok2 && s != nil {
				return s, true
			}
			if a, ok2 := v.(*middleware.AgentScope); ok2 && a != nil {
				return internalScopeFromAgentScope(a), true
			}
		}
	}
	if ctx != nil {
		if s, ok := ctx.Value(callerScopeKey).(*workitem.InternalCallerScope); ok && s != nil {
			return s, true
		}
	}
	return nil, false
}

func (h *Handler) ensureBrowser(c *app.RequestContext) bool {
	if h.browser == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Browser automation service is not configured."))
		return false
	}
	return true
}

func rejectUnknownQueryKeys(c *app.RequestContext, allowed ...string) error {
	allowedSet := make(map[string]struct{}, len(allowed))
	for _, k := range allowed {
		allowedSet[k] = struct{}{}
	}
	var badErr error
	c.QueryArgs().VisitAll(func(k, _ []byte) {
		if badErr != nil {
			return
		}
		key := string(k)
		if _, ok := allowedSet[key]; !ok {
			badErr = errno.ValidationError.WithMessage(fmt.Sprintf("Unknown query parameter %q.", key))
		}
	})
	return badErr
}

func rejectNullFields(fields pack.FieldSet, keys ...string) error {
	for _, k := range keys {
		if fields.IsNull(k) {
			return errno.ValidationError.WithMessage(fmt.Sprintf("Field %q must not be null.", k))
		}
	}
	return nil
}

func handoffActiveErr(tabID string, msg, inboxID *string, det *browser.HandoffDetection) error {
	text := "Tab is paused awaiting human handoff completion."
	if msg != nil && strings.TrimSpace(*msg) != "" {
		text = *msg
	}
	details := map[string]string{"browser_tab_id": tabID}
	if inboxID != nil && *inboxID != "" {
		details["handoff_inbox_item_id"] = *inboxID
	}
	if det != nil {
		if det.Category != "" {
			details["category"] = string(det.Category)
		}
		if reason := strings.TrimSpace(det.Reason); reason != "" {
			details["reason"] = reason
		} else if det.InboxReason != "" {
			details["reason"] = det.InboxReason
		}
		if det.ReasonLabel != "" {
			details["reason_label"] = det.ReasonLabel
		}
		if det.TriggerAction != "" {
			details["trigger_action"] = det.TriggerAction
		}
		if det.TriggerSelector != "" {
			details["trigger_selector"] = det.TriggerSelector
		}
		if det.MatchedRule != "" {
			details["matched_rule"] = det.MatchedRule
		}
		if det.InitiatedByBotID != "" {
			details["initiated_by_bot_id"] = det.InitiatedByBotID
		}
		if det.InitiatedByBotName != "" {
			details["initiated_by_bot_name"] = det.InitiatedByBotName
		}
		if det.Domain != "" {
			details["domain"] = det.Domain
		}
	}
	return errno.BrowserHandoffActive.WithMessage(text).WithDetails(details)
}
