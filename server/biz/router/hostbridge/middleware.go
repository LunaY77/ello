package hostbridge

import (
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/middleware"
)

// BridgeHandler extends the generated HTTP ServiceHandler with the WebSocket
// upgrade handler mounted at GET /v1/hosts/bridge.
type BridgeHandler interface {
	ServiceHandler
	WSBridgeHandler() app.HandlerFunc
}

// MiddlewareConfig configures authentication and drain enforcement for the
// HostBridge HTTP routes.
type MiddlewareConfig struct {
	Verifier   middleware.TokenVerifier
	DrainCheck middleware.DrainChecker
}

// RegisterProtected mounts the generated HostBridge HTTP routes with per-route
// RBAC and Scope enforcement (ListHosts restricted to control-plane roles,
// UploadArtifact permitting execution nodes and local_admin with host:artifact_upload)
// alongside the WebSocket bridge handler at /v1/hosts/bridge.
func RegisterProtected(r route.IRouter, h BridgeHandler, cfg MiddlewareConfig, extraMW ...app.HandlerFunc) {
	RegisterWithMiddleware(r, h, cfg.routeMiddleware, extraMW...)
	wsChain := make([]app.HandlerFunc, 0, len(extraMW)+1)
	wsChain = append(wsChain, extraMW...)
	wsChain = append(wsChain, h.WSBridgeHandler())
	r.GET("/v1/hosts/bridge", wsChain...)
}

func (cfg MiddlewareConfig) routeMiddleware(op string) []app.HandlerFunc {
	if cfg.Verifier == nil {
		return nil
	}
	var opts []middleware.AuthOption
	if cfg.DrainCheck != nil {
		opts = append(opts, middleware.WithDrainChecker(cfg.DrainCheck))
	}
	chain := []app.HandlerFunc{middleware.Auth(cfg.Verifier, opts...)}
	if op == "ListHosts" {
		chain = append(
			chain,
			middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleUIClient),
			middleware.RequireScope(middleware.ScopeAPIRead),
		)
		return chain
	}
	chain = append(
		chain,
		middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleExecutionNode),
		middleware.RequireScope(middleware.ScopeHostArtifactUpload),
	)
	return chain
}
