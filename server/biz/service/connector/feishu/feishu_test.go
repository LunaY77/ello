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
	if err := core.AssertConfigHasNoPlaintextSecrets(json.RawMessage(`{"verification_token":"raw"}`)); !errors.Is(err, errno.ConnectorSecretError) {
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
