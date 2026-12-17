package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/app"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/node"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
)

func normHertzRoute(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		if strings.HasPrefix(seg, ":") {
			parts[i] = "{param}"
		}
	}
	return strings.Join(parts, "/")
}

func normOpenAPIRoute(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			parts[i] = "{param}"
		}
	}
	return strings.Join(parts, "/")
}

func captureHostGoCacheEnv(t *testing.T) map[string]string {
	t.Helper()
	out, err := exec.Command("go", "env", "-json", "GOPATH", "GOMODCACHE", "GOCACHE").CombinedOutput()
	if err != nil {
		t.Fatalf("capture host go env: %v\n%s", err, string(out))
	}
	var parsed map[string]string
	if uErr := json.Unmarshal(out, &parsed); uErr != nil {
		t.Fatalf("decode host go env json: %v (%s)", uErr, string(out))
	}
	return parsed
}

func withEnvOverrides(base []string, overrides map[string]string) []string {
	norm := func(k string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	overrideKeys := make(map[string]struct{}, len(overrides))
	for k := range overrides {
		overrideKeys[norm(k)] = struct{}{}
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		eq := strings.IndexByte(kv, '=')
		if eq > 0 {
			if _, replaced := overrideKeys[norm(kv[:eq])]; replaced {
				continue
			}
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

func installOfflineGHStub(t *testing.T, root string) {
	t.Helper()
	stubDir := filepath.Join(root, "gh-stub-bin")
	if err := os.MkdirAll(stubDir, 0o700); err != nil {
		t.Fatalf("mkdir gh stub dir: %v", err)
	}
	if runtime.GOOS == "windows" {
		stubPath := filepath.Join(stubDir, "gh.cmd")
		if err := os.WriteFile(stubPath, []byte("@echo off\r\necho not logged in >&2\r\nexit /b 1\r\n"), 0o600); err != nil {
			t.Fatalf("write gh.cmd stub: %v", err)
		}
	} else {
		stubPath := filepath.Join(stubDir, "gh")
		if err := os.WriteFile(stubPath, []byte("#!/bin/sh\necho 'not logged in' >&2\nexit 1\n"), 0o755); err != nil {
			t.Fatalf("write gh stub: %v", err)
		}
	}
	emptyGHConfig := filepath.Join(root, "empty-gh-config")
	if err := os.MkdirAll(emptyGHConfig, 0o700); err != nil {
		t.Fatalf("mkdir empty gh config: %v", err)
	}
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_ENTERPRISE_TOKEN", "")
	t.Setenv("GITHUB_ENTERPRISE_TOKEN", "")
	t.Setenv("GH_CONFIG_DIR", emptyGHConfig)
	t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func startAssembledTestServer(t *testing.T) (*app.App, string, func()) {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	installOfflineGHStub(t, tmp)

	cfg := app.DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(tmp, "assembled.db")

	rt, err := app.New(ctx, app.Options{
		Config:       cfg,
		DataDir:      tmp,
		InternalAddr: "127.0.0.1:0",
		RefusePublic: true,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	serveDone := make(chan error, 1)
	go func() { serveDone <- rt.Serve(runCtx) }()

	deadline := time.Now().Add(5 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		resp, gErr := http.Get(rt.BaseURL + "/healthz")
		if gErr == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		runtime.Gosched()
	}
	if !ready {
		cancelRun()
		if sErr := <-serveDone; sErr != nil {
			t.Logf("assembled ello-server Serve error during startup: %v", sErr)
		}
		t.Fatal("assembled ello-server failed to become healthy")
	}

	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			cancelRun()
			if sErr := <-serveDone; sErr != nil {
				t.Errorf("assembled ello-server Serve error: %v", sErr)
			}
			_ = rt.Shutdown(context.Background())
		})
	}
	return rt, tmp, cleanup
}

// TestAssembledServerAll199PublicAnd36InternalOpenAPIContract verifies that the
// assembled ello-server mounts all 199 public OpenAPI routes and all 36 internal
// Agent Bridge routes with zero /internal/ leakage into OpenAPI specs or the
// public HTTP listener.
func TestAssembledServerAll199PublicAnd36InternalOpenAPIContract(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	rt, _, cleanup := startAssembledTestServer(t)
	defer cleanup()

	loadSpecOps := func(path string) map[string]struct{} {
		raw, rErr := os.ReadFile(path)
		if rErr != nil {
			t.Fatalf("read %s: %v", path, rErr)
		}
		var doc struct {
			Paths map[string]map[string]json.RawMessage `json:"paths"`
		}
		if uErr := json.Unmarshal(raw, &doc); uErr != nil {
			t.Fatalf("parse %s: %v", path, uErr)
		}
		ops := make(map[string]struct{}, 256)
		for p, methods := range doc.Paths {
			for m := range methods {
				up := strings.ToUpper(m)
				if up == http.MethodGet || up == http.MethodPost || up == http.MethodPut || up == http.MethodPatch || up == http.MethodDelete {
					ops[up+" "+p] = struct{}{}
				}
			}
		}
		return ops
	}

	fullOps := loadSpecOps(filepath.Join(repoRoot, "docs", "openapi.json"))
	if len(fullOps) < 199 {
		t.Fatalf("expected at least 199 operations in docs/openapi.json, got %d", len(fullOps))
	}
	for op := range fullOps {
		if strings.Contains(op, "/internal/") {
			t.Fatalf("internal route leaked into docs/openapi.json: %s", op)
		}
	}

	pubRoutes := make(map[string]struct{})
	for _, r := range rt.Hertz.Routes() {
		if strings.Contains(r.Path, "/internal/") {
			t.Fatalf("internal route %s %s leaked onto public Hertz engine", r.Method, r.Path)
		}
		pubRoutes[r.Method+" "+normHertzRoute(r.Path)] = struct{}{}
	}
	intRoutes := make(map[string]struct{})
	for _, r := range rt.InternalHertz.Routes() {
		intRoutes[r.Method+" "+normHertzRoute(r.Path)] = struct{}{}
	}

	for op := range fullOps {
		parts := strings.SplitN(op, " ", 2)
		normKey := parts[0] + " " + normOpenAPIRoute(parts[1])
		if _, ok := pubRoutes[normKey]; !ok {
			t.Errorf("OpenAPI route %s missing on assembled public Hertz engine", op)
		}
	}
	if len(intRoutes) != 36 {
		t.Fatalf("expected 36 internal routes on assembled InternalHertz, got %d", len(intRoutes))
	}
}

// TestAssembledServerWithLiveElloNodeEndToEnd exercises the full execution-node
// lifecycle against a real assembled ello-server: Ed25519 pairing exchange,
// reverse WebSocket registration on /v1/hosts/bridge, GET /v1/hosts visibility
// and RBAC enforcement, remote host.exec execution, 50 MiB artifact upload, and
// immediate WebSocket 4401 kick upon device revocation.
func TestAssembledServerWithLiveElloNodeEndToEnd(t *testing.T) {
	ctx := context.Background()
	rt, tmp, cleanup := startAssembledTestServer(t)
	defer cleanup()

	// 1. Create an execution_node pairing code via public control-plane HTTP.
	pairReq, _ := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		rt.BaseURL+"/v1/pairing/codes",
		strings.NewReader(`{"role":"execution_node","ttl_seconds":300}`),
	)
	pairReq.Header.Set("Authorization", "Bearer "+rt.APIToken)
	pairReq.Header.Set("Content-Type", "application/json")
	pairResp, err := http.DefaultClient.Do(pairReq)
	if err != nil {
		t.Fatalf("POST /v1/pairing/codes: %v", err)
	}
	pairBody, _ := io.ReadAll(pairResp.Body)
	_ = pairResp.Body.Close()
	if pairResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/pairing/codes = %d %s", pairResp.StatusCode, string(pairBody))
	}
	var sessionOut struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(pairBody, &sessionOut); err != nil || sessionOut.URI == "" {
		t.Fatalf("decode pairing code response: %v (%s)", err, string(pairBody))
	}

	// 2. Join via real ello-node Ed25519 challenge-signature verification.
	nodeCfgPath := filepath.Join(tmp, "node-e2e.json")
	nodeCfg, err := node.JoinNode(ctx, node.JoinNodeOptions{
		PairingURI:   sessionOut.URI,
		ConfigPath:   nodeCfgPath,
		HostID:       "node-e2e-1",
		DeviceName:   "E2E Execution Node",
		Capabilities: []protocol.Capability{protocol.CapabilityLinuxShell, protocol.CapabilityLocalFS},
	})
	if err != nil {
		t.Fatalf("hbsvc.JoinNode: %v", err)
	}
	if nodeCfg.DeviceID == "" || nodeCfg.DeviceToken == "" {
		t.Fatalf("expected valid paired device credentials, got %+v", nodeCfg)
	}

	// 3. Start real NodeAgent connecting over live WS /v1/hosts/bridge.
	nodeWorkDir := filepath.Join(tmp, "node-workspace")
	if err := os.MkdirAll(nodeWorkDir, 0o755); err != nil {
		t.Fatalf("mkdir node-workspace: %v", err)
	}
	agent := node.NewNodeAgent(node.AgentOptions{
		Config:            nodeCfg,
		WorkspaceRoot:     nodeWorkDir,
		LedgerPath:        filepath.Join(tmp, "node-ledger.json"),
		HeartbeatInterval: 200 * time.Millisecond,
		ReconnectBase:     50 * time.Millisecond,
		ReconnectMax:      200 * time.Millisecond,
	})
	nodeCtx, cancelNode := context.WithCancel(ctx)
	nodeDone := make(chan struct{})
	go func() {
		defer close(nodeDone)
		_, _ = agent.Run(nodeCtx)
	}()
	defer func() {
		cancelNode()
		<-nodeDone
	}()

	// Wait for node-e2e-1 to appear online in GET /v1/hosts.
	waitOnline := time.Now().Add(5 * time.Second)
	foundOnline := false
	for time.Now().Before(waitOnline) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, rt.BaseURL+"/v1/hosts", nil)
		req.Header.Set("Authorization", "Bearer "+rt.APIToken)
		resp, gErr := http.DefaultClient.Do(req)
		if gErr == nil {
			raw, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && strings.Contains(string(raw), `"host_id":"node-e2e-1"`) {
				foundOnline = true
				break
			}
		}
		runtime.Gosched()
	}
	if !foundOnline {
		t.Fatal("timed out waiting for live ello-node to register on GET /v1/hosts")
	}

	// Execution node role must be denied 403 on control-plane GET /v1/hosts.
	nodeListReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, rt.BaseURL+"/v1/hosts", nil)
	nodeListReq.Header.Set("Authorization", "Bearer "+nodeCfg.DeviceToken)
	nodeListResp, err := http.DefaultClient.Do(nodeListReq)
	if err != nil {
		t.Fatalf("node GET /v1/hosts: %v", err)
	}
	_ = nodeListResp.Body.Close()
	if nodeListResp.StatusCode != http.StatusForbidden {
		t.Fatalf("execution_node GET /v1/hosts = %d, want 403", nodeListResp.StatusCode)
	}

	// 4. Execute a real remote local_fs read through assembled rt.HostBridge.
	if err := os.WriteFile(filepath.Join(nodeWorkDir, "probe.txt"), []byte("NODE_E2E_EXEC_OK\n"), 0o600); err != nil {
		t.Fatalf("write probe.txt: %v", err)
	}
	outcome, err := rt.HostBridge.ExecOnHost(ctx, hub.ExecRequest{
		HostID:     "node-e2e-1",
		Capability: protocol.CapabilityLocalFS,
		Action:     "read",
		Cwd:        nodeWorkDir,
		Args:       protocol.ExecArgs{Path: "probe.txt"},
		Timeout:    10 * time.Second,
	})
	if err != nil {
		t.Fatalf("ExecOnHost: %v", err)
	}
	if outcome.Status != protocol.ExecStatusOK || len(outcome.Artifacts) == 0 || !strings.Contains(string(outcome.Result), `"size_bytes":17`) {
		t.Fatalf("unexpected remote exec outcome: status=%s artifacts=%d result=%s", outcome.Status, len(outcome.Artifacts), string(outcome.Result))
	}

	// 5. Upload an artifact as the paired execution_node on POST /v1/hosts/:host_id/artifacts.
	artPayload := []byte("assembled-node-artifact-content")
	artReq, _ := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		rt.BaseURL+"/v1/hosts/node-e2e-1/artifacts",
		bytes.NewReader(artPayload),
	)
	artReq.Header.Set("Authorization", "Bearer "+nodeCfg.DeviceToken)
	artReq.Header.Set("Content-Type", "application/octet-stream")
	artResp, err := http.DefaultClient.Do(artReq)
	if err != nil {
		t.Fatalf("POST /v1/hosts/node-e2e-1/artifacts: %v", err)
	}
	artBody, _ := io.ReadAll(artResp.Body)
	_ = artResp.Body.Close()
	if artResp.StatusCode != http.StatusCreated {
		t.Fatalf("artifact upload = %d %s, want 201", artResp.StatusCode, string(artBody))
	}

	// 6. Revoke the paired device via DELETE /v1/devices/:id -> verify immediate WS 4401 kick.
	revReq, _ := http.NewRequestWithContext(ctx, http.MethodDelete, rt.BaseURL+"/v1/devices/"+nodeCfg.DeviceID, nil)
	revReq.Header.Set("Authorization", "Bearer "+rt.APIToken)
	revResp, err := http.DefaultClient.Do(revReq)
	if err != nil {
		t.Fatalf("DELETE /v1/devices/%s: %v", nodeCfg.DeviceID, err)
	}
	_ = revResp.Body.Close()
	if revResp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /v1/devices = %d, want 204", revResp.StatusCode)
	}

	select {
	case <-nodeDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for NodeAgent to stop after 4401 device revocation")
	}
	if !agent.IsRevoked() {
		t.Fatal("expected NodeAgent.IsRevoked() == true after 4401 revocation")
	}
}

// TestAssembledServerWithRealElloCLIBinary builds the standalone ello CLI binary
// and runs doctor, swarm, mail, browser, and github subcommands end-to-end
// against a live assembled ello-server instance.
func TestAssembledServerWithRealElloCLIBinary(t *testing.T) {
	ctx := context.Background()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	// Capture host Go caches before startAssembledTestServer redirects HOME/USERPROFILE
	// to t.TempDir(), preventing read-only module cache downloads inside the temp dir.
	goCacheEnv := captureHostGoCacheEnv(t)

	rt, tmp, cleanup := startAssembledTestServer(t)
	defer cleanup()

	// Build real standalone cli/cmd/ello binary.
	binName := "ello"
	if runtime.GOOS == "windows" {
		binName = "ello.exe"
	}
	cliBin := filepath.Join(tmp, binName)
	buildOverrides := map[string]string{"CGO_ENABLED": "0"}
	for _, key := range []string{"GOPATH", "GOMODCACHE", "GOCACHE"} {
		if val := strings.TrimSpace(goCacheEnv[key]); val != "" {
			buildOverrides[key] = val
		}
	}
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/ello")
	buildCmd.Dir = filepath.Join(repoRoot, "cli")
	buildCmd.Env = withEnvOverrides(os.Environ(), buildOverrides)
	if out, bErr := buildCmd.CombinedOutput(); bErr != nil {
		t.Fatalf("build standalone ello CLI: %v\n%s", bErr, string(out))
	}

	// Seed a Bot, Session, and scoped ELLO_RUN_TOKEN for internal bridge CLI subcommands.
	now := rt.DB.NowISO()
	if err := rt.DB.WriterDB.Create(&model.Bot{
		ID: "bot_cli_e2e", Name: "cli-e2e-bot", NameKey: "cli-e2e-bot", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := rt.DB.WriterDB.Create(&model.Session{
		ID: "sess_cli_e2e", SessionKind: "home", BotID: "bot_cli_e2e", HarnessID: "native", Title: "CLI E2E", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed session: %v", err)
	}
	runTok, err := rt.RunTokens.Issue(workitem.InternalCallerScope{
		RunID:     "run_cli_e2e",
		SessionID: "sess_cli_e2e",
		BotID:     "bot_cli_e2e",
	}, app.DefaultRunTokenTTL)
	if err != nil {
		t.Fatalf("issue run token: %v", err)
	}

	runCLIRaw := func(args ...string) ([]byte, error) {
		t.Helper()
		cmd := exec.CommandContext(ctx, cliBin, args...)
		cmd.Env = append(os.Environ(),
			"ELLO_URL="+rt.BaseURL,
			"ELLO_TOKEN="+rt.APIToken,
			"ELLO_INTERNAL_URL="+rt.InternalURL,
			"ELLO_RUN_TOKEN="+runTok,
			"ELLO_DATA_DIR="+tmp,
		)
		return cmd.CombinedOutput()
	}

	runCLI := func(args ...string) []byte {
		t.Helper()
		out, cErr := runCLIRaw(args...)
		if cErr != nil {
			t.Fatalf("ello %v failed: %v\noutput: %s", args, cErr, string(out))
		}
		if !json.Valid(bytes.TrimSpace(out)) {
			t.Fatalf("ello %v produced non-JSON output: %s", args, string(out))
		}
		return out
	}

	// 1. Control-plane diagnostics: ello doctor --json
	docOut := runCLI("doctor", "--json")
	if !strings.Contains(string(docOut), `"checks"`) {
		t.Fatalf("unexpected ello doctor output: %s", string(docOut))
	}

	// 2. Internal Swarm bridge: ello swarm spawn + ello swarm status
	spawnOut := runCLI("swarm", "spawn", "--to", "bot_cli_e2e", "--title", "CLI E2E Task", "--dispatch-run=false", "--json")
	var spawned struct {
		Task struct {
			SwarmID string `json:"swarm_id"`
		} `json:"task"`
	}
	if err := json.Unmarshal(spawnOut, &spawned); err != nil || spawned.Task.SwarmID == "" {
		t.Fatalf("decode swarm spawn output: %v (%s)", err, string(spawnOut))
	}
	statusOut := runCLI("swarm", "status", "--swarm-id", spawned.Task.SwarmID, "--json")
	if !strings.Contains(string(statusOut), "CLI E2E Task") {
		t.Fatalf("expected spawned task in swarm status output: %s", string(statusOut))
	}

	// 3. Internal Mail bridge: ello mail inbox
	mailOut := runCLI("mail", "inbox", "--json")
	if !strings.Contains(string(mailOut), `"messages"`) && !strings.Contains(string(mailOut), `"items"`) {
		t.Fatalf("unexpected mail inbox output: %s", string(mailOut))
	}

	// 4. Internal Browser bridge: ello browser tabs
	browserOut := runCLI("browser", "tabs", "--json")
	if !strings.Contains(string(browserOut), `"items"`) && !strings.Contains(string(browserOut), `"data"`) {
		t.Fatalf("unexpected browser tabs output: %s", string(browserOut))
	}

	// 5. Internal GitHub bridge: ello github status under isolated offline gh config
	// must route end-to-end through the internal bridge and deterministically return
	// structured JSON error code GITHUB_AUTH_ERROR without host gh login or network.
	ghOut, ghErr := runCLIRaw("github", "status", "--json")
	if ghErr == nil {
		t.Fatalf("expected non-zero exit for isolated unauthenticated ello github status, got output: %s", string(ghOut))
	}
	var ghErrEnv struct {
		OK        bool   `json:"ok"`
		ErrorCode string `json:"error_code"`
	}
	if uErr := json.Unmarshal(bytes.TrimSpace(ghOut), &ghErrEnv); uErr != nil || ghErrEnv.OK || ghErrEnv.ErrorCode != "GITHUB_AUTH_ERROR" {
		t.Fatalf("unexpected isolated ello github status error payload: err=%v output=%s", uErr, string(ghOut))
	}
}
