package session

import (
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	"github.com/LunaY77/ello/server/biz/middleware"
)

// MiddlewareConfig holds optional security middlewares mounted on the public
// Session and Usage routes.
type MiddlewareConfig struct {
	Verifier    middleware.TokenVerifier
	DrainCheck  middleware.DrainChecker
	Idempotency middleware.IdempotencyStore
}

// RegisterProtected mounts all 27 Session and Usage routes onto r with explicit
// dependency injection and per-route security middleware (no global state).
func RegisterProtected(r *server.Hertz, h ServiceHandler, cfg MiddlewareConfig) {
	RegisterWithMiddleware(r, h, cfg.routeMiddleware)
}

func (cfg MiddlewareConfig) routeMiddleware(op string) []app.HandlerFunc {
	if op == "StreamSession" {
		return cfg.streamAuthMw()
	}
	return cfg.controlPlaneAuthMw()
}

func (cfg MiddlewareConfig) controlPlaneAuthMw() []app.HandlerFunc {
	if cfg.Verifier == nil {
		if cfg.Idempotency != nil {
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
		middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleUIClient),
	}
	if cfg.Idempotency != nil {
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
	}
}
