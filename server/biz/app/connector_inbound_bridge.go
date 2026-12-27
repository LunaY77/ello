package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/bytedance/gopkg/util/gopool"
	lru "github.com/hashicorp/golang-lru/v2"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/automation"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const connectorSessionCacheCap = 4096

// connectorInboundAutomationBridge dispatches validated connector inbound
// messages both to matching event automations and to conversational Bot sessions
// (e.g. Feishu DM/group chat), delivering assistant replies back via Outbox.
type connectorInboundAutomationBridge struct {
	db           *dal.DBPair
	engine       *automation.Engine
	connectors   *core.Manager
	outbox       *core.Outbox
	sessions     *sessionsvc.Service
	authResolver core.AuthModeResolver
	drain        *DrainState

	mu                  sync.Mutex
	closed              bool
	nextWaiterID        uint64
	activeCancels       map[uint64]context.CancelFunc
	watchedRuns         map[string]struct{}
	wg                  sync.WaitGroup
	inboundMsgToSession *lru.Cache[string, string]
	peerBotToSession    *lru.Cache[string, string]

	needsYouMu sync.RWMutex
	needsYou   *connectorNeedsYouCoordinator
}

var _ core.InboundSink = (*connectorInboundAutomationBridge)(nil)

func newConnectorInboundAutomationBridge(
	db *dal.DBPair,
	engine *automation.Engine,
	connectors *core.Manager,
	outbox *core.Outbox,
	sessions *sessionsvc.Service,
	authResolver core.AuthModeResolver,
	drain *DrainState,
) *connectorInboundAutomationBridge {
	msgCache, _ := lru.New[string, string](connectorSessionCacheCap)
	peerCache, _ := lru.New[string, string](connectorSessionCacheCap)
	return &connectorInboundAutomationBridge{
		db:                  db,
		engine:              engine,
		connectors:          connectors,
		outbox:              outbox,
		sessions:            sessions,
		authResolver:        authResolver,
		drain:               drain,
		activeCancels:       make(map[uint64]context.CancelFunc),
		watchedRuns:         make(map[string]struct{}),
		inboundMsgToSession: msgCache,
		peerBotToSession:    peerCache,
	}
}

func (b *connectorInboundAutomationBridge) setNeedsYouCoordinator(c *connectorNeedsYouCoordinator) {
	if b == nil {
		return
	}
	b.needsYouMu.Lock()
	b.needsYou = c
	b.needsYouMu.Unlock()
}

func (b *connectorInboundAutomationBridge) getNeedsYouCoordinator() *connectorNeedsYouCoordinator {
	if b == nil {
		return nil
	}
	b.needsYouMu.RLock()
	c := b.needsYou
	b.needsYouMu.RUnlock()
	return c
}

// Close cancels and waits for any in-flight asynchronous reply deliveries.
func (b *connectorInboundAutomationBridge) Close() {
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

// HandleInbound triggers matching event automations and routes authorized
// conversational messages (such as Feishu) to the resolved target Bot session.
func (b *connectorInboundAutomationBridge) HandleInbound(ctx context.Context, msg core.InboundMessage) (core.InboundDispatchResult, error) {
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
		if _, err := b.engine.TriggerEvent(ctx, eventName, raw); err != nil && !errors.Is(err, errno.ServiceUnavailable) {
			return res, err
		}
	}

	routedBotID, routedSessionID, action, routed, routeErr := b.routeInboundChatMessage(ctx, msg)
	if routeErr != nil {
		return res, routeErr
	}
	if routed {
		if action == "" {
			action = "routed_session"
		}
		res.Action = action
		if routedBotID != "" {
			res.BotID = &routedBotID
		}
		if routedSessionID != "" {
			res.SessionID = &routedSessionID
		}
	}
	return res, nil
}

func (b *connectorInboundAutomationBridge) routeInboundChatMessage(
	ctx context.Context,
	msg core.InboundMessage,
) (botID, sessionID, action string, routed bool, err error) {
	if b.db == nil || b.sessions == nil || b.sessions.Scheduler() == nil || b.connectors == nil {
		return "", "", "", false, nil
	}
	if b.drain != nil && b.drain.IsDraining() {
		return "", "", "", false, nil
	}
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return "", "", "", false, nil
	}

	connRow, err := b.db.ReaderQuery.Connector.WithContext(ctx).
		Where(b.db.ReaderQuery.Connector.ID.Eq(msg.ConnectorID)).
		First()
	if err != nil || connRow == nil || connRow.Enabled == 0 || strings.EqualFold(connRow.Kind, "github") {
		return "", "", "", false, nil
	}

	aclRows, err := b.db.ReaderQuery.ConnectorBotACL.WithContext(ctx).
		Where(b.db.ReaderQuery.ConnectorBotACL.ConnectorID.Eq(connRow.ID)).
		Find()
	if err != nil || len(aclRows) == 0 {
		return "", "", "", false, err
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
		return "", "", "", false, err
	}
	botsByID := make(map[string]*model.Bot, len(allowedBots))
	for _, bot := range allowedBots {
		botsByID[bot.ID] = bot
	}

	whitelist, err := b.db.ReaderQuery.ConnectorWhitelist.WithContext(ctx).
		Where(b.db.ReaderQuery.ConnectorWhitelist.ConnectorID.Eq(connRow.ID)).
		Find()
	if err != nil {
		return "", "", "", false, err
	}
	if !isInboundPeerWhitelisted(msg.PeerID, whitelist) {
		return "", "", "", false, nil
	}
	peerKind := resolveInboundPeerKind(msg, whitelist)

	if needsYou := b.getNeedsYouCoordinator(); needsYou != nil {
		nyBotID, nySessID, nyAction, handled, nyErr := needsYou.TryHandleInbound(
			ctx, connRow, msg, allowedBots, botsByID, whitelist, peerKind,
		)
		if nyErr != nil {
			return "", "", "", false, nyErr
		}
		if handled {
			if nyAction == "" {
				nyAction = needsYouActionResolved
			}
			return nyBotID, nySessID, nyAction, true, nil
		}
	}

	targetBot, quotedSID := b.resolveTargetBotAndQuotedSession(ctx, connRow, msg, allowedBots, botsByID)
	if targetBot == nil {
		return "", "", "", false, nil
	}
	if cErr := core.EnforceInboundRoutingCompliance(
		ctx, targetBot, msg.PeerID, peerKind, json.RawMessage(connRow.ConfigJSON), whitelist, b.authResolver,
	); cErr != nil {
		return "", "", "", false, cErr
	}

	sessID, err := b.resolveOrCreateConnectorSession(ctx, connRow, msg, targetBot, quotedSID)
	if err != nil {
		return "", "", "", false, err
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
		return "", "", "", false, err
	}

	b.spawnOutboundReplyWaiter(ctx, connRow.ID, msg, peerKind, sessID, subRes, sub)
	return targetBot.ID, sessID, "routed_session", true, nil
}

func (b *connectorInboundAutomationBridge) spawnOutboundReplyWaiter(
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
	directRunID := ""
	isQueued := subRes.Disposition == scheduler.DispositionQueued || subRes.Disposition == scheduler.DispositionInterrupting
	if !isQueued && subRes.RunID != nil {
		directRunID = strings.TrimSpace(*subRes.RunID)
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		cancelWait()
		if sub != nil {
			sub.Close()
		}
		return
	}
	if directRunID != "" {
		if _, exists := b.watchedRuns[directRunID]; exists {
			b.mu.Unlock()
			cancelWait()
			if sub != nil {
				sub.Close()
			}
			return
		}
		b.watchedRuns[directRunID] = struct{}{}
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
			if directRunID != "" {
				delete(b.watchedRuns, directRunID)
			}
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
