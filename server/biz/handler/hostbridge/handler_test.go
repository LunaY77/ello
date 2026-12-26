package hostbridge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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

	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	hbrouter "github.com/LunaY77/ello/server/biz/router/hostbridge"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/node"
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

func waitHostOnline(t *testing.T, bridge *hub.Bridge, hostID string) protocol.HostInfo {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for {
		if info, ok := bridge.Registry().Get(hostID, false); ok {
			return info
		}
		select {
		case <-deadline.C:
			t.Fatalf("host %q did not register online in time", hostID)
		case <-ticker.C:
		}
	}
}

func TestHertzHostBridge_EndToEndNodeExecArtifactsAndRevocation(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	wsDir := filepath.Join(tmp, "workspace")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatalf("mkdir wsDir: %v", err)
	}
	artRoot := filepath.Join(tmp, "artifacts-remote")

	// Prepare one small (<= 256 KiB inline) and one large (> 256 KiB HTTP upload) file.
	smallBytes := []byte("hello-small-inline-artifact")
	if err := os.WriteFile(filepath.Join(wsDir, "small.txt"), smallBytes, 0o600); err != nil {
		t.Fatalf("write small.txt: %v", err)
	}
	largeBytes := bytes.Repeat([]byte("A"), 300*1024)
	if err := os.WriteFile(filepath.Join(wsDir, "large.bin"), largeBytes, 0o600); err != nil {
		t.Fatalf("write large.bin: %v", err)
	}

	verifier := &stubTokenVerifier{
		tokens: map[string]*middleware.Principal{
			"tok-admin":  middleware.LocalAdminPrincipal(),
			"tok-ui":     {Kind: "device", DeviceID: "dev_ui", Role: middleware.RoleUIClient, Scopes: []string{middleware.ScopeAPIRead, middleware.ScopeAPIWrite}},
			"tok-node-1": {Kind: "device", DeviceID: "dev_node_1", Role: middleware.RoleExecutionNode, HostID: "node-e2e-1", Scopes: []string{middleware.ScopeHostBridge, middleware.ScopeHostArtifactUpload}},
			"tok-node-2": {Kind: "device", DeviceID: "dev_node_2", Role: middleware.RoleExecutionNode, HostID: "node-e2e-2", Scopes: []string{middleware.ScopeHostBridge, middleware.ScopeHostArtifactUpload}},
		},
		tokenErrors: map[string]error{
			"tok-forbidden": errno.AuthForbidden,
		},
	}

	bridge := hub.NewBridge(protocol.DefaultConfig(), hub.WithArtifactsRoot(artRoot))
	baseURL, shutdown := startTestHertzHostBridgeServer(t, bridge, verifier, artRoot)
	defer shutdown()

	// Start real NodeAgent connecting over real WebSocket via DirectWSTransport.
	nodeCfg := node.Config{
		Version:           1,
		Endpoint:          baseURL,
		DeviceID:          "dev_node_1",
		DeviceToken:       "tok-node-1",
		HostID:            "node-e2e-1",
		DisplayName:       "E2E Node 1",
		ServerID:          "srv_e2e",
		ServerPublicKey:   "pub",
		ServerFingerprint: "fp",
		Capabilities:      []protocol.Capability{protocol.CapabilityLocalFS, protocol.CapabilityLinuxShell},
		Transport:         protocol.TransportDirect,
	}

	// Verify DirectWSTransport NEVER places the token in the WebSocket URL query.
	trCheck, err := node.NewDirectWSTransport(baseURL, nodeCfg.DeviceToken, nil)
	if err != nil {
		t.Fatalf("NewDirectWSTransport: %v", err)
	}
	if strings.Contains(trCheck.URL(), "tok-node-1") || strings.Contains(trCheck.URL(), "token=") {
		t.Fatalf("Bearer token leaked into WS URL: %s", trCheck.URL())
	}

	agentCtx, cancelAgent := context.WithCancel(context.Background())
	defer cancelAgent()
	agent := node.NewNodeAgent(node.AgentOptions{
		Config:            nodeCfg,
		WorkspaceRoot:     wsDir,
		LedgerPath:        filepath.Join(tmp, "node-jobs.json"),
		HeartbeatInterval: 10 * time.Second,
	})
	agentExitCh := make(chan int, 1)
	go func() {
		code, _ := agent.Run(agentCtx)
		agentExitCh <- code
	}()

	info := waitHostOnline(t, bridge, "node-e2e-1")
	if info.LeaseEpoch != 1 {
		t.Fatalf("expected lease_epoch 1, got %d", info.LeaseEpoch)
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
	reqNodeHosts.Header.Set("Authorization", "Bearer tok-node-1")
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
	if len(hostList.Items) != 1 || hostList.Items[0].HostID != "node-e2e-1" {
		t.Fatalf("unexpected /v1/hosts response: %+v", hostList.Items)
	}

	// 2. End-to-end local_fs.read small inline (<= 256 KiB).
	smallOut, err := bridge.ExecOnHost(context.Background(), hub.ExecRequest{
		HostID:     "node-e2e-1",
		Capability: protocol.CapabilityLocalFS,
		Action:     "read",
		Args:       protocol.ExecArgs{Path: "small.txt", MimeType: "text/plain"},
	})
	if err != nil {
		t.Fatalf("ExecOnHost small local_fs.read: %v", err)
	}
	if smallOut.Status != protocol.ExecStatusOK || len(smallOut.Artifacts) != 1 || smallOut.Artifacts[0].InlineBase64 == "" {
		t.Fatalf("expected inline artifact for small.txt, got %+v", smallOut)
	}

	// 3. End-to-end local_fs.read large (> 256 KiB -> HTTP POST /v1/hosts/node-e2e-1/artifacts).
	largeOut, err := bridge.ExecOnHost(context.Background(), hub.ExecRequest{
		HostID:     "node-e2e-1",
		Capability: protocol.CapabilityLocalFS,
		Action:     "read",
		Args:       protocol.ExecArgs{Path: "large.bin", MimeType: "application/octet-stream"},
	})
	if err != nil {
		t.Fatalf("ExecOnHost large local_fs.read: %v", err)
	}
	if largeOut.Status != protocol.ExecStatusOK || len(largeOut.Artifacts) != 1 || largeOut.Artifacts[0].ArtifactID == "" {
		t.Fatalf("expected HTTP-uploaded artifact_id for large.bin, got %+v", largeOut)
	}
	wantSum := sha256.Sum256(largeBytes)
	if largeOut.Artifacts[0].SHA256 != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("sha256 mismatch for uploaded artifact: got %s", largeOut.Artifacts[0].SHA256)
	}

	// 4. Online device revocation via KickDevice -> WS 4401 -> NodeAgent stops immediately with exit 44.
	kicked := bridge.KickDevice("dev_node_1", 4401, "device revoked")
	if kicked != 1 {
		t.Fatalf("expected 1 kicked connection, got %d", kicked)
	}
	select {
	case code := <-agentExitCh:
		if code != 44 || !agent.IsRevoked() || agent.ConnectAttempts() != 1 {
			t.Fatalf("expected immediate 4401 stop (code=44, attempts=1), got code=%d revoked=%v attempts=%d", code, agent.IsRevoked(), agent.ConnectAttempts())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for NodeAgent to exit on WS 4401")
	}

	// 5. ui_client attempting WS /v1/hosts/bridge receives WS 4403 and NodeAgent stops immediately (exit 43).
	uiAgent := node.NewNodeAgent(node.AgentOptions{
		Config: node.Config{
			Version:           1,
			Endpoint:          baseURL,
			DeviceID:          "dev_ui",
			DeviceToken:       "tok-ui",
			HostID:            "node-ui-bad",
			DisplayName:       "UI Bad",
			ServerID:          "srv_e2e",
			ServerPublicKey:   "pub",
			ServerFingerprint: "fp",
			Capabilities:      node.DefaultNodeCapabilities(),
			Transport:         protocol.TransportDirect,
		},
	})
	uiCode, uiErr := uiAgent.Run(context.Background())
	if uiErr == nil || uiCode != 43 || uiAgent.ConnectAttempts() != 1 {
		t.Fatalf("expected WS 4403 immediate stop (code=43, attempts=1), got code=%d attempts=%d err=%v", uiCode, uiAgent.ConnectAttempts(), uiErr)
	}

	// 6. Verifier returning errno.AuthForbidden maps to WS 4403 (not 4401) and stops immediately (exit 43).
	forbAgent := node.NewNodeAgent(node.AgentOptions{
		Config: node.Config{
			Version:           1,
			Endpoint:          baseURL,
			DeviceID:          "dev_forb",
			DeviceToken:       "tok-forbidden",
			HostID:            "node-forb",
			DisplayName:       "Forbidden Node",
			ServerID:          "srv_e2e",
			ServerPublicKey:   "pub",
			ServerFingerprint: "fp",
			Capabilities:      node.DefaultNodeCapabilities(),
			Transport:         protocol.TransportDirect,
		},
	})
	forbCode, forbErr := forbAgent.Run(context.Background())
	if forbErr == nil || forbCode != 43 || forbAgent.FatalCloseCode() != 4403 || forbAgent.ConnectAttempts() != 1 {
		t.Fatalf("expected errno.AuthForbidden -> WS 4403 immediate stop, got code=%d close=%d attempts=%d err=%v",
			forbCode, forbAgent.FatalCloseCode(), forbAgent.ConnectAttempts(), forbErr)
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
		wantExitCode  int
		wantCloseCode int
	}{
		{
			name:          "ui_client role rejected with WS 4403",
			token:         "tok-ui",
			wantExitCode:  43,
			wantCloseCode: 4403,
		},
		{
			name:          "verifier errno.AuthForbidden rejected with WS 4403",
			token:         "tok-forbidden",
			wantExitCode:  43,
			wantCloseCode: 4403,
		},
		{
			name:          "unknown token rejected with WS 4401",
			token:         "tok-revoked-unknown",
			wantExitCode:  44,
			wantCloseCode: 4401,
		},
	}

	const stressRounds = 20
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for round := range stressRounds {
				agent := node.NewNodeAgent(node.AgentOptions{
					Config: node.Config{
						Version:           1,
						Endpoint:          baseURL,
						DeviceID:          "dev_reject",
						DeviceToken:       tc.token,
						HostID:            fmt.Sprintf("node-reject-%d", round),
						DisplayName:       "Reject Stress Node",
						ServerID:          "srv_reject",
						ServerPublicKey:   "pub",
						ServerFingerprint: "fp",
						Capabilities:      node.DefaultNodeCapabilities(),
						Transport:         protocol.TransportDirect,
					},
					WorkspaceRoot: tmp,
					LedgerPath:    filepath.Join(tmp, "node-jobs.json"),
					MaxAttempts:   3,
					SleepFn:       func(_ context.Context, _ time.Duration) error { return nil },
				})

				code, err := agent.Run(context.Background())
				if err == nil || code != tc.wantExitCode || agent.FatalCloseCode() != tc.wantCloseCode || agent.ConnectAttempts() != 1 {
					t.Fatalf("round %d: expected immediate stop (code=%d close=%d attempts=1), got code=%d close=%d attempts=%d err=%v",
						round, tc.wantExitCode, tc.wantCloseCode, code, agent.FatalCloseCode(), agent.ConnectAttempts(), err)
				}
				if len(agent.ReconnectDelays()) != 0 {
					t.Fatalf("round %d: expected zero reconnect delays, got %v", round, agent.ReconnectDelays())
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

	// Connect node-art-1 so it is registered online and owned by dev_node_1.
	agentCtx, cancelAgent := context.WithCancel(context.Background())
	defer cancelAgent()
	agent := node.NewNodeAgent(node.AgentOptions{
		Config: node.Config{
			Version:           1,
			Endpoint:          baseURL,
			DeviceID:          "dev_node_1",
			DeviceToken:       "tok-node-1",
			HostID:            "node-art-1",
			DisplayName:       "Art Node 1",
			ServerID:          "srv_art",
			ServerPublicKey:   "pub",
			ServerFingerprint: "fp",
			Capabilities:      []protocol.Capability{protocol.CapabilityLocalFS},
			Transport:         protocol.TransportDirect,
		},
	})
	go func() {
		_, _ = agent.Run(agentCtx)
	}()
	waitHostOnline(t, bridge, "node-art-1")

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

	// 5. Owner execution_node streaming 26 MiB to artifact route -> 201 Created!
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

	// 6. Owner execution_node streaming 51 MiB -> 413 Payload Too Large & zero .part temp files!
	payload51MB := &repeatReader{b: 'C', remaining: 51 * 1024 * 1024}
	req51, _ := http.NewRequest(http.MethodPost, uploadURL, payload51MB)
	req51.ContentLength = 51 * 1024 * 1024
	req51.Header.Set("Authorization", "Bearer tok-node-1")
	req51.Header.Set("Content-Type", "application/octet-stream")
	resp, err = client.Do(req51)
	if err != nil {
		// Some TCP stacks reset connection after immediate 413 with Connection: close; tolerate only if no response.
		if !errors.Is(err, io.EOF) {
			t.Fatalf("owner 51MB artifact post error: %v", err)
		}
	} else {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413 for 51MB artifact upload, got %d", resp.StatusCode)
		}
	}

	// Verify no leftover .part files exist in artifact directory.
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
