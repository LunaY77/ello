package connector

import (
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/middleware"
)

const maxWebhookBodyBytes = 1 << 20 // 1 MiB cap for incoming GitHub webhook payloads

// MiddlewareConfig configures authentication, RBAC, drain enforcement, and
// idempotency for the 18 public /v1/connectors/* routes.
type MiddlewareConfig struct {
	Verifier    middleware.TokenVerifier
	DrainCheck  middleware.DrainChecker
	Idempotency middleware.IdempotencyStore
}

// RegisterProtected mounts all 17 RBAC-protected connector control-plane routes
// and the 1 HMAC-authenticated GitHub webhook route (without Bearer auth,
// capped at 1 MiB) onto r.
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
	chain := make([]app.HandlerFunc, 0, 3)
	if cfg.Verifier != nil {
		var opts []middleware.AuthOption
		if cfg.DrainCheck != nil {
			opts = append(opts, middleware.WithDrainChecker(cfg.DrainCheck))
		}
		chain = append(chain, middleware.Auth(cfg.Verifier, opts...))
	}
	chain = append(chain, middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleUIClient))
	if op == "CreateConnector" && cfg.Idempotency != nil {
		chain = append(chain, middleware.Idempotency(cfg.Idempotency))
	}
	return chain
}
