package connector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkauth "github.com/larksuite/oapi-sdk-go/v3/service/auth/v3"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/LunaY77/ello/server/biz/dal"
)

// DefaultFeishuDomain is the default Feishu Open Platform base domain.
const DefaultFeishuDomain = "https://open.feishu.cn"

var (
	feishuContentErrorCodes = map[int]struct{}{
		230001: {}, 230025: {}, 99992402: {},
	}
	feishuRateLimitCodes = map[int]struct{}{
		230020: {}, 99991400: {},
	}
	feishuRefusedErrorCodes = map[int]struct{}{
		99991672: {}, 230002: {}, 230006: {}, 230011: {}, 230013: {}, 230015: {},
		230017: {}, 230018: {}, 230019: {}, 230022: {}, 230027: {}, 230028: {},
		230029: {}, 230034: {}, 230035: {}, 230036: {}, 230038: {}, 230050: {},
		230053: {}, 230054: {}, 230055: {}, 230071: {}, 230072: {}, 230075: {},
		230099: {}, 230111: {}, 232009: {},
	}
	feishuCapabilities = []string{"dm", "reply", "rich_text", "card", "reactions", "websocket"}
)

// FeishuAPI abstracts outbound Feishu Open API calls for deterministic offline testing.
type FeishuAPI interface {
	IsConfigured() bool
	Probe(ctx context.Context) AdapterProbeResult
	SendMessage(ctx context.Context, peerID string, payload OutboundPayload) (DeliveryReceipt, error)
	AddReaction(ctx context.Context, messageID, emojiType string) error
	Close() error
}

// SDKFeishuClient implements FeishuAPI over the official github.com/larksuite/oapi-sdk-go/v3 SDK.
type SDKFeishuClient struct {
	appID     string
	appSecret string
	client    *lark.Client
	clock     func() time.Time
}

// FeishuClientOption configures SDKFeishuClient.
type FeishuClientOption func(*feishuClientConfig)

type feishuClientConfig struct {
	baseURL    string
	httpClient larkcore.HttpClient
	timeout    time.Duration
	clock      func() time.Time
}

// WithFeishuBaseURL overrides the Feishu Open Platform base URL.
func WithFeishuBaseURL(baseURL string) FeishuClientOption {
	return func(c *feishuClientConfig) {
		if strings.TrimSpace(baseURL) != "" {
			c.baseURL = strings.TrimSpace(baseURL)
		}
	}
}

// WithFeishuHTTPClient injects an offline or custom larkcore.HttpClient into the SDK.
func WithFeishuHTTPClient(hc larkcore.HttpClient) FeishuClientOption {
	return func(c *feishuClientConfig) {
		c.httpClient = hc
	}
}

// WithFeishuClock injects a deterministic clock for probe latency measurement.
func WithFeishuClock(clock func() time.Time) FeishuClientOption {
	return func(c *feishuClientConfig) {
		if clock != nil {
			c.clock = clock
		}
	}
}

// NewSDKFeishuClient builds an SDKFeishuClient using the official Lark Go SDK.
func NewSDKFeishuClient(appID, appSecret string, opts ...FeishuClientOption) *SDKFeishuClient {
	cfg := feishuClientConfig{
		baseURL: DefaultFeishuDomain,
		timeout: 15 * time.Second,
		clock:   func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	sdkOpts := []lark.ClientOptionFunc{
		lark.WithOpenBaseUrl(normalizeFeishuDomain(cfg.baseURL)),
		lark.WithReqTimeout(cfg.timeout),
		lark.WithLogLevel(larkcore.LogLevelError),
	}
	if cfg.httpClient != nil {
		sdkOpts = append(sdkOpts, lark.WithHttpClient(cfg.httpClient))
	}
	cleanID := strings.TrimSpace(appID)
	cleanSecret := strings.TrimSpace(appSecret)
	return &SDKFeishuClient{
		appID:     cleanID,
		appSecret: cleanSecret,
		client:    lark.NewClient(cleanID, cleanSecret, sdkOpts...),
		clock:     cfg.clock,
	}
}

// IsConfigured reports whether both app_id and app_secret are populated.
func (c *SDKFeishuClient) IsConfigured() bool {
	return c.appID != "" && c.appSecret != ""
}

// Close releases client resources.
func (c *SDKFeishuClient) Close() error {
	return nil
}

// Probe performs a non-destructive tenant_access_token exchange to verify credentials.
func (c *SDKFeishuClient) Probe(ctx context.Context) AdapterProbeResult {
	start := c.clock()
	caps := append([]string(nil), feishuCapabilities...)
	if !c.IsConfigured() {
		errMsg := "missing_credentials: app_id and app_secret are required"
		return AdapterProbeResult{
			OK:           false,
			Kind:         KindFeishu,
			LatencyMS:    0,
			Error:        &errMsg,
			Capabilities: caps,
		}
	}
	req := larkauth.NewInternalTenantAccessTokenReqBuilder().
		Body(larkauth.NewInternalTenantAccessTokenReqBodyBuilder().
			AppId(c.appID).
			AppSecret(c.appSecret).
			Build()).
		Build()
	resp, err := c.client.Auth.TenantAccessToken.Internal(ctx, req)
	elapsedMS := max(int64(0), c.clock().Sub(start).Milliseconds())
	if err != nil {
		errMsg := fmt.Sprintf("FEISHU_TOKEN_ERROR: %v", err)
		return AdapterProbeResult{
			OK:           false,
			Kind:         KindFeishu,
			LatencyMS:    elapsedMS,
			Error:        &errMsg,
			Capabilities: caps,
		}
	}
	if resp == nil || !resp.Success() {
		code := -1
		msg := "Feishu rejected tenant_access_token request."
		if resp != nil {
			code = resp.Code
			if resp.Msg != "" {
				msg = resp.Msg
			}
		}
		errMsg := fmt.Sprintf("FEISHU_AUTH_%d: %s", code, msg)
		return AdapterProbeResult{
			OK:           false,
			Kind:         KindFeishu,
			LatencyMS:    elapsedMS,
			Error:        &errMsg,
			Capabilities: caps,
		}
	}
	detail := "tenant_access_token_verified"
	return AdapterProbeResult{
		OK:           true,
		Kind:         KindFeishu,
		LatencyMS:    elapsedMS,
		Detail:       &detail,
		Capabilities: caps,
	}
}

// SendMessage delivers an interactive card, rich-text post (with plain-text fallback),
// or reply message idempotently using a deterministic UUID derived from payload.IdemKey.
func (c *SDKFeishuClient) SendMessage(ctx context.Context, peerID string, payload OutboundPayload) (DeliveryReceipt, error) {
	if !c.IsConfigured() {
		return DeliveryReceipt{}, &DeliveryError{
			Outcome:   DeliveryOutcomeRejected,
			Retryable: false,
			ErrorCode: "FEISHU_CREDENTIALS_MISSING",
			Message:   "Feishu app_id or app_secret is missing.",
		}
	}
	useReply := payload.Kind == OutboxKindReply && payload.ReplyTo != nil && strings.TrimSpace(*payload.ReplyTo) != ""
	if !useReply && strings.TrimSpace(peerID) == "" {
		return DeliveryReceipt{}, &DeliveryError{
			Outcome:   DeliveryOutcomeRejected,
			Retryable: false,
			ErrorCode: "FEISHU_MISSING_PEER_ID",
			Message:   "Target peer_id (open_id) is required.",
		}
	}
	uuid := feishuIdemUUID(payload.IdemKey)

	if cardJSON := strings.TrimSpace(payload.Metadata["card_json"]); cardJSON != "" {
		return c.sendTypedMessage(ctx, useReply, peerID, payload.ReplyTo, "interactive", cardJSON, uuid)
	}

	for _, msgType := range []string{"post", "text"} {
		content, err := buildFeishuMessageContent(msgType, payload.Text)
		if err != nil {
			return DeliveryReceipt{}, &DeliveryError{
				Outcome:   DeliveryOutcomeRejected,
				Retryable: false,
				ErrorCode: "FEISHU_CONTENT_ENCODE",
				Message:   "Failed to encode Feishu outbound payload.",
				Cause:     err,
			}
		}
		receipt, fallback, sendErr := c.sendAttempt(ctx, useReply, peerID, payload.ReplyTo, msgType, content, uuid)
		if sendErr == nil && !fallback {
			return receipt, nil
		}
		if sendErr != nil {
			return DeliveryReceipt{}, sendErr
		}
	}
	return DeliveryReceipt{}, &DeliveryError{
		Outcome:   DeliveryOutcomeUnknown,
		Retryable: false,
		ErrorCode: "FEISHU_SEND_UNKNOWN",
		Message:   "Feishu message delivery failed after fallback.",
	}
}

func (c *SDKFeishuClient) sendTypedMessage(
	ctx context.Context,
	useReply bool,
	peerID string,
	replyTo *string,
	msgType, content, uuid string,
) (DeliveryReceipt, error) {
	receipt, _, err := c.sendAttempt(ctx, useReply, peerID, replyTo, msgType, content, uuid)
	return receipt, err
}

func (c *SDKFeishuClient) sendAttempt(
	ctx context.Context,
	useReply bool,
	peerID string,
	replyTo *string,
	msgType, content, uuid string,
) (DeliveryReceipt, bool, error) {
	ok, code, apiMsg, messageID, callErr := c.execFeishuSend(ctx, useReply, peerID, replyTo, msgType, content, uuid)
	if callErr != nil {
		return DeliveryReceipt{}, false, &DeliveryError{
			Outcome:   DeliveryOutcomeUnknown,
			Retryable: true,
			ErrorCode: "FEISHU_TRANSPORT_ERROR",
			Message:   fmt.Sprintf("Feishu transport error: %v", callErr),
			Cause:     callErr,
		}
	}
	if ok && messageID != "" {
		idCopy := messageID
		return DeliveryReceipt{
			ExternalMessageID: &idCopy,
			DeliveredAt:       dal.FormatISO(c.clock()),
			Metadata:          map[string]string{"msg_type": msgType, "peer_id": peerID},
		}, false, nil
	}
	fallback, err := classifyFeishuSendFailure(msgType, code, apiMsg)
	return DeliveryReceipt{}, fallback, err
}

func (c *SDKFeishuClient) execFeishuSend(
	ctx context.Context,
	useReply bool,
	peerID string,
	replyTo *string,
	msgType, content, uuid string,
) (ok bool, code int, apiMsg, messageID string, err error) {
	if useReply {
		req := larkim.NewReplyMessageReqBuilder().
			MessageId(strings.TrimSpace(*replyTo)).
			Body(larkim.NewReplyMessageReqBodyBuilder().MsgType(msgType).Content(content).Uuid(uuid).Build()).
			Build()
		resp, callErr := c.client.Im.Message.Reply(ctx, req)
		if resp != nil {
			ok, code, apiMsg = resp.Success(), resp.Code, resp.Msg
			if resp.Data != nil && resp.Data.MessageId != nil {
				messageID = *resp.Data.MessageId
			}
		}
		return ok, code, apiMsg, messageID, callErr
	}
	req := larkim.NewCreateMessageReqBuilder().
		ReceiveIdType("open_id").
		Body(larkim.NewCreateMessageReqBodyBuilder().ReceiveId(strings.TrimSpace(peerID)).MsgType(msgType).Content(content).Uuid(uuid).Build()).
		Build()
	resp, callErr := c.client.Im.Message.Create(ctx, req)
	if resp != nil {
		ok, code, apiMsg = resp.Success(), resp.Code, resp.Msg
		if resp.Data != nil && resp.Data.MessageId != nil {
			messageID = *resp.Data.MessageId
		}
	}
	return ok, code, apiMsg, messageID, callErr
}

func classifyFeishuSendFailure(msgType string, code int, apiMsg string) (bool, error) {
	if _, isRate := feishuRateLimitCodes[code]; isRate {
		return false, &DeliveryError{
			Outcome:   DeliveryOutcomeRejected,
			Retryable: true,
			ErrorCode: fmt.Sprintf("FEISHU_%d", code),
			Message:   "Feishu rate limited.",
		}
	}
	if _, isContent := feishuContentErrorCodes[code]; isContent {
		if msgType == "post" {
			return true, nil
		}
		return false, &DeliveryError{
			Outcome:   DeliveryOutcomeRejected,
			Retryable: false,
			ErrorCode: fmt.Sprintf("FEISHU_%d", code),
			Message:   fmt.Sprintf("Feishu rejected message content (code=%d): %s", code, apiMsg),
		}
	}
	if _, isRefused := feishuRefusedErrorCodes[code]; isRefused {
		return false, &DeliveryError{
			Outcome:   DeliveryOutcomeRejected,
			Retryable: false,
			ErrorCode: fmt.Sprintf("FEISHU_%d", code),
			Message:   fmt.Sprintf("Feishu refused message (code=%d): %s", code, apiMsg),
		}
	}
	return false, &DeliveryError{
		Outcome:   DeliveryOutcomeUnknown,
		Retryable: false,
		ErrorCode: fmt.Sprintf("FEISHU_UNEXPECTED_%d", code),
		Message:   fmt.Sprintf("Unexpected Feishu response (code=%d): %s", code, apiMsg),
	}
}

// AddReaction adds an emoji reaction to a received Feishu message.
func (c *SDKFeishuClient) AddReaction(ctx context.Context, messageID, emojiType string) error {
	if !c.IsConfigured() || strings.TrimSpace(messageID) == "" || strings.TrimSpace(emojiType) == "" {
		return nil
	}
	req := larkim.NewCreateMessageReactionReqBuilder().
		MessageId(strings.TrimSpace(messageID)).
		Body(larkim.NewCreateMessageReactionReqBodyBuilder().
			ReactionType(larkim.NewEmojiBuilder().EmojiType(strings.TrimSpace(emojiType)).Build()).
			Build()).
		Build()
	resp, err := c.client.Im.MessageReaction.Create(ctx, req)
	if err != nil {
		return err
	}
	if resp == nil || !resp.Success() {
		code := -1
		if resp != nil {
			code = resp.Code
		}
		return fmt.Errorf("feishu reaction failed (code=%d)", code)
	}
	return nil
}

func feishuIdemUUID(idemKey string) string {
	sum := sha256.Sum256([]byte(idemKey))
	return hex.EncodeToString(sum[:])[:32]
}

type feishuPostNode struct {
	Tag  string `json:"tag"`
	Text string `json:"text"`
}

type feishuPostLocale struct {
	Title   string             `json:"title"`
	Content [][]feishuPostNode `json:"content"`
}

type feishuPostPayload struct {
	ZhCN feishuPostLocale `json:"zh_cn"`
}

type feishuTextPayload struct {
	Text string `json:"text"`
}

func buildFeishuMessageContent(msgType, text string) (string, error) {
	if msgType == "post" {
		raw, err := json.Marshal(feishuPostPayload{
			ZhCN: feishuPostLocale{
				Title:   "",
				Content: [][]feishuPostNode{{{Tag: "md", Text: text}}},
			},
		})
		return string(raw), err
	}
	raw, err := json.Marshal(feishuTextPayload{Text: text})
	return string(raw), err
}

func normalizeFeishuDomain(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultFeishuDomain
	}
	trimmed = strings.TrimRight(trimmed, "/")
	trimmed = strings.TrimSuffix(trimmed, "/open-apis")
	return trimmed
}
