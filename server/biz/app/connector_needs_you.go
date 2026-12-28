package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bytedance/gopkg/util/gopool"
	lru "github.com/hashicorp/golang-lru/v2"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/biz/service/connector/feishu"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/keylock"
)

const (
	needsYouMessageCacheCap    = 4096
	needsYouSweepInterval      = 5 * time.Second
	needsYouJustResolvedWindow = 5 * time.Minute
	needsYouInboundIdemTTL     = 24 * time.Hour
	needsYouAlreadyDoneText    = "该待办已在其他端处理完成，无需重复操作。"

	needsYouActionResolved            = "resolved_needs_you"
	needsYouActionIgnoredUnauthorized = "ignored_needs_you_unauthorized"
	needsYouActionIgnoredDuplicate    = "ignored_needs_you_duplicate"
)

var (
	errNeedsYouAlreadyResolved = errors.New("needs_you inbox item is already resolved")
	defaultNeedsYouRedactor    = eventbus.NewSecretRedactor()
)

type needsYouResolveOutcome struct {
	summary      string
	sessionWoken bool
	rejected     bool
}

type feishuNeedsYouTarget struct {
	connectorID string
	peerID      string
	peerKind    core.PeerKind
}

type storedChoicePayloadView struct {
	ItemID      *string              `json:"item_id"`
	WorkItemID  *string              `json:"work_item_id"`
	CommentID   *string              `json:"comment_id"`
	Question    string               `json:"question"`
	Context     *string              `json:"context"`
	Recommended *string              `json:"recommended"`
	MultiSelect bool                 `json:"multi_select"`
	Options     []inbox.ChoiceOption `json:"options"`
	AllowNote   *bool                `json:"allow_note"`
}

type parsedSingleNeedsYouReply struct {
	// For KindChoice:
	selectedOptionIDs []string
	selectedSummary   string
	dismiss           bool
	// For KindBotOffer:
	offerAction  string
	offerSummary string
	// Shared optional note:
	note *string
}

type replyParseHintError struct {
	hint string
}

func (e *replyParseHintError) Error() string { return e.hint }

// connectorNeedsYouCoordinator bridges pending Needs you decisions (choice and
// bot_offer) to bound Feishu channels and translates authenticated inbound
// Feishu replies into atomic domain resolutions via workitem.Service and
// session.Service.
//
// Durability & security invariants:
//   - Outbound notifications enqueue through core.Outbox with deterministic
//     idempotency keys ("needs_you:<connector_id>:<inbox_item_id>:rev<revision>")
//     and persist inbox_item_id inside outbox_items.payload_json metadata so
//     quoted and direct replies recover cleanly across server restarts without
//     relying solely on in-memory caches.
//   - Inbound resolution strictly requires an enabled Feishu connector, active
//     ConnectorBotACL authorization, ConnectorWhitelist membership (including
//     sender verification in group chats), and personal-subscription compliance.
//   - Group chats are never targeted implicitly; non-Feishu sessions deliver
//     only to an explicitly configured notification target or a unique single
//     whitelisted DM peer.
type connectorNeedsYouCoordinator struct {
	db            *dal.DBPair
	hub           *realtime.Hub
	inbox         *inbox.Service
	workItems     *workitem.Service
	askWaiters    *inbox.AskWaiterRegistry
	sessions      *sessionsvc.Service
	connectors    *core.Manager
	outbox        *core.Outbox
	inboundBridge *connectorInboundAutomationBridge
	drain         *DrainState

	mu              sync.Mutex
	started         bool
	extMsgToInboxID *lru.Cache[string, string]
	itemLocks       *keylock.Map[string]
}

// wireConnectorNeedsYou constructs and attaches the bidirectional Feishu
// Needs you coordinator using initialized domain services on a.domains without
// mutating domainBundle definitions.
func (a *App) wireConnectorNeedsYou() *connectorNeedsYouCoordinator {
	if a == nil || a.DB == nil || a.domains == nil {
		return nil
	}
	d := a.domains
	if d.inboxSvc == nil || d.connectorOutbox == nil || d.inboundBridge == nil {
		return nil
	}
	if existing := d.inboundBridge.getNeedsYouCoordinator(); existing != nil {
		return existing
	}
	msgCache, _ := lru.New[string, string](needsYouMessageCacheCap)
	coord := &connectorNeedsYouCoordinator{
		db:              a.DB,
		hub:             a.Hub,
		inbox:           d.inboxSvc,
		workItems:       d.workItemSvc,
		askWaiters:      d.askWaiters,
		sessions:        d.sessionSvc,
		connectors:      d.connectorMgr,
		outbox:          d.connectorOutbox,
		inboundBridge:   d.inboundBridge,
		drain:           a.Drain,
		extMsgToInboxID: msgCache,
		itemLocks:       keylock.New[string](),
	}
	d.inboundBridge.setNeedsYouCoordinator(coord)
	d.connectorOutbox.SetOnExternalMessageSent(func(connectorID, peerID, sessionID, externalMsgID string) {
		d.inboundBridge.RecordExternalMessageSession(connectorID, peerID, sessionID, externalMsgID)
	})
	return coord
}

// Start subscribes to GlobalEventBus committed inbox creation events, runs an
// immediate startup sweep over pending choice and bot_offer items, and performs
// periodic reconciliation until ctx is cancelled.
func (c *connectorNeedsYouCoordinator) Start(ctx context.Context, wg *sync.WaitGroup) {
	if c == nil || c.db == nil || c.inbox == nil || c.outbox == nil {
		return
	}
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return
	}
	c.started = true
	c.mu.Unlock()

	var sub *realtime.GlobalSubscription
	if c.hub != nil && c.hub.Bus() != nil {
		// Subscribe before running the initial sweep so no committed inbox event
		// can fall between startup reconciliation and live stream consumption.
		sub = c.hub.Bus().Subscribe("", "internal:connector_needs_you")
	}

	wg.Add(1)
	gopool.CtxGo(ctx, func() {
		defer wg.Done()
		if sub != nil {
			defer sub.Close("shutdown")
		}
		c.SweepPending(ctx)

		ticker := time.NewTicker(needsYouSweepInterval)
		defer ticker.Stop()

		var eventsCh <-chan realtime.GlobalStreamFrame
		if sub != nil {
			for {
				frame, ok := sub.NextBacklog()
				if !ok {
					break
				}
				c.handleGlobalFrame(ctx, frame)
			}
			eventsCh = sub.Events()
		}

		for {
			select {
			case <-ctx.Done():
				return
			case frame, ok := <-eventsCh:
				if !ok {
					eventsCh = nil
					continue
				}
				c.handleGlobalFrame(ctx, frame)
			case <-ticker.C:
				c.SweepPending(ctx)
			}
		}
	})
}

func (c *connectorNeedsYouCoordinator) handleGlobalFrame(ctx context.Context, frame realtime.GlobalStreamFrame) {
	if ctx.Err() != nil || (c.drain != nil && c.drain.IsDraining()) {
		return
	}
	if frame.Resync != nil {
		c.SweepPending(ctx)
		return
	}
	if frame.Delta == nil || frame.Delta.Entity != "inbox" {
		return
	}
	if frame.Delta.Op == dal.ChangeActionCreated && strings.TrimSpace(frame.Delta.EntityID) != "" {
		c.DispatchInboxItem(ctx, strings.TrimSpace(frame.Delta.EntityID))
	}
}

// SweepPending scans all currently pending choice and bot_offer inbox items and
// ensures each eligible item has been enqueued idempotently to its target
// Feishu channel.
func (c *connectorNeedsYouCoordinator) SweepPending(ctx context.Context) {
	if c == nil || c.db == nil || ctx.Err() != nil || (c.drain != nil && c.drain.IsDraining()) {
		return
	}
	tbl := c.db.ReaderQuery.InboxItem
	rows, err := tbl.WithContext(ctx).
		Select(tbl.ID).
		Where(
			tbl.State.Eq(string(inbox.StatePending)),
			tbl.Kind.In(string(inbox.KindChoice), string(inbox.KindBotOffer)),
		).
		Order(tbl.CreatedAt.Asc(), tbl.ID.Asc()).
		Limit(200).
		Find()
	if err != nil {
		if ctx.Err() == nil {
			slog.WarnContext(ctx, "connector needs_you pending sweep query failed", "err", err)
		}
		return
	}
	for _, row := range rows {
		if ctx.Err() != nil {
			return
		}
		if row != nil && strings.TrimSpace(row.ID) != "" {
			c.DispatchInboxItem(ctx, row.ID)
		}
	}
}

// DispatchInboxItem evaluates a single inbox item and delivers a structured
// Feishu Needs you notification when pending and bound to an authorized channel.
func (c *connectorNeedsYouCoordinator) DispatchInboxItem(ctx context.Context, inboxItemID string) {
	cleanID := strings.TrimSpace(inboxItemID)
	if c == nil || cleanID == "" || ctx.Err() != nil || (c.drain != nil && c.drain.IsDraining()) {
		return
	}
	unlock := c.itemLocks.Lock(cleanID)
	defer unlock()

	itemView, err := c.inbox.GetItem(ctx, cleanID)
	if err != nil || itemView == nil {
		return
	}
	if itemView.State != inbox.StatePending {
		return
	}
	if itemView.Kind != inbox.KindChoice && itemView.Kind != inbox.KindBotOffer {
		return
	}
	if c.isInboxViewExpired(itemView) {
		return
	}

	botRow, ok := c.loadActiveBot(ctx, itemView.BotID)
	if !ok {
		return
	}

	target, ok := c.resolveFeishuTargetForInboxItem(ctx, itemView, botRow)
	if !ok {
		return
	}

	idemKey := fmt.Sprintf("needs_you:%s:%s:rev%d", target.connectorID, itemView.ID, itemView.Revision)
	msgText, err := c.formatFeishuNeedsYouMessage(ctx, itemView, botRow, target)
	if err != nil || strings.TrimSpace(msgText) == "" {
		return
	}

	outboxRow, err := c.outbox.Enqueue(ctx, core.OutboxEnqueueInput{
		ConnectorID: target.connectorID,
		PeerID:      target.peerID,
		Text:        msgText,
		IdemKey:     idemKey,
		Kind:        core.OutboxKindInboxPrompt,
		SessionID:   itemView.SessionID,
		RunID:       itemView.RunID,
		Metadata: map[string]string{
			"inbox_item_id": itemView.ID,
			"inbox_kind":    string(itemView.Kind),
			"bot_id":        itemView.BotID,
			"peer_kind":     string(target.peerKind),
		},
	})
	if err != nil {
		slog.WarnContext(ctx, "connector needs_you enqueue failed",
			"inbox_item_id", itemView.ID, "connector_id", target.connectorID, "err", err)
		return
	}

	// Respect Outbox exponential backoff: only perform immediate delivery for
	// brand-new pending rows (Attempts == 0, NextRetryAt == nil). Already-sent
	// rows or rows waiting on retry backoff are handled by ProcessDueRetries.
	if outboxRow.Status != string(core.OutboxStatusPending) || outboxRow.Attempts != 0 || outboxRow.NextRetryAt != nil {
		return
	}

	delivRes, delivErr := c.outbox.DeliverItem(ctx, outboxRow.ID)
	if delivErr != nil {
		slog.DebugContext(ctx, "connector needs_you immediate delivery deferred to retry worker",
			"inbox_item_id", itemView.ID, "outbox_id", outboxRow.ID, "err", delivErr)
	}
	for _, extID := range delivRes.ExternalIDs {
		c.recordExternalMessageInbox(target.connectorID, target.peerID, extID, itemView.ID)
		if itemView.SessionID != nil && strings.TrimSpace(*itemView.SessionID) != "" && c.inboundBridge != nil {
			c.inboundBridge.RecordExternalMessageSession(target.connectorID, target.peerID, *itemView.SessionID, extID)
		}
	}
}

func (c *connectorNeedsYouCoordinator) resolveFeishuTargetForInboxItem(
	ctx context.Context,
	itemView *inbox.ItemView,
	botRow *model.Bot,
) (feishuNeedsYouTarget, bool) {
	// Priority 1: session already bound to an active Feishu conversation route.
	if itemView.SessionID != nil && strings.TrimSpace(*itemView.SessionID) != "" {
		sid := strings.TrimSpace(*itemView.SessionID)
		if target, ok := c.lookupSessionBoundFeishuTarget(ctx, sid, botRow); ok {
			return target, true
		}
	}

	// Priority 2: Bot bound via ConnectorBotACL to an enabled Feishu connector
	// with an explicit notification target or a unique whitelisted DM peer.
	aclQ := c.db.ReaderQuery.ConnectorBotACL
	acls, err := aclQ.WithContext(ctx).Where(aclQ.BotID.Eq(botRow.ID)).Find()
	if err != nil || len(acls) == 0 {
		return feishuNeedsYouTarget{}, false
	}
	connIDs := make([]string, len(acls))
	for i, a := range acls {
		connIDs[i] = a.ConnectorID
	}
	connQ := c.db.ReaderQuery.Connector
	conns, err := connQ.WithContext(ctx).
		Where(
			connQ.ID.In(connIDs...),
			connQ.Enabled.Neq(0),
		).
		Order(connQ.UpdatedAt.Desc(), connQ.ID.Asc()).
		Find()
	if err != nil || len(conns) == 0 {
		return feishuNeedsYouTarget{}, false
	}
	for _, connRow := range conns {
		if connRow == nil || !strings.EqualFold(strings.TrimSpace(connRow.Kind), feishu.KindFeishu) {
			continue
		}
		target, ok := c.resolveControlledConnectorTarget(ctx, connRow, botRow)
		if ok {
			return target, true
		}
	}
	return feishuNeedsYouTarget{}, false
}

func (c *connectorNeedsYouCoordinator) lookupSessionBoundFeishuTarget(
	ctx context.Context,
	sessionID string,
	botRow *model.Bot,
) (feishuNeedsYouTarget, bool) {
	cr := c.db.ReaderQuery.ConnectorRoute
	routes, err := cr.WithContext(ctx).
		Where(cr.ActiveSessionID.Eq(sessionID), cr.BotID.Eq(botRow.ID)).
		Order(cr.UpdatedAt.Desc()).
		Find()
	if err == nil {
		for _, r := range routes {
			if target, ok := c.validateSessionFeishuCandidate(ctx, r.ConnectorID, r.PeerID, botRow); ok {
				return target, true
			}
		}
	}

	// Also inspect recent reply outbox records for quoted secondary sessions
	// interacting over Feishu that are not the current primary active_session_id.
	o := c.db.ReaderQuery.OutboxItem
	recentReplies, err := o.WithContext(ctx).
		Where(o.SessionID.Eq(sessionID), o.Kind.Eq(string(core.OutboxKindReply))).
		Order(o.CreatedAt.Desc(), o.ID.Desc()).
		Limit(20).
		Find()
	if err == nil {
		for _, item := range recentReplies {
			if target, ok := c.validateSessionFeishuCandidate(ctx, item.ConnectorID, item.PeerID, botRow); ok {
				return target, true
			}
		}
	}
	return feishuNeedsYouTarget{}, false
}

func (c *connectorNeedsYouCoordinator) validateSessionFeishuCandidate(
	ctx context.Context,
	connectorID, peerID string,
	botRow *model.Bot,
) (feishuNeedsYouTarget, bool) {
	cleanCID := strings.TrimSpace(connectorID)
	cleanPeer := strings.TrimSpace(peerID)
	if cleanCID == "" || cleanPeer == "" {
		return feishuNeedsYouTarget{}, false
	}
	connQ := c.db.ReaderQuery.Connector
	connRow, err := connQ.WithContext(ctx).Where(connQ.ID.Eq(cleanCID)).First()
	if err != nil || connRow == nil || connRow.Enabled == 0 || !strings.EqualFold(connRow.Kind, feishu.KindFeishu) {
		return feishuNeedsYouTarget{}, false
	}
	aclQ := c.db.ReaderQuery.ConnectorBotACL
	aclCnt, err := aclQ.WithContext(ctx).
		Where(aclQ.ConnectorID.Eq(cleanCID), aclQ.BotID.Eq(botRow.ID)).
		Count()
	if err != nil || aclCnt == 0 {
		return feishuNeedsYouTarget{}, false
	}
	whitelist, err := c.db.ReaderQuery.ConnectorWhitelist.WithContext(ctx).
		Where(c.db.ReaderQuery.ConnectorWhitelist.ConnectorID.Eq(cleanCID)).
		Find()
	if err != nil || !isInboundPeerWhitelisted(cleanPeer, whitelist) {
		return feishuNeedsYouTarget{}, false
	}
	peerKind := peerKindFromWhitelist(cleanPeer, whitelist)
	var authRes core.AuthModeResolver
	if c.inboundBridge != nil {
		authRes = c.inboundBridge.authResolver
	}
	if err := core.EnforceInboundRoutingCompliance(
		ctx, botRow, cleanPeer, peerKind, json.RawMessage(connRow.ConfigJSON), whitelist, authRes,
	); err != nil {
		return feishuNeedsYouTarget{}, false
	}
	return feishuNeedsYouTarget{
		connectorID: cleanCID,
		peerID:      cleanPeer,
		peerKind:    peerKind,
	}, true
}

func (c *connectorNeedsYouCoordinator) resolveControlledConnectorTarget(
	ctx context.Context,
	connRow *model.Connector,
	botRow *model.Bot,
) (feishuNeedsYouTarget, bool) {
	whitelist, err := c.db.ReaderQuery.ConnectorWhitelist.WithContext(ctx).
		Where(c.db.ReaderQuery.ConnectorWhitelist.ConnectorID.Eq(connRow.ID)).
		Order(c.db.ReaderQuery.ConnectorWhitelist.CreatedAt.Asc(), c.db.ReaderQuery.ConnectorWhitelist.PeerID.Asc()).
		Find()
	if err != nil || len(whitelist) == 0 {
		return feishuNeedsYouTarget{}, false
	}
	var authRes core.AuthModeResolver
	if c.inboundBridge != nil {
		authRes = c.inboundBridge.authResolver
	}

	// 1. Check explicit notification target configured on the connector.
	if explicitPeer := extractConfiguredNotifyTarget(connRow.ConfigJSON); explicitPeer != "" {
		if !isInboundPeerWhitelisted(explicitPeer, whitelist) {
			return feishuNeedsYouTarget{}, false
		}
		pk := peerKindFromWhitelist(explicitPeer, whitelist)
		if err := core.EnforceInboundRoutingCompliance(
			ctx, botRow, explicitPeer, pk, json.RawMessage(connRow.ConfigJSON), whitelist, authRes,
		); err != nil {
			return feishuNeedsYouTarget{}, false
		}
		return feishuNeedsYouTarget{
			connectorID: connRow.ID,
			peerID:      explicitPeer,
			peerKind:    pk,
		}, true
	}

	// 2. Otherwise allow strictly a unique single whitelisted DM peer; never
	// broadcast implicitly to group chats.
	var dmPeers []*model.ConnectorWhitelist
	for _, w := range whitelist {
		if w != nil && w.PeerKind == string(core.PeerKindDM) && strings.TrimSpace(w.PeerID) != "" {
			dmPeers = append(dmPeers, w)
		}
	}
	if len(dmPeers) != 1 {
		return feishuNeedsYouTarget{}, false
	}
	dmPeer := strings.TrimSpace(dmPeers[0].PeerID)
	if err := core.EnforceInboundRoutingCompliance(
		ctx, botRow, dmPeer, core.PeerKindDM, json.RawMessage(connRow.ConfigJSON), whitelist, authRes,
	); err != nil {
		return feishuNeedsYouTarget{}, false
	}
	return feishuNeedsYouTarget{
		connectorID: connRow.ID,
		peerID:      dmPeer,
		peerKind:    core.PeerKindDM,
	}, true
}

func extractConfiguredNotifyTarget(configJSON string) string {
	trimmed := strings.TrimSpace(configJSON)
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		return ""
	}
	var cfg struct {
		NotifyPeerID       string `json:"notify_peer_id"`
		NotifyChatID       string `json:"notify_chat_id"`
		NotificationPeerID string `json:"notification_peer_id"`
		NotificationChatID string `json:"notification_chat_id"`
		OwnerPeerID        string `json:"owner_peer_id"`
	}
	if json.Unmarshal([]byte(trimmed), &cfg) != nil {
		return ""
	}
	for _, cand := range []string{
		cfg.NotifyPeerID,
		cfg.NotifyChatID,
		cfg.NotificationPeerID,
		cfg.NotificationChatID,
		cfg.OwnerPeerID,
	} {
		if clean := strings.TrimSpace(cand); clean != "" {
			return clean
		}
	}
	return ""
}

func peerKindFromWhitelist(peerID string, whitelist []*model.ConnectorWhitelist) core.PeerKind {
	cleanPeer := strings.TrimSpace(peerID)
	for _, w := range whitelist {
		if w != nil && strings.TrimSpace(w.PeerID) == cleanPeer {
			if w.PeerKind == string(core.PeerKindGroup) {
				return core.PeerKindGroup
			}
			return core.PeerKindDM
		}
	}
	if strings.HasPrefix(cleanPeer, "oc_") {
		return core.PeerKindGroup
	}
	return core.PeerKindDM
}

func (c *connectorNeedsYouCoordinator) formatFeishuNeedsYouMessage(
	ctx context.Context,
	itemView *inbox.ItemView,
	botRow *model.Bot,
	target feishuNeedsYouTarget,
) (string, error) {
	botName := strings.TrimSpace(botRow.Name)
	if botName == "" {
		botName = itemView.BotID
	}
	sessionTitle := c.lookupSessionTitle(ctx, itemView.SessionID)
	qIdx, qTotal := c.lookupPendingOrdinalForTarget(ctx, itemView, target)

	switch itemView.Kind {
	case inbox.KindChoice:
		return c.formatFeishuChoiceMessage(ctx, itemView, botName, sessionTitle, qIdx, qTotal)
	case inbox.KindBotOffer:
		return c.formatFeishuBotOfferMessage(ctx, itemView, botName, sessionTitle, qIdx, qTotal)
	default:
		return "", nil
	}
}

func (c *connectorNeedsYouCoordinator) formatFeishuChoiceMessage(
	ctx context.Context,
	itemView *inbox.ItemView,
	botName, sessionTitle string,
	qIdx, qTotal int,
) (string, error) {
	var payload storedChoicePayloadView
	if err := json.Unmarshal(itemView.Payload, &payload); err != nil {
		return "", err
	}
	workItemTitle := c.lookupChoiceWorkItemTitle(ctx, itemView)

	var b strings.Builder
	if qTotal > 1 && qIdx > 0 {
		fmt.Fprintf(&b, "【待你拍板 · 问题 #%d/%d】\n", qIdx, qTotal)
	} else {
		b.WriteString("【待你拍板 · Needs you】\n")
	}
	fmt.Fprintf(&b, "发起 Bot：%s\n", botName)
	switch {
	case workItemTitle != "":
		fmt.Fprintf(&b, "关联事项：%s\n", workItemTitle)
	case sessionTitle != "":
		fmt.Fprintf(&b, "关联会话：%s\n", sessionTitle)
	}

	question := strings.TrimSpace(payload.Question)
	if question == "" {
		question = strings.TrimSpace(itemView.Title)
	}
	if payload.MultiSelect {
		fmt.Fprintf(&b, "问题 [可多选]：%s\n", question)
	} else {
		fmt.Fprintf(&b, "问题：%s\n", question)
	}
	if payload.Context != nil {
		ctxNote := strings.TrimSpace(*payload.Context)
		if ctxNote != "" && ctxNote != question {
			fmt.Fprintf(&b, "背景：%s\n", truncateNeedsYouRunes(ctxNote, 240))
		}
	}

	recLabel := ""
	if payload.Recommended != nil {
		recLabel = strings.TrimSpace(*payload.Recommended)
	}
	if len(payload.Options) > 0 {
		b.WriteString("\n选项：\n")
		for i, opt := range payload.Options {
			isRec := opt.Recommended || (recLabel != "" && strings.EqualFold(strings.TrimSpace(opt.Label), recLabel))
			fmt.Fprintf(&b, "%d. %s", i+1, strings.TrimSpace(opt.Label))
			if isRec {
				b.WriteString("（推荐）")
			}
			if opt.Description != nil && strings.TrimSpace(*opt.Description) != "" {
				fmt.Fprintf(&b, " — %s", strings.TrimSpace(*opt.Description))
			}
			b.WriteByte('\n')
		}
	}

	allowNote := payload.AllowNote == nil || *payload.AllowNote
	b.WriteByte('\n')
	switch {
	case len(payload.Options) == 0:
		b.WriteString("回复指引：直接回复文字即可提交你的意见。")
	case payload.MultiSelect:
		b.WriteString("回复指引：直接回复编号组合（如 1,2）或「编号组合 + 补充说明」（如 1,2 先灰度）。")
	case allowNote:
		fmt.Fprintf(&b, "回复指引：直接回复选项编号（1-%d，如 1）或「编号 + 补充说明」（如 1 按此执行），也可直接回复文字意见。", len(payload.Options))
	default:
		fmt.Fprintf(&b, "回复指引：请直接回复有效选项编号（1-%d）。", len(payload.Options))
	}
	if qTotal > 1 {
		b.WriteString(" 多题可引用对应消息回复，或按 1:选项 2:选项 一并回复。")
	}
	return b.String(), nil
}

func (c *connectorNeedsYouCoordinator) formatFeishuBotOfferMessage(
	ctx context.Context,
	itemView *inbox.ItemView,
	botName, sessionTitle string,
	qIdx, qTotal int,
) (string, error) {
	var payload inbox.BotOfferPayload
	if err := json.Unmarshal(itemView.Payload, &payload); err != nil {
		return "", err
	}
	proposer := strings.TrimSpace(payload.ProposerBotName)
	if proposer == "" {
		proposer = botName
	}
	roleSummary := strings.TrimSpace(payload.Proposal.Role)
	if roleSummary == "" {
		roleSummary = truncateNeedsYouRunes(strings.TrimSpace(payload.Proposal.InitialSoul), 160)
	}
	if roleSummary == "" {
		roleSummary = "未填写职责摘要"
	}
	engineSpec := strings.TrimSpace(payload.Proposal.DefaultHarnessID)
	if engineSpec == "" {
		engineSpec = "native"
	}
	if payload.Proposal.DefaultModel != nil && strings.TrimSpace(*payload.Proposal.DefaultModel) != "" {
		engineSpec += " / " + strings.TrimSpace(*payload.Proposal.DefaultModel)
	}
	connSummary := c.describeConnectorNames(ctx, payload.Proposal.ConnectorIDs)

	var b strings.Builder
	if qTotal > 1 && qIdx > 0 {
		fmt.Fprintf(&b, "【待你拍板 · 创建新 Bot 提案 #%d/%d】\n", qIdx, qTotal)
	} else {
		b.WriteString("【待你拍板 · 创建新 Bot 提案】\n")
	}
	fmt.Fprintf(&b, "发起 Bot：%s\n", proposer)
	if sessionTitle != "" {
		fmt.Fprintf(&b, "关联会话：%s\n", sessionTitle)
	}
	fmt.Fprintf(&b, "提议 Bot：%s\n", strings.TrimSpace(payload.Proposal.Name))
	fmt.Fprintf(&b, "职责摘要：%s\n", roleSummary)
	fmt.Fprintf(&b, "引擎/模型：%s\n", engineSpec)
	fmt.Fprintf(&b, "绑定连接器：%s\n", connSummary)
	b.WriteString("\n选项：\n")
	b.WriteString("1. 批准创建并继续\n")
	b.WriteString("2. 拒绝提案\n\n")
	b.WriteString("回复指引：直接回复 1（或「批准」）创建并继续，回复 2（或「拒绝」）拒绝提案；可在编号后附补充备注。")
	if qTotal > 1 {
		b.WriteString(" 多题可引用对应消息回复，或按 1:选项 2:选项 一并回复。")
	}
	return b.String(), nil
}

func (c *connectorNeedsYouCoordinator) describeConnectorNames(ctx context.Context, ids []string) string {
	if len(ids) == 0 {
		return "无"
	}
	connQ := c.db.ReaderQuery.Connector
	rows, err := connQ.WithContext(ctx).Where(connQ.ID.In(ids...)).Find()
	if err != nil || len(rows) == 0 {
		return strings.Join(ids, ", ")
	}
	byID := make(map[string]string, len(rows))
	for _, r := range rows {
		if r != nil {
			byID[r.ID] = fmt.Sprintf("%s(%s)", r.Name, r.Kind)
		}
	}
	labels := make([]string, 0, len(ids))
	for _, id := range ids {
		if desc, ok := byID[id]; ok {
			labels = append(labels, desc)
		} else {
			labels = append(labels, id)
		}
	}
	return strings.Join(labels, ", ")
}

func (c *connectorNeedsYouCoordinator) lookupSessionTitle(ctx context.Context, sessionID *string) string {
	if sessionID == nil || strings.TrimSpace(*sessionID) == "" {
		return ""
	}
	s := c.db.ReaderQuery.Session
	row, err := s.WithContext(ctx).Select(s.Title).Where(s.ID.Eq(strings.TrimSpace(*sessionID))).First()
	if err != nil || row == nil {
		return ""
	}
	return strings.TrimSpace(row.Title)
}

func (c *connectorNeedsYouCoordinator) lookupChoiceWorkItemTitle(ctx context.Context, itemView *inbox.ItemView) string {
	wiID := inbox.ExtractChoiceWorkItemID(itemView.Payload)
	if wiID == "" {
		l := c.db.ReaderQuery.WorkItemLink
		if link, err := l.WithContext(ctx).Where(l.InboxItemID.Eq(itemView.ID)).First(); err == nil && link != nil {
			wiID = strings.TrimSpace(link.ItemID)
		}
	}
	if wiID == "" {
		return ""
	}
	w := c.db.ReaderQuery.WorkItem
	row, err := w.WithContext(ctx).Select(w.Title).Where(w.ID.Eq(wiID)).First()
	if err != nil || row == nil {
		return ""
	}
	return strings.TrimSpace(row.Title)
}

func (c *connectorNeedsYouCoordinator) lookupPendingOrdinalForTarget(
	ctx context.Context,
	itemView *inbox.ItemView,
	target feishuNeedsYouTarget,
) (idx, total int) {
	cleanCID := strings.TrimSpace(target.connectorID)
	cleanPeer := strings.TrimSpace(target.peerID)

	// Align ordinal counting with findActivePendingItemsForPeer by aggregating
	// active pending items across all sessions bound to (connectorID, peerID)
	// and all inbox prompts previously delivered to that same Feishu target,
	// always including itemView itself.
	allowedBotIDs := make(map[string]struct{})
	if cleanCID != "" {
		aclQ := c.db.ReaderQuery.ConnectorBotACL
		if acls, err := aclQ.WithContext(ctx).Where(aclQ.ConnectorID.Eq(cleanCID)).Find(); err == nil {
			for _, a := range acls {
				if a != nil && strings.TrimSpace(a.BotID) != "" {
					allowedBotIDs[strings.TrimSpace(a.BotID)] = struct{}{}
				}
			}
		}
	}
	allowedBotIDs[itemView.BotID] = struct{}{}

	sessionSet := make(map[string]struct{})
	inboxIDSet := map[string]struct{}{itemView.ID: {}}
	if itemView.SessionID != nil && strings.TrimSpace(*itemView.SessionID) != "" {
		sessionSet[strings.TrimSpace(*itemView.SessionID)] = struct{}{}
	}
	if cleanCID != "" && cleanPeer != "" {
		cr := c.db.ReaderQuery.ConnectorRoute
		if routes, err := cr.WithContext(ctx).
			Where(cr.ConnectorID.Eq(cleanCID), cr.PeerID.Eq(cleanPeer)).
			Find(); err == nil {
			for _, r := range routes {
				if r != nil && strings.TrimSpace(r.ActiveSessionID) != "" {
					if _, ok := allowedBotIDs[r.BotID]; ok {
						sessionSet[strings.TrimSpace(r.ActiveSessionID)] = struct{}{}
					}
				}
			}
		}
		o := c.db.ReaderQuery.OutboxItem
		if prompts, err := o.WithContext(ctx).
			Where(
				o.ConnectorID.Eq(cleanCID),
				o.PeerID.Eq(cleanPeer),
				o.Kind.Eq(string(core.OutboxKindInboxPrompt)),
			).
			Order(o.CreatedAt.Desc(), o.ID.Desc()).
			Limit(100).
			Find(); err == nil {
			for _, p := range prompts {
				if p == nil {
					continue
				}
				if p.SessionID != nil && strings.TrimSpace(*p.SessionID) != "" {
					sessionSet[strings.TrimSpace(*p.SessionID)] = struct{}{}
				}
				var payload struct {
					Metadata map[string]string `json:"metadata"`
				}
				if json.Unmarshal([]byte(p.PayloadJSON), &payload) == nil {
					if id := strings.TrimSpace(payload.Metadata["inbox_item_id"]); id != "" {
						inboxIDSet[id] = struct{}{}
					}
				}
				if id := parseInboxIDFromNeedsYouIdemKey(p.IdemKey); id != "" {
					inboxIDSet[id] = struct{}{}
				}
			}
		}
	}

	tbl := c.db.ReaderQuery.InboxItem
	candidates := make(map[string]*model.InboxItem)
	if len(sessionSet) > 0 {
		sids := make([]string, 0, len(sessionSet))
		for sid := range sessionSet {
			sids = append(sids, sid)
		}
		if rows, err := tbl.WithContext(ctx).
			Where(
				tbl.SessionID.In(sids...),
				tbl.State.Eq(string(inbox.StatePending)),
				tbl.Kind.In(string(inbox.KindChoice), string(inbox.KindBotOffer)),
			).
			Find(); err == nil {
			for _, r := range rows {
				if r != nil {
					candidates[r.ID] = r
				}
			}
		}
	}
	if len(inboxIDSet) > 0 {
		ids := make([]string, 0, len(inboxIDSet))
		for id := range inboxIDSet {
			if _, ok := candidates[id]; !ok {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			if rows, err := tbl.WithContext(ctx).
				Where(
					tbl.ID.In(ids...),
					tbl.State.Eq(string(inbox.StatePending)),
					tbl.Kind.In(string(inbox.KindChoice), string(inbox.KindBotOffer)),
				).
				Find(); err == nil {
				for _, r := range rows {
					if r != nil {
						candidates[r.ID] = r
					}
				}
			}
		}
	}

	valid := make([]*model.InboxItem, 0, len(candidates))
	for _, r := range candidates {
		if _, ok := allowedBotIDs[r.BotID]; !ok {
			continue
		}
		v := inbox.RowToView(r)
		if !c.isInboxViewExpired(&v) {
			valid = append(valid, r)
		}
	}
	if len(valid) <= 1 {
		return 1, 1
	}
	slices.SortFunc(valid, func(a, b *model.InboxItem) int {
		if c := cmp.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	for i, r := range valid {
		if r.ID == itemView.ID {
			return i + 1, len(valid)
		}
	}
	return len(valid), len(valid)
}

// --- Inbound Feishu Quick-Reply Interception & Atomic Resolution ---

// TryHandleInbound inspects an authenticated inbound connector message for a
// quoted or direct reply targeting a pending choice or bot_offer item. When
// matched (including out-of-range option correction, already-resolved races,
// SQLite-persisted duplicate replays, or unauthorized sender rejections),
// handled is true so normal chat routing does not inject duplicate user turns.
func (c *connectorNeedsYouCoordinator) TryHandleInbound(
	ctx context.Context,
	connRow *model.Connector,
	msg core.InboundMessage,
	allowedBots []*model.Bot,
	botsByID map[string]*model.Bot,
	whitelist []*model.ConnectorWhitelist,
	peerKind core.PeerKind,
) (botID, sessionID, action string, handled bool, err error) {
	if c == nil || connRow == nil || !strings.EqualFold(strings.TrimSpace(connRow.Kind), feishu.KindFeishu) {
		return "", "", "", false, nil
	}
	if c.inbox == nil || c.outbox == nil {
		return "", "", "", false, nil
	}

	// Persistent SQLite replay guard: if this Feishu message_id was already
	// processed as a Needs you decision (even before a server restart or
	// adapter reconnect), silently consume the replay so it can never approve
	// a subsequent pending card.
	if alreadyClaimed, lookupErr := c.isInboundNeedsYouMessageClaimed(ctx, connRow.ID, msg.MessageID); lookupErr != nil {
		return "", "", "", false, lookupErr
	} else if alreadyClaimed {
		return "", "", needsYouActionIgnoredDuplicate, true, nil
	}

	mentionedBot, cleanedText := stripLeadingMentionedBot(msg.Text, allowedBots)
	if cleanedText == "" {
		return "", "", "", false, nil
	}

	// 1. Quoted reply targeting a specific Needs you notification message.
	if msg.ReplyToID != nil && strings.TrimSpace(*msg.ReplyToID) != "" {
		replyID := strings.TrimSpace(*msg.ReplyToID)
		if quotedInboxID, samePeer := c.lookupInboxItemForExternalMessage(ctx, connRow.ID, msg.PeerID, replyID); quotedInboxID != "" {
			if !samePeer {
				// Cross-peer forged quotes are strictly barred from mutating Needs
				// you state or hijacking the quoted prompt.
				return "", "", needsYouActionIgnoredUnauthorized, true, nil
			}
			return c.handleQuotedInboxReply(ctx, connRow, msg, peerKind, whitelist, botsByID, quotedInboxID, cleanedText)
		}
	}

	// 2. Direct reply in Feishu DM / conversation thread.
	pendingItems, err := c.findActivePendingItemsForPeer(ctx, connRow, msg, mentionedBot, botsByID, whitelist, peerKind)
	if err != nil {
		return "", "", "", false, err
	}
	if len(pendingItems) == 0 {
		// Check whether the user sent a strict option reply ("1", "批准", etc.)
		// right after Desktop already resolved the latest inbox_prompt on this peer.
		if recentItem := c.findJustResolvedPromptItem(ctx, connRow.ID, msg.PeerID, botsByID); recentItem != nil {
			if isStrictQuickReplyAttempt(recentItem, cleanedText) {
				if !isInboundSenderAuthorizedForApproval(connRow.ConfigJSON, msg, whitelist, peerKind, []inbox.ItemView{*recentItem}, botsByID) {
					return "", "", needsYouActionIgnoredUnauthorized, true, nil
				}
				reserved, rErr := c.claimInboundNeedsYouMessage(ctx, connRow.ID, msg.MessageID)
				if rErr != nil {
					return "", "", "", false, rErr
				}
				if !reserved {
					return "", "", needsYouActionIgnoredDuplicate, true, nil
				}
				c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, recentItem.SessionID, needsYouAlreadyDoneText, "already_resolved:"+recentItem.ID)
				return recentItem.BotID, derefOptionalString(recentItem.SessionID), needsYouActionResolved, true, nil
			}
		}
		return "", "", "", false, nil
	}

	// Explicit multi-question syntax ("1:1 2:2", "2:1", "1:2", "1:1,3", "1:批准")
	// MUST NEVER fall through to single-question parsing even if len(pendingItems) == 1
	// (e.g., Desktop just resolved Q1 right as the user sent "1:1 2:2" for Q1+Q2).
	if looksLikeMultiQuestionSyntax(cleanedText) {
		if !isInboundSenderAuthorizedForApproval(connRow.ConfigJSON, msg, whitelist, peerKind, pendingItems, botsByID) {
			return "", "", needsYouActionIgnoredUnauthorized, true, nil
		}
		return c.handleMultiQuestionDirectReply(ctx, connRow, msg, peerKind, botsByID, pendingItems, cleanedText)
	}

	if len(pendingItems) > 1 {
		// If the user typed a bare option index, option index + note ("1 先灰度"),
		// or approval command (+ note) while multiple Needs you items are pending,
		// intercept and request explicit question numbering or quoted reply instead
		// of leaking into normal chat on default_bot_id.
		if isAmbiguousMultiPendingAttempt(pendingItems, cleanedText) {
			if !isInboundSenderAuthorizedForApproval(connRow.ConfigJSON, msg, whitelist, peerKind, pendingItems, botsByID) {
				return "", "", needsYouActionIgnoredUnauthorized, true, nil
			}
			reserved, rErr := c.claimInboundNeedsYouMessage(ctx, connRow.ID, msg.MessageID)
			if rErr != nil {
				return "", "", "", false, rErr
			}
			if !reserved {
				return "", "", needsYouActionIgnoredDuplicate, true, nil
			}
			hint := fmt.Sprintf("当前有 %d 项待拍板待办，请引用对应通知消息回复，或按 1:选项 2:选项 格式回复。", len(pendingItems))
			first := pendingItems[0]
			c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, first.SessionID, hint, "disambiguate")
			return first.BotID, derefOptionalString(first.SessionID), needsYouActionResolved, true, nil
		}
		return "", "", "", false, nil
	}

	// Single pending item on this peer/session.
	targetItem := pendingItems[0]
	bot := botsByID[targetItem.BotID]
	if bot == nil {
		return "", "", "", false, nil
	}
	allowFreeText := c.allowDirectFreeTextForSinglePending(ctx, connRow.ID, msg.PeerID, peerKind, targetItem)
	parsed, matched, parseErr := parseDirectSingleItemReply(&targetItem, cleanedText, allowFreeText)
	if !matched && parseErr == nil {
		return "", "", "", false, nil
	}
	if !isInboundSenderAuthorizedForApproval(connRow.ConfigJSON, msg, whitelist, peerKind, []inbox.ItemView{targetItem}, botsByID) {
		return "", "", needsYouActionIgnoredUnauthorized, true, nil
	}
	reserved, rErr := c.claimInboundNeedsYouMessage(ctx, connRow.ID, msg.MessageID)
	if rErr != nil {
		return "", "", "", false, rErr
	}
	if !reserved {
		return "", "", needsYouActionIgnoredDuplicate, true, nil
	}
	if parseErr != nil {
		c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, targetItem.SessionID, parseErr.Error(), "invalid:"+targetItem.ID)
		return bot.ID, derefOptionalString(targetItem.SessionID), needsYouActionResolved, true, nil
	}
	outcome, err := c.resolveSingleItemAndWake(ctx, connRow, msg, peerKind, bot, &targetItem, parsed)
	if err != nil {
		if isAlreadyResolvedErr(ctx, err, c.inbox, targetItem.ID) {
			c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, targetItem.SessionID, needsYouAlreadyDoneText, "already_resolved:"+targetItem.ID)
			return bot.ID, derefOptionalString(targetItem.SessionID), needsYouActionResolved, true, nil
		}
		if notice, nonRetryable := classifyNonRetryableResolutionError(err); nonRetryable {
			c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, targetItem.SessionID, notice, "failed:"+targetItem.ID)
			return bot.ID, derefOptionalString(targetItem.SessionID), needsYouActionResolved, true, nil
		}
		// No inbox_items mutation occurred on this retryable failure; release
		// the SQLite reservation so Feishu WS retry can recover.
		c.releaseInboundNeedsYouMessage(ctx, connRow.ID, msg.MessageID)
		return "", "", "", false, err
	}
	c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, targetItem.SessionID, formatNeedsYouConfirmation(outcome), "confirmed:"+targetItem.ID)
	return bot.ID, derefOptionalString(targetItem.SessionID), needsYouActionResolved, true, nil
}

func (c *connectorNeedsYouCoordinator) handleQuotedInboxReply(
	ctx context.Context,
	connRow *model.Connector,
	msg core.InboundMessage,
	peerKind core.PeerKind,
	whitelist []*model.ConnectorWhitelist,
	botsByID map[string]*model.Bot,
	inboxItemID, cleanedText string,
) (string, string, string, bool, error) {
	itemView, err := c.inbox.GetItem(ctx, inboxItemID)
	if err != nil {
		if errors.Is(err, errno.NotFound) {
			return "", "", needsYouActionIgnoredUnauthorized, true, nil
		}
		return "", "", "", false, err
	}
	if itemView.Kind != inbox.KindChoice && itemView.Kind != inbox.KindBotOffer {
		return "", "", "", false, nil
	}
	bot := botsByID[itemView.BotID]
	if bot == nil {
		// The quoted prompt belongs to a Bot no longer granted ACL on this
		// connector; silently consume so "1" never falls through to default_bot_id.
		return "", "", needsYouActionIgnoredUnauthorized, true, nil
	}
	if !isInboundSenderAuthorizedForApproval(connRow.ConfigJSON, msg, whitelist, peerKind, []inbox.ItemView{*itemView}, botsByID) {
		return "", "", needsYouActionIgnoredUnauthorized, true, nil
	}
	var authRes core.AuthModeResolver
	if c.inboundBridge != nil {
		authRes = c.inboundBridge.authResolver
	}
	if err := core.EnforceInboundRoutingCompliance(
		ctx, bot, msg.PeerID, peerKind, json.RawMessage(connRow.ConfigJSON), whitelist, authRes,
	); err != nil {
		slog.DebugContext(ctx, "connector needs_you quoted reply blocked by routing compliance",
			"connector_id", connRow.ID, "inbox_item_id", itemView.ID, "err", err)
		return "", "", needsYouActionIgnoredUnauthorized, true, nil
	}
	reserved, rErr := c.claimInboundNeedsYouMessage(ctx, connRow.ID, msg.MessageID)
	if rErr != nil {
		return "", "", "", false, rErr
	}
	if !reserved {
		return "", "", needsYouActionIgnoredDuplicate, true, nil
	}
	if itemView.State != inbox.StatePending || c.isInboxViewExpired(itemView) {
		c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, itemView.SessionID, needsYouAlreadyDoneText, "already_resolved:"+itemView.ID)
		return bot.ID, derefOptionalString(itemView.SessionID), needsYouActionResolved, true, nil
	}

	// Quoted replies always target this exact card, so free-form text answers on
	// choice cards with allow_note=true are accepted directly; bot_offer cards
	// require an explicit accept/reject command and return a friendly format guide
	// when quoted with free-form questions instead of triggering an error.
	parsed, matched, parseErr := parseDirectSingleItemReply(itemView, cleanedText, true)
	if parseErr != nil {
		c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, itemView.SessionID, parseErr.Error(), "invalid:"+itemView.ID)
		return bot.ID, derefOptionalString(itemView.SessionID), needsYouActionResolved, true, nil
	}
	if !matched {
		hint := "请回复有效选项编号，或引用本消息补充说明。"
		if itemView.Kind == inbox.KindBotOffer {
			hint = "请回复 1（批准创建）或 2（拒绝提案），可在编号后附补充备注。"
		}
		c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, itemView.SessionID, hint, "format_hint:"+itemView.ID)
		return bot.ID, derefOptionalString(itemView.SessionID), needsYouActionResolved, true, nil
	}
	outcome, resErr := c.resolveSingleItemAndWake(ctx, connRow, msg, peerKind, bot, itemView, parsed)
	if resErr != nil {
		if isAlreadyResolvedErr(ctx, resErr, c.inbox, itemView.ID) {
			c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, itemView.SessionID, needsYouAlreadyDoneText, "already_resolved:"+itemView.ID)
			return bot.ID, derefOptionalString(itemView.SessionID), needsYouActionResolved, true, nil
		}
		if notice, nonRetryable := classifyNonRetryableResolutionError(resErr); nonRetryable {
			c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, itemView.SessionID, notice, "failed:"+itemView.ID)
			return bot.ID, derefOptionalString(itemView.SessionID), needsYouActionResolved, true, nil
		}
		c.releaseInboundNeedsYouMessage(ctx, connRow.ID, msg.MessageID)
		return "", "", "", false, resErr
	}
	c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, itemView.SessionID, formatNeedsYouConfirmation(outcome), "confirmed:"+itemView.ID)
	return bot.ID, derefOptionalString(itemView.SessionID), needsYouActionResolved, true, nil
}

func (c *connectorNeedsYouCoordinator) handleMultiQuestionDirectReply(
	ctx context.Context,
	connRow *model.Connector,
	msg core.InboundMessage,
	peerKind core.PeerKind,
	botsByID map[string]*model.Bot,
	pendingItems []inbox.ItemView,
	cleanedText string,
) (string, string, string, bool, error) {
	first := pendingItems[0]
	plans, parseErr := parseMultiQuestionReplies(pendingItems, cleanedText)
	if parseErr != nil {
		reserved, rErr := c.claimInboundNeedsYouMessage(ctx, connRow.ID, msg.MessageID)
		if rErr != nil {
			return "", "", "", false, rErr
		}
		if !reserved {
			return "", "", needsYouActionIgnoredDuplicate, true, nil
		}
		c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, first.SessionID, parseErr.Error(), "invalid_multi")
		return first.BotID, derefOptionalString(first.SessionID), needsYouActionResolved, true, nil
	}

	reserved, rErr := c.claimInboundNeedsYouMessage(ctx, connRow.ID, msg.MessageID)
	if rErr != nil {
		return "", "", "", false, rErr
	}
	if !reserved {
		return "", "", needsYouActionIgnoredDuplicate, true, nil
	}

	summaries := make([]string, 0, len(plans))
	failedNotices := make([]string, 0)
	alreadyCount := 0
	mutatedCount := 0
	anyWoken := false
	allRejected := true
	var primaryBotID, primarySessID string
	for _, plan := range plans {
		item := pendingItems[plan.questionIdx]
		bot := botsByID[item.BotID]
		if bot == nil {
			continue
		}
		if primaryBotID == "" {
			primaryBotID = bot.ID
			primarySessID = derefOptionalString(item.SessionID)
		}
		outcome, err := c.resolveSingleItemAndWake(ctx, connRow, msg, peerKind, bot, &item, plan.parsed)
		if err != nil {
			if isAlreadyResolvedErr(ctx, err, c.inbox, item.ID) {
				alreadyCount++
				continue
			}
			if notice, nonRetryable := classifyNonRetryableResolutionError(err); nonRetryable {
				failedNotices = append(failedNotices, fmt.Sprintf("问题%d：%s", plan.questionIdx+1, notice))
				continue
			}
			// Critical idempotency invariant: if any earlier question already
			// mutated inbox_items, NEVER release the SQLite idempotency key or
			// return a retryable error that triggers Feishu replay of the whole
			// multi-question message against future cards.
			if mutatedCount > 0 {
				failedNotices = append(failedNotices, fmt.Sprintf("问题%d：系统繁忙未完成，请单独回复该待办", plan.questionIdx+1))
				break
			}
			c.releaseInboundNeedsYouMessage(ctx, connRow.ID, msg.MessageID)
			return "", "", "", false, err
		}
		mutatedCount++
		if outcome.sessionWoken {
			anyWoken = true
		}
		if !outcome.rejected {
			allRejected = false
		}
		summaries = append(summaries, fmt.Sprintf("问题%d=%s", plan.questionIdx+1, outcome.summary))
	}
	if len(summaries) == 0 && len(failedNotices) == 0 && alreadyCount > 0 {
		c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, first.SessionID, needsYouAlreadyDoneText, "already_resolved_multi")
		return first.BotID, derefOptionalString(first.SessionID), needsYouActionResolved, true, nil
	}
	if len(summaries) == 0 && len(failedNotices) > 0 {
		c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, first.SessionID, strings.Join(failedNotices, "；"), "failed_multi")
		return primaryBotID, primarySessID, needsYouActionResolved, true, nil
	}
	confirmText := formatNeedsYouConfirmation(needsYouResolveOutcome{
		summary:      strings.Join(summaries, "；"),
		sessionWoken: anyWoken,
		rejected:     allRejected && len(summaries) > 0,
	})
	if len(failedNotices) > 0 {
		confirmText += "（部分未完成：" + strings.Join(failedNotices, "；") + "）"
	}
	c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, first.SessionID, confirmText, "confirmed_multi")
	return primaryBotID, primarySessID, needsYouActionResolved, true, nil
}

func inboundNeedsYouIdemKey(connectorID, messageID string) string {
	cleanCID := strings.TrimSpace(connectorID)
	cleanMsg := strings.TrimSpace(messageID)
	if cleanCID == "" || cleanMsg == "" {
		return ""
	}
	return "feishu_needs_you:" + cleanCID + ":" + cleanMsg
}

func (c *connectorNeedsYouCoordinator) isInboundNeedsYouMessageClaimed(
	ctx context.Context,
	connectorID, messageID string,
) (bool, error) {
	if c == nil || c.db == nil {
		return false, nil
	}
	key := inboundNeedsYouIdemKey(connectorID, messageID)
	if key == "" {
		return false, nil
	}
	_, found, err := c.db.Idempotency().Lookup(ctx, key, "FEISHU", "needs_you_inbound", strings.TrimSpace(connectorID))
	if err != nil {
		if errors.Is(err, errno.IdempotencyConflict) {
			return true, nil
		}
		return false, err
	}
	return found, nil
}

func (c *connectorNeedsYouCoordinator) claimInboundNeedsYouMessage(
	ctx context.Context,
	connectorID, messageID string,
) (bool, error) {
	if c == nil || c.db == nil {
		return true, nil
	}
	key := inboundNeedsYouIdemKey(connectorID, messageID)
	if key == "" {
		return true, nil
	}
	return c.db.Idempotency().TryReserve(ctx, &model.IdempotencyKey{
		IdemKey:      key,
		Method:       "FEISHU",
		Route:        "needs_you_inbound",
		RequestHash:  strings.TrimSpace(connectorID),
		StatusCode:   200,
		ResponseJSON: "{}",
	}, needsYouInboundIdemTTL)
}

func (c *connectorNeedsYouCoordinator) releaseInboundNeedsYouMessage(
	ctx context.Context,
	connectorID, messageID string,
) {
	if c == nil || c.db == nil {
		return
	}
	key := inboundNeedsYouIdemKey(connectorID, messageID)
	if key == "" {
		return
	}
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = c.db.WriteTx(cleanCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, err := tx.IdempotencyKey.WithContext(cleanCtx).Where(tx.IdempotencyKey.IdemKey.Eq(key)).Delete()
		return nil, err
	})
}

func (c *connectorNeedsYouCoordinator) resolveSingleItemAndWake(
	ctx context.Context,
	connRow *model.Connector,
	msg core.InboundMessage,
	peerKind core.PeerKind,
	bot *model.Bot,
	snapshot *inbox.ItemView,
	parsed parsedSingleNeedsYouReply,
) (needsYouResolveOutcome, error) {
	unlock := c.itemLocks.Lock(snapshot.ID)
	defer unlock()

	// Re-fetch latest ItemView for up-to-date Revision and ArgsHash before CAS.
	latest, err := c.inbox.GetItem(ctx, snapshot.ID)
	if err != nil {
		return needsYouResolveOutcome{}, err
	}
	if latest.State != inbox.StatePending || c.isInboxViewExpired(latest) {
		return needsYouResolveOutcome{}, errNeedsYouAlreadyResolved
	}

	targetSessionID := derefOptionalString(latest.SessionID)
	boundToFeishu := targetSessionID != "" && c.isSessionBoundToConnectorPeer(ctx, connRow.ID, msg.PeerID, targetSessionID)

	var (
		sub             *sse.Subscription
		prevActiveRunID string
		prevLatestRunID string
		beforeISO       string
	)
	if boundToFeishu && c.sessions != nil {
		beforeISO = c.db.NowISO()
		if c.sessions.Scheduler() != nil {
			if active := c.sessions.Scheduler().ActiveRunID(targetSessionID); active != nil {
				prevActiveRunID = strings.TrimSpace(*active)
			}
		}
		prevLatestRunID = c.lookupLatestRunIDForSession(ctx, targetSessionID)
		if c.sessions.Bus() != nil && !c.sessions.Bus().IsClosed() {
			sub, _ = c.sessions.Bus().Subscribe(targetSessionID, "")
		}
	}
	closeSubIfUnused := func() {
		if sub != nil {
			sub.Close()
			sub = nil
		}
	}
	defer closeSubIfUnused()

	rev := latest.Revision
	switch latest.Kind {
	case inbox.KindChoice:
		if c.workItems == nil {
			return needsYouResolveOutcome{}, errno.ServiceUnavailable.WithMessage("Work item service is not configured.")
		}
		var choiceMeta storedChoicePayloadView
		_ = json.Unmarshal(latest.Payload, &choiceMeta)
		choiceCommentID := derefOptionalString(choiceMeta.CommentID)

		decToken := "selected"
		if parsed.dismiss {
			decToken = "dismissed"
		}
		resView, rErr := c.workItems.ResolveChoiceInbox(ctx, c.inbox, latest.ID, inbox.ResolveInput{
			Decision: inbox.ChoiceResolutionDecision{
				Kind:              string(inbox.KindChoice),
				Decision:          &decToken,
				SelectedOptionIDs: parsed.selectedOptionIDs,
			},
			ExpectedRevision: &rev,
			ExpectedArgsHash: latest.ArgsHash,
			DecidedVia:       "feishu",
			Note:             parsed.note,
		}, c.askWaiters)
		if rErr != nil {
			return needsYouResolveOutcome{}, rErr
		}
		// If the choice item was standalone (not linked to a work_item ask comment)
		// and had no inline --wait waiter, wake the idle originating session directly.
		var fallbackSubRes *scheduler.RunSubmissionResult
		if resView.ResumedVia == "none" && !parsed.dismiss && targetSessionID != "" {
			fallbackSubRes = c.wakeIdleStandaloneChoiceSession(ctx, bot, targetSessionID, latest, parsed)
		}
		sessionWoken := resView.ResumedVia == "inline" || resView.ResumedVia == "durable_resume" || fallbackSubRes != nil
		if boundToFeishu && c.inboundBridge != nil {
			if subRes, ok := c.locateChoiceWakeSubmission(
				ctx, targetSessionID, prevActiveRunID, prevLatestRunID, choiceCommentID, beforeISO, resView.ResumedVia, fallbackSubRes,
			); ok {
				handedSub := sub
				sub = nil
				c.inboundBridge.spawnOutboundReplyWaiter(ctx, connRow.ID, msg, peerKind, targetSessionID, subRes, handedSub)
			}
		}
		return needsYouResolveOutcome{
			summary:      formatConfirmedSummary(parsed.selectedSummary, parsed.note),
			sessionWoken: sessionWoken,
			rejected:     parsed.dismiss,
		}, nil

	case inbox.KindBotOffer:
		if c.sessions == nil {
			return needsYouResolveOutcome{}, errno.ServiceUnavailable.WithMessage("Session service is not configured.")
		}
		offerResp, rErr := c.sessions.ResolveBotOfferByID(ctx, latest.ID, sessionsvc.ResolveBotOfferRequest{
			Action:           parsed.offerAction,
			ExpectedRevision: &rev,
			ExpectedArgsHash: latest.ArgsHash,
			DecidedVia:       "feishu",
			Note:             parsed.note,
		})
		if rErr != nil {
			return needsYouResolveOutcome{}, rErr
		}
		sessionWoken := offerResp != nil && offerResp.SessionWoken != nil && *offerResp.SessionWoken
		if boundToFeishu && c.inboundBridge != nil && sessionWoken && offerResp.WakeRunID != nil {
			handedSub := sub
			sub = nil
			c.inboundBridge.spawnOutboundReplyWaiter(ctx, connRow.ID, msg, peerKind, targetSessionID, scheduler.RunSubmissionResult{
				Disposition: scheduler.DispositionStarted,
				RunID:       offerResp.WakeRunID,
			}, handedSub)
		}
		sum := parsed.offerSummary
		if offerResp != nil && offerResp.CreatedBotName != nil && strings.TrimSpace(*offerResp.CreatedBotName) != "" {
			sum = fmt.Sprintf("批准创建 Bot %s", strings.TrimSpace(*offerResp.CreatedBotName))
		}
		return needsYouResolveOutcome{
			summary:      formatConfirmedSummary(sum, parsed.note),
			sessionWoken: sessionWoken,
			rejected:     parsed.offerAction == "reject",
		}, nil

	default:
		return needsYouResolveOutcome{}, errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported Needs you kind %q.", latest.Kind))
	}
}

func (c *connectorNeedsYouCoordinator) lookupLatestRunIDForSession(ctx context.Context, sessionID string) string {
	if c == nil || c.db == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	r := c.db.ReaderQuery.Run
	row, err := r.WithContext(ctx).
		Select(r.ID).
		Where(r.SessionID.Eq(strings.TrimSpace(sessionID))).
		Order(r.CreatedAt.Desc(), r.ID.Desc()).
		First()
	if err != nil || row == nil {
		return ""
	}
	return strings.TrimSpace(row.ID)
}

func (c *connectorNeedsYouCoordinator) locateChoiceWakeSubmission(
	ctx context.Context,
	sessionID, prevActiveRunID, prevLatestRunID, choiceCommentID, beforeISO, resumedVia string,
	fallbackSubRes *scheduler.RunSubmissionResult,
) (scheduler.RunSubmissionResult, bool) {
	if c.sessions == nil || c.sessions.Scheduler() == nil || sessionID == "" {
		return scheduler.RunSubmissionResult{}, false
	}
	if fallbackSubRes != nil {
		return *fallbackSubRes, true
	}
	switch resumedVia {
	case "inline":
		runID := prevActiveRunID
		if runID == "" {
			if active := c.sessions.Scheduler().ActiveRunID(sessionID); active != nil {
				runID = strings.TrimSpace(*active)
			}
		}
		if runID == "" {
			return scheduler.RunSubmissionResult{}, false
		}
		return scheduler.RunSubmissionResult{
			Disposition: scheduler.DispositionStarted,
			RunID:       &runID,
		}, true

	case "durable_resume":
		if active := c.sessions.Scheduler().ActiveRunID(sessionID); active != nil {
			curID := strings.TrimSpace(*active)
			if curID != "" && curID != prevActiveRunID && curID != prevLatestRunID {
				return scheduler.RunSubmissionResult{
					Disposition: scheduler.DispositionStarted,
					RunID:       &curID,
				}, true
			}
		}
		// Check whether WakeSession queued a turn behind prevActiveRunID, preferring
		// exact wiask:<comment_id> correlation before matching newly queued items.
		q := c.db.ReaderQuery.RunQueueItem
		if choiceCommentID != "" {
			if qRow, qErr := q.WithContext(ctx).
				Where(
					q.SessionID.Eq(sessionID),
					q.InputID.Eq("wiask:"+choiceCommentID),
					q.Status.In(string(scheduler.QueueStatusQueued), string(scheduler.QueueStatusSteering)),
				).
				First(); qErr == nil && qRow != nil {
				qid := qRow.ID
				var prevPtr *string
				if prevActiveRunID != "" {
					p := prevActiveRunID
					prevPtr = &p
				}
				return scheduler.RunSubmissionResult{
					Disposition: scheduler.DispositionQueued,
					RunID:       prevPtr,
					QueueItemID: &qid,
				}, true
			}
		}
		qQuery := q.WithContext(ctx).Where(
			q.SessionID.Eq(sessionID),
			q.Status.In(string(scheduler.QueueStatusQueued), string(scheduler.QueueStatusSteering)),
		)
		if beforeISO != "" {
			qQuery = qQuery.Where(q.CreatedAt.Gte(beforeISO))
		}
		if qRow, qErr := qQuery.Order(q.CreatedAt.Desc(), q.ID.Desc()).First(); qErr == nil && qRow != nil {
			qid := qRow.ID
			var prevPtr *string
			if prevActiveRunID != "" {
				p := prevActiveRunID
				prevPtr = &p
			}
			return scheduler.RunSubmissionResult{
				Disposition: scheduler.DispositionQueued,
				RunID:       prevPtr,
				QueueItemID: &qid,
			}, true
		}
		// Fast-completed new run fallback: strictly exclude prevLatestRunID,
		// prevActiveRunID, and any historical run created before beforeISO so we
		// never replay a prior completed run's assistant message.
		r := c.db.ReaderQuery.Run
		runQuery := r.WithContext(ctx).Where(r.SessionID.Eq(sessionID))
		if prevLatestRunID != "" {
			runQuery = runQuery.Where(r.ID.Neq(prevLatestRunID))
		}
		if prevActiveRunID != "" && prevActiveRunID != prevLatestRunID {
			runQuery = runQuery.Where(r.ID.Neq(prevActiveRunID))
		}
		if beforeISO != "" {
			runQuery = runQuery.Where(r.CreatedAt.Gte(beforeISO))
		}
		if rRow, rErr := runQuery.Order(r.CreatedAt.Desc(), r.ID.Desc()).First(); rErr == nil && rRow != nil {
			rid := rRow.ID
			return scheduler.RunSubmissionResult{
				Disposition: scheduler.DispositionStarted,
				RunID:       &rid,
			}, true
		}
	}
	return scheduler.RunSubmissionResult{}, false
}

func (c *connectorNeedsYouCoordinator) wakeIdleStandaloneChoiceSession(
	ctx context.Context,
	bot *model.Bot,
	sessionID string,
	itemView *inbox.ItemView,
	parsed parsedSingleNeedsYouReply,
) *scheduler.RunSubmissionResult {
	if c.sessions == nil || c.sessions.Scheduler() == nil || bot == nil || bot.Enabled == 0 || bot.Paused != 0 || bot.ArchivedAt != nil {
		return nil
	}
	if c.sessions.Scheduler().ActiveRunID(sessionID) != nil {
		return nil
	}
	s := c.db.ReaderQuery.Session
	sessRow, err := s.WithContext(ctx).Where(s.ID.Eq(sessionID)).First()
	if err != nil || sessRow == nil || sessRow.ArchivedAt != nil {
		return nil
	}
	r := c.db.ReaderQuery.Run
	busyCnt, err := r.WithContext(ctx).
		Where(
			r.SessionID.Eq(sessionID),
			r.Status.In(
				string(scheduler.RunStatusQueued),
				string(scheduler.RunStatusRunning),
				string(scheduler.RunStatusWaitingForUser),
				string(scheduler.RunStatusWaitingForPeer),
			),
		).
		Count()
	if err != nil || busyCnt > 0 {
		return nil
	}

	var payload storedChoicePayloadView
	_ = json.Unmarshal(itemView.Payload, &payload)
	question := firstNonEmptyStr(strings.TrimSpace(payload.Question), strings.TrimSpace(itemView.Title))

	var b strings.Builder
	fmt.Fprintf(&b, "[System Receipt: Needs You Choice Resolved]\nInbox item %s answered via Feishu.\nQuestion: %s\n", itemView.ID, question)
	if parsed.selectedSummary != "" {
		fmt.Fprintf(&b, "Selected: %s\n", parsed.selectedSummary)
	}
	if parsed.note != nil && strings.TrimSpace(*parsed.note) != "" {
		fmt.Fprintf(&b, "User note: %s\n", strings.TrimSpace(*parsed.note))
	}
	b.WriteString("Continue execution with this decision.")

	subRes, err := c.sessions.Scheduler().SubmitMessage(
		ctx,
		sessionID,
		scheduler.RunInputItem{
			InputID:    "feishu_choice_wake:" + itemView.ID,
			Text:       b.String(),
			SourceKind: "choice_inbox_resolved",
		},
		scheduler.DeliveryAuto,
		"approval_resume",
		nil,
	)
	if err != nil {
		return nil
	}
	return &subRes
}

func (c *connectorNeedsYouCoordinator) isSessionBoundToConnectorPeer(
	ctx context.Context,
	connectorID, peerID, sessionID string,
) bool {
	cleanCID := strings.TrimSpace(connectorID)
	cleanPeer := strings.TrimSpace(peerID)
	cleanSID := strings.TrimSpace(sessionID)
	if cleanCID == "" || cleanPeer == "" || cleanSID == "" {
		return false
	}
	cr := c.db.ReaderQuery.ConnectorRoute
	if cnt, err := cr.WithContext(ctx).
		Where(
			cr.ConnectorID.Eq(cleanCID),
			cr.PeerID.Eq(cleanPeer),
			cr.ActiveSessionID.Eq(cleanSID),
		).
		Count(); err == nil && cnt > 0 {
		return true
	}
	o := c.db.ReaderQuery.OutboxItem
	if cnt, err := o.WithContext(ctx).
		Where(
			o.ConnectorID.Eq(cleanCID),
			o.PeerID.Eq(cleanPeer),
			o.SessionID.Eq(cleanSID),
			o.Kind.Eq(string(core.OutboxKindReply)),
		).
		Count(); err == nil && cnt > 0 {
		return true
	}
	return false
}

// allowDirectFreeTextForSinglePending enables unquoted free-form text answers
// ONLY when all three strict preconditions hold:
//  1. The inbound message arrived in a direct message (peerKind == PeerKindDM).
//  2. The pending choice belongs to the Feishu session directly bound to this
//     (connectorID, peerID) — never a non-Feishu desktop session pushed via Tier-2.
//  3. That session has a run explicitly paused in waiting_for_user state.
func (c *connectorNeedsYouCoordinator) allowDirectFreeTextForSinglePending(
	ctx context.Context,
	connectorID, peerID string,
	peerKind core.PeerKind,
	item inbox.ItemView,
) bool {
	if peerKind != core.PeerKindDM || item.Kind != inbox.KindChoice {
		return false
	}
	if item.SessionID == nil || strings.TrimSpace(*item.SessionID) == "" {
		return false
	}
	sid := strings.TrimSpace(*item.SessionID)
	if !c.isSessionBoundToConnectorPeer(ctx, connectorID, peerID, sid) {
		return false
	}
	r := c.db.ReaderQuery.Run
	cnt, err := r.WithContext(ctx).
		Where(r.SessionID.Eq(sid), r.Status.Eq(string(scheduler.RunStatusWaitingForUser))).
		Count()
	return err == nil && cnt > 0
}

func (c *connectorNeedsYouCoordinator) sendFeishuNotice(
	ctx context.Context,
	connectorID string,
	inboundMsg core.InboundMessage,
	peerKind core.PeerKind,
	sessionID *string,
	text, idemSuffix string,
) {
	if c.outbox == nil || strings.TrimSpace(text) == "" {
		return
	}
	msgKey := strings.TrimSpace(inboundMsg.MessageID)
	var replyTo *string
	if msgKey != "" {
		replyTo = &msgKey
	} else {
		msgKey = c.db.NowISO()
	}
	item, err := c.outbox.Enqueue(ctx, core.OutboxEnqueueInput{
		ConnectorID: connectorID,
		PeerID:      inboundMsg.PeerID,
		Text:        text,
		IdemKey:     fmt.Sprintf("needs_you_ack:%s:%s:%s", connectorID, msgKey, idemSuffix),
		Kind:        core.OutboxKindReply,
		ReplyTo:     replyTo,
		SessionID:   sessionID,
		Metadata: map[string]string{
			"peer_kind":          string(peerKind),
			"inbound_message_id": msgKey,
		},
	})
	if err != nil {
		slog.WarnContext(ctx, "connector needs_you ack enqueue failed", "connector_id", connectorID, "err", err)
		return
	}
	if _, dErr := c.outbox.DeliverItem(ctx, item.ID); dErr != nil {
		slog.DebugContext(ctx, "connector needs_you ack delivery deferred to retry worker",
			"connector_id", connectorID, "outbox_id", item.ID, "err", dErr)
	}
}

func (c *connectorNeedsYouCoordinator) recordExternalMessageInbox(connectorID, peerID, externalMsgID, inboxItemID string) {
	cleanExt := strings.TrimSpace(externalMsgID)
	cleanInb := strings.TrimSpace(inboxItemID)
	if cleanExt == "" || cleanInb == "" {
		return
	}
	key := externalMessageCacheKey(connectorID, peerID, cleanExt)
	c.mu.Lock()
	if c.extMsgToInboxID != nil {
		c.extMsgToInboxID.Add(key, cleanInb)
	}
	c.mu.Unlock()
}

func (c *connectorNeedsYouCoordinator) lookupInboxItemForExternalMessage(
	ctx context.Context,
	connectorID, peerID, externalMsgID string,
) (inboxItemID string, samePeer bool) {
	cleanPeer := strings.TrimSpace(peerID)
	cleanExt := strings.TrimSpace(externalMsgID)
	if cleanExt == "" {
		return "", false
	}
	cacheKey := externalMessageCacheKey(connectorID, cleanPeer, cleanExt)
	c.mu.Lock()
	var cached string
	if c.extMsgToInboxID != nil {
		cached, _ = c.extMsgToInboxID.Get(cacheKey)
	}
	c.mu.Unlock()
	if cached != "" {
		return cached, true
	}

	o := c.db.ReaderQuery.OutboxItem
	rows, err := o.WithContext(ctx).
		Where(
			o.ConnectorID.Eq(connectorID),
			o.Kind.Eq(string(core.OutboxKindInboxPrompt)),
		).
		Order(o.CreatedAt.Desc(), o.ID.Desc()).
		Limit(100).
		Find()
	if err != nil {
		return "", false
	}
	for _, row := range rows {
		var payload struct {
			ExternalIDs []string          `json:"external_ids"`
			Metadata    map[string]string `json:"metadata"`
		}
		if json.Unmarshal([]byte(row.PayloadJSON), &payload) != nil {
			continue
		}
		if !slices.Contains(payload.ExternalIDs, cleanExt) {
			continue
		}
		inbID := strings.TrimSpace(payload.Metadata["inbox_item_id"])
		if inbID == "" {
			inbID = parseInboxIDFromNeedsYouIdemKey(row.IdemKey)
		}
		if inbID != "" {
			matchedPeer := strings.TrimSpace(row.PeerID) == cleanPeer
			if matchedPeer {
				c.recordExternalMessageInbox(connectorID, cleanPeer, cleanExt, inbID)
			}
			return inbID, matchedPeer
		}
	}
	return "", false
}

func (c *connectorNeedsYouCoordinator) findActivePendingItemsForPeer(
	ctx context.Context,
	connRow *model.Connector,
	msg core.InboundMessage,
	mentionedBot *model.Bot,
	botsByID map[string]*model.Bot,
	whitelist []*model.ConnectorWhitelist,
	peerKind core.PeerKind,
) ([]inbox.ItemView, error) {
	cleanPeer := strings.TrimSpace(msg.PeerID)
	sessionSet := make(map[string]struct{})
	inboxIDSet := make(map[string]struct{})

	// 1. If quoting a regular session reply message, scope to that session.
	if msg.ReplyToID != nil && strings.TrimSpace(*msg.ReplyToID) != "" && c.inboundBridge != nil {
		if sid := c.inboundBridge.lookupSessionForExternalMessage(ctx, connRow.ID, cleanPeer, *msg.ReplyToID); sid != "" {
			sessionSet[sid] = struct{}{}
		}
	}

	// 2. Sessions bound via connector_routes on (connector_id, peer_id).
	cr := c.db.ReaderQuery.ConnectorRoute
	if routes, err := cr.WithContext(ctx).
		Where(cr.ConnectorID.Eq(connRow.ID), cr.PeerID.Eq(cleanPeer)).
		Find(); err == nil {
		for _, r := range routes {
			if r == nil || botsByID[r.BotID] == nil {
				continue
			}
			if mentionedBot != nil && r.BotID != mentionedBot.ID {
				continue
			}
			if sid := strings.TrimSpace(r.ActiveSessionID); sid != "" {
				sessionSet[sid] = struct{}{}
			}
		}
	}

	// 3. Pending items notified directly to (connector_id, peer_id) via outbox_items
	// (covers non-Feishu Desktop/Automation sessions pushed to Feishu DM).
	o := c.db.ReaderQuery.OutboxItem
	if prompts, err := o.WithContext(ctx).
		Where(
			o.ConnectorID.Eq(connRow.ID),
			o.PeerID.Eq(cleanPeer),
			o.Kind.Eq(string(core.OutboxKindInboxPrompt)),
		).
		Order(o.CreatedAt.Desc(), o.ID.Desc()).
		Limit(100).
		Find(); err == nil {
		for _, p := range prompts {
			if p == nil {
				continue
			}
			if p.SessionID != nil && strings.TrimSpace(*p.SessionID) != "" {
				sessionSet[strings.TrimSpace(*p.SessionID)] = struct{}{}
			}
			var payload struct {
				Metadata map[string]string `json:"metadata"`
			}
			if json.Unmarshal([]byte(p.PayloadJSON), &payload) == nil {
				if id := strings.TrimSpace(payload.Metadata["inbox_item_id"]); id != "" {
					inboxIDSet[id] = struct{}{}
				}
			}
			if id := parseInboxIDFromNeedsYouIdemKey(p.IdemKey); id != "" {
				inboxIDSet[id] = struct{}{}
			}
		}
	}

	if len(sessionSet) == 0 && len(inboxIDSet) == 0 {
		return nil, nil
	}

	tbl := c.db.ReaderQuery.InboxItem
	candidates := make(map[string]*model.InboxItem)
	if len(sessionSet) > 0 {
		sids := make([]string, 0, len(sessionSet))
		for sid := range sessionSet {
			sids = append(sids, sid)
		}
		rows, err := tbl.WithContext(ctx).
			Where(
				tbl.SessionID.In(sids...),
				tbl.State.Eq(string(inbox.StatePending)),
				tbl.Kind.In(string(inbox.KindChoice), string(inbox.KindBotOffer)),
			).
			Find()
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r != nil {
				candidates[r.ID] = r
			}
		}
	}
	if len(inboxIDSet) > 0 {
		ids := make([]string, 0, len(inboxIDSet))
		for id := range inboxIDSet {
			if _, already := candidates[id]; !already {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			rows, err := tbl.WithContext(ctx).
				Where(
					tbl.ID.In(ids...),
					tbl.State.Eq(string(inbox.StatePending)),
					tbl.Kind.In(string(inbox.KindChoice), string(inbox.KindBotOffer)),
				).
				Find()
			if err != nil {
				return nil, err
			}
			for _, r := range rows {
				if r != nil {
					candidates[r.ID] = r
				}
			}
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	var authRes core.AuthModeResolver
	if c.inboundBridge != nil {
		authRes = c.inboundBridge.authResolver
	}
	views := make([]inbox.ItemView, 0, len(candidates))
	for _, r := range candidates {
		bot := botsByID[r.BotID]
		if bot == nil {
			continue
		}
		if mentionedBot != nil && bot.ID != mentionedBot.ID {
			continue
		}
		if err := core.EnforceInboundRoutingCompliance(
			ctx, bot, cleanPeer, peerKind, json.RawMessage(connRow.ConfigJSON), whitelist, authRes,
		); err != nil {
			continue
		}
		v := inbox.RowToView(r)
		if c.isInboxViewExpired(&v) {
			continue
		}
		views = append(views, v)
	}
	slices.SortFunc(views, func(a, b inbox.ItemView) int {
		if c := cmp.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return views, nil
}

func (c *connectorNeedsYouCoordinator) findJustResolvedPromptItem(
	ctx context.Context,
	connectorID, peerID string,
	botsByID map[string]*model.Bot,
) *inbox.ItemView {
	o := c.db.ReaderQuery.OutboxItem
	latestRows, err := o.WithContext(ctx).
		Where(o.ConnectorID.Eq(connectorID), o.PeerID.Eq(strings.TrimSpace(peerID))).
		Order(o.CreatedAt.Desc(), o.ID.Desc()).
		Limit(1).
		Find()
	if err != nil || len(latestRows) == 0 || latestRows[0] == nil {
		return nil
	}
	latestOut := latestRows[0]
	if latestOut.Kind != string(core.OutboxKindInboxPrompt) {
		return nil
	}
	var payload struct {
		Metadata map[string]string `json:"metadata"`
	}
	_ = json.Unmarshal([]byte(latestOut.PayloadJSON), &payload)
	inbID := strings.TrimSpace(payload.Metadata["inbox_item_id"])
	if inbID == "" {
		inbID = parseInboxIDFromNeedsYouIdemKey(latestOut.IdemKey)
	}
	if inbID == "" {
		return nil
	}
	itemView, err := c.inbox.GetItem(ctx, inbID)
	if err != nil || itemView == nil || itemView.State == inbox.StatePending {
		return nil
	}
	if botsByID[itemView.BotID] == nil {
		return nil
	}
	// Only intercept strict quick-reply races within a short grace window after
	// resolution so normal chat messages sent later are never misclassified.
	if itemView.ResolvedAt == nil || strings.TrimSpace(*itemView.ResolvedAt) == "" {
		return nil
	}
	resolvedAt, parseErr := dal.ParseISO(*itemView.ResolvedAt)
	if parseErr != nil {
		return nil
	}
	if c.db.Now().Sub(resolvedAt) > needsYouJustResolvedWindow {
		return nil
	}
	return itemView
}

func (c *connectorNeedsYouCoordinator) loadActiveBot(ctx context.Context, botID string) (*model.Bot, bool) {
	b := c.db.ReaderQuery.Bot
	row, err := b.WithContext(ctx).Where(b.ID.Eq(strings.TrimSpace(botID))).First()
	if err != nil || row == nil {
		return nil, false
	}
	if row.Enabled == 0 || row.Paused != 0 || row.ArchivedAt != nil {
		return nil, false
	}
	return row, true
}

func (c *connectorNeedsYouCoordinator) isInboxViewExpired(item *inbox.ItemView) bool {
	if item == nil || item.ExpiresAt == nil || strings.TrimSpace(*item.ExpiresAt) == "" {
		return false
	}
	exp, err := dal.ParseISO(*item.ExpiresAt)
	if err != nil {
		return false
	}
	return !exp.After(c.db.Now())
}

// --- Security & Quick-Reply Grammar Helpers ---

func extractExplicitOwnerPeerID(configJSON string) string {
	trimmed := strings.TrimSpace(configJSON)
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		return ""
	}
	var parsed struct {
		OwnerPeerID string `json:"owner_peer_id"`
	}
	if json.Unmarshal([]byte(trimmed), &parsed) != nil {
		return ""
	}
	return strings.TrimSpace(parsed.OwnerPeerID)
}

func resolveEffectiveOwnerPeerID(configJSON string, whitelist []*model.ConnectorWhitelist) string {
	if explicit := extractExplicitOwnerPeerID(configJSON); explicit != "" {
		return explicit
	}
	if inferred := core.ExtractOwnerPeerID(json.RawMessage(configJSON), whitelist); inferred != "" {
		return inferred
	}
	var singleDM string
	dmCount := 0
	for _, w := range whitelist {
		if w != nil && w.PeerKind == string(core.PeerKindDM) && strings.TrimSpace(w.PeerID) != "" {
			singleDM = strings.TrimSpace(w.PeerID)
			dmCount++
		}
	}
	if dmCount == 1 {
		return singleDM
	}
	return ""
}

// isInboundSenderAuthorizedForApproval enforces strict approval authorization
// across both DM and group chats:
//   - The peer channel must be whitelisted in ConnectorWhitelist.
//   - When explicit owner_peer_id is configured on the connector, ONLY that
//     owner identity may approve or reject Needs you items (both DM and group).
//   - For high-privilege KindBotOffer items or bots configured with
//     who_can_ask="owner_only", the sender must strictly match the effective
//     owner identity (failing closed if no unambiguous owner exists).
//   - In group chats without explicit owner restriction, fail-closed unless
//     sender_open_id matches a whitelisted human DM member.
func isInboundSenderAuthorizedForApproval(
	configJSON string,
	msg core.InboundMessage,
	whitelist []*model.ConnectorWhitelist,
	peerKind core.PeerKind,
	targetItems []inbox.ItemView,
	botsByID map[string]*model.Bot,
) bool {
	if !isInboundPeerWhitelisted(msg.PeerID, whitelist) {
		return false
	}
	senderID := strings.TrimSpace(msg.Metadata["sender_open_id"])
	if peerKind != core.PeerKindGroup && senderID == "" {
		senderID = strings.TrimSpace(msg.PeerID)
	}
	if senderID == "" {
		return false
	}

	explicitOwner := extractExplicitOwnerPeerID(configJSON)
	if explicitOwner != "" {
		return senderID == explicitOwner
	}

	requireOwnerOnly := false
	for i := range targetItems {
		if targetItems[i].Kind == inbox.KindBotOffer {
			requireOwnerOnly = true
			break
		}
		if bot := botsByID[targetItems[i].BotID]; bot != nil &&
			strings.EqualFold(strings.TrimSpace(bot.WhoCanAsk), "owner_only") {
			requireOwnerOnly = true
			break
		}
	}
	if requireOwnerOnly {
		effectiveOwner := resolveEffectiveOwnerPeerID(configJSON, whitelist)
		return effectiveOwner != "" && senderID == effectiveOwner
	}

	if peerKind != core.PeerKindGroup {
		return true
	}
	for _, w := range whitelist {
		if w != nil && w.PeerKind == string(core.PeerKindDM) && strings.TrimSpace(w.PeerID) == senderID {
			return true
		}
	}
	return false
}

// stripLeadingMentionedBot strips a leading "@BotName" mention safely using
// rune slicing and strings.EqualFold rather than byte offsets from
// strings.ToLower, preventing out-of-bounds panics or UTF-8 corruption when
// input contains Unicode characters whose lowercase forms change byte length.
func stripLeadingMentionedBot(raw string, allowedBots []*model.Bot) (*model.Bot, string) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "@") || len(allowedBots) == 0 {
		return matchMentionedAllowedBot(trimmed, allowedBots), trimmed
	}
	afterAtRunes := []rune(trimmed[1:])
	sorted := make([]*model.Bot, len(allowedBots))
	copy(sorted, allowedBots)
	slices.SortFunc(sorted, func(a, b *model.Bot) int {
		return cmp.Compare(utf8.RuneCountInString(b.Name), utf8.RuneCountInString(a.Name))
	})
	for _, bot := range sorted {
		for _, cand := range []string{strings.TrimSpace(bot.Name), strings.TrimSpace(bot.NameKey)} {
			clean := strings.TrimPrefix(cand, "@")
			if clean == "" {
				continue
			}
			candRunes := []rune(clean)
			if len(afterAtRunes) < len(candRunes) {
				continue
			}
			if !strings.EqualFold(string(afterAtRunes[:len(candRunes)]), clean) {
				continue
			}
			restRunes := afterAtRunes[len(candRunes):]
			if len(restRunes) > 0 && isBotHandleContinuation(restRunes[0]) {
				continue
			}
			rest := strings.TrimLeftFunc(string(restRunes), func(r rune) bool {
				return unicode.IsSpace(r) || r == ':' || r == '：' || r == ',' || r == '，'
			})
			return bot, strings.TrimSpace(rest)
		}
	}
	return matchMentionedAllowedBot(trimmed, allowedBots), trimmed
}

type multiQuestionReplyPlan struct {
	questionIdx int
	parsed      parsedSingleNeedsYouReply
}

func parseMultiQuestionPairToken(tok string) (qNum int, optPart string, ok bool) {
	qPart, right, hasColon := cutColonPair(tok)
	if !hasColon || qPart == "" || right == "" {
		return 0, "", false
	}
	qVal, overflow, intOK := parseUnsignedIntStrict(qPart)
	if !intOK || overflow {
		return 0, "", false
	}
	if _, note, _, hasNums := extractLeadingNumberSelection(right, true); hasNums && note == "" {
		return qVal, right, true
	}
	if classifyApprovalKeyword(right) != 0 {
		return qVal, right, true
	}
	return 0, "", false
}

func isValidMultiQuestionPairToken(tok string) bool {
	_, _, ok := parseMultiQuestionPairToken(tok)
	return ok
}

// normalizeMultiQuestionTokens normalizes multi-question Feishu reply inputs
// into space-delimited tokens shared by looksLikeMultiQuestionSyntax,
// parseMultiQuestionReplies, and isPureMultiQuestionQuickReply:
//   - Replaces semicolons and newlines with spaces.
//   - Splits ASCII/full-width commas ("," / "，") into spaces when followed by
//     either another question header ("<digits>\s*[:：]") or non-numeric prose
//     (e.g. trailing note), while preserving intra-option multi-select commas
//     such as ",3" in "1:1,3，2:2" and "1:1,3,2:2".
//   - When at least 2 question headers ("<digits>\s*[:：]") are present, folds
//     whitespace around the colon (and after intra-option commas) so inputs
//     such as "1: 1 2: 2", "1: 1，2: 2", and "1： 1，2： 2" tokenize cleanly into
//     ["1:1", "2:2"] without affecting single-question colon notes such as
//     "1: 先灰度观察".
func normalizeMultiQuestionTokens(text string) []string {
	s := strings.NewReplacer("；", " ", ";", " ", "\n", " ", "\r", " ").Replace(strings.TrimSpace(text))
	if s == "" {
		return nil
	}
	s = splitMultiQuestionDelimiters(s)
	if countQuestionColonHeaders(s) >= 2 {
		s = foldMultiQuestionHeaderSpaces(s)
	}
	fields := strings.Fields(s)
	// Also normalize a single bare "<q>:" / "<q>：" header followed by a valid
	// option token (e.g. "2: 1", "1: 2", "1: 2 先灰度") into "<q>:<opt>", while
	// leaving prose notes like "1: 先灰度观察" untouched (and letting
	// looksLikeMultiQuestionSyntax exclude time/quantifier notes such as
	// "1: 15 分钟后执行").
	if len(fields) >= 2 && isBareQuestionColonHeader(fields[0]) && isValidMultiQuestionPairToken(fields[0]+fields[1]) {
		merged := make([]string, 0, len(fields)-1)
		merged = append(merged, fields[0]+fields[1])
		merged = append(merged, fields[2:]...)
		return merged
	}
	return fields
}

func isBareQuestionColonHeader(tok string) bool {
	qPart, right, hasColon := cutColonPair(tok)
	if !hasColon || qPart == "" || right != "" {
		return false
	}
	_, overflow, ok := parseUnsignedIntStrict(qPart)
	return ok && !overflow
}

func splitMultiQuestionDelimiters(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		if r == ',' || r == '，' {
			afterWS := skipSpaceRunes(s, i+w)
			if matchesQuestionColonHeaderAt(s, afterWS) || !startsWithSignedDigitAt(s, afterWS) {
				b.WriteByte(' ')
				i += w
				continue
			}
		}
		if r == '、' {
			afterWS := skipSpaceRunes(s, i+w)
			if matchesQuestionColonHeaderAt(s, afterWS) {
				b.WriteByte(' ')
				i += w
				continue
			}
		}
		b.WriteString(s[i : i+w])
		i += w
	}
	return b.String()
}

func countQuestionColonHeaders(s string) int {
	count := 0
	atBoundary := true
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		if unicode.IsSpace(r) {
			atBoundary = true
			i += w
			continue
		}
		if atBoundary && matchesQuestionColonHeaderAt(s, i) {
			count++
			// Advance past digits + optional spaces + colon.
			j := i
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			j = skipSpaceRunes(s, j)
			if j < len(s) {
				_, cw := utf8.DecodeRuneInString(s[j:])
				j += cw
			}
			i = j
			atBoundary = false
			continue
		}
		atBoundary = false
		i += w
	}
	return count
}

func foldMultiQuestionHeaderSpaces(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	atBoundary := true
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		if unicode.IsSpace(r) {
			b.WriteByte(' ')
			i = skipSpaceRunes(s, i)
			atBoundary = true
			continue
		}
		if atBoundary && matchesQuestionColonHeaderAt(s, i) {
			j := i
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				b.WriteByte(s[j])
				j++
			}
			j = skipSpaceRunes(s, j)
			cr, cw := utf8.DecodeRuneInString(s[j:])
			b.WriteRune(cr)
			j = skipSpaceRunes(s, j+cw)
			i = j
			atBoundary = false
			continue
		}
		if (r == ',' || r == '，' || r == '、') && !atBoundary {
			afterWS := skipSpaceRunes(s, i+w)
			if startsWithSignedDigitAt(s, afterWS) && !matchesQuestionColonHeaderAt(s, afterWS) {
				b.WriteRune(r)
				i = afterWS
				continue
			}
		}
		b.WriteString(s[i : i+w])
		i += w
		atBoundary = false
	}
	return b.String()
}

func skipSpaceRunes(s string, pos int) int {
	for pos < len(s) {
		r, w := utf8.DecodeRuneInString(s[pos:])
		if !unicode.IsSpace(r) {
			break
		}
		pos += w
	}
	return pos
}

func matchesQuestionColonHeaderAt(s string, pos int) bool {
	if pos >= len(s) || s[pos] < '0' || s[pos] > '9' {
		return false
	}
	j := pos
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
	}
	j = skipSpaceRunes(s, j)
	if j >= len(s) {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s[j:])
	return r == ':' || r == '：'
}

func startsWithSignedDigitAt(s string, pos int) bool {
	if pos >= len(s) {
		return false
	}
	if s[pos] == '-' {
		pos++
	}
	return pos < len(s) && s[pos] >= '0' && s[pos] <= '9'
}

// looksLikeMultiQuestionSyntax detects explicit multi-question reply grammar
// regardless of the current live pending count so racing Desktop resolutions
// can never cause "1:1 2:2", "1:1,2:2", "1:1，2:2", "1: 1 2: 2", "2:1", or
// "1:2 先灰度" to fall through into single-question parsing and mis-approve the
// remaining card.
//
// Matched forms:
//   - Two or more leading "<q>:<opt>" pairs (including ASCII/full-width comma
//     separators without spaces and spaces after colons when >=2 headers exist).
//   - A standalone single "<q>:<opt>" token with no trailing prose (e.g. "2:1",
//     "1:2", "1:1,3", "1:批准").
//   - A single "<q>:<opt>" (q >= 1) with tight colon + option/keyword followed
//     by non-quantifier note text (e.g. "1:2 先灰度", "1:1,3 先灰度",
//     "1:批准 先灰度", "2:1 先灰度").
//
// Explicitly NOT matched (allowed through as single-question option + note):
//   - "1：15 分钟后执行" / "1:15 分钟后执行" / "1: 15 分钟后执行" (time/quantifier unit).
//   - "1：先灰度观察" / "1: 先灰度观察" (free-form note after colon).
func looksLikeMultiQuestionSyntax(text string) bool {
	fields := normalizeMultiQuestionTokens(text)
	if len(fields) == 0 {
		return false
	}
	if _, _, ok1 := parseMultiQuestionPairToken(fields[0]); !ok1 {
		return false
	}
	if len(fields) == 1 {
		return true
	}
	if isValidMultiQuestionPairToken(fields[1]) {
		return true
	}
	return !startsWithNaturalQuantifierOrTimeUnit(fields[1])
}

func parseMultiQuestionReplies(
	pendingItems []inbox.ItemView,
	text string,
) ([]multiQuestionReplyPlan, error) {
	tokens := normalizeMultiQuestionTokens(text)
	if len(tokens) == 0 {
		return nil, &replyParseHintError{hint: "请按 1:选项编号 2:选项编号 格式回复。"}
	}

	type rawPair struct {
		qNum int
		spec string
	}
	var pairs []rawPair
	consumed := 0
	for i, tok := range tokens {
		qNum, optPart, ok := parseMultiQuestionPairToken(tok)
		if !ok {
			break
		}
		pairs = append(pairs, rawPair{qNum: qNum, spec: optPart})
		consumed = i + 1
	}
	if len(pairs) == 0 {
		return nil, &replyParseHintError{hint: "请按 1:选项编号 2:选项编号 格式回复。"}
	}

	// Refuse partial or stale-list multi-question execution whenever the active
	// pending list size or question indices do not match the user's reply so a
	// concurrent Desktop resolution can never silently shift question indices.
	staleMismatch := len(pendingItems) < 2 || len(pairs) != len(pendingItems)
	seenQ := make(map[int]struct{}, len(pairs))
	for _, p := range pairs {
		if p.qNum < 1 || p.qNum > len(pendingItems) {
			staleMismatch = true
			break
		}
		if _, dup := seenQ[p.qNum]; dup {
			return nil, &replyParseHintError{
				hint: fmt.Sprintf("题号 %d 重复出现，请每题指定一次选项。", p.qNum),
			}
		}
		seenQ[p.qNum] = struct{}{}
	}
	if staleMismatch {
		return nil, &replyParseHintError{
			hint: fmt.Sprintf("待办列表刚发生变化（当前共 %d 项待拍板，与回复的题号数量或范围不一致），未执行任何操作，请根据当前最新待办重新回复或直接引用目标通知卡片回复。", len(pendingItems)),
		}
	}

	var sharedNote *string
	if consumed < len(tokens) {
		rem := strings.TrimSpace(strings.Join(tokens[consumed:], " "))
		if rem != "" {
			sharedNote = &rem
		}
	}

	plans := make([]multiQuestionReplyPlan, 0, len(pairs))
	for i, p := range pairs {
		item := pendingItems[p.qNum-1]
		specWithNote := p.spec
		if i == len(pairs)-1 && sharedNote != nil {
			specWithNote = p.spec + " " + *sharedNote
		}
		parsed, matched, pErr := parseDirectSingleItemReply(&item, specWithNote, false)
		if pErr != nil {
			return nil, &replyParseHintError{
				hint: fmt.Sprintf("第 %d 题：%s", p.qNum, pErr.Error()),
			}
		}
		if !matched {
			return nil, &replyParseHintError{
				hint: fmt.Sprintf("第 %d 题选项 %q 无效，请回复有效选项编号。", p.qNum, p.spec),
			}
		}
		plans = append(plans, multiQuestionReplyPlan{
			questionIdx: p.qNum - 1,
			parsed:      parsed,
		})
	}
	return plans, nil
}

func parseDirectSingleItemReply(
	item *inbox.ItemView,
	text string,
	allowFreeTextFallback bool,
) (parsed parsedSingleNeedsYouReply, matched bool, err error) {
	switch item.Kind {
	case inbox.KindBotOffer:
		return parseBotOfferQuickReply(item, text)
	case inbox.KindChoice:
		return parseChoiceQuickReply(item, text, allowFreeTextFallback)
	default:
		return parsedSingleNeedsYouReply{}, false, nil
	}
}

func parseBotOfferQuickReply(
	item *inbox.ItemView,
	text string,
) (parsedSingleNeedsYouReply, bool, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return parsedSingleNeedsYouReply{}, false, nil
	}
	var payload inbox.BotOfferPayload
	_ = json.Unmarshal(item.Payload, &payload)
	botLabel := firstNonEmptyStr(strings.TrimSpace(payload.Proposal.Name), "新 Bot")

	indices, noteStr, hasOverflow, hasNumbers := extractLeadingNumberSelection(trimmed, false)
	if hasNumbers {
		if hasOverflow {
			return parsedSingleNeedsYouReply{}, true, &replyParseHintError{
				hint: "选项编号超出有效范围（1 批准 / 2 拒绝），请重新回复 1 或 2。",
			}
		}
		for _, idx := range indices {
			if idx != 1 && idx != 2 {
				return parsedSingleNeedsYouReply{}, true, &replyParseHintError{
					hint: fmt.Sprintf("选项编号 %d 超出有效范围（1 批准 / 2 拒绝），请重新回复 1 或 2。", idx),
				}
			}
		}
		if len(indices) > 1 {
			return parsedSingleNeedsYouReply{}, true, &replyParseHintError{
				hint: "Bot 创建提案为单选，请回复 1（批准创建）或 2（拒绝提案）。",
			}
		}
		switch indices[0] {
		case 1:
			return parsedSingleNeedsYouReply{
				offerAction:  "accept",
				offerSummary: "批准创建 Bot " + botLabel,
				note:         optionalStrPtr(noteStr),
			}, true, nil
		default:
			return parsedSingleNeedsYouReply{
				offerAction:  "reject",
				offerSummary: "拒绝创建 Bot " + botLabel,
				note:         optionalStrPtr(noteStr),
			}, true, nil
		}
	}

	head, tail := splitKeywordAndNote(trimmed)
	switch classifyApprovalKeyword(head) {
	case 1:
		return parsedSingleNeedsYouReply{
			offerAction:  "accept",
			offerSummary: "批准创建 Bot " + botLabel,
			note:         optionalStrPtr(tail),
		}, true, nil
	case -1:
		return parsedSingleNeedsYouReply{
			offerAction:  "reject",
			offerSummary: "拒绝创建 Bot " + botLabel,
			note:         optionalStrPtr(tail),
		}, true, nil
	default:
		return parsedSingleNeedsYouReply{}, false, nil
	}
}

func parseChoiceQuickReply(
	item *inbox.ItemView,
	text string,
	allowFreeTextFallback bool,
) (parsedSingleNeedsYouReply, bool, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return parsedSingleNeedsYouReply{}, false, nil
	}
	var payload storedChoicePayloadView
	if err := json.Unmarshal(item.Payload, &payload); err != nil {
		return parsedSingleNeedsYouReply{}, false, err
	}
	allowNote := payload.AllowNote == nil || *payload.AllowNote
	numOpts := len(payload.Options)

	// Open-ended choice question with zero preset options: any reply is the answer.
	if numOpts == 0 {
		return parsedSingleNeedsYouReply{
			selectedOptionIDs: []string{},
			selectedSummary:   truncateNeedsYouRunes(trimmed, 60),
			note:              &trimmed,
		}, true, nil
	}

	// 1. Numeric option selection: "1", "1 补充说明", "1 15 分钟后执行", "1,3", "1 3",
	//    "1,3 补充说明". Any out-of-range integer (including 0, -1, 100, 1,100) is
	//    rejected explicitly and never falls back to free text or normal chat.
	indices, noteStr, hasOverflow, hasNumbers := extractLeadingNumberSelection(trimmed, payload.MultiSelect)
	if hasNumbers {
		if hasOverflow {
			return parsedSingleNeedsYouReply{}, true, &replyParseHintError{
				hint: fmt.Sprintf("选项编号超出有效范围（1-%d），请重新回复有效编号。", numOpts),
			}
		}
		for _, idx := range indices {
			if idx < 1 || idx > numOpts {
				return parsedSingleNeedsYouReply{}, true, &replyParseHintError{
					hint: fmt.Sprintf("选项编号 %d 超出有效范围（1-%d），请重新回复有效编号。", idx, numOpts),
				}
			}
		}
		dedupIdx := dedupeIntsPreserveOrder(indices)
		if !payload.MultiSelect && len(dedupIdx) > 1 {
			return parsedSingleNeedsYouReply{}, true, &replyParseHintError{
				hint: fmt.Sprintf("当前问题为单选，请仅回复 1 个选项编号（1-%d）。", numOpts),
			}
		}
		if noteStr != "" && !allowNote {
			return parsedSingleNeedsYouReply{}, true, &replyParseHintError{
				hint: fmt.Sprintf("当前问题不支持附加说明，请仅回复选项编号（1-%d）。", numOpts),
			}
		}
		selIDs := make([]string, 0, len(dedupIdx))
		selLabels := make([]string, 0, len(dedupIdx))
		for _, idx := range dedupIdx {
			opt := payload.Options[idx-1]
			selIDs = append(selIDs, opt.ID)
			selLabels = append(selLabels, opt.Label)
		}
		return parsedSingleNeedsYouReply{
			selectedOptionIDs: selIDs,
			selectedSummary:   strings.Join(selLabels, "、"),
			note:              optionalStrPtr(noteStr),
		}, true, nil
	}

	// 2. Exact option label or option ID match (case-insensitive).
	for _, opt := range payload.Options {
		if strings.EqualFold(trimmed, strings.TrimSpace(opt.Label)) ||
			strings.EqualFold(trimmed, strings.TrimSpace(opt.ID)) {
			return parsedSingleNeedsYouReply{
				selectedOptionIDs: []string{opt.ID},
				selectedSummary:   opt.Label,
			}, true, nil
		}
	}

	// 3. Affirmative / negative keyword match on 2-option boolean choices.
	head, tail := splitKeywordAndNote(trimmed)
	if kw := classifyApprovalKeyword(head); kw != 0 && numOpts == 2 && !payload.MultiSelect {
		if matchedOpt, ok := matchBooleanChoiceOption(payload.Options, kw > 0); ok {
			var notePtr *string
			if tail != "" && allowNote {
				notePtr = &tail
			}
			return parsedSingleNeedsYouReply{
				selectedOptionIDs: []string{matchedOpt.ID},
				selectedSummary:   matchedOpt.Label,
				note:              notePtr,
			}, true, nil
		}
	}

	// 4. Free-form text reply when quoted or when session is actively blocked on ask --wait.
	if allowFreeTextFallback {
		if !allowNote {
			return parsedSingleNeedsYouReply{}, true, &replyParseHintError{
				hint: fmt.Sprintf("当前问题需从预设选项中选择，请回复有效选项编号（1-%d）。", numOpts),
			}
		}
		return parsedSingleNeedsYouReply{
			selectedOptionIDs: []string{},
			selectedSummary:   truncateNeedsYouRunes(trimmed, 60),
			note:              &trimmed,
		}, true, nil
	}
	return parsedSingleNeedsYouReply{}, false, nil
}

// extractLeadingNumberSelection parses leading option index expressions without
// artificial 2-digit truncation:
//   - Explicit list separators ("," / "，" / "、" / "/" / "+") always bind
//     subsequent integer tokens (so "1,2" on single-select triggers a clear
//     single-select error and "1,100" triggers an out-of-range error).
//   - Single-select cards (multiSelect == false) treat everything after space
//     as note text ("1 15 分钟后执行" -> [1] + note "15 分钟后执行").
//   - Multi-select cards (multiSelect == true) treat whitespace-separated
//     integers as multiple selections ONLY when the entire message consists of
//     integers ("1 3" -> [1, 3]); when natural text follows ("1 2 小时后执行"),
//     only the leading selection is parsed and "2 小时后执行" remains the note.
func extractLeadingNumberSelection(trimmed string, multiSelect bool) (indices []int, note string, hasOverflow, ok bool) {
	if trimmed == "" {
		return nil, "", false, false
	}
	numVal, nextPos, overflow, found := scanLeadingIntToken(trimmed, 0)
	if !found {
		return nil, "", false, false
	}
	indices = append(indices, numVal)
	hasOverflow = overflow
	cursor := nextPos
	sawExplicitSep := false

	for cursor < len(trimmed) {
		sepEnd, hasExplicit := consumeExplicitMultiSelectSeparator(trimmed, cursor)
		if !hasExplicit {
			break
		}
		nextNum, afterNum, nextOverflow, nextFound := scanLeadingIntToken(trimmed, sepEnd)
		if !nextFound {
			break
		}
		sawExplicitSep = true
		indices = append(indices, nextNum)
		if nextOverflow {
			hasOverflow = true
		}
		cursor = afterNum
	}

	// For multi-select without explicit separators, allow pure whitespace-
	// separated integer lists (e.g. "1 3") ONLY when zero trailing prose exists.
	if multiSelect && !sawExplicitSep && cursor < len(trimmed) {
		if wsNums, wsOverflow, allInts := parsePureWhitespaceIntList(trimmed[cursor:]); allInts && len(wsNums) > 0 {
			indices = append(indices, wsNums...)
			if wsOverflow {
				hasOverflow = true
			}
			return indices, "", hasOverflow, true
		}
	}

	rem := strings.TrimSpace(trimmed[cursor:])
	rem = strings.TrimLeftFunc(rem, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(".。、:：;；,，-—", r)
	})
	return indices, strings.TrimSpace(rem), hasOverflow, true
}

func scanLeadingIntToken(s string, pos int) (val, nextPos int, overflow, ok bool) {
	if pos >= len(s) {
		return 0, pos, false, false
	}
	start := pos
	if s[pos] == '-' {
		if pos+1 >= len(s) || s[pos+1] < '0' || s[pos+1] > '9' {
			return 0, pos, false, false
		}
		pos++
	}
	if s[pos] < '0' || s[pos] > '9' {
		return 0, start, false, false
	}
	end := pos
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end < len(s) {
		nextRune, _ := utf8.DecodeRuneInString(s[end:])
		if !isOptionNumberBoundaryRune(nextRune) {
			return 0, start, false, false
		}
	}
	n, err := strconv.Atoi(s[start:end])
	if err != nil {
		return 0, end, true, true
	}
	return n, end, false, true
}

func parseUnsignedIntStrict(s string) (val int, overflow, ok bool) {
	if len(s) == 0 {
		return 0, false, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false, false
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, true, true
	}
	return n, false, true
}

func isOptionNumberBoundaryRune(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune(",，、/+.:：;；-—", r)
}

func consumeExplicitMultiSelectSeparator(s string, pos int) (nextPos int, ok bool) {
	if pos >= len(s) {
		return pos, false
	}
	cur := pos
	sawExplicit := false
	for cur < len(s) {
		r, w := utf8.DecodeRuneInString(s[cur:])
		if strings.ContainsRune(",，、/+", r) {
			sawExplicit = true
			cur += w
			continue
		}
		if unicode.IsSpace(r) {
			cur += w
			continue
		}
		break
	}
	return cur, sawExplicit
}

func parsePureWhitespaceIntList(rem string) (vals []int, overflow, ok bool) {
	if rem == "" {
		return nil, false, false
	}
	firstRune, _ := utf8.DecodeRuneInString(rem)
	if !unicode.IsSpace(firstRune) {
		return nil, false, false
	}
	fields := strings.Fields(rem)
	if len(fields) == 0 {
		return nil, false, false
	}
	vals = make([]int, 0, len(fields))
	for _, f := range fields {
		v, endPos, ov, found := scanLeadingIntToken(f, 0)
		if !found || endPos != len(f) {
			return nil, false, false
		}
		vals = append(vals, v)
		if ov {
			overflow = true
		}
	}
	return vals, overflow, true
}

func cutColonPair(tok string) (left, right string, ok bool) {
	if l, r, found := strings.Cut(tok, ":"); found {
		return strings.TrimSpace(l), strings.TrimSpace(r), true
	}
	if l, r, found := strings.Cut(tok, "："); found {
		return strings.TrimSpace(l), strings.TrimSpace(r), true
	}
	return "", "", false
}

func splitKeywordAndNote(trimmed string) (head, tail string) {
	for i, r := range trimmed {
		if unicode.IsSpace(r) || r == ':' || r == '：' || r == ',' || r == '，' || r == ';' || r == '；' {
			head = strings.TrimSpace(trimmed[:i])
			rest := strings.TrimLeftFunc(trimmed[i:], func(c rune) bool {
				return unicode.IsSpace(c) || c == ':' || c == '：' || c == ',' || c == '，' || c == ';' || c == '；'
			})
			return head, strings.TrimSpace(rest)
		}
	}
	return trimmed, ""
}

func classifyApprovalKeyword(token string) int {
	switch strings.ToLower(strings.TrimSpace(token)) {
	case "批准", "同意", "确认", "通过", "允许", "创建", "是",
		"approve", "approved", "accept", "accepted", "allow", "yes", "ok":
		return 1
	case "拒绝", "取消", "驳回", "不同意", "不允许", "不创建", "否",
		"reject", "rejected", "deny", "denied", "cancel", "no":
		return -1
	default:
		return 0
	}
}

func isExplicitApprovalKeyword(token string) bool {
	switch strings.ToLower(strings.TrimSpace(token)) {
	case "批准", "同意", "确认", "通过", "允许", "创建",
		"approve", "approved", "accept", "accepted", "allow",
		"拒绝", "取消", "驳回", "不同意", "不允许", "不创建",
		"reject", "rejected", "deny", "denied", "cancel":
		return true
	default:
		return false
	}
}

func startsWithNaturalQuantifierOrTimeUnit(note string) bool {
	trimmed := strings.TrimSpace(note)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{
		"月份", "月", "日", "号", "点钟", "点", "分钟", "分", "秒", "小时",
		"天", "周", "星期", "年", "个", "条", "次", "项", "件", "份", "张",
		"篇", "页", "行", "层", "楼", "台", "家", "位", "名", "人", "块",
		"元", "万", "千", "百", "倍", "成", "折", "%", "％",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	firstTok := lower
	if idx := strings.IndexAny(lower, " \t,.;:!?()[]"); idx >= 0 {
		firstTok = lower[:idx]
	}
	switch firstTok {
	case "am", "pm", "st", "nd", "rd", "th", "min", "mins", "minute", "minutes",
		"hr", "hrs", "hour", "hours", "day", "days", "week", "weeks",
		"month", "months", "year", "years", "item", "items", "bug", "bugs":
		return true
	}
	return false
}

func matchBooleanChoiceOption(opts []inbox.ChoiceOption, wantAffirmative bool) (inbox.ChoiceOption, bool) {
	for _, opt := range opts {
		kw := classifyApprovalKeyword(opt.Label)
		if wantAffirmative && kw > 0 {
			return opt, true
		}
		if !wantAffirmative && kw < 0 {
			return opt, true
		}
	}
	return inbox.ChoiceOption{}, false
}

// isStrictQuickReplyAttempt matches ONLY unambiguous bare approval commands
// (pure option indices like "1" / "1,3", pure multi-question tokens like
// "1:2 2:1", standalone approval keywords like "批准" / "拒绝", or exact option
// labels/IDs) so natural sentences such as "1 月份的报表帮我拉一下", "2 点开会",
// or "OK 帮我查日志" are never misclassified as stale approval attempts.
func isStrictQuickReplyAttempt(item *inbox.ItemView, cleanedText string) bool {
	trimmed := strings.TrimSpace(cleanedText)
	if trimmed == "" {
		return false
	}
	if _, noteStr, _, hasNums := extractLeadingNumberSelection(trimmed, true); hasNums && noteStr == "" {
		return true
	}
	if isPureMultiQuestionQuickReply(trimmed) {
		return true
	}
	head, tail := splitKeywordAndNote(trimmed)
	if tail == "" && classifyApprovalKeyword(head) != 0 {
		return true
	}
	if item != nil && item.Kind == inbox.KindChoice {
		var payload storedChoicePayloadView
		if json.Unmarshal(item.Payload, &payload) == nil {
			for _, opt := range payload.Options {
				if strings.EqualFold(trimmed, strings.TrimSpace(opt.Label)) ||
					strings.EqualFold(trimmed, strings.TrimSpace(opt.ID)) {
					return true
				}
			}
		}
	}
	return false
}

func isPureMultiQuestionQuickReply(trimmed string) bool {
	fields := normalizeMultiQuestionTokens(trimmed)
	if len(fields) == 0 {
		return false
	}
	for _, tok := range fields {
		if !isValidMultiQuestionPairToken(tok) {
			return false
		}
	}
	return true
}

// isAmbiguousMultiPendingAttempt detects unquoted approval attempts when >= 2
// Needs you cards are pending, including both bare inputs ("1", "批准") and
// option/approval commands with trailing notes ("1 先灰度", "1,2 先灰度",
// "批准 没问题") while letting natural sentences ("1 月份的报表", "2 点开会",
// "OK 帮我查日志") pass through to normal chat.
func isAmbiguousMultiPendingAttempt(items []inbox.ItemView, cleanedText string) bool {
	trimmed := strings.TrimSpace(cleanedText)
	if trimmed == "" {
		return false
	}
	for i := range items {
		if isStrictQuickReplyAttempt(&items[i], trimmed) {
			return true
		}
	}
	head, _ := splitKeywordAndNote(trimmed)
	if isExplicitApprovalKeyword(head) {
		return true
	}

	maxOpts := 0
	anyMulti := false
	for i := range items {
		switch items[i].Kind {
		case inbox.KindBotOffer:
			maxOpts = max(maxOpts, 2)
		case inbox.KindChoice:
			var payload storedChoicePayloadView
			if json.Unmarshal(items[i].Payload, &payload) == nil {
				maxOpts = max(maxOpts, len(payload.Options))
				if payload.MultiSelect {
					anyMulti = true
				}
			}
		}
	}
	if maxOpts == 0 {
		return false
	}
	indices, noteStr, hasOverflow, hasNums := extractLeadingNumberSelection(trimmed, anyMulti)
	if !hasNums || hasOverflow {
		return false
	}
	for _, idx := range indices {
		if idx < 1 || idx > maxOpts {
			return false
		}
	}
	if len(indices) == 1 && noteStr != "" && startsWithNaturalQuantifierOrTimeUnit(noteStr) {
		return false
	}
	return true
}

func classifyNonRetryableResolutionError(err error) (string, bool) {
	appErr, ok := errno.AsError(err)
	if !ok || appErr.Retryable() {
		return "", false
	}
	detail := strings.TrimSpace(defaultNeedsYouRedactor.RedactText(appErr.Detail()))
	if detail != "" && appErr.HTTPStatus() >= 400 && appErr.HTTPStatus() < 500 {
		return "操作未完成：" + truncateNeedsYouRunes(detail, 120), true
	}
	return "操作未完成，请在桌面端查看并处理。", true
}

func formatNeedsYouConfirmation(out needsYouResolveOutcome) string {
	sum := strings.TrimSpace(out.summary)
	if out.sessionWoken {
		if sum == "" {
			return "✓ 已确认，会话继续执行。"
		}
		return fmt.Sprintf("✓ 已确认：%s，会话继续执行。", sum)
	}
	if out.rejected {
		if sum == "" {
			return "✓ 已拒绝该提案。"
		}
		return fmt.Sprintf("✓ 已拒绝该提案（%s）。", sum)
	}
	if sum == "" {
		return "✓ 已记录确认结果。"
	}
	return fmt.Sprintf("✓ 已记录确认结果：%s。", sum)
}

func isAlreadyResolvedErr(ctx context.Context, err error, inboxSvc *inbox.Service, itemID string) bool {
	if errors.Is(err, errNeedsYouAlreadyResolved) {
		return true
	}
	if appErr, ok := errno.AsError(err); ok && appErr.Code() == "collab.already_resolved" {
		return true
	}
	if (errors.Is(err, errno.Conflict) || errors.Is(err, errno.RevisionConflict)) && inboxSvc != nil {
		if cur, gErr := inboxSvc.GetItem(ctx, itemID); gErr == nil && cur != nil && cur.State != inbox.StatePending {
			return true
		}
	}
	return false
}

func parseInboxIDFromNeedsYouIdemKey(idemKey string) string {
	// Format: "needs_you:<connector_id>:<inbox_item_id>:rev<revision>"
	if !strings.HasPrefix(idemKey, "needs_you:") {
		return ""
	}
	parts := strings.Split(idemKey, ":")
	if len(parts) < 4 {
		return ""
	}
	return strings.TrimSpace(parts[2])
}

func formatConfirmedSummary(primary string, note *string) string {
	sum := strings.TrimSpace(primary)
	if note != nil {
		n := strings.TrimSpace(*note)
		if n != "" && n != sum {
			if sum == "" {
				return truncateNeedsYouRunes(n, 60)
			}
			return fmt.Sprintf("%s（备注：%s）", sum, truncateNeedsYouRunes(n, 40))
		}
	}
	if sum == "" {
		return "已提交"
	}
	return sum
}

func dedupeIntsPreserveOrder(in []int) []int {
	seen := make(map[int]struct{}, len(in))
	out := make([]int, 0, len(in))
	for _, v := range in {
		if _, dup := seen[v]; !dup {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	return out
}

func truncateNeedsYouRunes(s string, maxLen int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= maxLen {
		return string(runes)
	}
	if maxLen <= 3 {
		return string(runes[:maxLen])
	}
	return strings.TrimRight(string(runes[:maxLen-3]), " ") + "..."
}
