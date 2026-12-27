package peer

import (
	"net/http"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/adaptor"
	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/pkg/constants"
)

// WSTunnelHandler returns the Hertz WebSocket upgrade handler for
// GET /v1/peers/tunnel backed by adaptor.HertzHandler and gorilla/websocket.
func (h *Handler) WSTunnelHandler() app.HandlerFunc {
	upgrader := websocket.Upgrader{
		ReadBufferSize:  64 * 1024,
		WriteBufferSize: 64 * 1024,
		CheckOrigin:     func(*http.Request) bool { return true },
	}
	stdHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		if h == nil || h.svc == nil || h.svc.WSTunnelTransport() == nil {
			closePeerWS(conn, constants.WSCloseGoingAway, "Peer tunnel unavailable")
			return
		}
		if h.isDraining() {
			closePeerWS(conn, constants.WSCloseGoingAway, "Server draining")
			return
		}
		h.svc.WSTunnelTransport().ServeInboundWS(r.Context(), r, conn)
	})
	return adaptor.HertzHandler(stdHandler)
}

func closePeerWS(conn *websocket.Conn, code int, reason string) {
	msg := websocket.FormatCloseMessage(code, reason)
	_ = conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
	_ = conn.Close()
}
