package auth

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/middleware"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// WhoAmIAgentContextResolver hydrates read-only Bot and Session metadata for
// an authenticated RoleAgentRun principal without coupling biz/handler/auth to
// DAL or Bot/Session domain services.
type WhoAmIAgentContextResolver func(
	ctx context.Context,
	scope *middleware.AgentScope,
) (*authmodel.WhoAmIBotSummary, *authmodel.WhoAmISessionSummary, error)

// Option configures optional dependencies on auth.Handler.
type Option func(*Handler)

// WithWhoAmIContext wires optional runtime metadata exposed by GET /v1/auth/whoami
// and GET /v1/whoami (agent context hydration, public base URL, and bundled CLI
// skill path).
func WithWhoAmIContext(
	resolver WhoAmIAgentContextResolver,
	publicURLFn func() string,
	bundledSkillPath string,
) Option {
	return func(h *Handler) {
		h.whoAmIResolver = resolver
		h.publicURLFn = publicURLFn
		h.bundledSkillPath = strings.TrimSpace(bundledSkillPath)
	}
}

// GetWhoAmI handles GET /v1/auth/whoami.
func (h *Handler) GetWhoAmI(ctx context.Context, c *app.RequestContext) {
	h.serveWhoAmI(ctx, c)
}

// GetWhoAmIAlias handles GET /v1/whoami.
func (h *Handler) GetWhoAmIAlias(ctx context.Context, c *app.RequestContext) {
	h.serveWhoAmI(ctx, c)
}

func (h *Handler) serveWhoAmI(ctx context.Context, c *app.RequestContext) {
	pack.RunNoBody(ctx, c, func(ctx context.Context, c *app.RequestContext) (*authmodel.WhoAmIResponse, error) {
		principal, ok := resolvePrincipal(ctx, c)
		if !ok {
			return nil, errno.AuthUnauthenticated
		}
		scopes := make([]string, len(principal.Scopes))
		copy(scopes, principal.Scopes)
		resp := &authmodel.WhoAmIResponse{
			Kind:             principal.Kind,
			Role:             string(principal.Role),
			Scopes:           scopes,
			DesktopOnline:    h.hub != nil && h.hub.ActiveGUISubscriberCount() > 0,
			DeviceId:         trimmedNonEmptyPtr(principal.DeviceID),
			HostId:           trimmedNonEmptyPtr(principal.HostID),
			BundledSkillPath: trimmedNonEmptyPtr(h.bundledSkillPath),
		}
		if h.publicURLFn != nil {
			resp.ElloUrl = trimmedNonEmptyPtr(h.publicURLFn())
		}
		if principal.IsAgentRun() {
			if err := h.hydrateAgentWhoAmI(ctx, c, principal, resp); err != nil {
				return nil, err
			}
		}
		return resp, nil
	})
}

func (h *Handler) hydrateAgentWhoAmI(
	ctx context.Context,
	c *app.RequestContext,
	principal *middleware.Principal,
	resp *authmodel.WhoAmIResponse,
) error {
	scope := principal.AgentScope
	if scope == nil {
		scope, _ = middleware.AgentScopeFromRequest(ctx, c)
	}
	if scope == nil || strings.TrimSpace(scope.BotID) == "" || strings.TrimSpace(scope.SessionID) == "" {
		return errno.AuthForbidden.WithMessage("Authenticated agent run scope is missing.")
	}
	resp.RunId = trimmedNonEmptyPtr(scope.RunID)
	if scope.SwarmID != nil {
		resp.SwarmId = trimmedNonEmptyPtr(*scope.SwarmID)
	}
	if scope.DispatchID != nil {
		resp.DispatchId = trimmedNonEmptyPtr(*scope.DispatchID)
	}
	if h.whoAmIResolver != nil {
		botView, sessView, err := h.whoAmIResolver(ctx, scope)
		if err != nil {
			return err
		}
		resp.Bot = botView
		resp.Session = sessView
	}
	return nil
}

func trimmedNonEmptyPtr(raw string) *string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return nil
	}
	return &cleaned
}
