// Package automation provides thin Hertz HTTP handlers for the browser
// automation control plane (/v1/browser/* and /internal/v1/browser/:action).
package automation

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/mw"
	"github.com/LunaY77/ello/server/biz/pack"
	svc "github.com/LunaY77/ello/server/biz/service/automation"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Config configures the automation Hertz Handler via explicit dependency injection.
type Config struct {
	Browser      *svc.BrowserService
	Computer     *svc.ComputerService
	Verifier     mw.TokenVerifier
	DrainChecker mw.DrainChecker
}

// Handler wires the 14 public browser routes and 1 internal agent-bridge
// browser route to the automation domain services.
type Handler struct {
	browser      *svc.BrowserService
	computer     *svc.ComputerService
	verifier     mw.TokenVerifier
	drainChecker mw.DrainChecker
}

// NewHandler constructs a thin automation Hertz Handler.
func NewHandler(cfg Config) *Handler {
	return &Handler{
		browser:      cfg.Browser,
		computer:     cfg.Computer,
		verifier:     cfg.Verifier,
		drainChecker: cfg.DrainChecker,
	}
}

// RegisterRoutes mounts all 14 public /v1/browser/* routes onto r with
// authentication (when Verifier is configured) and strict role enforcement
// allowing only local_admin and ui_client principals.
func (h *Handler) RegisterRoutes(r route.IRouter, extraMW ...app.HandlerFunc) {
	chain := make([]app.HandlerFunc, 0, len(extraMW)+3)
	chain = append(chain, extraMW...)
	if h.verifier != nil {
		var opts []mw.AuthOption
		if h.drainChecker != nil {
			opts = append(opts, mw.WithDrainChecker(h.drainChecker))
		}
		chain = append(chain, mw.Auth(h.verifier, opts...))
	}
	chain = append(chain, mw.RequireRole(mw.RoleLocalAdmin, mw.RoleUIClient), rejectForbiddenBrowserPageIDMW)

	g := r.Group("/v1/browser", chain...)
	g.GET("/profiles", h.ListProfiles)
	g.POST("/profiles", h.CreateProfile)
	g.GET("/profiles/:profile_id", h.GetProfile)
	g.DELETE("/profiles/:profile_id", h.DeleteProfile)

	g.GET("/tabs", h.ListTabs)
	g.POST("/tabs", h.CreateTab)
	g.GET("/tabs/:browser_tab_id", h.GetTab)
	g.PATCH("/tabs/:browser_tab_id", h.PatchTab)
	g.DELETE("/tabs/:browser_tab_id", h.DeleteTab)
	g.POST("/tabs/:browser_tab_id/action", h.ExecuteTabAction)
	g.POST("/tabs/:browser_tab_id/batch", h.ExecuteTabBatch)
	g.GET("/tabs/:browser_tab_id/snapshot", h.GetTabSnapshot)
	g.POST("/tabs/:browser_tab_id/handoff/takeover", h.TakeoverTabHandoff)
	g.POST("/tabs/:browser_tab_id/handoff/resume", h.ResumeTabHandoff)
}

// ListProfiles handles GET /v1/browser/profiles.
func (h *Handler) ListProfiles(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	if err := rejectUnknownQueryKeys(c, "scope_kind"); err != nil {
		pack.Error(c, err)
		return
	}
	var req svc.ListProfilesRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	var scope *svc.BrowserProfileScope
	if req.ScopeKind != nil && strings.TrimSpace(*req.ScopeKind) != "" {
		s := svc.BrowserProfileScope(strings.TrimSpace(*req.ScopeKind))
		scope = &s
	}
	items, err := h.browser.ListProfiles(ctx, scope)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, svc.BrowserProfileListResponse{Items: items})
}

// CreateProfile handles POST /v1/browser/profiles.
func (h *Handler) CreateProfile(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req svc.CreateProfileRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, "name", "scope_kind"); err != nil {
		pack.Error(c, err)
		return
	}
	view, err := h.browser.CreateProfile(ctx, svc.CreateProfileInput(req))
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, view)
}

// GetProfile handles GET /v1/browser/profiles/:profile_id.
func (h *Handler) GetProfile(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req svc.ProfilePathRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	view, err := h.browser.GetProfile(ctx, req.ProfileID)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, view)
}

// DeleteProfile handles DELETE /v1/browser/profiles/:profile_id.
func (h *Handler) DeleteProfile(ctx context.Context, c *app.RequestContext) {
	if !h.ensureBrowser(c) {
		return
	}
	var req svc.ProfilePathRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if err := h.browser.DeleteProfile(ctx, req.ProfileID); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}

func (h *Handler) ensureBrowser(c *app.RequestContext) bool {
	if h.browser == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Browser automation service is not configured."))
		return false
	}
	return true
}

func rejectForbiddenBrowserPageIDMW(ctx context.Context, c *app.RequestContext) {
	var forbiddenErr error
	c.QueryArgs().VisitAll(func(k, _ []byte) {
		if forbiddenErr == nil && strings.EqualFold(string(k), "browser_page_id") {
			forbiddenErr = errno.ValidationError.WithMessage("Use 'browser_tab_id' instead of forbidden 'browser_page_id'.")
		}
	})
	if forbiddenErr != nil {
		pack.Error(c, forbiddenErr)
		c.Abort()
		return
	}
	if err := svc.RejectBrowserPageIDJSON(c.Request.Body()); err != nil {
		pack.Error(c, err)
		c.Abort()
		return
	}
	c.Next(ctx)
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

func handoffActiveErr(tabID string, msg, inboxID *string) error {
	text := "Tab is paused awaiting human handoff completion."
	if msg != nil && strings.TrimSpace(*msg) != "" {
		text = *msg
	}
	details := map[string]string{"browser_tab_id": tabID}
	if inboxID != nil && *inboxID != "" {
		details["handoff_inbox_item_id"] = *inboxID
	}
	return errno.BrowserHandoffActive.WithMessage(text).WithDetails(details)
}
