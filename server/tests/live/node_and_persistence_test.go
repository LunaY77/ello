//go:build live_l1

package live_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// TestL1HostBridgeWSAndElloNodeBinary verifies real WebSocket Host Bridge
// JSON-RPC protocol framing (malformed JSON -> -32600, host.register +
// host.heartbeat -> visible online in GET /v1/hosts, host.unregister ->
// offline) and runs the compiled ello-node binary (`version`, `join`, and
// `doctor`) against the running ello-server.
func TestL1HostBridgeWSAndElloNodeBinary(t *testing.T) {
	ctx := t.Context()
	srv := startLiveServer(t, liveServerOpts{})

	// 1. Dial real WS /v1/hosts/bridge with local admin Bearer token.
	wsURL := "ws://" + srv.Addr + "/v1/hosts/bridge"
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+srv.APIToken)
	conn, dialResp, err := websocket.DefaultDialer.DialContext(ctx, wsURL, headers)
	if err != nil {
		status := 0
		if dialResp != nil {
			status = dialResp.StatusCode
		}
		t.Fatalf("dial %s failed (status=%d): %v", wsURL, status, err)
	}
	if dialResp != nil && dialResp.Body != nil {
		_ = dialResp.Body.Close()
	}
	defer func() { _ = conn.Close() }()

	// 1a. Malformed non-JSON frame is safely ignored without tearing down the
	// socket, and a malformed strict-schema frame carrying a JSON-RPC id MUST
	// receive an immediate JSON-RPC -32600 error response.
	if err := conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("SetWriteDeadline: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, []byte("{malformed-json")); err != nil {
		t.Fatalf("write raw malformed WS frame: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"jsonrpc":"2.0","id":"bad-1","method":"host.register","unknown_field":true}`)); err != nil {
		t.Fatalf("write invalid-schema WS frame: %v", err)
	}
	var errFrame struct {
		ID    string `json:"id"`
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	readWSJSON(t, conn, &errFrame)
	if errFrame.ID != "bad-1" || errFrame.Error == nil || errFrame.Error.Code != -32600 {
		t.Fatalf("malformed WS JSON error = (id=%q, err=%+v), want id=\"bad-1\" code=-32600", errFrame.ID, errFrame.Error)
	}

	// 1b. Valid host.register -> online with lease_epoch >= 1.
	const wsHostID = "l1-ws-host"
	writeWSJSON(t, conn, map[string]any{
		"jsonrpc": "2.0",
		"id":      "reg-1",
		"method":  "host.register",
		"params": map[string]any{
			"host_id":      wsHostID,
			"display_name": "L1 WS Host",
			"capabilities": []string{"local_fs"},
			"node_kind":    "headless_node",
			"transport":    "direct",
		},
	})
	var regResp struct {
		ID     string `json:"id"`
		Result *struct {
			HostID     string `json:"host_id"`
			Status     string `json:"status"`
			LeaseEpoch int64  `json:"lease_epoch"`
		} `json:"result"`
		Error json.RawMessage `json:"error"`
	}
	readWSJSON(t, conn, &regResp)
	if len(regResp.Error) > 0 || regResp.Result == nil || regResp.Result.HostID != wsHostID || regResp.Result.LeaseEpoch < 1 {
		t.Fatalf("unexpected host.register response: %+v err=%s", regResp.Result, string(regResp.Error))
	}
	leaseEpoch := regResp.Result.LeaseEpoch

	// 1c. Valid host.heartbeat -> ok=true.
	writeWSJSON(t, conn, map[string]any{
		"jsonrpc": "2.0",
		"id":      "hb-1",
		"method":  "host.heartbeat",
		"params": map[string]any{
			"host_id":     wsHostID,
			"lease_epoch": leaseEpoch,
		},
	})
	var hbResp struct {
		Result *struct {
			OK bool `json:"ok"`
		} `json:"result"`
		Error json.RawMessage `json:"error"`
	}
	readWSJSON(t, conn, &hbResp)
	if len(hbResp.Error) > 0 || hbResp.Result == nil || !hbResp.Result.OK {
		t.Fatalf("unexpected host.heartbeat response: %+v err=%s", hbResp.Result, string(hbResp.Error))
	}

	// 1d. GET /v1/hosts MUST show l1-ws-host online.
	if !hostVisibleOnline(ctx, t, srv, wsHostID) {
		t.Fatalf("expected %q to appear online in GET /v1/hosts", wsHostID)
	}

	// 1e. host.unregister -> ok=true and host goes offline in GET /v1/hosts.
	writeWSJSON(t, conn, map[string]any{
		"jsonrpc": "2.0",
		"id":      "unreg-1",
		"method":  "host.unregister",
		"params": map[string]any{
			"host_id":     wsHostID,
			"lease_epoch": leaseEpoch,
			"reason":      "l1_complete",
		},
	})
	var unregResp struct {
		Result *struct {
			OK bool `json:"ok"`
		} `json:"result"`
		Error json.RawMessage `json:"error"`
	}
	readWSJSON(t, conn, &unregResp)
	if len(unregResp.Error) > 0 || unregResp.Result == nil || !unregResp.Result.OK {
		t.Fatalf("unexpected host.unregister response: %+v err=%s", unregResp.Result, string(unregResp.Error))
	}
	if hostVisibleOnline(ctx, t, srv, wsHostID) {
		t.Fatalf("expected %q to be offline after host.unregister", wsHostID)
	}

	// 2. Compiled `ello-node` binary: `version`, `join`, and `doctor --json`.
	nodeEnv := isolatedEnvMap(srv.HomeDir, srv.ElloHome)
	verOut, verErr, err := runBinaryCmd(ctx, t, srv.Bins.Node, srv.ElloHome, nodeEnv, "version")
	if err != nil || !strings.Contains(verOut, "ello-node") {
		t.Fatalf("ello-node version failed: err=%v stdout=%q stderr=%q", err, verOut, verErr)
	}

	// Issue a real execution_node pairing URI from ello-server and pair via ello-node join.
	pairResp, pairBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/pairing/codes", srv.APIToken, map[string]any{
		"role":           "execution_node",
		"ttl_seconds":    300,
		"transport_hint": "direct",
	})
	if pairResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/pairing/codes (execution_node) = %d (%s)", pairResp.StatusCode, string(pairBody))
	}
	var pairCode struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(pairBody, &pairCode); err != nil || pairCode.URI == "" {
		t.Fatalf("decode pairing code response: %v (%s)", err, string(pairBody))
	}

	nodeCfgPath := filepath.Join(srv.ElloHome, "node.json")
	joinOut, joinErr, err := runBinaryCmd(ctx, t, srv.Bins.Node, srv.ElloHome, nodeEnv,
		"join", pairCode.URI,
		"--config", nodeCfgPath,
		"--host-id", "l1-paired-node",
		"--name", "L1 Paired Node",
		"--json",
	)
	if err != nil {
		t.Fatalf("ello-node join failed: %v (stdout=%s stderr=%s)", err, joinOut, joinErr)
	}

	docOut, docErr, err := runBinaryCmd(ctx, t, srv.Bins.Node, srv.ElloHome, nodeEnv,
		"doctor", "--config", nodeCfgPath, "--json",
	)
	if err != nil {
		t.Fatalf("ello-node doctor --json failed: %v (stdout=%s stderr=%s)", err, docOut, docErr)
	}
	var docReport struct {
		OK            bool   `json:"ok"`
		Configured    bool   `json:"configured"`
		TreeGuardOK   bool   `json:"tree_guard_ok"`
		LoopbackOK    bool   `json:"loopback_ok"`
		EndpointReach string `json:"endpoint_reach"`
	}
	if err := json.Unmarshal([]byte(docOut), &docReport); err != nil {
		t.Fatalf("decode ello-node doctor JSON: %v (%s)", err, docOut)
	}
	if !docReport.OK || !docReport.Configured || !docReport.TreeGuardOK || !docReport.LoopbackOK || docReport.EndpointReach != "http_200" {
		t.Fatalf("unexpected ello-node doctor report: %s", docOut)
	}

	// Ensure paired device_token is never leaked in join/doctor outputs or server logs.
	rawNodeCfg, err := os.ReadFile(nodeCfgPath)
	if err != nil {
		t.Fatalf("read node.json: %v", err)
	}
	var nodeCfg struct {
		DeviceToken string `json:"device_token"`
	}
	if err := json.Unmarshal(rawNodeCfg, &nodeCfg); err != nil || nodeCfg.DeviceToken == "" {
		t.Fatalf("decode node.json: %v", err)
	}
	assertNoSecretLeak(t, "ello-node join output", joinOut+joinErr, nodeCfg.DeviceToken)
	assertNoSecretLeak(t, "ello-node doctor output", docOut+docErr, nodeCfg.DeviceToken)
	assertNoSecretLeak(t, "ello-server logs after ello-node doctor", srv.CombinedLogs(), nodeCfg.DeviceToken)
}

func writeWSJSON(t *testing.T, conn *websocket.Conn, payload any) {
	t.Helper()
	if err := conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("SetWriteDeadline: %v", err)
	}
	if err := conn.WriteJSON(payload); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
}

func readWSJSON(t *testing.T, conn *websocket.Conn, dst any) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	_, payload, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	if err := json.Unmarshal(payload, dst); err != nil {
		t.Fatalf("unmarshal WS payload %s: %v", string(payload), err)
	}
}

func hostVisibleOnline(ctx context.Context, t *testing.T, srv *liveServer, hostID string) bool {
	t.Helper()
	resp, body := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/hosts", srv.APIToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/hosts = %d (%s)", resp.StatusCode, string(body))
	}
	var listing struct {
		Items []struct {
			HostID  string `json:"host_id"`
			Status  string `json:"status"`
			Healthy bool   `json:"healthy"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &listing); err != nil {
		t.Fatalf("decode /v1/hosts: %v (%s)", err, string(body))
	}
	for _, item := range listing.Items {
		if item.HostID == hostID && item.Healthy {
			return true
		}
	}
	return false
}

// TestL1CoreBusinessFlowAndRestartPersistence exercises Project + Worktree
// creation, Git status/diff with include_hunks=true, pure-Go workspace search
// (engine=="go"), Automation validation (malformed cron & overflow interval ->
// 422), Bot + Session creation and deletion (verifying .v4.jsonl and
// chat-scratch cleanup), and full SQLite persistence across a graceful
// ello-server stop and restart on the same ELLO_HOME.
func TestL1CoreBusinessFlowAndRestartPersistence(t *testing.T) {
	ctx := t.Context()
	fakeHome := t.TempDir()
	elloHome := filepath.Join(fakeHome, "ello-home")

	// Start with rg excluded from PATH so workspace search deterministically
	// exercises the built-in pure-Go fallback engine on every platform.
	srv := startLiveServer(t, liveServerOpts{
		HomeDir:   fakeHome,
		ElloHome:  elloHome,
		DisableRG: true,
	})

	// 1. Initialize a clean temporary Git repository inside fakeHome with
	// isolated Git config and signing disabled for deterministic commits across
	// developer machines with global commit.gpgsign=true and Windows CRLF defaults.
	repoDir := filepath.Join(fakeHome, "l1-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir repoDir: %v", err)
	}
	initGitRepo(t, repoDir, fakeHome, elloHome)

	// 2. Create Project and child Worktree.
	projResp, projBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/projects", srv.APIToken, map[string]any{
		"name":      "L1 Persistence Project",
		"root_path": repoDir,
	})
	if projResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/projects = %d (%s)", projResp.StatusCode, string(projBody))
	}
	var proj struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(projBody, &proj); err != nil || proj.ID == "" {
		t.Fatalf("decode project: %v (%s)", err, string(projBody))
	}

	wtResp, wtBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/projects/"+proj.ID+"/worktrees", srv.APIToken, map[string]any{
		"branch": "feat/l1-live-check",
	})
	if wtResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/projects/%s/worktrees = %d (%s)", proj.ID, wtResp.StatusCode, string(wtBody))
	}
	var wtWrap struct {
		Worktree struct {
			ID   string `json:"id"`
			Path string `json:"path"`
		} `json:"worktree"`
	}
	if err := json.Unmarshal(wtBody, &wtWrap); err != nil || wtWrap.Worktree.ID == "" || wtWrap.Worktree.Path == "" {
		t.Fatalf("decode worktree: %v (%s)", err, string(wtBody))
	}
	wt := wtWrap.Worktree

	// 3. Modify a tracked file and verify Git status + diff (include_hunks=true).
	updatedFile := "package main\n\n// l1-pure-go-search-needle\nfunc main() {\n\tprintln(\"l1-updated\")\n}\n"
	if err := os.WriteFile(filepath.Join(wt.Path, "app.go"), []byte(updatedFile), 0o644); err != nil {
		t.Fatalf("modify app.go in worktree: %v", err)
	}

	stResp, stBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/worktrees/"+wt.ID+"/git/status", srv.APIToken, nil)
	if stResp.StatusCode != http.StatusOK {
		t.Fatalf("GET git/status = %d (%s)", stResp.StatusCode, string(stBody))
	}
	var gitStatus struct {
		IsClean  bool `json:"is_clean"`
		Unstaged []struct {
			Path string `json:"path"`
		} `json:"unstaged"`
	}
	if err := json.Unmarshal(stBody, &gitStatus); err != nil || gitStatus.IsClean || len(gitStatus.Unstaged) == 0 {
		t.Fatalf("unexpected git/status payload: %s (err=%v)", string(stBody), err)
	}

	diffResp, diffBody := doJSONRequest(ctx, t, http.MethodGet,
		srv.BaseURL+"/v1/worktrees/"+wt.ID+"/git/diff?scope=uncommitted&include_hunks=true",
		srv.APIToken, nil)
	if diffResp.StatusCode != http.StatusOK {
		t.Fatalf("GET git/diff = %d (%s)", diffResp.StatusCode, string(diffBody))
	}
	var gitDiff struct {
		Files []struct {
			Path  string `json:"path"`
			Hunks []struct {
				Header string `json:"header"`
			} `json:"hunks"`
		} `json:"files"`
	}
	if err := json.Unmarshal(diffBody, &gitDiff); err != nil {
		t.Fatalf("decode git/diff: %v (%s)", err, string(diffBody))
	}
	foundCleanHunk := false
	for _, f := range gitDiff.Files {
		if f.Path != "app.go" {
			continue
		}
		if len(f.Hunks) != 1 {
			t.Fatalf("expected exactly 1 diff hunk for app.go, got %d (%s)", len(f.Hunks), string(diffBody))
		}
		hdr := f.Hunks[0].Header
		if !strings.HasPrefix(hdr, "@@ -") || !strings.Contains(hdr, " @@") || strings.ContainsAny(hdr, "\r\n") {
			t.Fatalf("expected single clean hunk header, got %q", hdr)
		}
		foundCleanHunk = true
	}
	if !foundCleanHunk {
		t.Fatalf("app.go diff hunk missing from git/diff response: %s", string(diffBody))
	}

	// 4. Workspace search MUST execute via built-in pure-Go engine ("go").
	searchURL := srv.BaseURL + "/v1/worktrees/" + wt.ID + "/search?mode=contents&q=" + url.QueryEscape("l1-pure-go-search-needle")
	searchResp, searchBody := doJSONRequest(ctx, t, http.MethodGet, searchURL, srv.APIToken, nil)
	if searchResp.StatusCode != http.StatusOK {
		t.Fatalf("GET workspace search = %d (%s)", searchResp.StatusCode, string(searchBody))
	}
	var searchRes struct {
		Engine string `json:"engine"`
		Items  []struct {
			Path string `json:"path"`
		} `json:"items"`
	}
	if err := json.Unmarshal(searchBody, &searchRes); err != nil {
		t.Fatalf("decode search response: %v (%s)", err, string(searchBody))
	}
	if searchRes.Engine != "go" || len(searchRes.Items) == 0 || searchRes.Items[0].Path != "app.go" {
		t.Fatalf("unexpected pure-Go search result: %s", string(searchBody))
	}

	// 5. Create Bot + test Automation validation (malformed cron & overflow interval -> 422) + valid Automation.
	botResp, botBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
		"name": "l1-persist-bot",
		"role": "dev",
	})
	if botResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d (%s)", botResp.StatusCode, string(botBody))
	}
	var bot struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(botBody, &bot); err != nil || bot.ID == "" {
		t.Fatalf("decode bot: %v (%s)", err, string(botBody))
	}

	badCronResp, badCronBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/automations", srv.APIToken, map[string]any{
		"name":          "Bad Cron Automation",
		"bot_id":        bot.ID,
		"trigger_kind":  "cron",
		"schedule_expr": "0 9 * * 7-7/0",
		"prompt":        "noop",
	})
	if badCronResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("malformed cron POST /v1/automations = %d, want 422 (%s)", badCronResp.StatusCode, string(badCronBody))
	}

	badIntResp, badIntBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/automations", srv.APIToken, map[string]any{
		"name":          "Overflow Interval Automation",
		"bot_id":        bot.ID,
		"trigger_kind":  "interval",
		"schedule_expr": "213503982334602d",
		"prompt":        "noop",
	})
	if badIntResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("overflow interval POST /v1/automations = %d, want 422 (%s)", badIntResp.StatusCode, string(badIntBody))
	}

	autoResp, autoBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/automations", srv.APIToken, map[string]any{
		"name":          "L1 Daily Check",
		"bot_id":        bot.ID,
		"project_id":    proj.ID,
		"worktree_id":   wt.ID,
		"trigger_kind":  "cron",
		"schedule_expr": "0 9 * * 1-5",
		"prompt":        "Run daily repository summary",
		"enabled":       false,
	})
	if autoResp.StatusCode != http.StatusCreated {
		t.Fatalf("valid POST /v1/automations = %d, want 201 (%s)", autoResp.StatusCode, string(autoBody))
	}
	var autoObj struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(autoBody, &autoObj); err != nil || autoObj.ID == "" {
		t.Fatalf("decode automation: %v (%s)", err, string(autoBody))
	}

	// 6. Create Session, seed its chat-scratch directory, delete Session, and
	// verify both `<sid>.v4.jsonl` and `chat-scratch/<sha256(sid)[:32]>` are removed.
	sessResp, sessBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions", srv.APIToken, map[string]any{
		"bot_id":      bot.ID,
		"project_id":  proj.ID,
		"worktree_id": wt.ID,
		"title":       "L1 Disposable Session",
	})
	if sessResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/sessions = %d (%s)", sessResp.StatusCode, string(sessBody))
	}
	var sess struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(sessBody, &sess); err != nil || sess.ID == "" {
		t.Fatalf("decode session: %v (%s)", err, string(sessBody))
	}

	journalPath := filepath.Join(elloHome, "sessions", sess.ID+".v4.jsonl")
	if _, err := os.Stat(journalPath); err != nil {
		t.Fatalf("expected session journal at %s: %v", journalPath, err)
	}
	scratchDir := sessionScratchDir(elloHome, sess.ID)
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		t.Fatalf("seed chat-scratch dir %s: %v", scratchDir, err)
	}
	if err := os.WriteFile(filepath.Join(scratchDir, "card.html"), []byte("<h1>l1</h1>"), 0o600); err != nil {
		t.Fatalf("seed chat-scratch artifact: %v", err)
	}

	delResp, delBody := doJSONRequest(ctx, t, http.MethodDelete, srv.BaseURL+"/v1/sessions/"+sess.ID, srv.APIToken, nil)
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /v1/sessions/%s = %d, want 204 (%s)", sess.ID, delResp.StatusCode, string(delBody))
	}
	if _, err := os.Stat(journalPath); !os.IsNotExist(err) {
		t.Fatalf("expected session journal %s removed after delete, stat err=%v", journalPath, err)
	}
	if _, err := os.Stat(scratchDir); !os.IsNotExist(err) {
		t.Fatalf("expected chat-scratch dir %s removed after delete, stat err=%v", scratchDir, err)
	}

	// 7. Gracefully stop and restart ello-server against the exact same ELLO_HOME
	// and verify Project, Bot, and Automation persisted in SQLite.
	srv.Stop(t)

	srv2 := startLiveServer(t, liveServerOpts{
		HomeDir:  fakeHome,
		ElloHome: elloHome,
	})

	p2Resp, p2Body := doJSONRequest(ctx, t, http.MethodGet, srv2.BaseURL+"/v1/projects/"+proj.ID, srv2.APIToken, nil)
	if p2Resp.StatusCode != http.StatusOK || !strings.Contains(string(p2Body), proj.Name) {
		t.Fatalf("post-restart GET /v1/projects/%s = %d (%s)", proj.ID, p2Resp.StatusCode, string(p2Body))
	}
	b2Resp, b2Body := doJSONRequest(ctx, t, http.MethodGet, srv2.BaseURL+"/v1/bots/"+bot.ID, srv2.APIToken, nil)
	if b2Resp.StatusCode != http.StatusOK || !strings.Contains(string(b2Body), bot.Name) {
		t.Fatalf("post-restart GET /v1/bots/%s = %d (%s)", bot.ID, b2Resp.StatusCode, string(b2Body))
	}
	a2Resp, a2Body := doJSONRequest(ctx, t, http.MethodGet, srv2.BaseURL+"/v1/automations/"+autoObj.ID, srv2.APIToken, nil)
	if a2Resp.StatusCode != http.StatusOK || !strings.Contains(string(a2Body), autoObj.Name) {
		t.Fatalf("post-restart GET /v1/automations/%s = %d (%s)", autoObj.ID, a2Resp.StatusCode, string(a2Body))
	}
	s2Resp, _ := doJSONRequest(ctx, t, http.MethodGet, srv2.BaseURL+"/v1/sessions/"+sess.ID, srv2.APIToken, nil)
	if s2Resp.StatusCode != http.StatusNotFound {
		t.Fatalf("post-restart GET deleted session %s = %d, want 404", sess.ID, s2Resp.StatusCode)
	}
}

func initGitRepo(t *testing.T, dir, homeDir, elloHome string) {
	t.Helper()
	ensureEmptyGitConfig(t, homeDir)
	gitEnv := withEnvOverrides(minimalSystemEnv(os.Environ()), isolatedEnvMap(homeDir, elloHome))
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = gitEnv
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "core.autocrlf", "false")
	runGit("config", "commit.gpgsign", "false")
	runGit("config", "tag.gpgsign", "false")
	runGit("config", "user.email", "l1-test@ello.local")
	runGit("config", "user.name", "Ello L1 Test")
	initial := "package main\n\n// l1-pure-go-search-needle\nfunc main() {\n\tprintln(\"initial\")\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte(initial), 0o644); err != nil {
		t.Fatalf("write initial app.go: %v", err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "initial")
}

func sessionScratchDir(elloHome, sessionID string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(sessionID)))
	digest := hex.EncodeToString(sum[:])[:32]
	return filepath.Join(filepath.Clean(elloHome), "chat-scratch", digest)
}
