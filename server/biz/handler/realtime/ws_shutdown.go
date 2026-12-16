package realtime

import (
	"time"

	"github.com/gorilla/websocket"
)

// CloseAllWS atomically marks the Hub as closing so any concurrent registerWS
// rejects immediately with closeCode, clears all active WebSocket registrations,
// and closes every active socket once without polling.
func (h *Hub) CloseAllWS(closeCode int, reason string) int {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	h.wsClosing = true
	targets := make([]*wsEntry, 0, len(h.wsConns))
	for _, entry := range h.wsConns {
		targets = append(targets, entry)
	}
	clear(h.wsConns)
	clear(h.wsByDev)
	h.mu.Unlock()

	msg := websocket.FormatCloseMessage(closeCode, reason)
	for _, entry := range targets {
		if entry != nil && entry.conn != nil {
			_ = entry.conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
			_ = entry.conn.Close()
		}
	}
	return len(targets)
}
