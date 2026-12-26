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
	principal, ok := resolvePrincipal(ctx, c)
	if !ok {
		pack.Error(c, errno.MissingAuth)
		return
	}

	scopes := make([]string, len(principal.Scopes))
	copy(scopes, principal.Scopes)

	resp := &authmodel.WhoAmIResponse{
		Kind:          principal.Kind,
		Role:          string(principal.Role),
		Scopes:        scopes,
		DesktopOnline: h.hub != nil && h.hub.ActiveGUISubscriberCount() > 0,
	}
	if id := strings.TrimSpace(principal.DeviceID); id != "" {
		resp.DeviceId = &id
	}
	if hid := strings.TrimSpace(principal.HostID); hid != "" {
		resp.HostId = &hid
	}
	if h.publicURLFn != nil {
		if u := strings.TrimSpace(h.publicURLFn()); u != "" {
			resp.ElloUrl = &u
		}
	}
	if h.bundledSkillPath != "" {
		sp := h.bundledSkillPath
		resp.BundledSkillPath = &sp
	}

	if principal.IsAgentRun() {
		scope := principal.AgentScope
		if scope == nil {
			scope, _ = middleware.AgentScopeFromRequest(ctx, c)
		}
		if scope == nil || strings.TrimSpace(scope.BotID) == "" || strings.TrimSpace(scope.SessionID) == "" {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is missing."))
			return
		}
		runID := strings.TrimSpace(scope.RunID)
		if runID != "" {
			resp.RunId = &runID
		}
		if scope.SwarmID != nil && strings.TrimSpace(*scope.SwarmID) != "" {
			v := strings.TrimSpace(*scope.SwarmID)
			resp.SwarmId = &v
		}
		if scope.DispatchID != nil && strings.TrimSpace(*scope.DispatchID) != "" {
			v := strings.TrimSpace(*scope.DispatchID)
			resp.DispatchId = &v
		}
		if h.whoAmIResolver != nil {
			botView, sessView, err := h.whoAmIResolver(ctx, scope)
			if err != nil {
				pack.Error(c, err)
				return
			}
			resp.Bot = botView
			resp.Session = sessView
		}
	}

	pack.OK(c, resp)
}
