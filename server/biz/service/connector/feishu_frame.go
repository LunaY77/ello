package connector

import (
	"container/list"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// SDKFeishuSocketRunner runs the official Lark Go SDK WebSocket long-connection client.
type SDKFeishuSocketRunner struct {
	HTTPClient larkcore.HttpClient
}

// Run starts the official larksuite/oapi-sdk-go/v3/ws client and cleanly closes
// it when ctx is cancelled.
func (r *SDKFeishuSocketRunner) Run(ctx context.Context, params FeishuSocketParams) error {
	eventHandler := dispatcher.NewEventDispatcher(params.VerificationToken, params.EncryptKey).
		OnP2MessageReceiveV1(func(evCtx context.Context, event *larkim.P2MessageReceiveV1) error {
			frame, ok := extractFrameFromSDKEvent(event)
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

func extractFrameFromSDKEvent(event *larkim.P2MessageReceiveV1) (FeishuInboundFrame, bool) {
	if event == nil || event.Event == nil || event.Event.Sender == nil || event.Event.Message == nil {
		return FeishuInboundFrame{}, false
	}
	sender := event.Event.Sender
	msg := event.Event.Message
	if sender.SenderId == nil || sender.SenderId.OpenId == nil || msg.MessageId == nil || msg.MessageType == nil {
		return FeishuInboundFrame{}, false
	}
	mentions := make(map[string]string, len(msg.Mentions))
	for _, m := range msg.Mentions {
		if m != nil && m.Id != nil && m.Id.OpenId != nil && m.Name != nil {
			mentions[*m.Id.OpenId] = *m.Name
		}
	}
	return FeishuInboundFrame{
		SenderOpenID: derefString(sender.SenderId.OpenId),
		MessageID:    derefString(msg.MessageId),
		MessageType:  derefString(msg.MessageType),
		ChatType:     derefString(msg.ChatType),
		ChatID:       derefString(msg.ChatId),
		ParentID:     derefString(msg.ParentId),
		Content:      derefString(msg.Content),
		Mentions:     mentions,
	}, true
}

// ParseFeishuInboundFrame converts a Feishu event frame into a normalized InboundMessage.
func ParseFeishuInboundFrame(connectorID string, frame FeishuInboundFrame, now time.Time) (InboundMessage, bool) {
	peerID := strings.TrimSpace(frame.SenderOpenID)
	msgID := strings.TrimSpace(frame.MessageID)
	msgType := strings.TrimSpace(frame.MessageType)
	if peerID == "" || msgID == "" || msgType == "" {
		return InboundMessage{}, false
	}
	peerKind := PeerKindGroup
	if frame.ChatType == "p2p" {
		peerKind = PeerKindDM
	}
	text, ok := extractFeishuContentText(msgType, frame.Content, frame.Mentions)
	if !ok {
		return InboundMessage{}, false
	}
	var replyTo *string
	if p := strings.TrimSpace(frame.ParentID); p != "" {
		replyTo = &p
	}
	meta := map[string]string{"message_type": msgType}
	if cid := strings.TrimSpace(frame.ChatID); cid != "" {
		meta["chat_id"] = cid
	}
	return InboundMessage{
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

func extractFeishuContentText(msgType, rawContent string, mentions map[string]string) (string, bool) {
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
		return payload.Text, true
	}
	if msgType == "post" {
		if trimmed == "" {
			return "", true
		}
		return extractFeishuPostText(trimmed, mentions)
	}
	return fmt.Sprintf("[unsupported message_type: %s]", msgType), true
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

func parseFeishuAdapterConfig(raw json.RawMessage) (FeishuAdapterConfig, error) {
	defaultEmoji := "EYES"
	cfg := FeishuAdapterConfig{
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
		return FeishuAdapterConfig{}, errno.ConnectorInvalidConfig.WithMessage("Invalid Feishu connector config JSON.").WithCause(err)
	}
	if cfg.ChunkChars < 200 || cfg.ChunkChars > 20000 {
		return FeishuAdapterConfig{}, errno.ConnectorInvalidConfig.WithMessage("Feishu chunk_chars must be between 200 and 20000.")
	}
	if cfg.DedupeWindowMinutes < 1 || cfg.DedupeWindowMinutes > 1440 {
		return FeishuAdapterConfig{}, errno.ConnectorInvalidConfig.WithMessage("Feishu dedupe_window_minutes must be between 1 and 1440.")
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = DefaultFeishuDomain
	}
	return cfg, nil
}

type boundedStringLRU struct {
	mu    sync.Mutex
	cap   int
	order *list.List
	items map[string]*list.Element
}

func newBoundedStringLRU(capacity int) *boundedStringLRU {
	if capacity < 1 {
		capacity = 1
	}
	return &boundedStringLRU{
		cap:   capacity,
		order: list.New(),
		items: make(map[string]*list.Element, min(capacity, 256)),
	}
}

func (l *boundedStringLRU) addIfNew(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if elem, ok := l.items[key]; ok {
		l.order.MoveToFront(elem)
		return false
	}
	elem := l.order.PushFront(key)
	l.items[key] = elem
	for l.order.Len() > l.cap {
		tail := l.order.Back()
		if tail == nil {
			break
		}
		l.order.Remove(tail)
		if k, ok := tail.Value.(string); ok {
			delete(l.items, k)
		}
	}
	return true
}

func scrubWithExtra(redactor SecretRedactor, text string, extra ...string) string {
	if redactor == nil {
		return text
	}
	return redactor.RedactText(text, extra...)
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
