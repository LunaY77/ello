// Package workspace implements thin Hertz HTTP handlers for the public
// workspace and Git control-plane routes (/v1/fs/dirs, /v1/projects/*,
// and /v1/worktrees/*).
package workspace

import (
	"context"
	"fmt"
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

const (
	defaultListLimit = 50
	maxListLimit     = 200
)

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

// resolveAgentWorktreeScope inspects the Hertz request Principal and returns
// (scope, true) when authenticated as RoleAgentRun, or (nil, false) for
// control-plane operators (local_admin / ui_client).
func resolveAgentWorktreeScope(ctx context.Context, c *app.RequestContext) (*workspacert.InternalWorktreeScope, bool) {
	principal, ok := middleware.PrincipalFromRequest(c)
	if !ok || principal == nil || !principal.IsAgentRun() {
		return nil, false
	}
	scope := principal.AgentScope
	if scope == nil {
		scope, _ = middleware.AgentScopeFromRequest(ctx, c)
	}
	if scope == nil || strings.TrimSpace(scope.BotID) == "" {
		return nil, true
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
	}, true
}

// ListDirs handles GET /v1/fs/dirs.
func (h *Handler) ListDirs(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.ListDirsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := boundedLimit("limit", req.Limit, wssvc.DefaultMaxListEntries, 1, wssvc.DefaultMaxListEntries)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.browser.ListDirs(ctx, req.GetPath(), req.GetIncludeHidden(), limit)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

func boundedLimit(name string, raw *int32, defaultVal, minVal, maxVal int) (int, error) {
	if raw == nil {
		return defaultVal, nil
	}
	v := int(*raw)
	if v < minVal || v > maxVal {
		return 0, errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must be an integer between %d and %d.", name, minVal, maxVal),
		)
	}
	return v, nil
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
