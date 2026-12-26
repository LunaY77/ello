package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	autoports "github.com/LunaY77/ello/server/biz/service/automation/ports"
	hbhub "github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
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

// browserRealtimeBridge publishes strongly-typed browser events onto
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
	if payload.BotID != nil && *payload.BotID != "" {
		scope["bot_id"] = *payload.BotID
	}
	if payload.SessionID != nil && *payload.SessionID != "" {
		scope["session_id"] = *payload.SessionID
	}
	if payload.ProjectID != nil && *payload.ProjectID != "" {
		scope["project_id"] = *payload.ProjectID
	}
	_ = b.hub.Bus().PublishNamed("browser.tab_updated", "browser", payload.BrowserTabID, op, nil, payload, scope, 0)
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

// browserHandoffSessionWaker bridges automation/ports.HandoffSessionWaker to
// session.Service so resuming a browser tab handoff wakes the linked session
// when it is currently idle.
type browserHandoffSessionWaker struct {
	db       *dal.DBPair
	sessions *sessionsvc.Service
}

var _ autoports.HandoffSessionWaker = (*browserHandoffSessionWaker)(nil)

// WakeIfIdle checks whether req.SessionID belongs to an active unpaused Bot
// and has no in-flight run, submitting an approval_resume turn to continue
// browser automation when idle.
func (w *browserHandoffSessionWaker) WakeIfIdle(
	ctx context.Context,
	req autoports.HandoffResumeWakeRequest,
) (bool, *string, error) {
	if w == nil || w.db == nil || w.sessions == nil || w.sessions.Scheduler() == nil {
		return false, nil, nil
	}
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		return false, nil, nil
	}
	sessRow, err := w.db.ReaderQuery.Session.WithContext(ctx).
		Where(w.db.ReaderQuery.Session.ID.Eq(sid)).
		First()
	if err != nil || sessRow == nil || sessRow.ArchivedAt != nil {
		return false, nil, nil
	}
	botRow, err := w.db.ReaderQuery.Bot.WithContext(ctx).
		Where(w.db.ReaderQuery.Bot.ID.Eq(sessRow.BotID)).
		First()
	if err != nil || botRow == nil || botRow.ArchivedAt != nil || botRow.Paused != 0 {
		return false, nil, nil
	}
	if w.sessions.Scheduler().ActiveRunID(sid) != nil {
		return false, nil, nil
	}
	r := w.db.ReaderQuery.Run
	activeCnt, err := r.WithContext(ctx).
		Where(
			r.SessionID.Eq(sid),
			r.Status.In(
				string(scheduler.RunStatusQueued),
				string(scheduler.RunStatusRunning),
				string(scheduler.RunStatusWaitingForUser),
				string(scheduler.RunStatusWaitingForPeer),
			),
		).
		Count()
	if err != nil || activeCnt > 0 {
		return false, nil, err
	}

	var b strings.Builder
	fmt.Fprintf(&b, "[System Receipt: Browser Handoff Resumed]\nHuman handoff completed on browser tab %s", req.BrowserTabID)
	if strings.TrimSpace(req.URL) != "" {
		fmt.Fprintf(&b, " (%s)", strings.TrimSpace(req.URL))
	}
	fmt.Fprintf(&b, ". Control has returned to agent (control_epoch=%d).", req.ControlEpoch)
	if req.Note != nil && strings.TrimSpace(*req.Note) != "" {
		fmt.Fprintf(&b, "\nOwner note: %s", strings.TrimSpace(*req.Note))
	}
	b.WriteString("\nContinue your browser automation on this tab.")

	subRes, err := w.sessions.Scheduler().SubmitMessage(
		ctx,
		sid,
		scheduler.RunInputItem{
			InputID:    fmt.Sprintf("browser_handoff_resume:%s:%d", req.BrowserTabID, req.ControlEpoch),
			Text:       b.String(),
			SourceKind: "browser_handoff_resume",
		},
		scheduler.DeliveryAuto,
		"approval_resume",
		nil,
	)
	if err != nil {
		return false, nil, err
	}
	if subRes.Disposition == scheduler.DispositionStarted && subRes.RunID != nil {
		return true, sse.CloneStringPtr(subRes.RunID), nil
	}
	return false, nil, nil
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

// browserConnectorSecretAdapter bridges automation/ports.SecretResolver to the
// encrypted connector secret store so browser fill/type actions can resolve
// SecretRef credentials at the execution boundary.
type browserConnectorSecretAdapter struct {
	bundle *domainBundle
}

var _ autoports.SecretResolver = (*browserConnectorSecretAdapter)(nil)

// Resolve decrypts ref through the active connector secret store.
func (a *browserConnectorSecretAdapter) Resolve(ctx context.Context, ref autoports.SecretRef) (string, error) {
	if a == nil || a.bundle == nil || a.bundle.connectorMgr == nil || a.bundle.connectorMgr.Secrets() == nil {
		return "", errno.ServiceUnavailable.WithMessage("Browser secret store is not configured.")
	}
	key := strings.TrimSpace(ref.SecretRef)
	if key == "" {
		return "", errno.ValidationError.WithMessage("secret_ref must not be empty.")
	}
	val, ok, err := a.bundle.connectorMgr.Secrets().Resolve(ctx, &key)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errno.ResourceNotFound.WithMessage(fmt.Sprintf("Secret %q was not found.", key))
	}
	return val, nil
}

func makeDynamicBrowserRootsProvider(pair *dal.DBPair, worktreesRoot string) func(ctx context.Context) []string {
	return func(ctx context.Context) []string {
		roots := make([]string, 0, 8)
		if trimmed := strings.TrimSpace(worktreesRoot); trimmed != "" {
			if resolved, err := filepath.EvalSymlinks(trimmed); err == nil && resolved != "" {
				roots = append(roots, resolved)
			}
			roots = append(roots, trimmed)
		}
		if pair == nil {
			return roots
		}
		p := pair.ReaderQuery.Project
		if projs, err := p.WithContext(ctx).Select(p.RootPath).Where(p.ArchivedAt.IsNull()).Find(); err == nil {
			for _, pr := range projs {
				if pr != nil && strings.TrimSpace(pr.RootPath) != "" {
					roots = append(roots, pr.RootPath)
				}
			}
		}
		w := pair.ReaderQuery.Worktree
		if wts, err := w.WithContext(ctx).Select(w.Path).Find(); err == nil {
			for _, wt := range wts {
				if wt != nil && strings.TrimSpace(wt.Path) != "" {
					roots = append(roots, wt.Path)
				}
			}
		}
		return roots
	}
}

func derefOptionalString(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}
