package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

func (b *connectorInboundAutomationBridge) resolveTargetBotAndQuotedSession(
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
func (b *connectorInboundAutomationBridge) RecordExternalMessageSession(connectorID, peerID, sessionID, externalMsgID string) {
	if b == nil {
		return
	}
	b.recordSessionMapping(connectorID, peerID, "", externalMsgID, sessionID)
}

func (b *connectorInboundAutomationBridge) lookupSessionForExternalMessage(ctx context.Context, connectorID, peerID, externalMsgID string) string {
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
// bot name cleanly terminate the handle.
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

func isInboundPeerWhitelisted(peerID string, whitelist []*model.ConnectorWhitelist) bool {
	cleanPeer := strings.TrimSpace(peerID)
	if cleanPeer == "" {
		return false
	}
	for _, w := range whitelist {
		if w != nil && strings.TrimSpace(w.PeerID) == cleanPeer {
			return true
		}
	}
	return false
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

func (b *connectorInboundAutomationBridge) resolveOrCreateConnectorSession(
	ctx context.Context,
	connRow *model.Connector,
	msg core.InboundMessage,
	targetBot *model.Bot,
	quotedSID string,
) (string, error) {
	if quotedSID != "" {
		return quotedSID, nil
	}
	cleanPeerID := strings.TrimSpace(msg.PeerID)
	peerKey := peerBotCacheKey(connRow.ID, cleanPeerID, targetBot.ID)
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
		b.mu.Lock()
		if b.peerBotToSession != nil {
			b.peerBotToSession.Remove(peerKey)
		}
		b.mu.Unlock()
	}

	// Authoritative lookup via persisted connector_routes so renamed titles and
	// process restarts continue routing inbound traffic to the exact same session.
	cr := b.db.ReaderQuery.ConnectorRoute
	if route, err := cr.WithContext(ctx).
		Where(
			cr.ConnectorID.Eq(connRow.ID),
			cr.PeerID.Eq(cleanPeerID),
			cr.BotID.Eq(targetBot.ID),
		).
		First(); err == nil && route != nil {
		if row, sErr := s.WithContext(ctx).Where(s.ID.Eq(route.ActiveSessionID)).First(); sErr == nil && row != nil && row.ArchivedAt == nil && row.BotID == targetBot.ID {
			b.recordSessionMapping(connRow.ID, cleanPeerID, targetBot.ID, "", row.ID)
			return row.ID, nil
		}
	}

	hid := sse.NormalizeHarnessID(targetBot.DefaultHarnessID)
	created, err := b.sessions.CreateSession(ctx, sessionsvc.CreateRequest{
		BotID:     targetBot.ID,
		HarnessID: &hid,
		Title:     connectorConversationTitle(connRow.Kind, connRow.ID, cleanPeerID),
		ConnectorRoute: &sessionsvc.ConnectorRouteBinding{
			ConnectorID: connRow.ID,
			PeerID:      cleanPeerID,
		},
	}, "")
	if err != nil {
		return "", err
	}
	b.recordSessionMapping(connRow.ID, cleanPeerID, targetBot.ID, "", created.ID)
	return created.ID, nil
}

func (b *connectorInboundAutomationBridge) recordSessionMapping(connectorID, peerID, botID, messageID, sessionID string) {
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
