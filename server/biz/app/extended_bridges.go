package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/bytedance/gopkg/util/gopool"
	lru "github.com/hashicorp/golang-lru/v2"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	autoports "github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	hbhub "github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/workflow"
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
	b.WriteString("\nContinue your browser workflow on this tab.")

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

// connectorAuthModeAdapter bridges connector/core.AuthModeResolver to harness.Registry.
type connectorAuthModeAdapter struct {
	registry *harnesssvc.Registry
}

var _ core.AuthModeResolver = (*connectorAuthModeAdapter)(nil)

// ResolveAuthMode classifies native as api_key and personal CLI harnesses as
// personal_subscription for connector whitelist/ACL compliance enforcement.
func (a *connectorAuthModeAdapter) ResolveAuthMode(_ context.Context, harnessID string) (core.AuthMode, error) {
	norm := strings.ToLower(strings.TrimSpace(harnessID))
	if norm == "native" {
		return core.AuthModeAPIKey, nil
	}
	switch norm {
	case "agy", "antigravity", "claude", "codex":
		return core.AuthModePersonalSubscription, nil
	default:
		return core.AuthModeUnknown, nil
	}
}

const connectorSessionCacheCap = 4096

// connectorInboundWorkflowBridge dispatches validated connector inbound
// messages both to matching event workflows and to conversational Bot sessions
// (e.g. Feishu DM/group chat), delivering assistant replies back via Outbox.
type connectorInboundWorkflowBridge struct {
	db           *dal.DBPair
	engine       *workflow.Engine
	connectors   *core.Manager
	outbox       *core.Outbox
	sessions     *sessionsvc.Service
	authResolver core.AuthModeResolver
	drain        *DrainState

	mu                  sync.Mutex
	closed              bool
	nextWaiterID        uint64
	activeCancels       map[uint64]context.CancelFunc
	wg                  sync.WaitGroup
	inboundMsgToSession *lru.Cache[string, string]
	peerBotToSession    *lru.Cache[string, string]
}

var _ core.InboundSink = (*connectorInboundWorkflowBridge)(nil)

func newConnectorInboundWorkflowBridge(
	db *dal.DBPair,
	engine *workflow.Engine,
	connectors *core.Manager,
	outbox *core.Outbox,
	sessions *sessionsvc.Service,
	authResolver core.AuthModeResolver,
	drain *DrainState,
) *connectorInboundWorkflowBridge {
	msgCache, _ := lru.New[string, string](connectorSessionCacheCap)
	peerCache, _ := lru.New[string, string](connectorSessionCacheCap)
	return &connectorInboundWorkflowBridge{
		db:                  db,
		engine:              engine,
		connectors:          connectors,
		outbox:              outbox,
		sessions:            sessions,
		authResolver:        authResolver,
		drain:               drain,
		activeCancels:       make(map[uint64]context.CancelFunc),
		inboundMsgToSession: msgCache,
		peerBotToSession:    peerCache,
	}
}

// Close cancels and waits for any in-flight asynchronous reply deliveries.
func (b *connectorInboundWorkflowBridge) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	cancels := make([]context.CancelFunc, 0, len(b.activeCancels))
	for id, fn := range b.activeCancels {
		cancels = append(cancels, fn)
		delete(b.activeCancels, id)
	}
	b.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
	b.wg.Wait()
}

// HandleInbound triggers matching event workflows and routes authorized
// conversational messages (such as Feishu) to the resolved target Bot session.
func (b *connectorInboundWorkflowBridge) HandleInbound(ctx context.Context, msg core.InboundMessage) (core.InboundDispatchResult, error) {
	res := core.InboundDispatchResult{
		Action:      "accepted",
		ConnectorID: msg.ConnectorID,
		PeerID:      msg.PeerID,
	}
	if b == nil {
		return res, nil
	}
	if b.engine != nil {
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
	}

	routedBotID, routedSessionID, routed, routeErr := b.routeInboundChatMessage(ctx, msg)
	if routeErr != nil {
		return res, routeErr
	}
	if routed {
		res.Action = "routed_session"
		res.BotID = &routedBotID
		res.SessionID = &routedSessionID
	}
	return res, nil
}

func (b *connectorInboundWorkflowBridge) routeInboundChatMessage(
	ctx context.Context,
	msg core.InboundMessage,
) (botID, sessionID string, routed bool, err error) {
	if b.db == nil || b.sessions == nil || b.sessions.Scheduler() == nil || b.connectors == nil {
		return "", "", false, nil
	}
	if b.drain != nil && b.drain.IsDraining() {
		return "", "", false, nil
	}
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return "", "", false, nil
	}

	connRow, err := b.db.ReaderQuery.Connector.WithContext(ctx).
		Where(b.db.ReaderQuery.Connector.ID.Eq(msg.ConnectorID)).
		First()
	if err != nil || connRow == nil || connRow.Enabled == 0 || strings.EqualFold(connRow.Kind, "github") {
		return "", "", false, nil
	}

	aclRows, err := b.db.ReaderQuery.ConnectorBotACL.WithContext(ctx).
		Where(b.db.ReaderQuery.ConnectorBotACL.ConnectorID.Eq(connRow.ID)).
		Find()
	if err != nil || len(aclRows) == 0 {
		return "", "", false, err
	}
	allowedIDs := make([]string, len(aclRows))
	for i, r := range aclRows {
		allowedIDs[i] = r.BotID
	}
	botQ := b.db.ReaderQuery.Bot
	allowedBots, err := botQ.WithContext(ctx).
		Where(
			botQ.ID.In(allowedIDs...),
			botQ.Enabled.Neq(0),
			botQ.Paused.Eq(0),
			botQ.ArchivedAt.IsNull(),
		).
		Find()
	if err != nil || len(allowedBots) == 0 {
		return "", "", false, err
	}
	botsByID := make(map[string]*model.Bot, len(allowedBots))
	for _, bot := range allowedBots {
		botsByID[bot.ID] = bot
	}

	targetBot, quotedSID := b.resolveTargetBotAndQuotedSession(ctx, connRow, msg, allowedBots, botsByID)
	if targetBot == nil {
		return "", "", false, nil
	}

	whitelist, err := b.db.ReaderQuery.ConnectorWhitelist.WithContext(ctx).
		Where(b.db.ReaderQuery.ConnectorWhitelist.ConnectorID.Eq(connRow.ID)).
		Find()
	if err != nil {
		return "", "", false, err
	}
	peerKind := resolveInboundPeerKind(msg, whitelist)
	if cErr := core.EnforceInboundRoutingCompliance(
		ctx, targetBot, msg.PeerID, peerKind, json.RawMessage(connRow.ConfigJSON), whitelist, b.authResolver,
	); cErr != nil {
		return "", "", false, cErr
	}

	sessID, err := b.resolveOrCreateConnectorSession(ctx, connRow, msg, targetBot, quotedSID)
	if err != nil {
		return "", "", false, err
	}
	b.recordSessionMapping(connRow.ID, msg.PeerID, targetBot.ID, msg.MessageID, sessID)

	var sub *sse.Subscription
	if b.sessions.Bus() != nil && !b.sessions.Bus().IsClosed() {
		sub, _ = b.sessions.Bus().Subscribe(sessID, "")
	}
	inputID := fmt.Sprintf("conn:%s:%s", connRow.ID, firstNonEmptyStr(strings.TrimSpace(msg.MessageID), b.db.NowISO()))
	subRes, err := b.sessions.Scheduler().SubmitMessage(
		ctx,
		sessID,
		scheduler.RunInputItem{
			InputID:    inputID,
			Text:       text,
			SourceKind: "connector",
		},
		scheduler.DeliveryAuto,
		"connector",
		nil,
	)
	if err != nil {
		if sub != nil {
			sub.Close()
		}
		return "", "", false, err
	}

	b.spawnOutboundReplyWaiter(ctx, connRow.ID, msg, peerKind, sessID, subRes, sub)
	return targetBot.ID, sessID, true, nil
}

func (b *connectorInboundWorkflowBridge) resolveTargetBotAndQuotedSession(
	ctx context.Context,
	connRow *model.Connector,
	msg core.InboundMessage,
	allowedBots []*model.Bot,
	botsByID map[string]*model.Bot,
) (*model.Bot, string) {
	if msg.ReplyToID != nil && strings.TrimSpace(*msg.ReplyToID) != "" {
		replyID := strings.TrimSpace(*msg.ReplyToID)
		if sid := b.lookupSessionForExternalMessage(ctx, connRow.ID, msg.PeerID, replyID); sid != "" {
			s := b.db.ReaderQuery.Session
			if sessRow, err := s.WithContext(ctx).Where(s.ID.Eq(sid)).First(); err == nil && sessRow != nil && sessRow.ArchivedAt == nil {
				if bot, ok := botsByID[sessRow.BotID]; ok {
					return bot, sessRow.ID
				}
			}
		}
	}

	if mentioned := matchMentionedAllowedBot(msg.Text, allowedBots); mentioned != nil {
		return mentioned, ""
	}

	if connRow.DefaultBotID != nil && strings.TrimSpace(*connRow.DefaultBotID) != "" {
		if bot, ok := botsByID[strings.TrimSpace(*connRow.DefaultBotID)]; ok {
			return bot, ""
		}
	}
	return nil, ""
}

func externalMessageCacheKey(connectorID, peerID, externalMsgID string) string {
	return strings.TrimSpace(connectorID) + "\x00" + strings.TrimSpace(peerID) + "\x00" + strings.TrimSpace(externalMsgID)
}

func peerBotCacheKey(connectorID, peerID, botID string) string {
	return strings.TrimSpace(connectorID) + "\x00" + strings.TrimSpace(peerID) + "\x00" + strings.TrimSpace(botID)
}

// RecordExternalMessageSession caches the (connectorID, peerID, externalMsgID) -> sessionID
// association as soon as an outbound message receives an external ID so rapid quoted replies
// resolve to the right conversation without racing SQLite outbox persistence.
func (b *connectorInboundWorkflowBridge) RecordExternalMessageSession(connectorID, peerID, sessionID, externalMsgID string) {
	if b == nil {
		return
	}
	b.recordSessionMapping(connectorID, peerID, "", externalMsgID, sessionID)
}

func (b *connectorInboundWorkflowBridge) lookupSessionForExternalMessage(ctx context.Context, connectorID, peerID, externalMsgID string) string {
	cleanPeer := strings.TrimSpace(peerID)
	cleanExtID := strings.TrimSpace(externalMsgID)
	if cleanExtID == "" {
		return ""
	}
	cacheKey := externalMessageCacheKey(connectorID, cleanPeer, cleanExtID)
	b.mu.Lock()
	var cached string
	if b.inboundMsgToSession != nil {
		cached, _ = b.inboundMsgToSession.Get(cacheKey)
	}
	b.mu.Unlock()
	if cached != "" {
		return cached
	}
	o := b.db.ReaderQuery.OutboxItem
	items, err := o.WithContext(ctx).
		Where(o.ConnectorID.Eq(connectorID), o.PeerID.Eq(cleanPeer), o.SessionID.IsNotNull()).
		Order(o.CreatedAt.Desc(), o.ID.Desc()).
		Limit(100).
		Find()
	if err != nil {
		return ""
	}
	for _, item := range items {
		if item.SessionID == nil || strings.TrimSpace(*item.SessionID) == "" {
			continue
		}
		var payload struct {
			ExternalIDs []string `json:"external_ids"`
			ReplyTo     *string  `json:"reply_to"`
		}
		if uErr := json.Unmarshal([]byte(item.PayloadJSON), &payload); uErr != nil {
			continue
		}
		if payload.ReplyTo != nil && strings.TrimSpace(*payload.ReplyTo) == cleanExtID {
			sid := strings.TrimSpace(*item.SessionID)
			b.recordSessionMapping(connectorID, cleanPeer, "", cleanExtID, sid)
			return sid
		}
		if slices.Contains(payload.ExternalIDs, cleanExtID) {
			sid := strings.TrimSpace(*item.SessionID)
			b.recordSessionMapping(connectorID, cleanPeer, "", cleanExtID, sid)
			return sid
		}
	}
	return ""
}

// matchMentionedAllowedBot resolves an @Bot mention in text using UTF-8 rune
// boundaries: email-like tokens (e.g. alice@work327) are rejected by inspecting
// the rune preceding '@', while CJK punctuation and text immediately after the
// bot name (e.g. "@Work327，你好" or "@Work327：查一下PR") cleanly terminate the
// handle.
func matchMentionedAllowedBot(text string, allowedBots []*model.Bot) *model.Bot {
	if !strings.Contains(text, "@") || len(allowedBots) == 0 {
		return nil
	}
	sorted := make([]*model.Bot, len(allowedBots))
	copy(sorted, allowedBots)
	slices.SortFunc(sorted, func(a, b *model.Bot) int {
		return cmp.Compare(len(b.Name), len(a.Name))
	})
	lowerText := strings.ToLower(text)
	for _, bot := range sorted {
		for _, cand := range []string{strings.TrimSpace(bot.Name), strings.TrimSpace(bot.NameKey)} {
			clean := strings.ToLower(strings.TrimPrefix(cand, "@"))
			if clean == "" {
				continue
			}
			token := "@" + clean
			idx := strings.Index(lowerText, token)
			for idx >= 0 {
				end := idx + len(token)
				validPrefix := true
				if idx > 0 {
					prevRune, _ := utf8.DecodeLastRuneInString(lowerText[:idx])
					validPrefix = !isBotMentionEmailPrefixChar(prevRune)
				}
				validSuffix := true
				if end < len(lowerText) {
					nextRune, _ := utf8.DecodeRuneInString(lowerText[end:])
					validSuffix = !isBotHandleContinuation(nextRune)
				}
				if validPrefix && validSuffix {
					return bot
				}
				nextRel := strings.Index(lowerText[end:], token)
				if nextRel < 0 {
					break
				}
				idx = end + nextRel
			}
		}
	}
	return nil
}

func isBotMentionEmailPrefixChar(r rune) bool {
	return (r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') ||
		r == '_' || r == '.' || r == '-' || r == '+'
}

func isBotHandleContinuation(r rune) bool {
	return (r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') ||
		r == '-' || r == '_'
}

func resolveInboundPeerKind(msg core.InboundMessage, whitelist []*model.ConnectorWhitelist) core.PeerKind {
	if strings.EqualFold(strings.TrimSpace(msg.Metadata["peer_kind"]), string(core.PeerKindGroup)) {
		return core.PeerKindGroup
	}
	for _, w := range whitelist {
		if w.PeerID == msg.PeerID && w.PeerKind == string(core.PeerKindGroup) {
			return core.PeerKindGroup
		}
	}
	return core.PeerKindDM
}

func connectorConversationTitle(kind, connectorID, peerID string) string {
	label := strings.ToUpper(strings.TrimSpace(kind))
	if label == "" {
		label = "CONNECTOR"
	}
	return fmt.Sprintf("%s: %s (%s)", label, strings.TrimSpace(peerID), strings.TrimSpace(connectorID))
}

func (b *connectorInboundWorkflowBridge) resolveOrCreateConnectorSession(
	ctx context.Context,
	connRow *model.Connector,
	msg core.InboundMessage,
	targetBot *model.Bot,
	quotedSID string,
) (string, error) {
	if quotedSID != "" {
		return quotedSID, nil
	}
	peerKey := peerBotCacheKey(connRow.ID, msg.PeerID, targetBot.ID)
	b.mu.Lock()
	var cachedSID string
	if b.peerBotToSession != nil {
		cachedSID, _ = b.peerBotToSession.Get(peerKey)
	}
	b.mu.Unlock()
	s := b.db.ReaderQuery.Session
	if cachedSID != "" {
		if row, err := s.WithContext(ctx).Where(s.ID.Eq(cachedSID)).First(); err == nil && row != nil && row.ArchivedAt == nil && row.BotID == targetBot.ID {
			return row.ID, nil
		}
	}
	title := connectorConversationTitle(connRow.Kind, connRow.ID, msg.PeerID)
	if existing, err := s.WithContext(ctx).
		Where(s.BotID.Eq(targetBot.ID), s.Title.Eq(title), s.ArchivedAt.IsNull()).
		Order(s.UpdatedAt.Desc(), s.ID.Desc()).
		First(); err == nil && existing != nil {
		return existing.ID, nil
	}
	hid := sse.NormalizeHarnessID(targetBot.DefaultHarnessID)
	created, err := b.sessions.CreateSession(ctx, sessionsvc.CreateRequest{
		BotID:     targetBot.ID,
		HarnessID: &hid,
		Title:     title,
	}, "")
	if err != nil {
		return "", err
	}
	return created.ID, nil
}

func (b *connectorInboundWorkflowBridge) recordSessionMapping(connectorID, peerID, botID, messageID, sessionID string) {
	cleanSID := strings.TrimSpace(sessionID)
	if cleanSID == "" {
		return
	}
	b.mu.Lock()
	if cleanBot := strings.TrimSpace(botID); cleanBot != "" && b.peerBotToSession != nil {
		b.peerBotToSession.Add(peerBotCacheKey(connectorID, peerID, cleanBot), cleanSID)
	}
	if cleanMsg := strings.TrimSpace(messageID); cleanMsg != "" && b.inboundMsgToSession != nil {
		b.inboundMsgToSession.Add(externalMessageCacheKey(connectorID, peerID, cleanMsg), cleanSID)
	}
	b.mu.Unlock()
}

func (b *connectorInboundWorkflowBridge) spawnOutboundReplyWaiter(
	ctx context.Context,
	connectorID string,
	msg core.InboundMessage,
	peerKind core.PeerKind,
	sessionID string,
	subRes scheduler.RunSubmissionResult,
	sub *sse.Subscription,
) {
	if b.outbox == nil {
		if sub != nil {
			sub.Close()
		}
		return
	}
	waitCtx, cancelWait := context.WithCancel(context.WithoutCancel(ctx))
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		cancelWait()
		if sub != nil {
			sub.Close()
		}
		return
	}
	b.nextWaiterID++
	waiterID := b.nextWaiterID
	b.activeCancels[waiterID] = cancelWait
	b.wg.Add(1)
	b.mu.Unlock()

	gopool.CtxGo(waitCtx, func() {
		defer b.wg.Done()
		defer func() {
			cancelWait()
			b.mu.Lock()
			delete(b.activeCancels, waiterID)
			b.mu.Unlock()
		}()
		if sub != nil {
			defer sub.Close()
		}
		finalRun, replyText, waitErr := awaitSubmittedTurnCompletion(waitCtx, b.db, b.sessions, sessionID, subRes, sub)
		if waitErr != nil || strings.TrimSpace(replyText) == "" {
			return
		}
		var runIDPtr *string
		runKey := "turn"
		if finalRun != nil && strings.TrimSpace(finalRun.ID) != "" {
			rCopy := strings.TrimSpace(finalRun.ID)
			runIDPtr = &rCopy
			runKey = rCopy
		}
		var replyToPtr *string
		msgKey := strings.TrimSpace(msg.MessageID)
		if msgKey != "" {
			replyToPtr = &msgKey
		} else {
			msgKey = runKey
		}
		item, enqErr := b.outbox.Enqueue(waitCtx, core.OutboxEnqueueInput{
			ConnectorID: connectorID,
			PeerID:      msg.PeerID,
			Text:        replyText,
			IdemKey:     fmt.Sprintf("connector_reply:%s:%s:%s", connectorID, msgKey, runKey),
			Kind:        core.OutboxKindReply,
			ReplyTo:     replyToPtr,
			SessionID:   &sessionID,
			RunID:       runIDPtr,
			Metadata: map[string]string{
				"peer_kind":          string(peerKind),
				"inbound_message_id": msgKey,
			},
		})
		if enqErr != nil {
			slog.Warn("connector reply enqueue failed", "connector_id", connectorID, "session_id", sessionID, "err", enqErr)
			return
		}
		if res, delivErr := b.outbox.DeliverItem(waitCtx, item.ID); delivErr != nil {
			slog.Warn("connector reply immediate delivery deferred to retry worker",
				"connector_id", connectorID, "outbox_id", item.ID, "err", delivErr)
		} else {
			for _, extID := range res.ExternalIDs {
				b.recordSessionMapping(connectorID, msg.PeerID, "", extID, sessionID)
			}
		}
	})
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
	norm := strings.ToLower(strings.TrimSpace(harnessID))
	if norm == "native" {
		return ports.AuthModeAPIKey, nil
	}
	switch norm {
	case "agy", "antigravity", "claude", "codex":
		return ports.AuthModeSubscription, nil
	default:
		return ports.AuthModeUnknown, nil
	}
}
