package auth

import (
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	"github.com/LunaY77/ello/server/biz/middleware"
)

// MiddlewareConfig configures authentication, role enforcement, drain guard,
// and idempotency middlewares attached to control-plane routes.
type MiddlewareConfig struct {
	Verifier    middleware.TokenVerifier
	DrainCheck  middleware.DrainChecker
	Idempotency middleware.IdempotencyStore
}

// RegisterProtected mounts all 13 control-plane routes onto r with explicit
// dependency injection and per-route security middleware (no global state).
func RegisterProtected(r *server.Hertz, h ServiceHandler, cfg MiddlewareConfig) {
	RegisterWithMiddleware(r, h, cfg.routeMiddleware)
}

func (cfg MiddlewareConfig) routeMiddleware(op string) []app.HandlerFunc {
	switch op {
	case "ExchangePairingCode":
		if cfg.DrainCheck == nil {
			return nil
		}
		return []app.HandlerFunc{middleware.RequireWriteNotDraining(cfg.DrainCheck)}
	case "GetHealth", "IssueStreamTicket":
		return cfg.anyAuthMw()
	case "StreamEvents":
		return cfg.streamAuthMw()
	default:
		return cfg.controlPlaneAuthMw()
	}
}

func (cfg MiddlewareConfig) controlPlaneAuthMw() []app.HandlerFunc {
	if cfg.Verifier == nil {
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
	}
}
