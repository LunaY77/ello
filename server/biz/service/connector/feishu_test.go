package connector_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/service/connector"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type fakeFeishuSocketRunner struct {
	started chan connector.FeishuSocketParams
	exited  chan struct{}
}

func newFakeFeishuSocketRunner() *fakeFeishuSocketRunner {
	return &fakeFeishuSocketRunner{
		started: make(chan connector.FeishuSocketParams, 4),
		exited:  make(chan struct{}, 4),
	}
}

func (r *fakeFeishuSocketRunner) Run(ctx context.Context, params connector.FeishuSocketParams) error {
	if params.OnReady != nil {
		params.OnReady()
	}
	r.started <- params
	<-ctx.Done()
	r.exited <- struct{}{}
	return nil
}

type fakeFeishuAPI struct {
	mu        sync.Mutex
	reactions []string
	sent      []connector.OutboundPayload
	closed    bool
}

func (f *fakeFeishuAPI) IsConfigured() bool { return true }
func (f *fakeFeishuAPI) Probe(_ context.Context) connector.AdapterProbeResult {
	d := "tenant_access_token_verified"
	return connector.AdapterProbeResult{OK: true, Kind: connector.KindFeishu, Detail: &d, Capabilities: []string{"dm"}}
}

func (f *fakeFeishuAPI) SendMessage(_ context.Context, _ string, payload connector.OutboundPayload) (connector.DeliveryReceipt, error) {
	f.mu.Lock()
	f.sent = append(f.sent, payload)
	f.mu.Unlock()
	id := "om_sent_1"
	return connector.DeliveryReceipt{ExternalMessageID: &id}, nil
}

func (f *fakeFeishuAPI) AddReaction(_ context.Context, messageID, emojiType string) error {
	f.mu.Lock()
	f.reactions = append(f.reactions, messageID+":"+emojiType)
	f.mu.Unlock()
	return nil
}

func (f *fakeFeishuAPI) Close() error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}

type recordingInboundSink struct {
	mu   sync.Mutex
	msgs []connector.InboundMessage
}

func (s *recordingInboundSink) HandleInbound(_ context.Context, msg connector.InboundMessage) (connector.InboundDispatchResult, error) {
	s.mu.Lock()
	s.msgs = append(s.msgs, msg)
	s.mu.Unlock()
	return connector.InboundDispatchResult{Action: "dispatched", ConnectorID: msg.ConnectorID, PeerID: msg.PeerID}, nil
}

func TestFeishuAdapterLifecycleDedupeWhitelistAndACL(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	runner := newFakeFeishuSocketRunner()
	fakeAPI := &fakeFeishuAPI{}
	sink := &recordingInboundSink{}

	adapters := connector.NewAdapterRegistry()
	if err := connector.RegisterFeishuAdapter(adapters, &connector.FeishuAdapterFactory{
		APIFactory: func(_, _, _ string) connector.FeishuAPI { return fakeAPI },
		Runner:     runner,
	}, false); err != nil {
		t.Fatalf("RegisterFeishuAdapter: %v", err)
	}

	mgr, err := connector.NewManager(db, adapters,
		connector.WithMasterKey([]byte("feishu-test-master-key")),
		connector.WithInboundSink(sink),
	)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close(ctx) })

	// Missing credentials must fail with ConnectorSecretError.
	noCred, err := mgr.Create(ctx, connector.CreateInput{Kind: connector.KindFeishu, Name: "NoCred", Enabled: true})
	if err != nil {
		t.Fatalf("Create noCred: %v", err)
	}
	if _, err := mgr.Start(ctx, noCred.ID); !errors.Is(err, errno.ConnectorSecretError) {
		t.Fatalf("Start missing credentials err = %v, want ConnectorSecretError", err)
	}

	bot := seedTestBot(t, db, "feishu-bot", "native", "any_connector_peer")
	conn, err := mgr.Create(ctx, connector.CreateInput{
		Kind:         connector.KindFeishu,
		Name:         "Feishu WS",
		Enabled:      true,
		AppID:        strPtr("cli_app_001"),
		AppSecret:    strPtr("feishu-app-secret-001"),
		DefaultBotID: &bot.ID,
	})
	if err != nil {
		t.Fatalf("Create feishu: %v", err)
	}
	if _, err := mgr.UpsertWhitelistMember(ctx, conn.ID, connector.WhitelistMemberInput{
		PeerID: "ou_allowed", PeerKind: connector.PeerKindDM,
	}); err != nil {
		t.Fatalf("UpsertWhitelistMember: %v", err)
	}

	started, err := mgr.Start(ctx, conn.ID)
	if err != nil || started.ConnectionState != connector.StateConnected {
		t.Fatalf("Start feishu = (%+v, %v), want connected", started, err)
	}

	params := <-runner.started

	// 1. Non-whitelisted peer is silently dropped.
	if err := params.OnFrame(ctx, connector.FeishuInboundFrame{
		SenderOpenID: "ou_stranger",
		MessageID:    "om_1",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"hello"}`,
	}); err != nil {
		t.Fatalf("OnFrame stranger: %v", err)
	}

	// 2. Whitelisted peer rich-text post is parsed and dispatched once; duplicate message_id ignored.
	postFrame := connector.FeishuInboundFrame{
		SenderOpenID: "ou_allowed",
		MessageID:    "om_2",
		MessageType:  "post",
		ChatType:     "p2p",
		Content:      `{"zh_cn":{"title":"Deploy","content":[[{"tag":"text","text":"Hi "},{"tag":"at","user_id":"ou_bot"},{"tag":"a","text":"docs","href":"https://example.test"}]]}}`,
		Mentions:     map[string]string{"ou_bot": "Ello"},
	}
	if err := params.OnFrame(ctx, postFrame); err != nil {
		t.Fatalf("OnFrame allowed: %v", err)
	}
	if err := params.OnFrame(ctx, postFrame); err != nil {
		t.Fatalf("OnFrame duplicate: %v", err)
	}

	// 3. Revoking default Bot ACL blocks subsequent frames.
	if err := mgr.RevokeBotACL(ctx, conn.ID, bot.ID); err != nil {
		t.Fatalf("RevokeBotACL: %v", err)
	}
	if err := params.OnFrame(ctx, connector.FeishuInboundFrame{
		SenderOpenID: "ou_allowed",
		MessageID:    "om_3",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"after revoke"}`,
	}); err != nil {
		t.Fatalf("OnFrame revoked ACL: %v", err)
	}

	sink.mu.Lock()
	if len(sink.msgs) != 1 {
		t.Fatalf("expected exactly 1 inbound message dispatched, got %d", len(sink.msgs))
	}
	gotText := sink.msgs[0].Text
	sink.mu.Unlock()
	if !strings.Contains(gotText, "Deploy") || !strings.Contains(gotText, "@Ello") || !strings.Contains(gotText, "docs (https://example.test)") {
		t.Fatalf("unexpected parsed post text: %q", gotText)
	}

	// 4. PATCH default_bot_id while running reloads Feishu adapter and routes next frame to botB.
	botB := seedTestBot(t, db, "feishu-bot-b", "native", "any_connector_peer")
	if _, err := mgr.GrantBotACL(ctx, conn.ID, botB.ID); err != nil {
		t.Fatalf("GrantBotACL botB: %v", err)
	}
	curView, err := mgr.Get(ctx, conn.ID)
	if err != nil {
		t.Fatalf("Get before default_bot_id patch: %v", err)
	}
	if _, err := mgr.Update(ctx, conn.ID, connector.UpdateInput{
		ExpectedRevision: curView.Revision,
		HasDefaultBotID:  true,
		DefaultBotID:     &botB.ID,
	}); err != nil {
		t.Fatalf("Update default_bot_id while running: %v", err)
	}
	reloadedParams := <-runner.started
	if err := reloadedParams.OnFrame(ctx, connector.FeishuInboundFrame{
		SenderOpenID: "ou_allowed",
		MessageID:    "om_4",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"routed to botB"}`,
	}); err != nil {
		t.Fatalf("OnFrame after default_bot_id reload: %v", err)
	}
	sink.mu.Lock()
	if len(sink.msgs) != 2 || sink.msgs[1].Text != "routed to botB" {
		t.Fatalf("expected 2nd inbound message dispatched after PATCH default_bot_id reload, got %+v", sink.msgs)
	}
	sink.mu.Unlock()

	// Clean Stop must cancel runner goroutine and close API client with zero leak.
	if _, err := mgr.Stop(ctx, conn.ID); err != nil {
		t.Fatalf("Stop feishu: %v", err)
	}
	select {
	case <-runner.exited:
	case <-time.After(2 * time.Second):
		t.Fatalf("feishu socket runner goroutine did not exit cleanly on Stop")
	}
	fakeAPI.mu.Lock()
	closed := fakeAPI.closed
	fakeAPI.mu.Unlock()
	if !closed {
		t.Fatalf("expected FeishuAPI.Close() to be called on Stop")
	}
}

type mockSDKHTTPClient struct {
	doFn func(req *http.Request) (*http.Response, error)
}

func (m *mockSDKHTTPClient) Do(req *http.Request) (*http.Response, error) {
	return m.doFn(req)
}

func jsonHTTPResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewBufferString(body)),
	}
}

func TestSDKFeishuClientOfflineProbeAndFallbackSend(t *testing.T) {
	ctx := context.Background()
	var msgTypes []string
	mockHTTP := &mockSDKHTTPClient{
		doFn: func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Path, "tenant_access_token/internal") {
				return jsonHTTPResp(200, `{"code":0,"msg":"ok","tenant_access_token":"t-token-123","expire":7200}`), nil
			}
			if strings.Contains(req.URL.Path, "/im/v1/messages") {
				raw, _ := io.ReadAll(req.Body)
				var body struct {
					MsgType string `json:"msg_type"`
				}
				_ = json.Unmarshal(raw, &body)
				msgTypes = append(msgTypes, body.MsgType)
				if body.MsgType == "post" {
					// Content error code triggers automatic fallback to plain text.
					return jsonHTTPResp(200, `{"code":230001,"msg":"invalid post format"}`), nil
				}
				return jsonHTTPResp(200, `{"code":0,"msg":"ok","data":{"message_id":"om_text_ok"}}`), nil
			}
			return jsonHTTPResp(404, `{"code":404,"msg":"not found"}`), nil
		},
	}

	client := connector.NewSDKFeishuClient("cli_123", "sec_456", connector.WithFeishuHTTPClient(mockHTTP))
	probe := client.Probe(ctx)
	if !probe.OK {
		t.Fatalf("Probe = %+v, want OK=true", probe)
	}

	receipt, err := client.SendMessage(ctx, "ou_user_1", connector.OutboundPayload{
		Text:    "hello fallback",
		Kind:    connector.OutboxKindProactive,
		IdemKey: "idem_fb_1",
	})
	if err != nil {
		t.Fatalf("SendMessage fallback: %v", err)
	}
	if receipt.ExternalMessageID == nil || *receipt.ExternalMessageID != "om_text_ok" {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
	if len(msgTypes) != 2 || msgTypes[0] != "post" || msgTypes[1] != "text" {
		t.Fatalf("expected post -> text fallback sequence, got %v", msgTypes)
	}
}
