// Package workspace implements thin Hertz HTTP handlers for the public
// workspace and Git control-plane routes (/v1/fs/dirs, /v1/projects/*,
// and /v1/worktrees/*).
package workspace

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/middleware"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/biz/pack"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	wsprs "github.com/LunaY77/ello/server/biz/service/workspace/prs"
	"github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const defaultListLimit = 50

// Option configures optional dependencies on workspace.Handler.
type Option func(*Handler)

// WithInternalWorktrees injects InternalWorktreeService to power pure-SQLite
// GET /v1/worktrees/ps, worktree lease release, and RoleAgentRun project
// visibility enforcement.
func WithInternalWorktrees(svc *workspacert.InternalWorktreeService) Option {
	return func(h *Handler) {
		h.internalWorktrees = svc
	}
}

// Handler wires workspace and Git routes to domain services via explicit
// constructor injection.
type Handler struct {
	browser           *wssvc.DirectoryBrowser
	svc               *wssvc.Service
	prs               *wsprs.Service
	internalWorktrees *workspacert.InternalWorktreeService
}

// NewHandler constructs a thin workspace HTTP Handler.
func NewHandler(
	browser *wssvc.DirectoryBrowser,
	svc *wssvc.Service,
	prs *wsprs.Service,
	opts ...Option,
) *Handler {
	h := &Handler{
		browser: browser,
		svc:     svc,
		prs:     prs,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	return h
}

// callerAgentWorktreeScope returns (scope, true, nil) when authenticated as
// RoleAgentRun, (nil, false, nil) for operator callers, or (nil, true, 403)
// if a RoleAgentRun principal lacks a bound scope.
func callerAgentWorktreeScope(ctx context.Context, c *app.RequestContext, missingMsg string) (*workspacert.InternalWorktreeScope, bool, error) {
	principal, ok := middleware.PrincipalFromRequest(c)
	if !ok || principal == nil || !principal.IsAgentRun() {
		return nil, false, nil
	}
	scope := principal.AgentScope
	if scope == nil {
		scope, _ = middleware.AgentScopeFromRequest(ctx, c)
	}
	if scope == nil || strings.TrimSpace(scope.BotID) == "" {
		return nil, true, errno.AuthForbidden.WithMessage(missingMsg)
	}
	var projID string
	if scope.ProjectID != nil {
		projID = strings.TrimSpace(*scope.ProjectID)
	}
	var dispPtr *string
	if scope.DispatchID != nil && strings.TrimSpace(*scope.DispatchID) != "" {
		d := strings.TrimSpace(*scope.DispatchID)
		dispPtr = &d
	}
	return &workspacert.InternalWorktreeScope{
		RunID:      strings.TrimSpace(scope.RunID),
		SessionID:  strings.TrimSpace(scope.SessionID),
		BotID:      strings.TrimSpace(scope.BotID),
		ProjectID:  projID,
		DispatchID: dispPtr,
	}, true, nil
}

// requireAgentProjectVisible resolves an optional RoleAgentRun scope and
// verifies that pid is authorized under Ello's 3-tier project visibility rules.
func (h *Handler) requireAgentProjectVisible(ctx context.Context, c *app.RequestContext, pid string) (*workspacert.InternalWorktreeScope, bool, error) {
	wtScope, isAgent, err := callerAgentWorktreeScope(ctx, c, "Authenticated agent run project scope is unavailable.")
	if err != nil || !isAgent {
		return nil, isAgent, err
	}
	if h.internalWorktrees == nil {
		return nil, true, errno.AuthForbidden.WithMessage("Authenticated agent run project scope is unavailable.")
	}
	visible, err := h.internalWorktrees.IsProjectVisible(ctx, *wtScope, pid)
	if err != nil {
		return nil, true, err
	}
	if !visible {
		return nil, true, errno.AuthForbidden.WithMessage("Project is outside the calling Bot's authorized project scope.")
	}
	return wtScope, true, nil
}

// ListDirs handles GET /v1/fs/dirs.
func (h *Handler) ListDirs(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *wsmodel.ListDirsRequest) (*wsmodel.DirectoryListing, error) {
		return h.browser.ListDirs(ctx, req.GetPath(), req.GetIncludeHidden(), intOrDefault(req.Limit, wssvc.DefaultMaxListEntries))
	})
}

func intOrDefault(raw *int32, defaultVal int) int {
	if raw == nil {
		return defaultVal
	}
	return int(*raw)
}

func nonEmptyPtr(val string) *string {
	if val == "" {
		return nil
	}
	return &val
}

func boolOrDefault(val *bool, defaultVal bool) bool {
	if val == nil {
		return defaultVal
	}
	return *val
}
