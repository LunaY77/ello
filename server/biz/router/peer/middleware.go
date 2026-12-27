package peer

import (
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/middleware"
)

// TunnelServiceHandler extends the generated HTTP ServiceHandler with the
// full-duplex WebSocket peer tunnel upgrade handler at GET /v1/peers/tunnel.
type TunnelServiceHandler interface {
	ServiceHandler
	WSTunnelHandler() app.HandlerFunc
}

// RegisterPeerProtected mounts the generated PeerService HTTP routes with
// declarative RBAC and scope policies alongside the WebSocket peer tunnel
// handler at GET /v1/peers/tunnel.
func RegisterPeerProtected(
	r route.IRouter,
	h TunnelServiceHandler,
	cfg middleware.RouteMiddlewareConfig,
	extraMW ...app.HandlerFunc,
) {
	RegisterProtected(r, h, cfg, extraMW...)
	wsChain := make([]app.HandlerFunc, 0, len(extraMW)+1)
	wsChain = append(wsChain, extraMW...)
	wsChain = append(wsChain, h.WSTunnelHandler())
	r.GET("/v1/peers/tunnel", wsChain...)
}
