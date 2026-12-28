package hostbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/config"
	"github.com/cloudwego/hertz/pkg/network/standard"
	"github.com/cloudwego/hertz/pkg/route"
	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	hbrouter "github.com/LunaY77/ello/server/biz/router/hostbridge"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/pkg/errno"
)

var _ hbrouter.BridgeHandler = (*Handler)(nil)

type stubTokenVerifier struct {
	mu          sync.Mutex
	tokens      map[string]*middleware.Principal
	tokenErrors map[string]error
}

func (v *stubTokenVerifier) VerifyBearerToken(_ context.Context, rawToken, _ string) (*middleware.Principal, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err, hasErr := v.tokenErrors[rawToken]; hasErr {
		return nil, err
	}
	p, ok := v.tokens[rawToken]
	if !ok {
		return nil, errno.AuthUnauthenticated
	}
	copyP := *p
	return &copyP, nil
}

func (v *stubTokenVerifier) VerifyStreamTicket(ctx context.Context, ticket, _ string) (*middleware.Principal, error) {
	return v.VerifyBearerToken(ctx, ticket, "")
}

type stubDrainChecker struct{}

func (stubDrainChecker) IsDraining() bool { return false }

func startTestHertzHostBridgeServer(
	t *testing.T,
	bridge *hub.Bridge,
	verifier middleware.TokenVerifier,
	artifactsRoot string,
) (string, func()) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	opt := config.NewOptions(nil)
	opt.Addr = addr
	opt.TransporterNewer = standard.NewTransporter
	opt.StreamRequestBody = true
	opt.MaxRequestBodySize = 60 * 1024 * 1024
	opt.CustomBinder = pack.NewStrictBinder()

	engine := route.NewEngine(opt)
	engine.Use(middleware.BodyLimit(middleware.BodyLimitConfig{
		DefaultMaxBytes: middleware.DefaultMaxBodyBytes,
		RouteOverrides:  []middleware.RouteBodyLimit{ArtifactBodyLimitOverride()},
	}))

	// Regular route to prove global 25 MiB body limit is NOT relaxed.
	engine.POST("/v1/regular-body-check", func(_ context.Context, c *app.RequestContext) {
		pack.OK(c, struct {
			Size int `json:"size"`
		}{Size: len(c.Request.Body())})
	})

	h := NewHandler(Config{
		Bridge:        bridge,
		Verifier:      verifier,
		DrainChecker:  stubDrainChecker{},
		ArtifactsRoot: artifactsRoot,
	})
	hbrouter.RegisterBridgeProtected(engine, h, middleware.RouteMiddlewareConfig{
		Verifier:   verifier,
		DrainCheck: stubDrainChecker{},
	})

	errCh := make(chan error, 1)
	go func() {
		errCh <- engine.Run()
	}()

	baseURL := "http://" + addr
	waitServerReady(t, baseURL)

	cleanup := func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		_ = bridge.Close(shutCtx)
		_ = engine.Shutdown(shutCtx)
		select {
		case runErr := <-errCh:
			_ = runErr
		case <-time.After(time.Second):
		}
	}
	return baseURL, cleanup
}

func waitServerReady(t *testing.T, baseURL string) {
	t.Helper()
	client := &http.Client{Timeout: 200 * time.Millisecond}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for {
		resp, err := client.Get(baseURL + "/v1/hosts")
		if err == nil {
			_ = resp.Body.Close()
			return
		}
		select {
		case <-deadline.C:
			t.Fatalf("test Hertz server at %s did not become ready", baseURL)
		case <-ticker.C:
		}
	}
}

func dialBridgeWS(t *testing.T, baseURL, token string) *websocket.Conn {
	t.Helper()
	wsURL := "ws://" + strings.TrimPrefix(baseURL, "http://") + "/v1/hosts/bridge"
	headers := http.Header{}
	if token != "" {
		headers.Set("Authorization", "Bearer "+token)
	}
	conn, resp, err := websocket.DefaultDialer.DialContext(context.Background(), wsURL, headers)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial %s: %v", wsURL, err)
	}
	return conn
}

func registerHostOverWS(t *testing.T, conn *websocket.Conn, hostID string, caps []protocol.Capability) protocol.RegisterResult {
	t.Helper()
	rawParams, _ := json.Marshal(protocol.RegisterParams{
		HostID:       hostID,
		DisplayName:  hostID,
		Capabilities: caps,
		NodeKind:     protocol.NodeKindDesktop,
		Transport:    protocol.TransportDirect,
	})
	if err := conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("SetWriteDeadline: %v", err)
	}
	if err := conn.WriteJSON(protocol.RPCFrame{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`"reg-1"`),
		Method:  "host.register",
		Params:  rawParams,
	}); err != nil {
		t.Fatalf("WriteJSON host.register: %v", err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	var resp protocol.RPCFrame
	if err := conn.ReadJSON(&resp); err != nil {
		t.Fatalf("ReadJSON host.register: %v", err)
	}
	if resp.Error != nil {
		t.Fatalf("host.register error: %v", resp.Error)
	}
	var res protocol.RegisterResult
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		t.Fatalf("unmarshal RegisterResult: %v", err)
	}
	return res
}

func TestHertzHostBridge_EndToEndRegistrationRBACAndRevocation(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	artRoot := filepath.Join(tmp, "artifacts-remote")

	verifier := &stubTokenVerifier{
		tokens: map[string]*middleware.Principal{
			"tok-admin":  middleware.LocalAdminPrincipal(),
			"tok-ui":     {Kind: "device", DeviceID: "dev_ui", Role: middleware.RoleUIClient, Scopes: []string{middleware.ScopeAPIRead, middleware.ScopeAPIWrite}},
			"tok-host-1": {Kind: "device", DeviceID: "dev_host_1", Role: middleware.RoleExecutionNode, HostID: "host-e2e-1", Scopes: []string{middleware.ScopeHostBridge, middleware.ScopeHostArtifactUpload}},
		},
		tokenErrors: map[string]error{
			"tok-forbidden": errno.AuthForbidden,
		},
	}

	bridge := hub.NewBridge(protocol.DefaultConfig(), hub.WithArtifactsRoot(artRoot))
	baseURL, shutdown := startTestHertzHostBridgeServer(t, bridge, verifier, artRoot)
	defer shutdown()

	conn := dialBridgeWS(t, baseURL, "tok-host-1")
	defer func() { _ = conn.Close() }()

	regRes := registerHostOverWS(t, conn, "host-e2e-1", []protocol.Capability{protocol.CapabilityWebviewBrowser})
	if regRes.LeaseEpoch != 1 {
		t.Fatalf("expected lease_epoch 1, got %d", regRes.LeaseEpoch)
	}

	// 1. GET /v1/hosts role isolation: unauth->401, execution_node->403, local_admin->200, ui_client->200.
	httpClient := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{DisableKeepAlives: true},
	}
	respUnauth, err := httpClient.Get(baseURL + "/v1/hosts")
	if err != nil {
		t.Fatalf("GET /v1/hosts unauth: %v", err)
	}
	_ = respUnauth.Body.Close()
	if respUnauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated GET /v1/hosts, got %d", respUnauth.StatusCode)
	}

	reqNodeHosts, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/v1/hosts", nil)
	reqNodeHosts.Header.Set("Authorization", "Bearer tok-host-1")
	respNodeHosts, err := httpClient.Do(reqNodeHosts)
	if err != nil {
		t.Fatalf("GET /v1/hosts as execution_node: %v", err)
	}
	_ = respNodeHosts.Body.Close()
	if respNodeHosts.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for execution_node GET /v1/hosts, got %d", respNodeHosts.StatusCode)
	}

	reqUIHosts, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/v1/hosts", nil)
	reqUIHosts.Header.Set("Authorization", "Bearer tok-ui")
	respUIHosts, err := httpClient.Do(reqUIHosts)
	if err != nil {
		t.Fatalf("GET /v1/hosts as ui_client: %v", err)
	}
	_ = respUIHosts.Body.Close()
	if respUIHosts.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for ui_client GET /v1/hosts, got %d", respUIHosts.StatusCode)
	}

	reqHosts, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/v1/hosts", nil)
	reqHosts.Header.Set("Authorization", "Bearer tok-admin")
	respHosts, err := httpClient.Do(reqHosts)
	if err != nil || respHosts.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/hosts failed: err=%v status=%v", err, respHosts)
	}
	var hostList protocol.HostListResponse
	_ = json.NewDecoder(respHosts.Body).Decode(&hostList)
	_ = respHosts.Body.Close()
	if len(hostList.Items) != 1 || hostList.Items[0].HostID != "host-e2e-1" {
		t.Fatalf("unexpected /v1/hosts response: %+v", hostList.Items)
	}

	// 2. Online device revocation via KickDevice -> WS 4401 close frame.
	kicked := bridge.KickDevice("dev_host_1", 4401, "device revoked")
	if kicked != 1 {
		t.Fatalf("expected 1 kicked connection, got %d", kicked)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _, readErr := conn.ReadMessage()
	var closeErr *websocket.CloseError
	if !errors.As(readErr, &closeErr) || closeErr.Code != 4401 {
		t.Fatalf("expected WS 4401 close frame on KickDevice, got %v", readErr)
	}
}

func TestHertzHostBridge_ImmediateAuthRejectPreserves4401And4403CloseFrame(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	artRoot := filepath.Join(tmp, "artifacts-remote")

	verifier := &stubTokenVerifier{
		tokens: map[string]*middleware.Principal{
			"tok-ui": {Kind: "device", DeviceID: "dev_ui", Role: middleware.RoleUIClient, Scopes: []string{middleware.ScopeAPIRead, middleware.ScopeAPIWrite}},
		},
		tokenErrors: map[string]error{
			"tok-forbidden": errno.AuthForbidden,
		},
	}

	bridge := hub.NewBridge(protocol.DefaultConfig(), hub.WithArtifactsRoot(artRoot))
	baseURL, shutdown := startTestHertzHostBridgeServer(t, bridge, verifier, artRoot)
	defer shutdown()

	cases := []struct {
		name          string
		token         string
		wantCloseCode int
	}{
		{
			name:          "ui_client role rejected with WS 4403",
			token:         "tok-ui",
			wantCloseCode: 4403,
		},
		{
			name:          "verifier errno.AuthForbidden rejected with WS 4403",
			token:         "tok-forbidden",
			wantCloseCode: 4403,
		},
		{
			name:          "unknown token rejected with WS 4401",
			token:         "tok-revoked-unknown",
			wantCloseCode: 4401,
		},
	}

	const stressRounds = 10
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for round := range stressRounds {
				conn := dialBridgeWS(t, baseURL, tc.token)
				_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
				_, _, readErr := conn.ReadMessage()
				_ = conn.Close()
				var closeErr *websocket.CloseError
				if !errors.As(readErr, &closeErr) || closeErr.Code != tc.wantCloseCode {
					t.Fatalf("round %d: expected WS close %d, got %v", round, tc.wantCloseCode, readErr)
				}
			}
		})
	}
}

func TestHertzHostBridge_ArtifactAuthAndStreaming26MBAnd51MBBodyLimits(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	artRoot := filepath.Join(tmp, "artifacts-remote")

	verifier := &stubTokenVerifier{
		tokens: map[string]*middleware.Principal{
			"tok-ui":     {Kind: "device", DeviceID: "dev_ui", Role: middleware.RoleUIClient, Scopes: []string{middleware.ScopeAPIRead, middleware.ScopeAPIWrite}},
			"tok-node-1": {Kind: "device", DeviceID: "dev_node_1", Role: middleware.RoleExecutionNode, HostID: "node-art-1", Scopes: []string{middleware.ScopeHostBridge, middleware.ScopeHostArtifactUpload}},
			"tok-node-2": {Kind: "device", DeviceID: "dev_node_2", Role: middleware.RoleExecutionNode, HostID: "node-art-2", Scopes: []string{middleware.ScopeHostBridge, middleware.ScopeHostArtifactUpload}},
		},
	}

	bridge := hub.NewBridge(protocol.DefaultConfig(), hub.WithArtifactsRoot(artRoot))
	baseURL, shutdown := startTestHertzHostBridgeServer(t, bridge, verifier, artRoot)
	defer shutdown()

	conn := dialBridgeWS(t, baseURL, "tok-node-1")
	defer func() { _ = conn.Close() }()
	registerHostOverWS(t, conn, "node-art-1", []protocol.Capability{protocol.CapabilityLocalFS})

	uploadURL := baseURL + "/v1/hosts/node-art-1/artifacts"
	client := &http.Client{Timeout: 30 * time.Second}

	// 1. Unauthenticated -> 401.
	resp, err := client.Post(uploadURL, "application/octet-stream", bytes.NewReader([]byte("x")))
	if err != nil {
		t.Fatalf("unauth post: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated upload, got %d", resp.StatusCode)
	}

	// 2. ui_client -> 403.
	reqUI, _ := http.NewRequest(http.MethodPost, uploadURL, bytes.NewReader([]byte("x")))
	reqUI.Header.Set("Authorization", "Bearer tok-ui")
	resp, err = client.Do(reqUI)
	if err != nil {
		t.Fatalf("ui_client post: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for ui_client upload, got %d", resp.StatusCode)
	}

	// 3. Cross-node execution_node -> 403.
	reqCross, _ := http.NewRequest(http.MethodPost, uploadURL, bytes.NewReader([]byte("x")))
	reqCross.Header.Set("Authorization", "Bearer tok-node-2")
	resp, err = client.Do(reqCross)
	if err != nil {
		t.Fatalf("cross-node post: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-node execution_node upload, got %d", resp.StatusCode)
	}

	// 4. Global 25 MiB BodyLimit MUST NOT be relaxed on regular routes (26 MiB -> 413).
	payload26MB := bytes.Repeat([]byte("B"), 26*1024*1024)
	reqRegular, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/regular-body-check", bytes.NewReader(payload26MB))
	resp, err = client.Do(reqRegular)
	if err != nil {
		t.Fatalf("regular 26MB post: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on regular route with 26MB body, got %d", resp.StatusCode)
	}

	// 5. Owner execution_node streaming 26 MiB to artifact route -> 201 Created.
	req26, _ := http.NewRequest(http.MethodPost, uploadURL, bytes.NewReader(payload26MB))
	req26.Header.Set("Authorization", "Bearer tok-node-1")
	req26.Header.Set("Content-Type", "application/octet-stream")
	resp, err = client.Do(req26)
	if err != nil {
		t.Fatalf("owner 26MB artifact post: %v", err)
	}
	raw26, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created for 26MB artifact upload, got %d: %s", resp.StatusCode, string(raw26))
	}
	var uploaded26 protocol.ArtifactUploadResponse
	if err := json.Unmarshal(raw26, &uploaded26); err != nil {
		t.Fatalf("decode 26MB response: %v", err)
	}
	if uploaded26.SizeBytes != int64(len(payload26MB)) || !strings.HasPrefix(uploaded26.ArtifactID, "hart_") {
		t.Fatalf("unexpected 26MB artifact metadata: %+v", uploaded26)
	}

	// 6. Owner execution_node streaming 51 MiB -> 413 Payload Too Large & zero .part temp files.
	payload51MB := &repeatReader{b: 'C', remaining: 51 * 1024 * 1024}
	req51, _ := http.NewRequest(http.MethodPost, uploadURL, payload51MB)
	req51.ContentLength = 51 * 1024 * 1024
	req51.Header.Set("Authorization", "Bearer tok-node-1")
	req51.Header.Set("Content-Type", "application/octet-stream")
	resp, err = client.Do(req51)
	if err != nil {
		if !errors.Is(err, io.EOF) {
			t.Fatalf("owner 51MB artifact post error: %v", err)
		}
	} else {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413 for 51MB artifact upload, got %d", resp.StatusCode)
		}
	}

	entries, err := os.ReadDir(filepath.Join(artRoot, "node-art-1"))
	if err != nil {
		t.Fatalf("readdir artifact host dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".part") {
			t.Fatalf("found leftover temp .part file after 51MB rejection: %s", entry.Name())
		}
	}
	_ = fmt.Sprintf("verified %d artifact files", len(entries))
}

type repeatReader struct {
	b         byte
	remaining int64
}

func (r *repeatReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	n := int64(len(p))
	if n > r.remaining {
		n = r.remaining
	}
	for i := range n {
		p[i] = r.b
	}
	r.remaining -= n
	return int(n), nil
}
