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
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/biz/service/connector/feishu"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/keylock"
)

const (
	needsYouMessageCacheCap = 4096
	needsYouSweepInterval   = 5 * time.Second
	needsYouAlreadyDoneText = "该待办已在其他端处理完成，无需重复操作。"
)

var errNeedsYouAlreadyResolved = errors.New("needs_you inbox item is already resolved")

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
	tbl := c.db.ReaderQuery.InboxItem
	var rows []*model.InboxItem
	var err error
	if itemView.SessionID != nil && strings.TrimSpace(*itemView.SessionID) != "" {
		rows, err = tbl.WithContext(ctx).
			Where(
				tbl.SessionID.Eq(strings.TrimSpace(*itemView.SessionID)),
				tbl.State.Eq(string(inbox.StatePending)),
				tbl.Kind.In(string(inbox.KindChoice), string(inbox.KindBotOffer)),
			).
			Order(tbl.CreatedAt.Asc(), tbl.ID.Asc()).
			Find()
	} else {
		rows, err = tbl.WithContext(ctx).
			Where(
				tbl.BotID.Eq(itemView.BotID),
				tbl.State.Eq(string(inbox.StatePending)),
				tbl.Kind.In(string(inbox.KindChoice), string(inbox.KindBotOffer)),
			).
			Order(tbl.CreatedAt.Asc(), tbl.ID.Asc()).
			Find()
	}
	if err != nil || len(rows) <= 1 {
		return 1, max(1, len(rows))
	}
	_ = target
	valid := make([]*model.InboxItem, 0, len(rows))
	for _, r := range rows {
		if r == nil {
			continue
		}
		v := inbox.RowToView(r)
		if !c.isInboxViewExpired(&v) {
			valid = append(valid, r)
		}
	}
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
// matched (including out-of-range option correction or already-resolved races),
// handled is true so normal chat routing does not inject duplicate user turns.
func (c *connectorNeedsYouCoordinator) TryHandleInbound(
	ctx context.Context,
	connRow *model.Connector,
	msg core.InboundMessage,
	allowedBots []*model.Bot,
	botsByID map[string]*model.Bot,
	whitelist []*model.ConnectorWhitelist,
	peerKind core.PeerKind,
) (botID, sessionID string, handled bool, err error) {
	if c == nil || connRow == nil || !strings.EqualFold(strings.TrimSpace(connRow.Kind), feishu.KindFeishu) {
		return "", "", false, nil
	}
	if c.inbox == nil || c.outbox == nil {
		return "", "", false, nil
	}
	mentionedBot, cleanedText := stripLeadingMentionedBot(msg.Text, allowedBots)
	if cleanedText == "" {
		return "", "", false, nil
	}

	// 1. Quoted reply targeting a specific Needs you notification message.
	if msg.ReplyToID != nil && strings.TrimSpace(*msg.ReplyToID) != "" {
		replyID := strings.TrimSpace(*msg.ReplyToID)
		if quotedInboxID, samePeer := c.lookupInboxItemForExternalMessage(ctx, connRow.ID, msg.PeerID, replyID); quotedInboxID != "" {
			if !samePeer || !isInboundSenderAuthorizedForApproval(connRow.ConfigJSON, msg, whitelist, peerKind) {
				// Cross-peer forged quotes and non-whitelisted group senders are strictly
				// barred from mutating Needs you state or hijacking the quoted prompt.
				return "", "", true, nil
			}
			return c.handleQuotedInboxReply(ctx, connRow, msg, peerKind, whitelist, botsByID, quotedInboxID, cleanedText)
		}
	}

	// 2. Direct reply in Feishu DM / conversation thread.
	pendingItems, err := c.findActivePendingItemsForPeer(ctx, connRow, msg, mentionedBot, botsByID, whitelist, peerKind)
	if err != nil {
		return "", "", false, err
	}
	if len(pendingItems) == 0 {
		// Check whether the user sent a strict option reply ("1", "批准", etc.)
		// right after Desktop already resolved the latest inbox_prompt on this peer.
		if recentItem := c.findJustResolvedPromptItem(ctx, connRow.ID, msg.PeerID, botsByID); recentItem != nil {
			if isStrictQuickReplyAttempt(recentItem, cleanedText) {
				if !isInboundSenderAuthorizedForApproval(connRow.ConfigJSON, msg, whitelist, peerKind) {
					return "", "", true, nil
				}
				c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, recentItem.SessionID, needsYouAlreadyDoneText, "already_resolved:"+recentItem.ID)
				return recentItem.BotID, derefOptionalString(recentItem.SessionID), true, nil
			}
		}
		return "", "", false, nil
	}

	// Check multi-question batch reply syntax ("1:1 2:2", "1:1,3 2:2 备注").
	if looksLikeMultiQuestionSyntax(cleanedText) {
		if !isInboundSenderAuthorizedForApproval(connRow.ConfigJSON, msg, whitelist, peerKind) {
			return "", "", true, nil
		}
		return c.handleMultiQuestionDirectReply(ctx, connRow, msg, peerKind, botsByID, pendingItems, cleanedText)
	}

	if len(pendingItems) > 1 {
		// If the user typed a bare option index or approve/reject command while
		// multiple Needs you items are pending, ask for explicit question numbering
		// instead of guessing or leaking the bare number into normal chat.
		if isAmbiguousMultiPendingAttempt(pendingItems, cleanedText) {
			if !isInboundSenderAuthorizedForApproval(connRow.ConfigJSON, msg, whitelist, peerKind) {
				return "", "", true, nil
			}
			hint := fmt.Sprintf("当前有 %d 项待拍板待办，请引用对应通知消息回复，或按 1:选项 2:选项 格式回复。", len(pendingItems))
			first := pendingItems[0]
			c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, first.SessionID, hint, "disambiguate")
			return first.BotID, derefOptionalString(first.SessionID), true, nil
		}
		return "", "", false, nil
	}

	// Single pending item on this peer/session.
	targetItem := pendingItems[0]
	bot := botsByID[targetItem.BotID]
	if bot == nil {
		return "", "", false, nil
	}
	allowFreeText := c.isSessionWaitingInlineOnAsk(ctx, targetItem)
	parsed, matched, parseErr := parseDirectSingleItemReply(&targetItem, cleanedText, allowFreeText)
	if !matched && parseErr == nil {
		return "", "", false, nil
	}
	if !isInboundSenderAuthorizedForApproval(connRow.ConfigJSON, msg, whitelist, peerKind) {
		return "", "", true, nil
	}
	if parseErr != nil {
		c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, targetItem.SessionID, parseErr.Error(), "invalid:"+targetItem.ID)
		return bot.ID, derefOptionalString(targetItem.SessionID), true, nil
	}
	summary, err := c.resolveSingleItemAndWake(ctx, connRow, msg, peerKind, bot, &targetItem, parsed)
	if err != nil {
		if isAlreadyResolvedErr(ctx, err, c.inbox, targetItem.ID) {
			c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, targetItem.SessionID, needsYouAlreadyDoneText, "already_resolved:"+targetItem.ID)
			return bot.ID, derefOptionalString(targetItem.SessionID), true, nil
		}
		return "", "", false, err
	}
	confirmText := fmt.Sprintf("✓ 已确认：%s，会话继续执行。", summary)
	c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, targetItem.SessionID, confirmText, "confirmed:"+targetItem.ID)
	return bot.ID, derefOptionalString(targetItem.SessionID), true, nil
}

func (c *connectorNeedsYouCoordinator) handleQuotedInboxReply(
	ctx context.Context,
	connRow *model.Connector,
	msg core.InboundMessage,
	peerKind core.PeerKind,
	whitelist []*model.ConnectorWhitelist,
	botsByID map[string]*model.Bot,
	inboxItemID, cleanedText string,
) (string, string, bool, error) {
	itemView, err := c.inbox.GetItem(ctx, inboxItemID)
	if err != nil {
		if errors.Is(err, errno.NotFound) {
			return "", "", false, nil
		}
		return "", "", false, err
	}
	if itemView.Kind != inbox.KindChoice && itemView.Kind != inbox.KindBotOffer {
		return "", "", false, nil
	}
	bot := botsByID[itemView.BotID]
	if bot == nil {
		return "", "", false, nil
	}
	var authRes core.AuthModeResolver
	if c.inboundBridge != nil {
		authRes = c.inboundBridge.authResolver
	}
	if err := core.EnforceInboundRoutingCompliance(
		ctx, bot, msg.PeerID, peerKind, json.RawMessage(connRow.ConfigJSON), whitelist, authRes,
	); err != nil {
		return "", "", false, err
	}
	if itemView.State != inbox.StatePending || c.isInboxViewExpired(itemView) {
		c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, itemView.SessionID, needsYouAlreadyDoneText, "already_resolved:"+itemView.ID)
		return bot.ID, derefOptionalString(itemView.SessionID), true, nil
	}

	// Quoted replies always target this exact card, so free-form text answers on
	// choice cards with allow_note=true are accepted directly.
	parsed, _, parseErr := parseDirectSingleItemReply(itemView, cleanedText, true)
	if parseErr != nil {
		c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, itemView.SessionID, parseErr.Error(), "invalid:"+itemView.ID)
		return bot.ID, derefOptionalString(itemView.SessionID), true, nil
	}
	summary, resErr := c.resolveSingleItemAndWake(ctx, connRow, msg, peerKind, bot, itemView, parsed)
	if resErr != nil {
		if isAlreadyResolvedErr(ctx, resErr, c.inbox, itemView.ID) {
			c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, itemView.SessionID, needsYouAlreadyDoneText, "already_resolved:"+itemView.ID)
			return bot.ID, derefOptionalString(itemView.SessionID), true, nil
		}
		return "", "", false, resErr
	}
	confirmText := fmt.Sprintf("✓ 已确认：%s，会话继续执行。", summary)
	c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, itemView.SessionID, confirmText, "confirmed:"+itemView.ID)
	return bot.ID, derefOptionalString(itemView.SessionID), true, nil
}

func (c *connectorNeedsYouCoordinator) handleMultiQuestionDirectReply(
	ctx context.Context,
	connRow *model.Connector,
	msg core.InboundMessage,
	peerKind core.PeerKind,
	botsByID map[string]*model.Bot,
	pendingItems []inbox.ItemView,
	cleanedText string,
) (string, string, bool, error) {
	plans, parseErr := parseMultiQuestionReplies(pendingItems, cleanedText)
	first := pendingItems[0]
	if parseErr != nil {
		c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, first.SessionID, parseErr.Error(), "invalid_multi")
		return first.BotID, derefOptionalString(first.SessionID), true, nil
	}

	summaries := make([]string, 0, len(plans))
	alreadyCount := 0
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
		sum, err := c.resolveSingleItemAndWake(ctx, connRow, msg, peerKind, bot, &item, plan.parsed)
		if err != nil {
			if isAlreadyResolvedErr(ctx, err, c.inbox, item.ID) {
				alreadyCount++
				continue
			}
			return "", "", false, err
		}
		summaries = append(summaries, fmt.Sprintf("问题%d=%s", plan.questionIdx+1, sum))
	}
	if len(summaries) == 0 && alreadyCount > 0 {
		c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, first.SessionID, needsYouAlreadyDoneText, "already_resolved_multi")
		return first.BotID, derefOptionalString(first.SessionID), true, nil
	}
	confirmText := fmt.Sprintf("✓ 已确认：%s，会话继续执行。", strings.Join(summaries, "；"))
	c.sendFeishuNotice(ctx, connRow.ID, msg, peerKind, first.SessionID, confirmText, "confirmed_multi")
	return primaryBotID, primarySessID, true, nil
}

func (c *connectorNeedsYouCoordinator) resolveSingleItemAndWake(
	ctx context.Context,
	connRow *model.Connector,
	msg core.InboundMessage,
	peerKind core.PeerKind,
	bot *model.Bot,
	snapshot *inbox.ItemView,
	parsed parsedSingleNeedsYouReply,
) (string, error) {
	unlock := c.itemLocks.Lock(snapshot.ID)
	defer unlock()

	// Re-fetch latest ItemView for up-to-date Revision and ArgsHash before CAS.
	latest, err := c.inbox.GetItem(ctx, snapshot.ID)
	if err != nil {
		return "", err
	}
	if latest.State != inbox.StatePending || c.isInboxViewExpired(latest) {
		return "", errNeedsYouAlreadyResolved
	}

	targetSessionID := derefOptionalString(latest.SessionID)
	boundToFeishu := targetSessionID != "" && c.isSessionBoundToConnectorPeer(ctx, connRow.ID, msg.PeerID, targetSessionID)

	var (
		sub       *sse.Subscription
		prevRunID string
	)
	if boundToFeishu && c.sessions != nil {
		if c.sessions.Scheduler() != nil {
			if active := c.sessions.Scheduler().ActiveRunID(targetSessionID); active != nil {
				prevRunID = strings.TrimSpace(*active)
			}
		}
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
			return "", errno.ServiceUnavailable.WithMessage("Work item service is not configured.")
		}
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
			return "", rErr
		}
		// If the choice item was standalone (not linked to a work_item ask comment)
		// and had no inline --wait waiter, wake the idle originating session directly.
		var fallbackSubRes *scheduler.RunSubmissionResult
		if resView.ResumedVia == "none" && !parsed.dismiss && targetSessionID != "" {
			fallbackSubRes = c.wakeIdleStandaloneChoiceSession(ctx, bot, targetSessionID, latest, parsed)
		}
		if boundToFeishu && c.inboundBridge != nil {
			if subRes, ok := c.locateChoiceWakeSubmission(ctx, targetSessionID, prevRunID, resView.ResumedVia, fallbackSubRes); ok {
				handedSub := sub
				sub = nil
				c.inboundBridge.spawnOutboundReplyWaiter(ctx, connRow.ID, msg, peerKind, targetSessionID, subRes, handedSub)
			}
		}
		return formatConfirmedSummary(parsed.selectedSummary, parsed.note), nil

	case inbox.KindBotOffer:
		if c.sessions == nil {
			return "", errno.ServiceUnavailable.WithMessage("Session service is not configured.")
		}
		offerResp, rErr := c.sessions.ResolveBotOfferByID(ctx, latest.ID, sessionsvc.ResolveBotOfferRequest{
			Action:           parsed.offerAction,
			ExpectedRevision: &rev,
			ExpectedArgsHash: latest.ArgsHash,
			DecidedVia:       "feishu",
			Note:             parsed.note,
		})
		if rErr != nil {
			return "", rErr
		}
		if boundToFeishu && c.inboundBridge != nil && offerResp != nil &&
			offerResp.SessionWoken != nil && *offerResp.SessionWoken && offerResp.WakeRunID != nil {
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
		return formatConfirmedSummary(sum, parsed.note), nil

	default:
		return "", errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported Needs you kind %q.", latest.Kind))
	}
}

func (c *connectorNeedsYouCoordinator) locateChoiceWakeSubmission(
	ctx context.Context,
	sessionID, prevRunID, resumedVia string,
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
		runID := prevRunID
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
			if curID != "" && curID != prevRunID {
				return scheduler.RunSubmissionResult{
					Disposition: scheduler.DispositionStarted,
					RunID:       &curID,
				}, true
			}
		}
		// Check whether WakeSession queued a turn behind prevRunID or already completed fast.
		q := c.db.ReaderQuery.RunQueueItem
		if qRow, qErr := q.WithContext(ctx).
			Where(
				q.SessionID.Eq(sessionID),
				q.Status.In(string(scheduler.QueueStatusQueued), string(scheduler.QueueStatusSteering)),
			).
			Order(q.CreatedAt.Desc(), q.ID.Desc()).
			First(); qErr == nil && qRow != nil {
			qid := qRow.ID
			var prevPtr *string
			if prevRunID != "" {
				p := prevRunID
				prevPtr = &p
			}
			return scheduler.RunSubmissionResult{
				Disposition: scheduler.DispositionQueued,
				RunID:       prevPtr,
				QueueItemID: &qid,
			}, true
		}
		r := c.db.ReaderQuery.Run
		runQuery := r.WithContext(ctx).Where(r.SessionID.Eq(sessionID))
		if prevRunID != "" {
			runQuery = runQuery.Where(r.ID.Neq(prevRunID))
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

func (c *connectorNeedsYouCoordinator) isSessionWaitingInlineOnAsk(ctx context.Context, item inbox.ItemView) bool {
	if item.Kind != inbox.KindChoice || item.SessionID == nil || strings.TrimSpace(*item.SessionID) == "" {
		return false
	}
	sid := strings.TrimSpace(*item.SessionID)
	r := c.db.ReaderQuery.Run
	cnt, err := r.WithContext(ctx).
		Where(r.SessionID.Eq(sid), r.Status.Eq(string(scheduler.RunStatusWaitingForUser))).
		Count()
	if err == nil && cnt > 0 {
		return true
	}
	if c.sessions != nil && c.sessions.Scheduler() != nil {
		return c.sessions.Scheduler().ActiveRunID(sid) != nil
	}
	return false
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

func isInboundSenderAuthorizedForApproval(
	configJSON string,
	msg core.InboundMessage,
	whitelist []*model.ConnectorWhitelist,
	peerKind core.PeerKind,
) bool {
	if !isInboundPeerWhitelisted(msg.PeerID, whitelist) {
		return false
	}
	if peerKind != core.PeerKindGroup {
		return true
	}
	// In group chats, fail-closed: sender_open_id must explicitly match either
	// the configured owner_peer_id or an authorized human DM identity in
	// ConnectorWhitelist so unwhitelisted group participants can never approve
	// or reject Needs you prompts.
	ownerPeer := core.ExtractOwnerPeerID(json.RawMessage(configJSON), whitelist)
	senderID := strings.TrimSpace(msg.Metadata["sender_open_id"])
	if senderID == "" {
		return false
	}
	if ownerPeer != "" && senderID == ownerPeer {
		return true
	}
	for _, w := range whitelist {
		if w != nil && w.PeerKind == string(core.PeerKindDM) && strings.TrimSpace(w.PeerID) == senderID {
			return true
		}
	}
	return false
}

func stripLeadingMentionedBot(raw string, allowedBots []*model.Bot) (*model.Bot, string) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "@") || len(allowedBots) == 0 {
		return matchMentionedAllowedBot(trimmed, allowedBots), trimmed
	}
	sorted := make([]*model.Bot, len(allowedBots))
	copy(sorted, allowedBots)
	slices.SortFunc(sorted, func(a, b *model.Bot) int {
		return cmp.Compare(len(b.Name), len(a.Name))
	})
	lower := strings.ToLower(trimmed)
	for _, bot := range sorted {
		for _, cand := range []string{strings.TrimSpace(bot.Name), strings.TrimSpace(bot.NameKey)} {
			clean := strings.ToLower(strings.TrimPrefix(cand, "@"))
			if clean == "" {
				continue
			}
			prefix := "@" + clean
			if !strings.HasPrefix(lower, prefix) {
				continue
			}
			rest := trimmed[len(prefix):]
			if len(rest) > 0 {
				nextRune, _ := utf8.DecodeRuneInString(rest)
				if isBotHandleContinuation(nextRune) {
					continue
				}
			}
			rest = strings.TrimLeftFunc(rest, func(r rune) bool {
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

func looksLikeMultiQuestionSyntax(text string) bool {
	normalized := strings.NewReplacer("；", " ", ";", " ", "\n", " ", "\r", " ").Replace(strings.TrimSpace(text))
	fields := strings.Fields(normalized)
	if len(fields) == 0 {
		return false
	}
	qPart, optPart, ok := cutColonPair(fields[0])
	if !ok || qPart == "" || optPart == "" {
		return false
	}
	if _, err := parseSmallNonNegativeInt(qPart); err != nil {
		return false
	}
	// Distinguish "1:2" / "1:1,3" / "1:批准 2:拒绝" from "1：按此执行" (option 1 + note):
	// require optPart to begin with a digit or a valid approval keyword, or require
	// a second "<qNum>:<opt>" pair token.
	firstOptRune, _ := utf8.DecodeRuneInString(optPart)
	if firstOptRune >= '0' && firstOptRune <= '9' {
		return true
	}
	if classifyApprovalKeyword(optPart) != 0 {
		return true
	}
	if len(fields) >= 2 {
		q2, opt2, ok2 := cutColonPair(fields[1])
		if ok2 && q2 != "" && opt2 != "" {
			if _, err2 := parseSmallNonNegativeInt(q2); err2 == nil {
				return true
			}
		}
	}
	return false
}

func parseMultiQuestionReplies(
	pendingItems []inbox.ItemView,
	text string,
) ([]multiQuestionReplyPlan, error) {
	normalized := strings.NewReplacer("；", " ", ";", " ", "\n", " ", "\r", " ").Replace(strings.TrimSpace(text))
	tokens := strings.Fields(normalized)
	if len(tokens) == 0 {
		return nil, &replyParseHintError{hint: "请按 1:选项编号 2:选项编号 格式回复。"}
	}

	type rawPair struct {
		qNum int
		spec string
	}
	var pairs []rawPair
	seenQ := make(map[int]struct{})
	consumed := 0
	for i, tok := range tokens {
		qPart, optPart, ok := cutColonPair(tok)
		if !ok {
			break
		}
		qNum, err := parseSmallNonNegativeInt(qPart)
		if err != nil {
			break
		}
		if qNum < 1 || qNum > len(pendingItems) {
			return nil, &replyParseHintError{
				hint: fmt.Sprintf("题号 %d 超出待办范围（当前共 %d 项待拍板），请按 1-%d 重新回复。", qNum, len(pendingItems), len(pendingItems)),
			}
		}
		if _, dup := seenQ[qNum]; dup {
			return nil, &replyParseHintError{
				hint: fmt.Sprintf("题号 %d 重复出现，请每题指定一次选项。", qNum),
			}
		}
		seenQ[qNum] = struct{}{}
		pairs = append(pairs, rawPair{qNum: qNum, spec: optPart})
		consumed = i + 1
	}
	if len(pairs) == 0 {
		return nil, &replyParseHintError{hint: "请按 1:选项编号 2:选项编号 格式回复。"}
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

	indices, noteStr, hasNumbers := extractLeadingNumberSelection(trimmed)
	if hasNumbers {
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
		case 2:
			return parsedSingleNeedsYouReply{
				offerAction:  "reject",
				offerSummary: "拒绝创建 Bot " + botLabel,
				note:         optionalStrPtr(noteStr),
			}, true, nil
		default:
			return parsedSingleNeedsYouReply{}, true, &replyParseHintError{
				hint: fmt.Sprintf("选项编号 %d 超出有效范围（1 批准 / 2 拒绝），请重新回复 1 或 2。", indices[0]),
			}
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

	// 1. Numeric option selection: "1", "1 补充说明", "1,3", "1 3", "1,3 补充说明".
	indices, noteStr, hasNumbers := extractLeadingNumberSelection(trimmed)
	if hasNumbers {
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

// extractLeadingNumberSelection parses leading option index expressions such as
// "1", "2.", "1 补充说明", "1：补充说明", "1，补充说明", "1,3", "1，3，补充说明",
// "1/3", "1+3", or "1 3 补充说明" without requiring ASCII spaces around CJK punctuation.
func extractLeadingNumberSelection(trimmed string) (indices []int, note string, ok bool) {
	if trimmed == "" {
		return nil, "", false
	}
	numVal, nextPos, found := scanLeadingSmallIntToken(trimmed, 0)
	if !found {
		return nil, "", false
	}
	indices = append(indices, numVal)
	cursor := nextPos

	for cursor < len(trimmed) {
		sepEnd, hasListSep := consumeMultiSelectSeparator(trimmed, cursor)
		if !hasListSep {
			break
		}
		nextNum, afterNum, nextFound := scanLeadingSmallIntToken(trimmed, sepEnd)
		if !nextFound {
			break
		}
		indices = append(indices, nextNum)
		cursor = afterNum
	}

	rem := strings.TrimSpace(trimmed[cursor:])
	rem = strings.TrimLeftFunc(rem, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(".。、:：;；,，-—", r)
	})
	return indices, strings.TrimSpace(rem), true
}

func scanLeadingSmallIntToken(s string, pos int) (val, nextPos int, ok bool) {
	if pos >= len(s) || s[pos] < '0' || s[pos] > '9' {
		return 0, pos, false
	}
	end := pos
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end-pos > 2 {
		return 0, pos, false
	}
	if end < len(s) {
		nextRune, _ := utf8.DecodeRuneInString(s[end:])
		if !isOptionNumberBoundaryRune(nextRune) {
			return 0, pos, false
		}
	}
	n, err := strconv.Atoi(s[pos:end])
	if err != nil {
		return 0, pos, false
	}
	return n, end, true
}

func isOptionNumberBoundaryRune(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune(",，、/+.:：;；-—", r)
}

func consumeMultiSelectSeparator(s string, pos int) (nextPos int, ok bool) {
	if pos >= len(s) {
		return pos, false
	}
	cur := pos
	sawSep := false
	for cur < len(s) {
		r, w := utf8.DecodeRuneInString(s[cur:])
		if unicode.IsSpace(r) || strings.ContainsRune(",，、/+", r) {
			sawSep = true
			cur += w
			continue
		}
		break
	}
	return cur, sawSep
}

func parseSmallNonNegativeInt(s string) (int, error) {
	if len(s) == 0 || len(s) > 2 {
		return 0, errors.New("not a 1-2 digit option index")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, errors.New("non-digit")
		}
	}
	return strconv.Atoi(s)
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

func isStrictQuickReplyAttempt(item *inbox.ItemView, cleanedText string) bool {
	if _, _, hasNums := extractLeadingNumberSelection(cleanedText); hasNums {
		return true
	}
	head, _ := splitKeywordAndNote(cleanedText)
	if classifyApprovalKeyword(head) != 0 {
		return true
	}
	if item != nil && item.Kind == inbox.KindChoice {
		var payload storedChoicePayloadView
		if json.Unmarshal(item.Payload, &payload) == nil {
			for _, opt := range payload.Options {
				if strings.EqualFold(cleanedText, strings.TrimSpace(opt.Label)) {
					return true
				}
			}
		}
	}
	return false
}

func isAmbiguousMultiPendingAttempt(items []inbox.ItemView, cleanedText string) bool {
	for i := range items {
		if isStrictQuickReplyAttempt(&items[i], cleanedText) {
			return true
		}
	}
	return false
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
