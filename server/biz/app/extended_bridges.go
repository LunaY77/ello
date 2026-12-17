package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/LunaY77/ello/server/biz/handler/realtime"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	hbhub "github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/workflow"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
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

// browserRealtimeBridge publishes strongly-typed browser and design events onto
// Global SSE and Session SSE streams.
type browserRealtimeBridge struct {
	hub     *realtime.Hub
	sessBus *sse.EventBus
}

var _ browser.RealtimePublisher = (*browserRealtimeBridge)(nil)

// PublishBrowserTabUpdated broadcasts a browser.tab_updated event on Global SSE.
func (b *browserRealtimeBridge) PublishBrowserTabUpdated(_ context.Context, op string, payload browser.TabUpdatedEvent) {
	if b == nil || b.hub == nil || b.hub.Bus() == nil {
		return
	}
	scope := map[string]string{"browser_tab_id": payload.BrowserTabID}
	if payload.SessionID != nil && *payload.SessionID != "" {
		scope["session_id"] = *payload.SessionID
	}
	if payload.ProjectID != nil && *payload.ProjectID != "" {
		scope["project_id"] = *payload.ProjectID
	}
	_ = b.hub.Bus().PublishNamed("browser.tab_updated", "browser", payload.BrowserTabID, op, nil, payload, scope, 0)
}

// PublishDesignAnnotationsChanged broadcasts a design.annotations_changed event on Global SSE.
func (b *browserRealtimeBridge) PublishDesignAnnotationsChanged(_ context.Context, op string, payload browser.DesignAnnotationsChangedEvent) {
	if b == nil || b.hub == nil || b.hub.Bus() == nil {
		return
	}
	rev := payload.Revision
	scope := map[string]string{"session_id": payload.SessionID}
	if payload.BrowserTabID != nil && *payload.BrowserTabID != "" {
		scope["browser_tab_id"] = *payload.BrowserTabID
	}
	_ = b.hub.Bus().PublishNamed("design.annotations_changed", "design", payload.AnnotationID, op, &rev, payload, scope, 0)
}

// PublishBrowserAgentCursor broadcasts a browser.agent_cursor frame on Session SSE.
func (b *browserRealtimeBridge) PublishBrowserAgentCursor(
	_ context.Context,
	sessionID string,
	harness sse.HarnessID,
	runID *string,
	payload browser.AgentCursorEvent,
) {
	if b == nil || b.sessBus == nil || b.sessBus.IsClosed() || strings.TrimSpace(sessionID) == "" {
		return
	}
	_, _ = b.sessBus.Publish(sessionID, sse.EventBrowserAgentCursor, sse.NormalizeHarnessID(string(harness)), runID, payload)
}

// PublishBrowserHandoffRequired broadcasts a browser.handoff_required frame on Session SSE.
func (b *browserRealtimeBridge) PublishBrowserHandoffRequired(
	_ context.Context,
	sessionID string,
	harness sse.HarnessID,
	runID *string,
	payload browser.HandoffRequiredEvent,
) {
	if b == nil || b.sessBus == nil || b.sessBus.IsClosed() || strings.TrimSpace(sessionID) == "" {
		return
	}
	_, _ = b.sessBus.Publish(sessionID, sse.EventBrowserHandoffRequired, sse.NormalizeHarnessID(string(harness)), runID, payload)
}

// connectorInboundWorkflowBridge forwards validated connector inbound messages
// into WorkflowEngine event triggers.
type connectorInboundWorkflowBridge struct {
	engine *workflow.Engine
}

var _ core.InboundSink = (*connectorInboundWorkflowBridge)(nil)

// HandleInbound triggers matching event workflows when an external connector
// receives an authorized inbound message.
func (b *connectorInboundWorkflowBridge) HandleInbound(ctx context.Context, msg core.InboundMessage) (core.InboundDispatchResult, error) {
	res := core.InboundDispatchResult{
		Action:      "accepted",
		ConnectorID: msg.ConnectorID,
		PeerID:      msg.PeerID,
	}
	if b == nil || b.engine == nil {
		return res, nil
	}
	eventName := "connector.message"
	if kind := strings.ToLower(strings.TrimSpace(msg.Metadata["kind"])); kind != "" {
		eventName = "connector." + kind + ".message"
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return res, err
	}
	if _, err := b.engine.TriggerEvent(ctx, eventName, raw); err != nil && !errors.Is(err, errno.ServerDraining) {
		return res, err
	}
	return res, nil
}

// harnessAuthModeAdapter resolves harness authentication modes for workflow
// compliance checks without coupling orchestrate directly to harness.Registry.
type harnessAuthModeAdapter struct {
	registry *harnesssvc.Registry
}

var _ ports.AuthModeResolver = (*harnessAuthModeAdapter)(nil)

// ResolveAuthMode returns the authentication mode for harnessID.
func (a *harnessAuthModeAdapter) ResolveAuthMode(_ context.Context, harnessID string) (ports.AuthMode, error) {
	if a == nil || a.registry == nil {
		return ports.AuthModeUnknown, nil
	}
	if strings.EqualFold(strings.TrimSpace(harnessID), "native") {
		return ports.AuthModeAPIKey, nil
	}
	return ports.AuthModeUnknown, nil
}
