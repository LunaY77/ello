package realtime

// CloseAllWS atomically marks the Hub as closing so any concurrent registerWS
// rejects immediately with closeCode, clears all active WebSocket registrations,
// and closes every active socket once through its serialized write lock.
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

	for _, entry := range targets {
		if entry != nil {
			_ = entry.writeClose(closeCode, reason)
		}
	}
	return len(targets)
}
