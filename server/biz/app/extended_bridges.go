package app

import (
	"strings"

	"github.com/LunaY77/ello/server/biz/handler/realtime"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	hbhub "github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

// hostBridgeEventPublisher routes ephemeral host lifecycle updates onto the
// Global SSE bus and streaming remote execution chunks onto the Session SSE bus.
type hostBridgeEventPublisher struct {
	hub     *realtime.Hub
	sessBus *sse.EventBus
}

var _ hbhub.EventPublisher = (*hostBridgeEventPublisher)(nil)

// PublishHostDelta broadcasts an in-memory host_bridge lifecycle delta onto the
// Global SSE event bus without touching SQLite change_events.
func (p *hostBridgeEventPublisher) PublishHostDelta(op string, info protocol.HostInfo, payload hbhub.HostEventPayload) {
	if p == nil || p.hub == nil || p.hub.Bus() == nil {
		return
	}
	rev := info.LeaseEpoch
	scope := map[string]string{"host_id": info.HostID}
	if info.DeviceID != "" {
		scope["device_id"] = info.DeviceID
	}
	_ = p.hub.Bus().PublishNamed("host_bridge.changed", "host_bridge", info.HostID, op, &rev, payload, scope, 0)
}

// PublishToolDelta forwards a redacted remote execution chunk onto Session SSE.
func (p *hostBridgeEventPublisher) PublishToolDelta(ev hbhub.ToolDeltaEvent) {
	if p == nil || p.sessBus == nil || p.sessBus.IsClosed() || strings.TrimSpace(ev.SessionID) == "" {
		return
	}
	var runPtr *string
	if trimmed := strings.TrimSpace(ev.RunID); trimmed != "" {
		runPtr = &trimmed
	}
	_, _ = p.sessBus.Publish(
		ev.SessionID, sse.EventToolDelta, sse.NormalizeHarnessID(ev.Harness), runPtr,
		ev,
	)
}

// onlineHostBridgeAdapter bridges hostbridge.Bridge to auth.OnlineHostProvider
// so GET /v1/health, GET /v1/bootstrap, and GET /v1/devices report live online
// execution hosts and their advertised capabilities.
type onlineHostBridgeAdapter struct {
	bridge *hbhub.Bridge
}

var _ authsvc.OnlineHostProvider = (*onlineHostBridgeAdapter)(nil)

// ListOnlineHosts returns all currently connected and non-expired execution hosts.
func (a *onlineHostBridgeAdapter) ListOnlineHosts() []authsvc.OnlineHostInfo {
	if a == nil || a.bridge == nil || a.bridge.Registry() == nil {
		return nil
	}
	hosts := a.bridge.Registry().ListHosts("", true)
	out := make([]authsvc.OnlineHostInfo, 0, len(hosts))
	for _, h := range hosts {
		caps := make([]string, len(h.Capabilities))
		for i, c := range h.Capabilities {
			caps[i] = string(c)
		}
		out = append(out, authsvc.OnlineHostInfo{
			HostID:       h.HostID,
			DeviceID:     h.DeviceID,
			Capabilities: caps,
		})
	}
	return out
}

func derefOptionalString(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}
