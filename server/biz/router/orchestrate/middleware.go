package orchestrate

import (
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/middleware"
)

// MiddlewareConfig configures authentication, control-plane RBAC, drain guard,
// and idempotency middleware for public Swarm and Workflow routes.
type MiddlewareConfig struct {
	Verifier    middleware.TokenVerifier
	DrainCheck  middleware.DrainChecker
	Idempotency middleware.IdempotencyStore
}

// RegisterProtected mounts all 10 public Orchestrate routes onto r with
// control-plane RBAC (local_admin and ui_client only) and per-operation
// idempotency replay protection on CreateWorkflow and RunWorkflow.
func RegisterProtected(r route.IRouter, h ServiceHandler, cfg MiddlewareConfig, extraMW ...app.HandlerFunc) {
	base := make([]app.HandlerFunc, 0, len(extraMW)+2)
	base = append(base, extraMW...)
	if cfg.Verifier != nil {
		var opts []middleware.AuthOption
		if cfg.DrainCheck != nil {
			opts = append(opts, middleware.WithDrainChecker(cfg.DrainCheck))
		}
		base = append(base, middleware.Auth(cfg.Verifier, opts...))
	}
	base = append(base, middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleUIClient))
	RegisterWithMiddleware(r, h, cfg.routeMiddleware, base...)
}

func (cfg MiddlewareConfig) routeMiddleware(op string) []app.HandlerFunc {
	if cfg.Idempotency == nil {
		return nil
	}
	if op == "CreateWorkflow" || op == "RunWorkflow" {
		return []app.HandlerFunc{middleware.Idempotency(cfg.Idempotency)}
	}
	return nil
}
