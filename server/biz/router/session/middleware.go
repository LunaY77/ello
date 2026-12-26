package session

import (
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/middleware"
)

// MiddlewareConfig holds security middlewares mounted on public Session and
// Usage routes.
type MiddlewareConfig struct {
	Verifier    middleware.TokenVerifier
	DrainCheck  middleware.DrainChecker
	Idempotency middleware.IdempotencyStore
}

// RegisterProtected mounts all public SessionService routes onto r with
// explicit dependency injection and per-route RBAC + Scope middleware.
func RegisterProtected(r route.IRouter, h ServiceHandler, cfg MiddlewareConfig) {
	RegisterWithMiddleware(r, h, cfg.routeMiddleware)
}

func (cfg MiddlewareConfig) routeMiddleware(op string) []app.HandlerFunc {
	switch op {
	case "StreamSession":
		return cfg.streamAuthMw()
	case "GetSession", "ListSessionDelegations":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeSessionsRead,
			false,
		)
	case "ListSessions",
		"ListSessionRecords",
		"ListSessionBranches",
		"ListSessionQueue",
		"GetSessionPromptPreview",
		"GetBotPromptPreview",
		"GetSessionVisual",
		"GetSessionVisualImage",
		"GetUsage":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient},
			middleware.ScopeAPIRead,
			false,
		)
	default:
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient},
			middleware.ScopeAPIWrite,
			true,
		)
	}
}

func (cfg MiddlewareConfig) scopedAuthMw(roles []middleware.Role, scope string, withIdempotency bool) []app.HandlerFunc {
	if cfg.Verifier == nil {
		if withIdempotency && cfg.Idempotency != nil {
			return []app.HandlerFunc{middleware.Idempotency(cfg.Idempotency)}
		}
		return nil
	}
	var opts []middleware.AuthOption
	if cfg.DrainCheck != nil {
		opts = append(opts, middleware.WithDrainChecker(cfg.DrainCheck))
	}
	chain := []app.HandlerFunc{
		middleware.Auth(cfg.Verifier, opts...),
		middleware.RequireRole(roles...),
		middleware.RequireScope(scope),
	}
	if withIdempotency && cfg.Idempotency != nil {
		chain = append(chain, middleware.Idempotency(cfg.Idempotency))
	}
	return chain
}

func (cfg MiddlewareConfig) streamAuthMw() []app.HandlerFunc {
	if cfg.Verifier == nil {
		return nil
	}
	return []app.HandlerFunc{
		middleware.Auth(cfg.Verifier, middleware.WithStreamChannel("session")),
		middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleUIClient),
		middleware.RequireScope(middleware.ScopeAPIRead),
	}
}
