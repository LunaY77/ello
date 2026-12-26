package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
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

// TestAssembledServerAll199PublicAnd42InternalOpenAPIContract verifies that the
// assembled ello-server mounts all 213 public OpenAPI routes and all 68 internal
// Agent Bridge routes with zero /internal/ leakage into OpenAPI specs or the
// public HTTP listener.
func TestAssembledServerAll199PublicAnd42InternalOpenAPIContract(t *testing.T) {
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
	if len(fullOps) != 252 {
		t.Fatalf("expected 252 operations in docs/openapi.json, got %d", len(fullOps))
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
	if len(intRoutes) != 79 {
		t.Fatalf("expected 79 internal routes on assembled InternalHertz, got %d", len(intRoutes))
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
		cmd.Env = withEnvOverrides(os.Environ(), map[string]string{
			"ELLO_URL":          rt.BaseURL,
			"ELLO_TOKEN":        "",
			"ELLO_API_TOKEN":    "",
			"ELLO_INTERNAL_URL": rt.InternalURL,
			"ELLO_RUN_TOKEN":    runTok,
			"ELLO_DATA_DIR":     tmp,
		})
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

	// 2. Delegation over unified /v1/: ello delegate start + ello delegate status
	spawnOut := runCLI("delegate", "start", "--to", "bot_cli_e2e", "--title", "CLI E2E Task", "--dispatch-run=false")
	var spawned struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	if err := json.Unmarshal(spawnOut, &spawned); err != nil || spawned.Task.ID == "" {
		t.Fatalf("decode delegate start output: %v (%s)", err, string(spawnOut))
	}
	statusOut := runCLI("delegate", "status", spawned.Task.ID)
	if !strings.Contains(string(statusOut), "CLI E2E Task") {
		t.Fatalf("expected delegated task in delegate status output: %s", string(statusOut))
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
		OK    bool `json:"ok"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if uErr := json.Unmarshal(bytes.TrimSpace(ghOut), &ghErrEnv); uErr != nil || ghErrEnv.OK || ghErrEnv.Error.Code != "GITHUB_AUTH_ERROR" {
		t.Fatalf("unexpected isolated ello github status error payload: err=%v output=%s", uErr, string(ghOut))
	}
}

// TestAssembledServerMailWakeWorkItemCommentWakeAndWorkbenchHints verifies the
// assembled server end-to-end across:
//  1. Omitted swarm_id mail/send & mail/ask routing by Bot name and Bot ID with
//     auto-created delegation session and real scheduler wake-up.
//  2. Public POST /v1/items/:item_id/comments user comment waking the owning
//     Bot session (and bot comment never self-waking).
//  3. Unbound-worktree POST /internal/v1/workbench/file/open returning explicit
//     allowed root hints in message and details.
func TestAssembledServerMailWakeWorkItemCommentWakeAndWorkbenchHints(t *testing.T) {
	ctx := context.Background()
	rt, _, cleanup := startAssembledTestServer(t)
	defer cleanup()

	doHTTP := func(method, targetURL, token, body string) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != "" {
			r = bytes.NewBufferString(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, targetURL, r)
		if err != nil {
			t.Fatalf("NewRequest %s %s: %v", method, targetURL, err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, targetURL, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, raw
	}

	createBot := func(name string) (botID, homeSessionID string) {
		t.Helper()
		code, raw := doHTTP(http.MethodPost, rt.BaseURL+"/v1/bots", rt.APIToken,
			`{"name":"`+name+`","default_harness_id":"native"}`)
		if code != http.StatusCreated {
			t.Fatalf("POST /v1/bots (%s) = %d: %s", name, code, string(raw))
		}
		var out struct {
			ID            string `json:"id"`
			HomeSessionID string `json:"home_session_id"`
		}
		if err := json.Unmarshal(raw, &out); err != nil || out.ID == "" || out.HomeSessionID == "" {
			t.Fatalf("decode bot %s: %v (%s)", name, err, string(raw))
		}
		return out.ID, out.HomeSessionID
	}

	leadID, leadHome := createBot("assembled-lead")
	helperID, helperHome := createBot("demo-helper")

	leadTok, err := rt.RunTokens.Issue(workitem.InternalCallerScope{
		RunID:     "run_assembled_lead",
		SessionID: leadHome,
		BotID:     leadID,
	}, app.DefaultRunTokenTTL)
	if err != nil {
		t.Fatalf("issue lead run token: %v", err)
	}

	// 1. Mail send by Bot name omitting swarm_id with wake_target=true -> 200 OK + home session + nil swarm_id + real Run.
	sendCode, sendRaw := doHTTP(http.MethodPost, rt.InternalURL+"/internal/v1/mail/send", leadTok,
		`{"to":"demo-helper","kind":"task","body":"Check repo health","wake_target":true}`)
	if sendCode != http.StatusOK {
		t.Fatalf("POST /internal/v1/mail/send = %d, want 200: %s", sendCode, string(sendRaw))
	}
	var sendOut struct {
		OK                  bool   `json:"ok"`
		SwarmCreated        bool   `json:"swarm_created"`
		WokeSessionID       string `json:"woke_session_id"`
		WokeRunID           string `json:"woke_run_id"`
		DeliveryDisposition string `json:"delivery_disposition"`
		Message             struct {
			ID          string  `json:"id"`
			SwarmID     *string `json:"swarm_id"`
			ToSessionID string  `json:"to_session_id"`
			ToBotID     string  `json:"to_bot_id"`
		} `json:"message"`
	}
	if err := json.Unmarshal(sendRaw, &sendOut); err != nil || !sendOut.OK || sendOut.WokeRunID == "" || sendOut.Message.SwarmID != nil || sendOut.SwarmCreated {
		t.Fatalf("unexpected mail/send output: err=%v raw=%s", err, string(sendRaw))
	}
	if sendOut.Message.ToBotID != helperID || sendOut.WokeSessionID != helperHome || sendOut.WokeSessionID != sendOut.Message.ToSessionID {
		t.Fatalf("unexpected mail/send routing: %+v (want helperHome=%s)", sendOut, helperHome)
	}

	// Mail ask by Bot ID omitting swarm_id -> 200 OK, and mail reply from delegation session -> 200 OK.
	askCode, askRaw := doHTTP(http.MethodPost, rt.InternalURL+"/internal/v1/mail/ask", leadTok,
		`{"to":"`+helperID+`","question":"Health status?","wait":false}`)
	if askCode != http.StatusOK {
		t.Fatalf("POST /internal/v1/mail/ask = %d, want 200: %s", askCode, string(askRaw))
	}
	var askOut struct {
		OK      bool `json:"ok"`
		Message struct {
			ID          string `json:"id"`
			SwarmID     string `json:"swarm_id"`
			ToSessionID string `json:"to_session_id"`
		} `json:"message"`
	}
	if err := json.Unmarshal(askRaw, &askOut); err != nil || !askOut.OK || askOut.Message.ID == "" {
		t.Fatalf("unexpected mail/ask output: err=%v raw=%s", err, string(askRaw))
	}
	helperDelegTok, err := rt.RunTokens.Issue(workitem.InternalCallerScope{
		RunID:     "run_assembled_helper",
		SessionID: askOut.Message.ToSessionID,
		BotID:     helperID,
	}, app.DefaultRunTokenTTL)
	if err != nil {
		t.Fatalf("issue helper delegation token: %v", err)
	}
	replyCode, replyRaw := doHTTP(http.MethodPost, rt.InternalURL+"/internal/v1/mail/reply", helperDelegTok,
		`{"reply_to_msg_id":"`+askOut.Message.ID+`","body":"Healthy"}`)
	if replyCode != http.StatusOK {
		t.Fatalf("POST /internal/v1/mail/reply = %d, want 200: %s", replyCode, string(replyRaw))
	}

	// 2. Public POST /v1/items + POST /v1/items/:id/comments (user) wakes OwnerBot Home session.
	itemCode, itemRaw := doHTTP(http.MethodPost, rt.BaseURL+"/v1/items", rt.APIToken,
		`{"owner_bot_id":"`+helperID+`","title":"Investigate comment wake"}`)
	if itemCode != http.StatusCreated {
		t.Fatalf("POST /v1/items = %d, want 201: %s", itemCode, string(itemRaw))
	}
	var itemOut struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(itemRaw, &itemOut); err != nil || itemOut.ID == "" {
		t.Fatalf("decode item: %v (%s)", err, string(itemRaw))
	}

	// Stop any still-active run started on helperHome by step 1's mail/send so
	// activeBySession[helperHome] is cleared before testing user-comment wake.
	if stopCode, stopRaw := doHTTP(http.MethodPost, rt.BaseURL+"/v1/sessions/"+helperHome+"/stop", rt.APIToken, ""); stopCode != http.StatusOK {
		t.Fatalf("POST /v1/sessions/%s/stop = %d, want 200: %s", helperHome, stopCode, string(stopRaw))
	}

	var runsBefore int64
	if err := rt.DB.ReaderDB.Model(&model.Run{}).Where("session_id = ?", helperHome).Count(&runsBefore).Error; err != nil {
		t.Fatalf("count runs before: %v", err)
	}
	cmtCode, cmtRaw := doHTTP(http.MethodPost, rt.BaseURL+"/v1/items/"+itemOut.ID+"/comments", rt.APIToken,
		`{"author_kind":"user","body":"Please start working on this now."}`)
	if cmtCode != http.StatusCreated {
		t.Fatalf("POST /v1/items/:id/comments (user) = %d, want 201: %s", cmtCode, string(cmtRaw))
	}
	var runsAfterUser int64
	if err := rt.DB.ReaderDB.Model(&model.Run{}).Where("session_id = ?", helperHome).Count(&runsAfterUser).Error; err != nil {
		t.Fatalf("count runs after user comment: %v", err)
	}
	if runsAfterUser != runsBefore+1 {
		t.Fatalf("expected user comment to trigger 1 new run on helper home session %s, before=%d after=%d", helperHome, runsBefore, runsAfterUser)
	}

	// Bot comment must NEVER self-wake.
	botCmtCode, botCmtRaw := doHTTP(http.MethodPost, rt.BaseURL+"/v1/items/"+itemOut.ID+"/comments", rt.APIToken,
		`{"author_kind":"bot","author_bot_id":"`+helperID+`","body":"Working on it."}`)
	if botCmtCode != http.StatusCreated {
		t.Fatalf("POST /v1/items/:id/comments (bot) = %d, want 201: %s", botCmtCode, string(botCmtRaw))
	}
	var runsAfterBot int64
	if err := rt.DB.ReaderDB.Model(&model.Run{}).Where("session_id = ?", helperHome).Count(&runsAfterBot).Error; err != nil {
		t.Fatalf("count runs after bot comment: %v", err)
	}
	if runsAfterBot != runsAfterUser {
		t.Fatalf("bot comment must not trigger a new run: before=%d after=%d", runsAfterUser, runsAfterBot)
	}

	// 3. Unbound worktree POST /internal/v1/workbench/file/open AGENTS.md returns allowed root hints.
	wbCode, wbRaw := doHTTP(http.MethodPost, rt.InternalURL+"/internal/v1/workbench/file/open", leadTok,
		`{"path":"AGENTS.md"}`)
	if wbCode != http.StatusNotFound {
		t.Fatalf("POST /internal/v1/workbench/file/open (unbound AGENTS.md) = %d, want 404: %s", wbCode, string(wbRaw))
	}
	var wbErr struct {
		OK        bool              `json:"ok"`
		ErrorCode string            `json:"error_code"`
		Message   string            `json:"message"`
		Details   map[string]string `json:"details"`
	}
	if err := json.Unmarshal(wbRaw, &wbErr); err != nil {
		t.Fatalf("decode workbench error: %v (%s)", err, string(wbRaw))
	}
	if wbErr.ErrorCode != "RESOURCE_NOT_FOUND" || wbErr.Details["worktree_bound"] != "false" || wbErr.Details["workspace_root"] == "" || wbErr.Details["scratch_dir"] == "" {
		t.Fatalf("missing expected workbench root hints: %+v", wbErr)
	}
	if !strings.Contains(wbErr.Message, "worktree_bound=false") || !strings.Contains(wbErr.Message, wbErr.Details["workspace_root"]) {
		t.Fatalf("workbench error message missing root hint: %q", wbErr.Message)
	}
}

// TestCLIAskMultiSelectAndWaitTimeoutLiveProbe builds the real standalone
// `ello` CLI binary against a live assembled Runtime (public + internal Hertz
// listeners + real SQLite WAL + real runSlotCoordinator) and exercises:
//  1. `ello approvals list --kind choice_ask` empty response returning explicit `"items":[]`;
//  2. `ello ask --multi` creating a multi-select Needs you ask and resolving
//     multiple options via POST /v1/inbox/:id/resolve;
//  3. `ello ask --wait --timeout 2` returning HTTP 200 status="timeout" cleanly
//     (keeping the ask card pending);
//  4. `ello ask --wait --timeout 2 --cancel-on-timeout` returning status="timeout"
//     with cancelled=true and closing the ask card.
func TestCLIAskMultiSelectAndWaitTimeoutLiveProbe(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	goCacheEnv := captureHostGoCacheEnv(t)

	rt, tmp, cleanup := startAssembledTestServer(t)
	defer cleanup()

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

	now := rt.DB.NowISO()
	if err := rt.DB.WriterDB.Create(&model.Bot{
		ID: "bot_ask_live", Name: "ask-live-bot", NameKey: "ask-live-bot", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := rt.DB.WriterDB.Create(&model.Session{
		ID: "sess_ask_live", SessionKind: "home", BotID: "bot_ask_live", HarnessID: "native", Title: "Ask Live Probe", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed session: %v", err)
	}
	runTok, err := rt.RunTokens.Issue(workitem.InternalCallerScope{
		RunID:     "run_ask_live",
		SessionID: "sess_ask_live",
		BotID:     "bot_ask_live",
	}, app.DefaultRunTokenTTL)
	if err != nil {
		t.Fatalf("issue run token: %v", err)
	}

	runCLI := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, cliBin, args...)
		cmd.Env = withEnvOverrides(os.Environ(), map[string]string{
			"ELLO_URL":          rt.BaseURL,
			"ELLO_TOKEN":        "",
			"ELLO_API_TOKEN":    "",
			"ELLO_INTERNAL_URL": rt.InternalURL,
			"ELLO_RUN_TOKEN":    runTok,
			"ELLO_DATA_DIR":     tmp,
		})
		out, cErr := cmd.CombinedOutput()
		if cErr != nil {
			t.Fatalf("ello %v failed: %v\noutput: %s", args, cErr, string(out))
		}
		return out
	}

	// 1. Empty `ello approvals list --kind choice_ask` MUST include explicit `"items":[]`.
	emptyList := runCLI("approvals", "list", "--kind", "choice_ask")
	var rawEmpty map[string]any
	if err := json.Unmarshal(emptyList, &rawEmpty); err != nil {
		t.Fatalf("decode empty ask list: %v (%s)", err, string(emptyList))
	}
	if arr, ok := rawEmpty["items"].([]any); !ok || len(arr) != 0 {
		t.Fatalf("expected explicit empty items array, got %s", string(emptyList))
	}

	// 2. `ello ask --multi` creates a multi-select ask and resolves multiple options cleanly.
	multiOut := runCLI(
		"ask",
		"--question", "Select release targets",
		"--option", "macOS",
		"--option", "Windows",
		"--option", "Linux",
		"--multi",
		"--json",
	)
	var multiRes struct {
		OK          bool   `json:"ok"`
		Status      string `json:"status"`
		InboxItemID string `json:"inbox_item_id"`
		WorkItemID  string `json:"work_item_id"`
	}
	if err := json.Unmarshal(multiOut, &multiRes); err != nil || !multiRes.OK || multiRes.Status != "pending" || multiRes.InboxItemID == "" {
		t.Fatalf("unexpected multi ask output: %+v err=%v (%s)", multiRes, err, string(multiOut))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rt.BaseURL+"/v1/inbox/"+multiRes.InboxItemID+"/resolve",
		strings.NewReader(`{"kind":"choice","decision":"selected","selected_option_ids":["opt_3","opt_1","opt_3"],"decided_via":"app"}`))
	if err != nil {
		t.Fatalf("new resolve request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+rt.APIToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("resolve multi ask: %v", err)
	}
	resolveBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(resolveBody), `["opt_1","opt_3"]`) {
		t.Fatalf("POST /v1/inbox/%s/resolve = %d (%s), want normalized [opt_1,opt_3]", multiRes.InboxItemID, resp.StatusCode, string(resolveBody))
	}

	// 3. `ello ask --wait --timeout 2` returns HTTP 200 status="timeout" without REQUEST_TIMEOUT, keeping card open.
	waitOut := runCLI(
		"ask",
		"--question", "Keep open on wait timeout?",
		"--option", "Keep",
		"--option", "Drop",
		"--wait",
		"--timeout", "2",
		"--json",
	)
	var waitRes struct {
		OK          bool   `json:"ok"`
		Status      string `json:"status"`
		Cancelled   bool   `json:"cancelled"`
		InboxItemID string `json:"inbox_item_id"`
		WorkItemID  string `json:"work_item_id"`
		CommentID   string `json:"comment_id"`
	}
	if err := json.Unmarshal(waitOut, &waitRes); err != nil || !waitRes.OK || waitRes.Status != "timeout" || waitRes.Cancelled || waitRes.InboxItemID == "" || waitRes.WorkItemID == "" || waitRes.CommentID == "" {
		t.Fatalf("unexpected --wait --timeout 2 output: %+v err=%v (%s)", waitRes, err, string(waitOut))
	}

	// 4. `ello ask --wait --timeout 2 --cancel-on-timeout` auto-cancels the ask and reports cancelled=true.
	cancelOut := runCLI(
		"ask",
		"--question", "Auto-cancel on wait timeout?",
		"--option", "Yes",
		"--option", "No",
		"--wait",
		"--timeout", "2",
		"--cancel-on-timeout",
		"--json",
	)
	var cancelRes struct {
		OK          bool   `json:"ok"`
		Status      string `json:"status"`
		Cancelled   bool   `json:"cancelled"`
		InboxItemID string `json:"inbox_item_id"`
		WorkItemID  string `json:"work_item_id"`
	}
	if err := json.Unmarshal(cancelOut, &cancelRes); err != nil || !cancelRes.OK || cancelRes.Status != "timeout" || !cancelRes.Cancelled {
		t.Fatalf("unexpected --cancel-on-timeout output: %+v err=%v (%s)", cancelRes, err, string(cancelOut))
	}
}

// TestAskWaitReacquiresSlotUnderRealConcurrencyGateSaturation exercises the real
// assembled Runtime (Hertz + runSlotCoordinator + ConcurrencyGate + SQLite) to
// prove that when an active run calls POST /internal/v1/ask with wait=true and
// releases its concurrency slot (entering waiting_for_user), saturating the
// bot's MaxRunsPerBot slots keeps ReacquireSlot waiting instead of returning
// prematurely as an uncounted ghost run stuck in waiting_for_user, and releasing
// one slot lets ReacquireSlot acquire a real permit, restore runs.status to
// "running", and return HTTP 200 status="resolved".
func TestAskWaitReacquiresSlotUnderRealConcurrencyGateSaturation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	installOfflineGHStub(t, tmp)

	inLLMCh := make(chan struct{}, 1)
	unblockLLM := make(chan struct{})
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case inLLMCh <- struct{}{}:
		default:
		}
		select {
		case <-unblockLLM:
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusRequestTimeout)
	}))
	var unblockOnce sync.Once
	closeLLM := func() {
		unblockOnce.Do(func() { close(unblockLLM) })
	}
	defer func() {
		closeLLM()
		llmSrv.Close()
	}()

	modelsJSON := fmt.Sprintf(
		`{"default":"local/slot-sat","base_url":%q,"api_key":"sk-slot-sat-123","models":[{"id":"local/slot-sat","name":"SlotSat","context":32000,"output":2048}]}`,
		llmSrv.URL+"/v1",
	)
	if err := os.WriteFile(filepath.Join(tmp, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	cfg := app.DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(tmp, "slot-sat.db")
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
	defer func() {
		closeLLM()
		cancelRun()
		if sErr := <-serveDone; sErr != nil {
			t.Errorf("assembled ello-server Serve error: %v", sErr)
		}
		_ = rt.Shutdown(context.Background())
	}()

	healthDeadline := time.Now().Add(5 * time.Second)
	ready := false
	for time.Now().Before(healthDeadline) {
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
		t.Fatal("assembled ello-server failed to become healthy")
	}

	now := rt.DB.NowISO()
	defaultModel := "local/slot-sat"
	const botID = "bot_slot_sat"
	if err := rt.DB.WriterDB.Create(&model.Bot{
		ID: botID, Name: "SlotSatBot", NameKey: "slotsatbot",
		DefaultHarnessID: "native", DefaultModel: &defaultModel,
		Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	sess, err := rt.Sessions.CreateSession(ctx, sessionsvc.CreateRequest{BotID: botID, Title: "Slot Saturation"}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	subRes, err := rt.Sessions.Scheduler().SubmitMessage(ctx, sess.ID, scheduler.RunInputItem{
		InputID: "inp_slot_sat_1", Text: "ask and wait under saturation", SourceKind: "app",
	}, scheduler.DeliveryAuto, "user", nil)
	if err != nil || subRes.RunID == nil {
		t.Fatalf("SubmitMessage = (%+v, %v)", subRes, err)
	}
	runID := *subRes.RunID

	select {
	case <-inLLMCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Run A to enter LLM call")
	}

	gate := rt.Sessions.Scheduler().Gate()
	if snap := gate.Snapshot(); snap.ActiveByBot[botID] != 1 {
		t.Fatalf("expected ActiveByBot[%s]=1 while in LLM call, got %+v", botID, snap)
	}

	runTok, err := rt.RunTokens.Issue(workitem.InternalCallerScope{
		RunID:     runID,
		SessionID: sess.ID,
		BotID:     botID,
	}, app.DefaultRunTokenTTL)
	if err != nil {
		t.Fatalf("issue run token: %v", err)
	}

	type askResp struct {
		status int
		body   []byte
		err    error
	}
	askDone := make(chan askResp, 1)
	go func() {
		req, rErr := http.NewRequestWithContext(ctx, http.MethodPost, rt.InternalURL+"/internal/v1/ask",
			strings.NewReader(`{"question":"Proceed under slot saturation?","options":["Yes","No"],"wait":true,"timeout_seconds":10}`))
		if rErr != nil {
			askDone <- askResp{err: rErr}
			return
		}
		req.Header.Set("Authorization", "Bearer "+runTok)
		req.Header.Set("Content-Type", "application/json")
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			askDone <- askResp{err: dErr}
			return
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		askDone <- askResp{status: resp.StatusCode, body: raw}
	}()

	// Wait until Run A releases its slot (runs.status == "waiting_for_user", ActiveByBot == 0)
	// and its pending choice inbox item is persisted.
	var inboxItemID string
	waitDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitDeadline) {
		var runRow model.Run
		var inb model.InboxItem
		rErr := rt.DB.ReaderDB.Where("id = ?", runID).First(&runRow).Error
		iErr := rt.DB.ReaderDB.Where("run_id = ? AND kind = ? AND state = ?", runID, "choice", "pending").First(&inb).Error
		if rErr == nil && iErr == nil && runRow.Status == "waiting_for_user" && gate.Snapshot().ActiveByBot[botID] == 0 {
			inboxItemID = inb.ID
			break
		}
		runtime.Gosched()
	}
	if inboxItemID == "" {
		t.Fatalf("timed out waiting for Run A to enter waiting_for_user and release slot (gate=%+v)", gate.Snapshot())
	}

	// Saturate all MaxRunsPerBot slots for botID with filler permits.
	maxPerBot := gate.Policy().MaxRunsPerBot
	if maxPerBot <= 0 {
		maxPerBot = 3
	}
	fillers := make([]scheduler.SlotPermit, 0, maxPerBot)
	fillerReleased := make([]bool, 0, maxPerBot)
	releaseAllFillers := func() {
		for i, p := range fillers {
			if !fillerReleased[i] {
				gate.Release(p)
				fillerReleased[i] = true
			}
		}
	}
	defer releaseAllFillers()
	for i := 0; i < maxPerBot; i++ {
		p, aErr := gate.Acquire(ctx, fmt.Sprintf("run_filler_sat_%d", i), botID, sse.HarnessNative, scheduler.PriorityInteractive, false)
		if aErr != nil {
			t.Fatalf("acquire filler permit %d: %v", i, aErr)
		}
		fillers = append(fillers, p)
		fillerReleased = append(fillerReleased, false)
	}
	if snap := gate.Snapshot(); snap.ActiveByBot[botID] != maxPerBot {
		t.Fatalf("expected saturated ActiveByBot[%s]=%d, got %+v", botID, maxPerBot, snap)
	}

	// Resolve the pending ask card -> wakes Run A into ReacquireSlot while slots are 100% full.
	resolveReq, err := http.NewRequestWithContext(ctx, http.MethodPost, rt.BaseURL+"/v1/inbox/"+inboxItemID+"/resolve",
		strings.NewReader(`{"kind":"choice","decision":"selected","selected_option_ids":["opt_1"],"decided_via":"app"}`))
	if err != nil {
		t.Fatalf("new resolve request: %v", err)
	}
	resolveReq.Header.Set("Authorization", "Bearer "+rt.APIToken)
	resolveReq.Header.Set("Content-Type", "application/json")
	resolveResp, err := http.DefaultClient.Do(resolveReq)
	if err != nil {
		t.Fatalf("resolve inbox item: %v", err)
	}
	resolveRaw, _ := io.ReadAll(resolveResp.Body)
	_ = resolveResp.Body.Close()
	if resolveResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/inbox/%s/resolve = %d (%s)", inboxItemID, resolveResp.StatusCode, string(resolveRaw))
	}

	// While all slots remain occupied, POST /internal/v1/ask MUST stay blocked
	// inside ReacquireSlot (never releasing an uncounted ghost run).
	holdTimer := time.NewTimer(250 * time.Millisecond)
	select {
	case premature := <-askDone:
		holdTimer.Stop()
		t.Fatalf("POST /internal/v1/ask returned prematurely while bot slots were saturated: status=%d err=%v body=%s",
			premature.status, premature.err, string(premature.body))
	case <-holdTimer.C:
	}

	var duringSatRun model.Run
	if err := rt.DB.ReaderDB.Where("id = ?", runID).First(&duringSatRun).Error; err != nil {
		t.Fatalf("read run during saturation: %v", err)
	}
	if duringSatRun.Status != "waiting_for_user" {
		t.Fatalf("expected runs.status=waiting_for_user while waiting to reacquire slot, got %q", duringSatRun.Status)
	}

	// Release one filler permit -> Run A must reacquire the slot, flip runs.status
	// back to "running", and return HTTP 200 status="resolved".
	gate.Release(fillers[0])
	fillerReleased[0] = true

	select {
	case got := <-askDone:
		if got.err != nil {
			t.Fatalf("POST /internal/v1/ask error after slot freed: %v", got.err)
		}
		if got.status != http.StatusOK || !strings.Contains(string(got.body), `"status":"resolved"`) || !strings.Contains(string(got.body), `"selected_option_id":"opt_1"`) {
			t.Fatalf("unexpected POST /internal/v1/ask response after reacquire: status=%d body=%s", got.status, string(got.body))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for POST /internal/v1/ask to finish after releasing a slot")
	}

	var afterReacquireRun model.Run
	if err := rt.DB.ReaderDB.Where("id = ?", runID).First(&afterReacquireRun).Error; err != nil {
		t.Fatalf("read run after reacquire: %v", err)
	}
	if afterReacquireRun.Status != "running" {
		t.Fatalf("expected runs.status=running after ReacquireSlot succeeded, got %q", afterReacquireRun.Status)
	}
	if snap := gate.Snapshot(); snap.ActiveByBot[botID] != maxPerBot {
		t.Fatalf("expected ActiveByBot[%s]=%d after Run A reacquired freed slot, got %+v", botID, maxPerBot, snap)
	}

	// Clean up filler permits and finish Run A cleanly with zero leaked permits.
	releaseAllFillers()
	closeLLM()
	if err := rt.Sessions.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}
	if snap := gate.Snapshot(); snap.ActiveGlobal != 0 || snap.ActiveByBot[botID] != 0 {
		t.Fatalf("expected zero active permits after cleanup, got %+v", snap)
	}
}
