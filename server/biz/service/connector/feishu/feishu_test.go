package feishu_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/biz/service/connector/feishu"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type stubFeishuAPI struct{}

func (s *stubFeishuAPI) IsConfigured() bool { return true }
func (s *stubFeishuAPI) Probe(_ context.Context) core.AdapterProbeResult {
	return core.AdapterProbeResult{OK: true, Kind: feishu.KindFeishu}
}

func (s *stubFeishuAPI) SendMessage(_ context.Context, _ string, _ core.OutboundPayload) (core.DeliveryReceipt, error) {
	return core.DeliveryReceipt{}, nil
}
func (s *stubFeishuAPI) AddReaction(_ context.Context, _, _ string) error { return nil }
func (s *stubFeishuAPI) Close() error                                     { return nil }

type scriptedSocketRunner struct {
	runFn func(ctx context.Context, params feishu.SocketParams) error
}

func (r *scriptedSocketRunner) Run(ctx context.Context, params feishu.SocketParams) error {
	return r.runFn(ctx, params)
}

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) Do(req *http.Request) (*http.Response, error) { return f(req) }

func TestFeishuVerificationTokenRefAndConnectLifecycle(t *testing.T) {
	ctx := context.Background()
	vault, err := core.NewAESGCMVault(nil, []byte("feishu-test-key"))
	if err != nil {
		t.Fatalf("NewAESGCMVault: %v", err)
	}
	store, err := core.NewPluggableSecretStore(vault)
	if err != nil {
		t.Fatalf("NewPluggableSecretStore: %v", err)
	}
	appSecRef, _ := store.Put(ctx, "con_fs_1:app_secret", "sec_app_123")
	verTokRef, _ := store.Put(ctx, "con_fs_1:verification_token", "ver_tok_secret_999")

	// Plaintext verification_token in config must be rejected; verification_token_ref is allowed.
	if err := core.AssertConfigHasNoPlaintextSecrets(json.RawMessage(`{"verification_token":"raw"}`)); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("plaintext verification_token err = %v, want ConnectorSecretError", err)
	}
	cfgBytes, _ := json.Marshal(map[string]any{
		"verification_token_ref": verTokRef,
	})
	if err := core.AssertConfigHasNoPlaintextSecrets(cfgBytes); err != nil {
		t.Fatalf("verification_token_ref rejected unexpectedly: %v", err)
	}

	// 1. Immediate WS startup error must propagate out of Connect (not hang or return nil).
	var capturedToken atomic.Value
	failRunner := &scriptedSocketRunner{
		runFn: func(_ context.Context, params feishu.SocketParams) error {
			capturedToken.Store(params.VerificationToken)
			return errors.New("ws handshake 401")
		},
	}
	appID := "cli_test_app"
	adapter, err := feishu.NewFeishuAdapter(core.RuntimeConfig{
		ConnectorID: "con_fs_1",
		Kind:        feishu.KindFeishu,
		Name:        "Feishu",
		Enabled:     true,
		AppID:       &appID,
		SecretRef:   &appSecRef,
		ConfigJSON:  cfgBytes,
	}, store, func(_, _, _ string) feishu.API { return &stubFeishuAPI{} }, failRunner, nil)
	if err != nil {
		t.Fatalf("NewFeishuAdapter: %v", err)
	}
	if err := adapter.Connect(ctx, core.RuntimeContext{ConnectorID: "con_fs_1"}); err == nil || !strings.Contains(err.Error(), "ws handshake 401") {
		t.Fatalf("Connect startup failure err = %v, want ws handshake 401", err)
	}
	if got, _ := capturedToken.Load().(string); got != "ver_tok_secret_999" {
		t.Fatalf("resolved VerificationToken = %q, want ver_tok_secret_999", got)
	}

	// 2. Context cancellation during Connect must cancel and join runner goroutine (zero leak).
	runnerExited := make(chan struct{})
	hangRunner := &scriptedSocketRunner{
		runFn: func(runCtx context.Context, _ feishu.SocketParams) error {
			defer close(runnerExited)
			<-runCtx.Done()
			return runCtx.Err()
		},
	}
	adapter2, err := feishu.NewFeishuAdapter(core.RuntimeConfig{
		ConnectorID: "con_fs_2",
		Kind:        feishu.KindFeishu,
		Name:        "FeishuCancel",
		Enabled:     true,
		AppID:       &appID,
		SecretRef:   &appSecRef,
		ConfigJSON:  cfgBytes,
	}, store, func(_, _, _ string) feishu.API { return &stubFeishuAPI{} }, hangRunner, nil)
	if err != nil {
		t.Fatalf("NewFeishuAdapter 2: %v", err)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := adapter2.Connect(cancelCtx, core.RuntimeContext{ConnectorID: "con_fs_2"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Connect cancelled err = %v, want context.Canceled", err)
	}
	select {
	case <-runnerExited:
	case <-time.After(time.Second):
		t.Fatalf("runner goroutine leaked after cancelled Connect")
	}
}

func TestFeishuHandleFrameRollsBackDedupeOnTransientErrorAndGroupChatRouting(t *testing.T) {
	ctx := context.Background()
	vault, _ := core.NewAESGCMVault(nil, []byte("feishu-frame-key"))
	store, _ := core.NewPluggableSecretStore(vault)
	appSecRef, _ := store.Put(ctx, "con_fs_grp:app_secret", "sec_app_123")
	appID := "cli_test_app"

	var onFrameFn func(context.Context, feishu.InboundFrame) error
	readyCh := make(chan struct{})
	runner := &scriptedSocketRunner{
		runFn: func(runCtx context.Context, params feishu.SocketParams) error {
			onFrameFn = params.OnFrame
			params.OnReady()
			close(readyCh)
			<-runCtx.Done()
			return nil
		},
	}
	adapter, err := feishu.NewFeishuAdapter(core.RuntimeConfig{
		ConnectorID: "con_fs_grp",
		Kind:        feishu.KindFeishu,
		Name:        "FeishuGroup",
		Enabled:     true,
		AppID:       &appID,
		SecretRef:   &appSecRef,
		ConfigJSON:  json.RawMessage(`{}`),
	}, store, func(_, _, _ string) feishu.API { return &stubFeishuAPI{} }, runner, nil)
	if err != nil {
		t.Fatalf("NewFeishuAdapter: %v", err)
	}

	var attempts atomic.Int32
	var received []core.InboundMessage
	var recMu sync.Mutex
	if err := adapter.Connect(ctx, core.RuntimeContext{
		ConnectorID: "con_fs_grp",
		IsPeerAllowed: func(_ context.Context, peerID string) (bool, error) {
			if attempts.Add(1) == 1 {
				return false, errors.New("sqlite busy")
			}
			return peerID == "oc_group_123", nil
		},
		OnInbound: func(_ context.Context, msg core.InboundMessage) error {
			recMu.Lock()
			received = append(received, msg)
			recMu.Unlock()
			return nil
		},
	}); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer func() { _ = adapter.Disconnect(ctx) }()
	<-readyCh

	frame := feishu.InboundFrame{
		SenderOpenID: "ou_sender_1",
		MessageID:    "om_msg_group_1",
		MessageType:  "text",
		ChatType:     "group",
		ChatID:       "oc_group_123",
		Content:      `{"text":"hello group"}`,
	}

	// First delivery fails during DB lookup; error must propagate and LRU key must be rolled back.
	if err := onFrameFn(ctx, frame); err == nil || !strings.Contains(err.Error(), "sqlite busy") {
		t.Fatalf("first handleFrame err = %v, want sqlite busy", err)
	}
	// Second delivery with same MessageID must succeed because dedupe was rolled back.
	if err := onFrameFn(ctx, frame); err != nil {
		t.Fatalf("retry handleFrame err = %v, want nil", err)
	}
	// Third delivery is a true duplicate and must be skipped without error.
	if err := onFrameFn(ctx, frame); err != nil {
		t.Fatalf("duplicate handleFrame err = %v, want nil", err)
	}

	recMu.Lock()
	defer recMu.Unlock()
	if len(received) != 1 {
		t.Fatalf("received %d messages, want 1", len(received))
	}
	if received[0].PeerID != "oc_group_123" || received[0].Metadata["sender_open_id"] != "ou_sender_1" || received[0].Metadata["peer_kind"] != "group" {
		t.Fatalf("unexpected group inbound routing: %+v", received[0])
	}
}

func TestSDKFeishuClientDynamicReceiveIDType(t *testing.T) {
	ctx := context.Background()
	var seenReceiveIDTypes []string
	var mu sync.Mutex
	hc := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Path, "tenant_access_token") {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{"code":0,"tenant_access_token":"t-123","expire":7200}`)),
			}, nil
		}
		mu.Lock()
		seenReceiveIDTypes = append(seenReceiveIDTypes, req.URL.Query().Get("receive_id_type"))
		mu.Unlock()
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewBufferString(`{"code":0,"data":{"message_id":"om_sent_1"}}`)),
		}, nil
	})
	client := feishu.NewSDKFeishuClient("cli_1", "sec_1", feishu.WithFeishuHTTPClient(hc))

	if _, err := client.SendMessage(ctx, "ou_dm_user", core.OutboundPayload{Text: "hi dm"}); err != nil {
		t.Fatalf("SendMessage DM: %v", err)
	}
	if _, err := client.SendMessage(ctx, "oc_group_chat", core.OutboundPayload{Text: "hi group"}); err != nil {
		t.Fatalf("SendMessage Group: %v", err)
	}
	if _, err := client.SendMessage(ctx, "custom_group", core.OutboundPayload{
		Text:     "hi metadata group",
		Metadata: map[string]string{"peer_kind": "group"},
	}); err != nil {
		t.Fatalf("SendMessage Metadata Group: %v", err)
	}

	want := []string{"open_id", "chat_id", "chat_id"}
	if len(seenReceiveIDTypes) != len(want) {
		t.Fatalf("seen receive_id_types = %v, want %v", seenReceiveIDTypes, want)
	}
	for i := range want {
		if seenReceiveIDTypes[i] != want[i] {
			t.Fatalf("call %d receive_id_type = %q, want %q (all=%v)", i, seenReceiveIDTypes[i], want[i], seenReceiveIDTypes)
		}
	}
}

func TestParseFeishuReceiveEventJSONAndTextMentionKeyResolution(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	// 1. Real Feishu Open Platform im.message.receive_v1 raw JSON payload with
	// @_user_1 placeholder and message.mentions array.
	rawEvent := []byte(`{
		"schema": "2.0",
		"header": {
			"event_id": "ev_real_mention_1",
			"event_type": "im.message.receive_v1",
			"create_time": "1735300800000"
		},
		"event": {
			"sender": {
				"sender_id": {
					"open_id": "ou_owner_real"
				},
				"sender_type": "user"
			},
			"message": {
				"message_id": "om_real_mention_1",
				"chat_id": "oc_real_group_1",
				"chat_type": "group",
				"message_type": "text",
				"content": "{\"text\":\"@_user_1 1\"}",
				"mentions": [
					{
						"key": "@_user_1",
						"id": {"open_id": "ou_bot_deploy"},
						"name": "DeployBot"
					}
				]
			}
		}
	}`)

	frame, ok := feishu.ParseFeishuReceiveEventJSON(rawEvent)
	if !ok {
		t.Fatalf("ParseFeishuReceiveEventJSON returned ok=false")
	}
	if frame.MentionKeys["@_user_1"] != "DeployBot" || frame.Mentions["ou_bot_deploy"] != "DeployBot" {
		t.Fatalf("unexpected mention maps: keys=%v mentions=%v", frame.MentionKeys, frame.Mentions)
	}
	inbound, ok := feishu.ParseFeishuInboundFrame("con_fs_real", frame, now)
	if !ok {
		t.Fatalf("ParseFeishuInboundFrame returned ok=false")
	}
	if inbound.Text != "@DeployBot 1" {
		t.Fatalf("inbound.Text = %q, want %q", inbound.Text, "@DeployBot 1")
	}
	if inbound.PeerID != "oc_real_group_1" || inbound.Metadata["sender_open_id"] != "ou_owner_real" {
		t.Fatalf("unexpected routing fields: %+v", inbound)
	}

	// 2. SDK P2MessageReceiveV1 struct with both @_user_1 and @_user_10:
	// longest-match + token-boundary prevents @_user_1 from corrupting @_user_10 into @DeployBot0.
	strPtr := func(s string) *string { return &s }
	sdkEv := &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderId: &larkim.UserId{OpenId: strPtr("ou_owner_real")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_real_mention_10"),
				ChatId:      strPtr("oc_real_group_1"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"@_user_10 @_user_1 1"}`),
				Mentions: []*larkim.MentionEvent{
					{Key: strPtr("@_user_1"), Id: &larkim.UserId{OpenId: strPtr("ou_bot_1")}, Name: strPtr("DeployBot")},
					{Key: strPtr("@_user_10"), Id: &larkim.UserId{OpenId: strPtr("ou_bot_10")}, Name: strPtr("AuditBot")},
				},
			},
		},
	}
	sdkFrame, ok := feishu.ExtractFrameFromSDKEvent(sdkEv)
	if !ok {
		t.Fatalf("ExtractFrameFromSDKEvent returned ok=false")
	}
	sdkMsg, ok := feishu.ParseFeishuInboundFrame("con_fs_real", sdkFrame, now)
	if !ok {
		t.Fatalf("ParseFeishuInboundFrame(sdkFrame) returned ok=false")
	}
	if sdkMsg.Text != "@AuditBot @DeployBot 1" {
		t.Fatalf("sdkMsg.Text = %q, want %q", sdkMsg.Text, "@AuditBot @DeployBot 1")
	}

	// 3. Partial mention list containing only @_user_1 must still leave @_user_10 untouched
	// (never rewriting @_user_10 to @DeployBot0), and a display name containing @_user_2
	// must not trigger double substitution.
	boundaryMsg, ok := feishu.ParseFeishuInboundFrame("con_fs_real", feishu.InboundFrame{
		SenderOpenID: "ou_owner_real",
		MessageID:    "om_boundary_1",
		MessageType:  "text",
		ChatType:     "group",
		ChatID:       "oc_real_group_1",
		Content:      `{"text":"@_user_10 @_user_1 @_user_2 1"}`,
		MentionKeys: map[string]string{
			"@_user_1": "Bot@_user_2",
			"@_user_2": "SecondBot",
		},
	}, now)
	if !ok {
		t.Fatalf("ParseFeishuInboundFrame(boundary) returned ok=false")
	}
	if boundaryMsg.Text != "@_user_10 @Bot@_user_2 @SecondBot 1" {
		t.Fatalf("boundaryMsg.Text = %q, want %q", boundaryMsg.Text, "@_user_10 @Bot@_user_2 @SecondBot 1")
	}
}
