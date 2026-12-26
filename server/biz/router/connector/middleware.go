package connector

import (
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/middleware"
)

const maxWebhookBodyBytes = 1 << 20 // 1 MiB cap for incoming GitHub webhook payloads

// MiddlewareConfig configures authentication, RBAC, token scope enforcement,
// drain enforcement, and idempotency for public Connector and GitHub routes.
type MiddlewareConfig struct {
	Verifier    middleware.TokenVerifier
	DrainCheck  middleware.DrainChecker
	Idempotency middleware.IdempotencyStore
}

// RegisterProtected mounts all RBAC-protected connector and GitHub routes and
// the HMAC-authenticated GitHub webhook route (without Bearer auth, capped at
// 1 MiB) onto r.
func RegisterProtected(r route.IRouter, h ServiceHandler, cfg MiddlewareConfig, extraMW ...app.HandlerFunc) {
	RegisterWithMiddleware(r, h, cfg.routeMiddleware, extraMW...)
}

func (cfg MiddlewareConfig) routeMiddleware(op string) []app.HandlerFunc {
	if op == "ReceiveGitHubWebhook" {
		chain := make([]app.HandlerFunc, 0, 2)
		if cfg.DrainCheck != nil {
			chain = append(chain, middleware.RequireWriteNotDraining(cfg.DrainCheck))
		}
		chain = append(chain, middleware.BodyLimit(middleware.BodyLimitConfig{DefaultMaxBytes: maxWebhookBodyBytes}))
		return chain
	}
	switch op {
	case "ListConnectorAuditLogs", "GetGitHubStatus", "GetGitHubPR":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeGitHubRead,
			false,
		)
	case "WatchGitHubPR", "CancelGitHubWatchPR":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeGitHubWrite,
			false,
		)
	case "ListConnectors",
		"GetConnector",
		"ListConnectorWhitelist",
		"ListConnectorBotACL",
		"GetConnectorGitHubStatus",
		"GetGitHubPolicy":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient},
			middleware.ScopeAPIRead,
			false,
		)
	case "CreateConnector":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient},
			middleware.ScopeAPIWrite,
			true,
		)
	default:
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient},
			middleware.ScopeAPIWrite,
			false,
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
