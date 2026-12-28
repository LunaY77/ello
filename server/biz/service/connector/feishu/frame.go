package feishu

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bytedance/gopkg/util/gopool"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// SDKFeishuSocketRunner runs the official Lark Go SDK WebSocket long-connection client.
type SDKFeishuSocketRunner struct {
	HTTPClient larkcore.HttpClient
}

// Run starts the official larksuite/oapi-sdk-go/v3/ws client and cleanly closes
// it when ctx is cancelled.
func (r *SDKFeishuSocketRunner) Run(ctx context.Context, params SocketParams) error {
	eventHandler := dispatcher.NewEventDispatcher(params.VerificationToken, params.EncryptKey).
		OnP2MessageReceiveV1(func(evCtx context.Context, event *larkim.P2MessageReceiveV1) error {
			frame, ok := ExtractFrameFromSDKEvent(event)
			if !ok || params.OnFrame == nil {
				return nil
			}
			return params.OnFrame(evCtx, frame)
		})

	opts := []larkws.ClientOption{
		larkws.WithEventHandler(eventHandler),
		larkws.WithAutoReconnect(true),
		larkws.WithDomain(normalizeFeishuDomain(params.Domain)),
		larkws.WithLogLevel(larkcore.LogLevelError),
	}
	if r != nil && r.HTTPClient != nil {
		opts = append(opts, larkws.WithHttpClient(r.HTTPClient))
	}
	if params.OnReady != nil {
		opts = append(opts, larkws.WithOnReady(params.OnReady))
		opts = append(opts, larkws.WithOnReconnected(params.OnReady))
	}
	if params.OnDisconnected != nil {
		opts = append(opts, larkws.WithOnDisconnected(params.OnDisconnected))
	}
	if params.OnError != nil {
		opts = append(opts, larkws.WithOnError(params.OnError))
	}

	wsClient := larkws.NewClient(params.AppID, params.AppSecret, opts...)
	closeDone := make(chan struct{})
	stopWatch := make(chan struct{})
	gopool.CtxGo(ctx, func() {
		defer close(closeDone)
		select {
		case <-ctx.Done():
			closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = wsClient.CloseAndWait(closeCtx)
			cancel()
		case <-stopWatch:
		}
	})
	err := wsClient.Start(ctx)
	close(stopWatch)
	<-closeDone
	return err
}

// ExtractFrameFromSDKEvent converts an official Lark Go SDK P2MessageReceiveV1
// event into an InboundFrame, preserving both OpenID-to-name mentions and
// Feishu text placeholder keys (e.g., "@_user_1" -> "DeployBot").
func ExtractFrameFromSDKEvent(event *larkim.P2MessageReceiveV1) (InboundFrame, bool) {
	if event == nil || event.Event == nil || event.Event.Sender == nil || event.Event.Message == nil {
		return InboundFrame{}, false
	}
	sender := event.Event.Sender
	msg := event.Event.Message
	if sender.SenderId == nil || sender.SenderId.OpenId == nil || msg.MessageId == nil || msg.MessageType == nil {
		return InboundFrame{}, false
	}
	mentions := make(map[string]string, len(msg.Mentions))
	mentionKeys := make(map[string]string, len(msg.Mentions))
	for _, m := range msg.Mentions {
		if m == nil {
			continue
		}
		name := strings.TrimSpace(core.DerefString(m.Name))
		if name == "" {
			continue
		}
		if m.Id != nil && m.Id.OpenId != nil {
			if oid := strings.TrimSpace(*m.Id.OpenId); oid != "" {
				mentions[oid] = name
			}
		}
		if key := strings.TrimSpace(core.DerefString(m.Key)); key != "" {
			mentionKeys[key] = name
		}
	}
	return InboundFrame{
		SenderOpenID: core.DerefString(sender.SenderId.OpenId),
		MessageID:    core.DerefString(msg.MessageId),
		MessageType:  core.DerefString(msg.MessageType),
		ChatType:     core.DerefString(msg.ChatType),
		ChatID:       core.DerefString(msg.ChatId),
		ParentID:     core.DerefString(msg.ParentId),
		Content:      core.DerefString(msg.Content),
		Mentions:     mentions,
		MentionKeys:  mentionKeys,
	}, true
}

// ParseFeishuReceiveEventJSON parses a raw Feishu Open Platform
// im.message.receive_v1 event JSON payload into an InboundFrame using the
// official Lark SDK schema, preserving message.mentions[].key placeholders.
func ParseFeishuReceiveEventJSON(raw []byte) (InboundFrame, bool) {
	var ev larkim.P2MessageReceiveV1
	if err := json.Unmarshal(raw, &ev); err != nil {
		return InboundFrame{}, false
	}
	return ExtractFrameFromSDKEvent(&ev)
}

// ParseFeishuInboundFrame converts a Feishu event frame into a normalized
// InboundMessage. For direct messages ("p2p"), PeerID is SenderOpenID; for
// group chats, PeerID is ChatID (falling back to SenderOpenID only when ChatID
// is empty) so group whitelists and proactive group replies address the group.
func ParseFeishuInboundFrame(connectorID string, frame InboundFrame, now time.Time) (core.InboundMessage, bool) {
	senderOpenID := strings.TrimSpace(frame.SenderOpenID)
	chatID := strings.TrimSpace(frame.ChatID)
	msgID := strings.TrimSpace(frame.MessageID)
	msgType := strings.TrimSpace(frame.MessageType)
	if senderOpenID == "" || msgID == "" || msgType == "" {
		return core.InboundMessage{}, false
	}
	peerKind := core.PeerKindGroup
	peerID := chatID
	if frame.ChatType == "p2p" {
		peerKind = core.PeerKindDM
		peerID = senderOpenID
	} else if peerID == "" {
		peerID = senderOpenID
	}
	text, ok := extractFeishuContentText(msgType, frame.Content, frame.MentionKeys, frame.Mentions)
	if !ok {
		return core.InboundMessage{}, false
	}
	var replyTo *string
	if p := strings.TrimSpace(frame.ParentID); p != "" {
		replyTo = &p
	}
	meta := map[string]string{
		"message_type":   msgType,
		"peer_kind":      string(peerKind),
		"sender_open_id": senderOpenID,
	}
	if chatID != "" {
		meta["chat_id"] = chatID
	}
	return core.InboundMessage{
		ConnectorID: connectorID,
		PeerID:      peerID,
		PeerKind:    peerKind,
		MessageID:   msgID,
		Text:        text,
		ReplyToID:   replyTo,
		ReceivedAt:  dal.FormatISO(now),
		Metadata:    meta,
	}, true
}

func extractFeishuContentText(msgType, rawContent string, mentionKeys, mentions map[string]string) (string, bool) {
	trimmed := strings.TrimSpace(rawContent)
	if msgType == "text" {
		if trimmed == "" {
			return "", true
		}
		var payload struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
			return "", false
		}
		return resolveFeishuTextMentionKeys(payload.Text, mentionKeys, mentions), true
	}
	if msgType == "post" {
		if trimmed == "" {
			return "", true
		}
		return extractFeishuPostText(trimmed, mentions)
	}
	return fmt.Sprintf("[unsupported message_type: %s]", msgType), true
}

// resolveFeishuTextMentionKeys replaces Feishu text mention placeholders
// (e.g. "@_user_1" -> "@DeployBot") in a single left-to-right pass ordered by
// descending placeholder length with token-boundary verification so "@_user_1"
// never partially rewrites "@_user_10" and display names containing placeholder
// text are never double-substituted.
func resolveFeishuTextMentionKeys(text string, mentionKeys, mentions map[string]string) string {
	if text == "" || (len(mentionKeys) == 0 && len(mentions) == 0) {
		return text
	}
	type replacementEntry struct {
		key  string
		repl string
	}
	merged := make(map[string]string, len(mentionKeys)+len(mentions))
	for k, name := range mentions {
		cleanKey := strings.TrimSpace(k)
		cleanName := strings.TrimSpace(name)
		if strings.HasPrefix(cleanKey, "@") && cleanName != "" {
			merged[cleanKey] = cleanName
		}
	}
	for k, name := range mentionKeys {
		cleanKey := strings.TrimSpace(k)
		cleanName := strings.TrimSpace(name)
		if cleanKey != "" && cleanName != "" {
			merged[cleanKey] = cleanName
		}
	}
	if len(merged) == 0 {
		return text
	}
	entries := make([]replacementEntry, 0, len(merged))
	for k, name := range merged {
		repl := name
		if !strings.HasPrefix(repl, "@") {
			repl = "@" + repl
		}
		entries = append(entries, replacementEntry{key: k, repl: repl})
	}
	slices.SortFunc(entries, func(a, b replacementEntry) int {
		if c := cmp.Compare(len(b.key), len(a.key)); c != 0 {
			return c
		}
		return cmp.Compare(a.key, b.key)
	})

	var b strings.Builder
	lastCopied := 0
	for i := 0; i < len(text); {
		matched := false
		for _, ent := range entries {
			if !strings.HasPrefix(text[i:], ent.key) {
				continue
			}
			end := i + len(ent.key)
			if !isFeishuMentionPlaceholderBoundary(ent.key, text, end) {
				continue
			}
			if b.Len() == 0 {
				b.Grow(len(text) + 32)
			}
			b.WriteString(text[lastCopied:i])
			b.WriteString(ent.repl)
			i = end
			lastCopied = end
			matched = true
			break
		}
		if !matched {
			_, w := utf8.DecodeRuneInString(text[i:])
			if w <= 0 {
				w = 1
			}
			i += w
		}
	}
	if lastCopied == 0 {
		return text
	}
	b.WriteString(text[lastCopied:])
	return b.String()
}

func isFeishuMentionPlaceholderBoundary(key, text string, end int) bool {
	if end >= len(text) || len(key) == 0 {
		return true
	}
	lastKeyByte := key[len(key)-1]
	if !isASCIIWordByte(lastKeyByte) {
		return true
	}
	return !isASCIIWordByte(text[end])
}

func isASCIIWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

type feishuIncomingPostNode struct {
	Tag       string `json:"tag"`
	Text      string `json:"text"`
	Href      string `json:"href"`
	UserID    string `json:"user_id"`
	UserName  string `json:"user_name"`
	EmojiType string `json:"emoji_type"`
}

type feishuIncomingPost struct {
	Title   string                     `json:"title"`
	Content [][]feishuIncomingPostNode `json:"content"`
}

func extractFeishuPostText(raw string, mentions map[string]string) (string, bool) {
	var direct feishuIncomingPost
	if err := json.Unmarshal([]byte(raw), &direct); err == nil && (direct.Title != "" || len(direct.Content) > 0) {
		return renderFeishuPost(direct, mentions), true
	}
	var localized map[string]feishuIncomingPost
	if err := json.Unmarshal([]byte(raw), &localized); err != nil {
		return "", false
	}
	if zh, ok := localized["zh_cn"]; ok {
		return renderFeishuPost(zh, mentions), true
	}
	for _, post := range localized {
		return renderFeishuPost(post, mentions), true
	}
	return "", true
}

func renderFeishuPost(post feishuIncomingPost, mentions map[string]string) string {
	lines := make([]string, 0, len(post.Content)+1)
	if post.Title != "" {
		lines = append(lines, post.Title)
	}
	for _, row := range post.Content {
		var sb strings.Builder
		for _, node := range row {
			sb.WriteString(renderFeishuPostNode(node, mentions))
		}
		lines = append(lines, sb.String())
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func renderFeishuPostNode(node feishuIncomingPostNode, mentions map[string]string) string {
	switch node.Tag {
	case "a":
		if node.Href != "" && strings.TrimSpace(node.Text) != "" && node.Text != node.Href {
			return fmt.Sprintf("%s (%s)", node.Text, node.Href)
		}
		if node.Href != "" {
			return node.Href
		}
		return node.Text
	case "at":
		name := node.UserName
		if name == "" {
			name = mentions[node.UserID]
		}
		if name == "" {
			name = node.Text
		}
		if name == "" {
			name = node.UserID
		}
		if strings.HasPrefix(name, "@") {
			return name
		}
		return "@" + name
	case "emotion":
		if node.EmojiType != "" {
			return fmt.Sprintf("[%s]", node.EmojiType)
		}
		return node.Text
	case "hr":
		if node.Text != "" {
			return node.Text
		}
		return "---"
	default:
		return node.Text
	}
}

func parseFeishuAdapterConfig(raw json.RawMessage) (AdapterConfig, error) {
	defaultEmoji := "EYES"
	cfg := AdapterConfig{
		ChunkChars:          defaultFeishuChunkChars,
		DedupeWindowMinutes: defaultFeishuDedupeMinutes,
		ReactionEmoji:       &defaultEmoji,
		BaseURL:             DefaultFeishuDomain,
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		return cfg, nil
	}
	if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil {
		return AdapterConfig{}, errno.ValidationError.WithMessage("Invalid Feishu connector config JSON.").WithCause(err)
	}
	if cfg.ChunkChars < 200 || cfg.ChunkChars > 20000 {
		return AdapterConfig{}, errno.ValidationError.WithMessage("Feishu chunk_chars must be between 200 and 20000.")
	}
	if cfg.DedupeWindowMinutes < 1 || cfg.DedupeWindowMinutes > 1440 {
		return AdapterConfig{}, errno.ValidationError.WithMessage("Feishu dedupe_window_minutes must be between 1 and 1440.")
	}
	if cfg.VerificationTokenRef != nil && strings.TrimSpace(*cfg.VerificationTokenRef) != "" {
		if _, err := core.ValidateSecretRef(strings.TrimSpace(*cfg.VerificationTokenRef)); err != nil {
			return AdapterConfig{}, err
		}
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = DefaultFeishuDomain
	}
	return cfg, nil
}
