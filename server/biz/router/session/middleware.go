package session

import (
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	"github.com/LunaY77/ello/server/biz/mw"
)

// MiddlewareConfig holds optional security middlewares mounted on the public
// Session and Usage routes.
type MiddlewareConfig struct {
	Verifier    mw.TokenVerifier
	DrainCheck  mw.DrainChecker
	Idempotency mw.IdempotencyStore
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
			return []app.HandlerFunc{mw.Idempotency(cfg.Idempotency)}
		}
		return nil
	}
	var opts []mw.AuthOption
	if cfg.DrainCheck != nil {
		opts = append(opts, mw.WithDrainChecker(cfg.DrainCheck))
	}
	chain := []app.HandlerFunc{
		mw.Auth(cfg.Verifier, opts...),
		mw.RequireRole(mw.RoleLocalAdmin, mw.RoleUIClient),
	}
	if cfg.Idempotency != nil {
		chain = append(chain, mw.Idempotency(cfg.Idempotency))
	}
	return chain
}

func (cfg MiddlewareConfig) streamAuthMw() []app.HandlerFunc {
	if cfg.Verifier == nil {
		return nil
	}
	return []app.HandlerFunc{
		mw.Auth(cfg.Verifier, mw.WithStreamChannel("session")),
		mw.RequireRole(mw.RoleLocalAdmin, mw.RoleUIClient),
	}
}
