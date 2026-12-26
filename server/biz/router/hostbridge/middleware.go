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

// RegisterBridgeProtected mounts the generated HostBridge HTTP routes with
// declarative RBAC and scope policies alongside the WebSocket bridge handler
// at GET /v1/hosts/bridge.
func RegisterBridgeProtected(
	r route.IRouter,
	h BridgeHandler,
	cfg middleware.RouteMiddlewareConfig,
	extraMW ...app.HandlerFunc,
) {
	RegisterProtected(r, h, cfg, extraMW...)
	wsChain := make([]app.HandlerFunc, 0, len(extraMW)+1)
	wsChain = append(wsChain, extraMW...)
	wsChain = append(wsChain, h.WSBridgeHandler())
	r.GET("/v1/hosts/bridge", wsChain...)
}
