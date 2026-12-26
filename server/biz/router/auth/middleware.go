package auth

import (
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/middleware"
)

// MiddlewareConfig configures authentication, role enforcement, token scope
// enforcement, drain guard, and idempotency middlewares attached to public
// control-plane authentication and bootstrap routes.
type MiddlewareConfig struct {
	Verifier    middleware.TokenVerifier
	DrainCheck  middleware.DrainChecker
	Idempotency middleware.IdempotencyStore
}

// RegisterProtected mounts all public AuthControlPlaneService routes onto r
// with explicit dependency injection and per-route RBAC + Scope middleware.
func RegisterProtected(r route.IRouter, h ServiceHandler, cfg MiddlewareConfig) {
	RegisterWithMiddleware(r, h, cfg.routeMiddleware)
}

func (cfg MiddlewareConfig) routeMiddleware(op string) []app.HandlerFunc {
	switch op {
	case "ExchangePairingCode":
		if cfg.DrainCheck == nil {
			return nil
		}
		return []app.HandlerFunc{middleware.RequireWriteNotDraining(cfg.DrainCheck)}
	case "GetHealth":
		return cfg.anyAuthMw()
	case "GetWhoAmI", "GetWhoAmIAlias":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeAuthWhoAmI,
			false,
		)
	case "IssueStreamTicket":
		// Execution nodes and UI/admin clients may mint channel-bound stream tickets;
		// agent_run callers are explicitly denied stream ticket issuance.
		return cfg.roleOnlyAuthMw(middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleExecutionNode)
	case "StreamEvents":
		return cfg.streamAuthMw()
	case "GetBootstrap", "GetSettings", "GetGlobalRules", "ListDevices", "ListChanges":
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

func (cfg MiddlewareConfig) roleOnlyAuthMw(roles ...middleware.Role) []app.HandlerFunc {
	if cfg.Verifier == nil {
		return nil
	}
	var opts []middleware.AuthOption
	if cfg.DrainCheck != nil {
		opts = append(opts, middleware.WithDrainChecker(cfg.DrainCheck))
	}
	return []app.HandlerFunc{
		middleware.Auth(cfg.Verifier, opts...),
		middleware.RequireRole(roles...),
	}
}

func (cfg MiddlewareConfig) anyAuthMw() []app.HandlerFunc {
	if cfg.Verifier == nil {
		return nil
	}
	var opts []middleware.AuthOption
	if cfg.DrainCheck != nil {
		opts = append(opts, middleware.WithDrainChecker(cfg.DrainCheck))
	}
	return []app.HandlerFunc{middleware.Auth(cfg.Verifier, opts...)}
}

func (cfg MiddlewareConfig) streamAuthMw() []app.HandlerFunc {
	if cfg.Verifier == nil {
		return nil
	}
	return []app.HandlerFunc{
		middleware.Auth(cfg.Verifier, middleware.WithStreamChannel("events")),
		middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleUIClient),
		middleware.RequireScope(middleware.ScopeAPIRead),
	}
}
