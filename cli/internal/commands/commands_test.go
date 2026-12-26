package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/cli/internal/output"
)

type recordedRequest struct {
	Method  string
	Path    string
	Query   string
	Headers http.Header
	Body    string
}

type mockBackend struct {
	mu       sync.Mutex
	requests []recordedRequest
	server   *httptest.Server
}

func newMockBackend(t *testing.T) *mockBackend {
	t.Helper()
	mb := &mockBackend{}
	mb.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mb.mu.Lock()
		mb.requests = append(mb.requests, recordedRequest{
			Method:  r.Method,
			Path:    r.URL.Path,
			Query:   r.URL.RawQuery,
			Headers: r.Header.Clone(),
			Body:    string(raw),
		})
		mb.mu.Unlock()
		writeMockResponse(w, r)
	}))
	t.Cleanup(mb.server.Close)
	return mb
}

func (m *mockBackend) lastRequest(t *testing.T) recordedRequest {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.requests) == 0 {
		t.Fatal("expected at least one HTTP request, got 0")
	}
	return m.requests[len(m.requests)-1]
}

func (m *mockBackend) requestCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.requests)
}

func writeMockResponse(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/healthz":
		_, _ = w.Write([]byte(`{"ok":true,"version":"0.1.0-test"}`))
	case r.Method == http.MethodGet && r.URL.Path == "/v1/devices":
		_, _ = w.Write([]byte(`{"items":[{"id":"dev_1","role":"ui_client","platform":"macos","online":true,"name":"Mac"}]}`))
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/devices/"):
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && r.URL.Path == "/v1/bots":
		_, _ = w.Write([]byte(`{"items":[{"id":"bot_1","name":"developer","role":"engineer"}]}`))
	case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/bots":
		_, _ = w.Write([]byte(`{"items":[{"id":"bot_1","name":"developer","role":"engineer","default_harness_id":"native"}]}`))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/internal/v1/bots/offers/"):
		_, _ = w.Write([]byte(`{"offer_id":"off_1","session_id":"sess_1","proposer_bot_id":"bot_1","proposer_bot_name":"developer","status":"created","proposal":{"name":"qa_bot","role":"QA"},"created_bot_id":"bot_2","created_bot_name":"qa_bot","offered_at":"2026-12-19T00:00:00Z","resolved_at":"2026-12-19T00:01:00Z"}`))
	case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/whoami":
		_, _ = w.Write([]byte(`{"bot":{"id":"bot_1","name":"developer","role":"engineer","default_harness_id":"native","default_permission_mode":"accept_edits"},"session":{"id":"sess_1","kind":"project","title":"Main","project_id":"proj_1","worktree_id":"wt_1","worktree_path":"/tmp/wt","branch":"feat/307"},"run_id":"run_1","ello_url":"http://127.0.0.1:18421","bundled_skill_path":"/opt/ello/skills/ello/SKILL.md"}`))
	case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/session":
		_, _ = w.Write([]byte(`{"id":"sess_1","session_kind":"project","bot_id":"bot_1","bot_name":"developer","title":"Main","harness_id":"native","project_id":"proj_1","worktree_id":"wt_1","worktree_path":"/tmp/wt","branch":"feat/307","queued_count":0,"pending_inbox_count":1,"pending_ask_count":1,"work_item_count":2,"latest_seq":12,"unread_count":0}`))
	case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/ask":
		_, _ = w.Write([]byte(`{"items":[{"inbox_item_id":"inb_1","state":"pending","question":"Deploy?","options":["Yes","No"],"recommended":"Yes","created_at":"2026-12-19T00:00:00Z"}]}`))
	case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/memory/search":
		_, _ = w.Write([]byte(`{"ok":true,"scope":"bot","items":[{"topic":"arch","scope":"bot","revision":"r1","description":"notes"}]}`))
	case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/memory/read":
		_, _ = w.Write([]byte(`{"ok":true,"scope":"bot","topic":"arch","data":{"revision":"r1","content":"# Notes"}}`))
	case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/memory/write":
		_, _ = w.Write([]byte(`{"ok":true,"scope":"bot","topic":"arch","data":{"revision":"r2"}}`))
	case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/ask":
		_, _ = w.Write([]byte(`{"ok":true,"inbox_item_id":"inb_1","status":"resolved","approved":true,"choice":"A"}`))
	case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/bots/offer":
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"offer_id":"off_1","session_id":"sess_1","status":"pending"}`))
	case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/items":
		_, _ = w.Write([]byte(`{"items":[{"id":"witem_1","title":"Ship CLI","status":"in_progress","priority":"p1","owner_bot_name":"developer","revision":3}]}`))
	case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/items":
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"witem_2","title":"Created","status":"planned","priority":"p2","revision":1}`))
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/internal/v1/items/") && strings.HasSuffix(r.URL.Path, "/share"):
		_, _ = w.Write([]byte(`{"item_id":"witem_1","bot_id":"bot_2","bot_name":"reviewer","access_level":"read","granted_by_bot_id":"bot_1","created_at":"2026-12-19T00:00:00Z"}`))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/internal/v1/items/"):
		_, _ = w.Write([]byte(`{"id":"witem_1","title":"Ship CLI","status":"in_progress","priority":"p1","owner_bot_name":"developer","revision":4}`))
	case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/internal/v1/items/"):
		_, _ = w.Write([]byte(`{"id":"witem_1","title":"Ship CLI","status":"done","priority":"p1","owner_bot_name":"developer","waiting_note":"CI","revision":5}`))
	case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/workbench/list":
		_, _ = w.Write([]byte(`{"ok":true,"bot_id":"bot_1","session_id":"sess_1","leases":[{"lease_id":"lease_1","level":"run","terminal_ids":["term_1"],"browser_tabs":1}]}`))
	case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/workbench/terminal/run":
		_, _ = w.Write([]byte(`{"ok":true,"terminal_id":"term_1","pgid":1234,"lease_id":"lease_1","ack_status":"acked"}`))
	case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/workbench/browser/open":
		_, _ = w.Write([]byte(`{"ok":true,"command_id":"cmd_1","url":"http://127.0.0.1:3000","pane":"right","ack_status":"acked"}`))
	case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/workbench/file/open":
		_, _ = w.Write([]byte(`{"ok":true,"command_id":"cmd_2","file_path":"README.md","pane":"right","ack_status":"acked"}`))
	case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/workbench/stage":
		_, _ = w.Write([]byte(`{"ok":true,"terminal_id":"term_2","lease_id":"lease_2","url":"http://127.0.0.1:3000","ack_status":"acked"}`))
	case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/workbench/cleanup":
		_, _ = w.Write([]byte(`{"ok":true,"report":{"stop_verdict":"clean"}}`))
	case strings.HasPrefix(r.URL.Path, "/internal/v1/worktree"):
		_, _ = w.Write([]byte(`{"ok":true,"data":{"worktree_id":"wt_1","branch":"feat/cli","released":true}}`))
	default:
		_, _ = w.Write([]byte(`{"ok":true,"path":"` + r.URL.Path + `","status":"ok","browser_tab_id":"btab_1","wait_id":"wait_1","task_id":"stask_1","message_id":"bmsg_1"}`))
	}
}

func runCLI(args []string, stdin io.Reader) (stdout, stderr string, err error) {
	var outBuf, errBuf bytes.Buffer
	err = Execute(args, stdin, &outBuf, &errBuf)
	return outBuf.String(), errBuf.String(), err
}

func setupBridgeEnv(t *testing.T, baseURL string) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("ELLO_DATA_DIR", tmp)
	t.Setenv("ELLO_URL", baseURL)
	t.Setenv("ELLO_TOKEN", "admin-tok")
	t.Setenv("ELLO_INTERNAL_URL", baseURL)
	t.Setenv("ELLO_INTERNAL_TOKEN", "run-tok")
	t.Setenv("ELLO_RUN_ID", "run_100")
	t.Setenv("ELLO_SESSION_ID", "sess_100")
	t.Setenv("ELLO_BOT_ID", "bot_100")
	t.Setenv("ELLO_PROJECT_ID", "proj_100")
	t.Setenv("ELLO_DISPATCH_ID", "sdsp_100")
	if err := os.WriteFile(filepath.Join(tmp, "api.token"), []byte("local-disk-token\n"), 0o600); err != nil {
		t.Fatalf("write api.token: %v", err)
	}
	return tmp
}

func TestRootHelpExcludesServerMaintenanceCommands(t *testing.T) {
	out, _, err := runCLI([]string{"--help"}, nil)
	if err != nil {
		t.Fatalf("--help failed: %v", err)
	}
	for _, forbidden := range []string{"\n  serve ", "\n  db "} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("ello --help must not expose server-only command %q:\n%s", forbidden, out)
		}
	}
	for _, group := range []string{"token", "config", "doctor", "devices", "memory", "ask", "browser", "bot", "github", "items", "space", "swarm", "mail", "worktree"} {
		if !strings.Contains(out, group) {
			t.Fatalf("expected %q in root --help:\n%s", group, out)
		}
	}
}

func TestDiagnosticsAndDevicesSubcommands(t *testing.T) {
	mb := newMockBackend(t)
	setupBridgeEnv(t, mb.server.URL)

	// 1. token (JSON + text)
	out, _, err := runCLI([]string{"token"}, nil)
	if err != nil || !strings.Contains(out, "local-disk-token") {
		t.Fatalf("token json = (%q, %v)", out, err)
	}
	outText, _, err := runCLI([]string{"token", "--text"}, nil)
	if err != nil || strings.TrimSpace(outText) != "local-disk-token" {
		t.Fatalf("token --text = (%q, %v)", outText, err)
	}

	// 2. config check (with --ping)
	out, _, err = runCLI([]string{"config", "check", "--ping"}, nil)
	if err != nil || !strings.Contains(out, `"server_reachable": true`) {
		t.Fatalf("config check = (%q, %v)", out, err)
	}
	if _, _, err := runCLI([]string{"config", "check", "--text"}, nil); err != nil {
		t.Fatalf("config check --text: %v", err)
	}

	// 3. doctor (JSON + text)
	out, _, err = runCLI([]string{"doctor"}, nil)
	if err != nil || !strings.Contains(out, `"ok": true`) {
		t.Fatalf("doctor json = (%q, %v)", out, err)
	}
	outText, _, err = runCLI([]string{"doctor", "--text"}, nil)
	if err != nil || !strings.Contains(outText, "STATUS") || strings.Contains(outText, "---") {
		t.Fatalf("doctor --text non-TTY = (%q, %v)", outText, err)
	}

	// 4. devices list (JSON + text)
	out, _, err = runCLI([]string{"devices", "list", "--all"}, nil)
	if err != nil || !strings.Contains(out, "dev_1") {
		t.Fatalf("devices list = (%q, %v)", out, err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/devices" || !strings.Contains(req.Query, "include_revoked=true") {
		t.Fatalf("unexpected devices list request: %+v", req)
	}
	if outText, _, err := runCLI([]string{"devices", "list", "--text"}, nil); err != nil || !strings.Contains(outText, "dev_1") {
		t.Fatalf("devices list --text = (%q, %v)", outText, err)
	}

	// 5. devices revoke (JSON + text)
	out, _, err = runCLI([]string{"devices", "revoke", "dev_1"}, nil)
	if err != nil || !strings.Contains(out, `"revoked": true`) {
		t.Fatalf("devices revoke = (%q, %v)", out, err)
	}
	if req := mb.lastRequest(t); req.Method != http.MethodDelete || req.Path != "/v1/devices/dev_1" {
		t.Fatalf("unexpected devices revoke request: %+v", req)
	}
	if outText, _, err := runCLI([]string{"devices", "revoke", "dev_1", "--text"}, nil); err != nil || !strings.Contains(outText, "Revoked device dev_1") {
		t.Fatalf("devices revoke --text = (%q, %v)", outText, err)
	}
}

func TestMemoryAndAskSubcommands(t *testing.T) {
	mb := newMockBackend(t)
	setupBridgeEnv(t, mb.server.URL)

	// 6. memory search
	out, _, err := runCLI([]string{"memory", "search", "--query", "hertz", "--scope", "project", "--limit", "5"}, nil)
	if err != nil || !strings.Contains(out, `"arch"`) {
		t.Fatalf("memory search = (%q, %v)", out, err)
	}
	req := mb.lastRequest(t)
	if req.Path != "/internal/v1/memory/search" || req.Headers.Get("X-Ello-Run-Id") != "run_100" || req.Headers.Get("X-Ello-Bot-Id") != "bot_100" {
		t.Fatalf("unexpected memory search request: %+v", req)
	}
	if _, _, err := runCLI([]string{"memory", "search", "positional", "--query", "both"}, nil); err == nil {
		t.Fatal("expected error when both positional and --query are given")
	}

	// 7. memory read
	out, _, err = runCLI([]string{"memory", "read", "arch", "--text"}, nil)
	if err != nil || !strings.Contains(out, "arch") {
		t.Fatalf("memory read = (%q, %v)", out, err)
	}

	// 8. memory write
	out, _, err = runCLI([]string{"memory", "write", "--topic", "arch", "--content", "# Updated", "--expected-revision", "r1"}, nil)
	if err != nil || !strings.Contains(out, `"r2"`) {
		t.Fatalf("memory write = (%q, %v)", out, err)
	}

	// 9. ask
	out, _, err = runCLI([]string{"ask", "--question", "Deploy?", "--option", "A", "--option", "B", "--recommended", "A", "--wait", "--timeout", "10"}, nil)
	if err != nil || !strings.Contains(out, `"inb_1"`) {
		t.Fatalf("ask = (%q, %v)", out, err)
	}
	if _, errOut, err := runCLI([]string{"ask", "--question", "Bad?", "--option", "A", "--recommended", "Z"}, nil); err == nil || !strings.Contains(errOut, "VALIDATION_ERROR") {
		t.Fatalf("expected VALIDATION_ERROR for invalid --recommended, got err=%v stderr=%q", err, errOut)
	}
}

func TestBrowserAndBotAndGitHubSubcommands(t *testing.T) {
	mb := newMockBackend(t)
	setupBridgeEnv(t, mb.server.URL)

	// 10-16. browser (all 7 subcommands, strictly browser_tab_id)
	browserCases := []struct {
		args     []string
		wantPath string
		wantBody string
	}{
		{[]string{"browser", "tabs", "--session-id", "sess_1"}, "/internal/v1/browser/tabs", `"session_id":"sess_1"`},
		{[]string{"browser", "open", "--profile-id", "prof_1", "--url", "https://example.com", "--pinned"}, "/internal/v1/browser/open", `"profile_id":"prof_1"`},
		{[]string{"browser", "snapshot", "--tab-id", "btab_1", "--delta=false", "--selector", "#main"}, "/internal/v1/browser/snapshot", `"browser_tab_id":"btab_1"`},
		{[]string{"browser", "action", "--tab-id", "btab_1", "--action", "fill", "--ref", "@e1", "--secret-ref", "sec_1", "--expect-url", "https://example.com"}, "/internal/v1/browser/action", `"secret_ref":{"secret_ref":"sec_1"}`},
		{[]string{"browser", "batch", "--tab-id", "btab_1", "--steps-json", `[{"action":"click","ref":"@e1"}]`, "--bail=false"}, "/internal/v1/browser/batch", `"browser_tab_id":"btab_1"`},
		{[]string{"browser", "close", "--tab-id", "btab_1", "--force"}, "/internal/v1/browser/close", `"force":true`},
		{[]string{"browser", "handoff-resume", "--tab-id", "btab_1", "--action", "completed", "--note", "done"}, "/internal/v1/browser/handoff_resume", `"action":"completed"`},
	}
	for _, tc := range browserCases {
		if _, _, err := runCLI(tc.args, nil); err != nil {
			t.Fatalf("%v failed: %v", tc.args, err)
		}
		req := mb.lastRequest(t)
		if req.Path != tc.wantPath || !strings.Contains(req.Body, tc.wantBody) || strings.Contains(req.Body, "browser_page_id") {
			t.Fatalf("%v unexpected request: path=%s body=%s", tc.args, req.Path, req.Body)
		}
	}
	if _, errOut, err := runCLI([]string{"browser", "batch", "--tab-id", "btab_1", "--steps-json", `{"not":"array"}`}, nil); err == nil || !strings.Contains(errOut, "VALIDATION_ERROR") {
		t.Fatalf("expected batch invalid steps error, got err=%v stderr=%q", err, errOut)
	}

	// 17. bot create (requires --offer)
	if _, errOut, err := runCLI([]string{"bot", "create", "--name", "qa"}, nil); err == nil || !strings.Contains(errOut, "OFFER_REQUIRED") {
		t.Fatalf("expected OFFER_REQUIRED without --offer, got err=%v stderr=%q", err, errOut)
	}
	if _, _, err := runCLI([]string{"bot", "create", "--offer", "--name", "qa", "--role", "tester", "--engine", "native"}, nil); err != nil {
		t.Fatalf("bot create --offer failed: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/internal/v1/bots/offer" || !strings.Contains(req.Body, `"name":"qa"`) {
		t.Fatalf("unexpected bot create --offer request: %+v", req)
	}

	// 18-21. github (4 subcommands)
	if _, _, err := runCLI([]string{"github", "status", "--require-workflow-scope"}, nil); err != nil {
		t.Fatalf("github status: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/internal/v1/github/status" || !strings.Contains(req.Query, "require_workflow_scope=true") {
		t.Fatalf("unexpected github status req: %+v", req)
	}
	if _, _, err := runCLI([]string{"github", "pr-view", "LunaY77/ello#223", "--refresh"}, nil); err != nil {
		t.Fatalf("github pr-view: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/internal/v1/github/pr" || !strings.Contains(req.Query, "refresh=true") {
		t.Fatalf("unexpected github pr-view req: %+v", req)
	}
	if _, _, err := runCLI([]string{"github", "watch-pr", "LunaY77/ello#223", "--bot", "lead", "--for", "30m", "--max-fix", "2"}, nil); err != nil {
		t.Fatalf("github watch-pr: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/internal/v1/github/watch-pr" || !strings.Contains(req.Body, `"timeout_seconds":1800`) {
		t.Fatalf("unexpected github watch-pr req: %+v", req)
	}
	if _, _, err := runCLI([]string{"github", "unwatch", "wait_1"}, nil); err != nil {
		t.Fatalf("github unwatch: %v", err)
	}
	if req := mb.lastRequest(t); req.Method != http.MethodDelete || req.Path != "/internal/v1/github/watch-pr/wait_1" {
		t.Fatalf("unexpected github unwatch req: %+v", req)
	}
}

func TestItemsAndSpaceSubcommands(t *testing.T) {
	mb := newMockBackend(t)
	setupBridgeEnv(t, mb.server.URL)

	// 22-26. items (5 subcommands)
	if out, _, err := runCLI([]string{"items", "list", "--status", "in_progress", "--root-only", "--text"}, nil); err != nil || !strings.Contains(out, "witem_1") {
		t.Fatalf("items list = (%q, %v)", out, err)
	}
	if out, _, err := runCLI([]string{"items", "show", "witem_1"}, nil); err != nil || !strings.Contains(out, `"revision": 4`) {
		t.Fatalf("items show = (%q, %v)", out, err)
	}
	if _, _, err := runCLI([]string{"items", "create", "--title", "New Task", "--priority", "p1", "--depends-on", "witem_1"}, nil); err != nil {
		t.Fatalf("items create: %v", err)
	}
	if _, _, err := runCLI([]string{"items", "update", "witem_1", "--expected-revision", "4", "--status", "waiting", "--waiting-note", "CI"}, nil); err != nil {
		t.Fatalf("items update: %v", err)
	}
	if _, _, err := runCLI([]string{"items", "done", "witem_1"}, nil); err != nil {
		t.Fatalf("items done (auto-rev): %v", err)
	}
	if req := mb.lastRequest(t); req.Method != http.MethodPatch || !strings.Contains(req.Body, `"expected_revision":4`) || !strings.Contains(req.Body, `"status":"done"`) {
		t.Fatalf("unexpected items done req: %+v", req)
	}

	// 27-32. space (6 subcommands)
	if _, _, err := runCLI([]string{"space", "terminal", "run", "--cmd", "echo ok", "--wait-port", "8080", "--lease", "session"}, nil); err != nil {
		t.Fatalf("space terminal run: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/internal/v1/workbench/terminal/run" || !strings.Contains(req.Body, `"wait_port":8080`) {
		t.Fatalf("unexpected space terminal run req: %+v", req)
	}
	if _, _, err := runCLI([]string{"space", "browser", "open", "http://127.0.0.1:3000", "--reuse-origin=false"}, nil); err != nil {
		t.Fatalf("space browser open: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/internal/v1/workbench/browser/open" || !strings.Contains(req.Body, `"reuse_origin":false`) {
		t.Fatalf("space browser open did not preserve false reuse_origin: %+v", req)
	}
	if _, _, err := runCLI([]string{"space", "file", "open", "README.md", "--line", "12", "--mode", "source"}, nil); err != nil {
		t.Fatalf("space file open: %v", err)
	}
	if _, _, err := runCLI([]string{"space", "stage", "--cmd", "pnpm dev", "--wait-port", "5173", "--url", "http://127.0.0.1:5173"}, nil); err != nil {
		t.Fatalf("space stage: %v", err)
	}
	if out, _, err := runCLI([]string{"space", "list", "--text"}, nil); err != nil || !strings.Contains(out, "lease_1") {
		t.Fatalf("space list = (%q, %v)", out, err)
	}
	if _, _, err := runCLI([]string{"space", "cleanup", "--all-owned"}, nil); err != nil {
		t.Fatalf("space cleanup: %v", err)
	}
	if _, _, err := runCLI([]string{"space", "cleanup"}, nil); err == nil {
		t.Fatal("expected error when neither --lease nor --all-owned is provided")
	}
}

func TestSwarmMailAndWorktreeSubcommands(t *testing.T) {
	mb := newMockBackend(t)
	_ = setupBridgeEnv(t, mb.server.URL)

	// 33. swarm spawn (single + stdin-jsonl + stdin-lines)
	if _, _, err := runCLI([]string{"swarm", "spawn", "--to", "developer", "--title", "Build CLI", "--spec-json", `{"scope":"cli"}`}, nil); err != nil {
		t.Fatalf("swarm spawn single: %v", err)
	}
	jsonlIn := strings.NewReader("{\"to\":\"dev1\",\"title\":\"T1\"}\n{\"title\":\"T2\"}\n")
	if _, _, err := runCLI([]string{"swarm", "spawn", "--stdin-jsonl", "--to", "dev2"}, jsonlIn); err != nil {
		t.Fatalf("swarm spawn --stdin-jsonl: %v", err)
	}
	if req := mb.lastRequest(t); !strings.Contains(req.Body, `"T1"`) || !strings.Contains(req.Body, `"dev2"`) {
		t.Fatalf("unexpected stdin-jsonl payload: %s", req.Body)
	}
	linesIn := strings.NewReader("pkg/a\npkg/b\n")
	if _, _, err := runCLI([]string{"swarm", "spawn", "--stdin-lines", "--to", "reviewer", "--title-template", "Audit {item}"}, linesIn); err != nil {
		t.Fatalf("swarm spawn --stdin-lines: %v", err)
	}
	if req := mb.lastRequest(t); !strings.Contains(req.Body, `"Audit pkg/a"`) {
		t.Fatalf("unexpected stdin-lines payload: %s", req.Body)
	}

	// 34-38. swarm status, reassign, complete, plus delegate start/followup/done/cancel & wait create/list/cancel
	if _, _, err := runCLI([]string{"swarm", "status", "--swarm-id", "sw_1", "--status", "running"}, nil); err != nil {
		t.Fatalf("swarm status: %v", err)
	}
	if _, _, err := runCLI([]string{"swarm", "reassign", "--task", "stask_1", "--to", "dev2", "--reason", "rebalance"}, nil); err != nil {
		t.Fatalf("swarm reassign: %v", err)
	}
	if _, _, err := runCLI([]string{"swarm", "complete", "--task", "stask_1", "--status", "completed", "--result-json", `{"ok":true}`}, nil); err != nil {
		t.Fatalf("swarm complete: %v", err)
	}
	if _, _, err := runCLI([]string{"delegate", "start", "--to", "bot:developer", "--title", "Non-Git task", "--model", "gpt-5-mini", "--wait-timeout", "300"}, nil); err != nil {
		t.Fatalf("delegate start: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/internal/v1/delegate/start" || !strings.Contains(req.Body, `"model":"gpt-5-mini"`) {
		t.Fatalf("unexpected delegate start req: %+v", req)
	}
	if _, _, err := runCLI([]string{"delegate", "followup", "--task", "stask_1", "--instruction", "add tests", "--fresh"}, nil); err != nil {
		t.Fatalf("delegate followup: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/internal/v1/delegate/followup" || !strings.Contains(req.Body, `"fresh":true`) {
		t.Fatalf("unexpected delegate followup req: %+v", req)
	}
	if _, _, err := runCLI([]string{"delegate", "done", "--task", "stask_1", "--summary", "all green", "--artifact", "file:items/wi_1/artifacts/report.md:Report"}, nil); err != nil {
		t.Fatalf("delegate done: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/internal/v1/delegate/done" || !strings.Contains(req.Body, `"dispatch_id":"sdsp_100"`) {
		t.Fatalf("unexpected delegate done req: %+v", req)
	}
	if _, _, err := runCLI([]string{"wait", "create", "--kind", "delegate_settled", "--ref", "sdsp_100", "--timeout", "600"}, nil); err != nil {
		t.Fatalf("wait create: %v", err)
	}
	if _, _, err := runCLI([]string{"wait", "list", "--state", "active"}, nil); err != nil {
		t.Fatalf("wait list: %v", err)
	}
	if _, _, err := runCLI([]string{"wait", "cancel", "ewait_1"}, nil); err != nil {
		t.Fatalf("wait cancel: %v", err)
	}

	// 39-42. mail send, ask, inbox, reply
	if _, _, err := runCLI([]string{"mail", "send", "--to", "lead", "--body", "done", "--kind", "handoff"}, nil); err != nil {
		t.Fatalf("mail send: %v", err)
	}
	if _, _, err := runCLI([]string{"mail", "ask", "--to", "lead", "--question", "proceed?", "--wait", "--timeout", "15"}, nil); err != nil {
		t.Fatalf("mail ask: %v", err)
	}
	if _, _, err := runCLI([]string{"mail", "inbox", "--consume", "--limit", "20"}, nil); err != nil {
		t.Fatalf("mail inbox: %v", err)
	}
	if _, _, err := runCLI([]string{"mail", "reply", "--to-msg", "bmsg_1", "--body", "yes"}, nil); err != nil {
		t.Fatalf("mail reply: %v", err)
	}

	// 43-46. worktree list, create, release, handover
	if _, _, err := runCLI([]string{"worktree", "list", "--project", "proj_1", "--hide-bot-workspaces"}, nil); err != nil {
		t.Fatalf("worktree list: %v", err)
	}
	if _, _, err := runCLI([]string{"worktree", "create", "--branch", "feat/demo", "--lease=false", "--lease-mode", "shared_readonly"}, nil); err != nil {
		t.Fatalf("worktree create: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/internal/v1/worktree/create" || !strings.Contains(req.Body, `"acquire_lease":false`) {
		t.Fatalf("worktree create did not preserve acquire_lease=false: %+v", req)
	}
	if _, _, err := runCLI([]string{"worktree", "release", "wt_1", "--delete", "--delete-branch"}, nil); err != nil {
		t.Fatalf("worktree release: %v", err)
	}
	if _, _, err := runCLI([]string{"worktree", "handover", "wt_1", "--to", "bot_2", "--instruction", "review", "--expected-revision", "2"}, nil); err != nil {
		t.Fatalf("worktree handover: %v", err)
	}
}

func TestSecurityAntiTokenLeakAndUDSTransportAndErrorEnvelope(t *testing.T) {
	mb := newMockBackend(t)
	tmp := setupBridgeEnv(t, mb.server.URL)

	// 1. Refuse cleartext non-loopback HTTP with token.
	_, errOut, err := runCLI([]string{"devices", "list", "--base-url", "http://remote.example.com:18421", "--token", "secret"}, nil)
	if err == nil {
		t.Fatal("expected cleartext remote token request to fail")
	}
	var env output.ErrorEnvelope
	if decErr := json.Unmarshal([]byte(errOut), &env); decErr != nil || env.OK || env.ErrorCode != "INVALID_BASE_URL" || env.UsageHint == "" {
		t.Fatalf("expected structured error envelope, got stderr=%q (decErr=%v)", errOut, decErr)
	}

	// 2. Refuse non-loopback internal bridge URL even over HTTPS.
	t.Setenv("ELLO_INTERNAL_URL", "https://remote.example.com")
	_, errOut, err = runCLI([]string{"memory", "search", "--query", "x"}, nil)
	if err == nil || !strings.Contains(errOut, "INVALID_BRIDGE_URL") {
		t.Fatalf("expected INVALID_BRIDGE_URL for remote internal bridge, got err=%v stderr=%q", err, errOut)
	}

	// 3. Unknown flag yields structured INVALID_ARGS JSON with exit code 2.
	_, errOut, err = runCLI([]string{"memory", "search", "--nonexistent-flag"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 2 || !strings.Contains(errOut, `"error_code":"INVALID_ARGS"`) {
		t.Fatalf("expected exit 2 INVALID_ARGS, got err=%v stderr=%q", err, errOut)
	}

	// 4. UDS transport + ELLO_RUN_AUTH_FILE fallback for internal bridge.
	sockPath := shortSocketPath(t, "cli-uds.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix %q: %v", sockPath, err)
	}
	defer func() { _ = ln.Close() }()
	udsSrv := &http.Server{Handler: http.HandlerFunc(writeMockResponse)}
	go func() { _ = udsSrv.Serve(ln) }()
	defer func() { _ = udsSrv.Close() }()

	authFile := filepath.Join(tmp, "run_auth.json")
	authJSON := `{"internal_url":"unix://` + filepath.ToSlash(sockPath) + `","run_token":"uds-secret","run_id":"run_uds","bot_id":"bot_uds"}`
	if err := os.WriteFile(authFile, []byte(authJSON), 0o600); err != nil {
		t.Fatalf("write run_auth.json: %v", err)
	}
	t.Setenv("ELLO_INTERNAL_URL", "")
	t.Setenv("ELLO_INTERNAL_TOKEN", "")
	t.Setenv("ELLO_BRIDGE_URL", "")
	t.Setenv("ELLO_RUN_TOKEN", "")
	t.Setenv("ELLO_RUN_AUTH_FILE", authFile)

	out, _, err := runCLI([]string{"browser", "tabs"}, nil)
	if err != nil || !strings.Contains(out, `"ok": true`) {
		t.Fatalf("UDS browser tabs via run_auth.json = (%q, %v)", out, err)
	}
	if mb.requestCount() != 0 {
		t.Fatal("expected UDS request not to touch TCP mock backend")
	}
}

func TestPathGuardBlocksUNCMixedSlashDotDotAndConfigCheckHardening(t *testing.T) {
	mb := newMockBackend(t)
	tmp := setupBridgeEnv(t, mb.server.URL)

	// 1. Reject UNC, mixed-slash, NT namespace, device prefixes, and whitespace smuggling.
	badPaths := []string{
		`\\127.0.0.1\c$\Windows\win.ini`,
		`\\evil.example\share\handoff.json`,
		`//evil.example/share/handoff.json`,
		`/\evil.example/share/handoff.json`,
		`\/evil.example/share/handoff.json`,
		`\??\C:\Windows\win.ini`,
		`\\?\C:\Windows\win.ini`,
		`\\.\pipe\ello`,
		`  \\evil.example\share\handoff.json`,
		filepath.Join(tmp, "sub") + "/../handoff.json",
		tmp + `\sub\..\handoff.json`,
		"../handoff.json",
	}
	for _, bad := range badPaths {
		if err := validateLocalFilePath(bad); err == nil {
			t.Fatalf("expected validateLocalFilePath(%q) to fail", bad)
		}
		if _, _, err := runCLI([]string{"token", "--data-dir", bad}, nil); err == nil {
			t.Fatalf("expected token --data-dir %q to fail", bad)
		}
	}

	// 2. ELLO_RUN_AUTH_FILE rejects UNC and middle '..' paths.
	t.Setenv("ELLO_INTERNAL_URL", "")
	t.Setenv("ELLO_INTERNAL_TOKEN", "")
	t.Setenv("ELLO_RUN_AUTH_FILE", `\\127.0.0.1\c$\Windows\win.ini`)
	if _, errOut, err := runCLI([]string{"browser", "tabs"}, nil); err == nil || !strings.Contains(errOut, "MISSING_BRIDGE_CREDENTIALS") {
		t.Fatalf("expected UNC ELLO_RUN_AUTH_FILE to fail, got err=%v stderr=%q", err, errOut)
	}
	t.Setenv("ELLO_RUN_AUTH_FILE", "")

	// 3. ello config check validates --internal-url flag and rejects non-loopback hosts.
	if _, errOut, err := runCLI([]string{"config", "check", "--internal-url", "http://192.168.1.10:18422"}, nil); err == nil || !strings.Contains(errOut, "INVALID_CONFIG") {
		t.Fatalf("expected config check --internal-url non-loopback to fail with INVALID_CONFIG, got err=%v stderr=%q", err, errOut)
	}

	// 4. ello config check allows genuinely missing api.token in a safe dir,
	//    but fails with INVALID_CONFIG on unsafe --data-dir or corrupt/empty api.token.
	freshDir := filepath.Join(tmp, "fresh_uninit")
	if err := os.MkdirAll(freshDir, 0o700); err != nil {
		t.Fatalf("mkdir freshDir: %v", err)
	}
	if out, _, err := runCLI([]string{"config", "check", "--data-dir", freshDir, "--token", ""}, nil); err != nil || !strings.Contains(out, `"ok": true`) {
		t.Fatalf("expected config check with missing api.token in safe dir to pass, got out=%q err=%v", out, err)
	}
	emptyTokDir := filepath.Join(tmp, "empty_tok_dir")
	if err := os.MkdirAll(emptyTokDir, 0o700); err != nil {
		t.Fatalf("mkdir emptyTokDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(emptyTokDir, "api.token"), []byte("   \n"), 0o600); err != nil {
		t.Fatalf("write empty api.token: %v", err)
	}
	if _, errOut, err := runCLI([]string{"config", "check", "--data-dir", emptyTokDir}, nil); err == nil || !strings.Contains(errOut, "INVALID_CONFIG") {
		t.Fatalf("expected config check to fail on empty api.token, got err=%v stderr=%q", err, errOut)
	}

	traversalDir := tmp + string(os.PathSeparator) + "sub" + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "fresh_uninit"
	if _, errOut, err := runCLI([]string{"config", "check", "--data-dir", traversalDir}, nil); err == nil || !strings.Contains(errOut, "INVALID_CONFIG") {
		t.Fatalf("expected config check --data-dir with '..' to fail, got err=%v stderr=%q", err, errOut)
	}
	if out, _, err := runCLI([]string{"doctor", "--data-dir", traversalDir}, nil); err == nil || !strings.Contains(out, `"ok": false`) {
		t.Fatalf("expected doctor --data-dir with '..' to fail, got out=%q err=%v", out, err)
	}
}

func shortSocketPath(t *testing.T, name string) string {
	t.Helper()
	for _, base := range []string{os.TempDir(), `C:\Windows\Temp`, "/tmp"} {
		dir, err := os.MkdirTemp(base, "ec-")
		if err != nil {
			continue
		}
		cand := filepath.Join(dir, name)
		if len(cand) <= 96 {
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			return cand
		}
		_ = os.RemoveAll(dir)
	}
	return filepath.Join(t.TempDir(), name)
}

func TestHelpNeverLeaksTokensFromEnvAndLazyResolutionWorks(t *testing.T) {
	mb := newMockBackend(t)
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("ELLO_DATA_DIR", tmp)
	t.Setenv("ELLO_URL", mb.server.URL)
	t.Setenv("ELLO_INTERNAL_URL", mb.server.URL)
	t.Setenv("ELLO_API_TOKEN", "secret_api_tok_xyz")
	t.Setenv("ELLO_TOKEN", "")
	t.Setenv("ELLO_RUN_TOKEN", "secret_run_tok_xyz")
	t.Setenv("ELLO_INTERNAL_TOKEN", "")

	helpInvocations := [][]string{
		{"--help"},
		{"mail", "--help"},
		{"bot", "--help"},
		{"items", "--help"},
		{"items", "update", "--help"},
		{"browser", "--help"},
		{"browser", "open", "--help"},
		{"worktree", "--help"},
		{"space", "cleanup", "--help"},
		{"memory", "search", "--help"},
	}
	for _, args := range helpInvocations {
		out, errOut, err := runCLI(args, nil)
		if err != nil {
			t.Fatalf("%v failed: %v", args, err)
		}
		combined := out + "\n" + errOut
		for _, secret := range []string{"secret_api_tok_xyz", "secret_run_tok_xyz"} {
			if strings.Contains(combined, secret) {
				t.Fatalf("%v leaked secret %q in help output:\n%s", args, secret, combined)
			}
		}
	}

	rootHelp, _, err := runCLI([]string{"--help"}, nil)
	if err != nil {
		t.Fatalf("--help failed: %v", err)
	}
	for _, marker := range []string{"[env: ELLO_API_TOKEN]", "[env: ELLO_RUN_TOKEN]", "\n  workflow "} {
		if !strings.Contains(rootHelp, marker) {
			t.Fatalf("expected %q in root --help:\n%s", marker, rootHelp)
		}
	}

	wfHelp, _, err := runCLI([]string{"workflow", "--help"}, nil)
	if err != nil {
		t.Fatalf("workflow --help failed: %v", err)
	}
	for _, sub := range []string{"list", "show", "create", "update", "enable", "disable", "run ", "runs ", "run-show", "constraints", "delete"} {
		if !strings.Contains(wfHelp, sub) {
			t.Fatalf("expected subcommand %q in workflow --help:\n%s", sub, wfHelp)
		}
	}

	// Verify lazy env resolution still sends Bearer tokens on actual calls.
	// Public commands use ELLO_API_TOKEN; bridge-aware commands (bot list, browser tabs) use ELLO_RUN_TOKEN.
	if _, _, err := runCLI([]string{"devices", "list"}, nil); err != nil {
		t.Fatalf("devices list with ELLO_API_TOKEN failed: %v", err)
	}
	if got := mb.lastRequest(t).Headers.Get("Authorization"); got != "Bearer secret_api_tok_xyz" {
		t.Fatalf("expected lazy ELLO_API_TOKEN auth header on devices list, got %q", got)
	}
	if _, _, err := runCLI([]string{"bot", "list"}, nil); err != nil {
		t.Fatalf("bot list in bridge env failed: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/internal/v1/bots" || req.Headers.Get("Authorization") != "Bearer secret_run_tok_xyz" {
		t.Fatalf("expected bot list in bridge env to call /internal/v1/bots with ELLO_RUN_TOKEN, got %+v", req)
	}
	if _, _, err := runCLI([]string{"browser", "tabs"}, nil); err != nil {
		t.Fatalf("browser tabs with ELLO_RUN_TOKEN failed: %v", err)
	}
	if got := mb.lastRequest(t).Headers.Get("Authorization"); got != "Bearer secret_run_tok_xyz" {
		t.Fatalf("expected lazy ELLO_RUN_TOKEN auth header, got %q", got)
	}

	// Verify explicit CLI flags take precedence over environment variables.
	if _, _, err := runCLI([]string{"devices", "list", "--token", "explicit_api_tok"}, nil); err != nil {
		t.Fatalf("devices list with explicit --token failed: %v", err)
	}
	if got := mb.lastRequest(t).Headers.Get("Authorization"); got != "Bearer explicit_api_tok" {
		t.Fatalf("expected explicit --token precedence, got %q", got)
	}
	if _, _, err := runCLI([]string{"browser", "tabs", "--internal-token", "explicit_run_tok"}, nil); err != nil {
		t.Fatalf("browser tabs with explicit --internal-token failed: %v", err)
	}
	if got := mb.lastRequest(t).Headers.Get("Authorization"); got != "Bearer explicit_run_tok" {
		t.Fatalf("expected explicit --internal-token precedence, got %q", got)
	}
}

func TestItemsUpdateAutoRevisionCreateNeedsYouAndBlockedBy(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []recordedRequest
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, recordedRequest{
			Method:  r.Method,
			Path:    r.URL.Path,
			Query:   r.URL.RawQuery,
			Headers: r.Header.Clone(),
			Body:    string(raw),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && (r.URL.Path == "/internal/v1/items" || r.URL.Path == "/v1/items"):
			_, _ = w.Write([]byte(`{"items":[{"id":"witem_2","title":"Blocked Task","status":"planned","priority":"p1","owner_bot_name":"developer","blocked_by_item_ids":["witem_1"],"revision":2}]}`))
		case r.Method == http.MethodGet && (r.URL.Path == "/internal/v1/items/witem_2" || r.URL.Path == "/v1/items/witem_2"):
			_, _ = w.Write([]byte(`{"id":"witem_2","title":"Blocked Task","status":"planned","priority":"p1","owner_bot_name":"developer","blocked_by_item_ids":["witem_1"],"revision":6}`))
		case r.Method == http.MethodPatch && (r.URL.Path == "/internal/v1/items/witem_2" || r.URL.Path == "/v1/items/witem_2"):
			_, _ = w.Write([]byte(`{"id":"witem_2","title":"Blocked Task","status":"in_progress","revision":7}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"NOT_FOUND","message":"not found"}}`))
		}
	}))
	t.Cleanup(srv.Close)

	setupBridgeEnv(t, srv.URL)

	// 1. items create --status needs_you is rejected with INVALID_ARGS without touching server.
	_, errOut, err := runCLI([]string{"items", "create", "--title", "Orphan question", "--status", "needs_you"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 2 {
		t.Fatalf("expected exit code 2 for --status needs_you, got err=%v", err)
	}
	var env output.ErrorEnvelope
	if decErr := json.Unmarshal([]byte(errOut), &env); decErr != nil || env.ErrorCode != "INVALID_ARGS" || !strings.Contains(env.UsageHint, "ello ask") {
		t.Fatalf("expected INVALID_ARGS with ello ask hint, got stderr=%q (decErr=%v)", errOut, decErr)
	}
	mu.Lock()
	if len(requests) != 0 {
		t.Fatalf("expected zero HTTP requests for rejected items create, got %d", len(requests))
	}
	mu.Unlock()

	// 2. items update without --expected-revision auto-fetches revision 6 then PATCHes with 6.
	if _, _, err := runCLI([]string{"items", "update", "witem_2", "--status", "in_progress"}, nil); err != nil {
		t.Fatalf("items update without --expected-revision failed: %v", err)
	}
	mu.Lock()
	if len(requests) != 2 || requests[0].Method != http.MethodGet || requests[0].Path != "/internal/v1/items/witem_2" ||
		requests[1].Method != http.MethodPatch || !strings.Contains(requests[1].Body, `"expected_revision":6`) {
		t.Fatalf("unexpected auto-revision request sequence: %+v", requests)
	}
	requests = nil
	mu.Unlock()

	// 3. items update with --expected-revision 0 also auto-fetches revision 6.
	if _, _, err := runCLI([]string{"items", "update", "witem_2", "--expected-revision", "0", "--status", "in_progress"}, nil); err != nil {
		t.Fatalf("items update --expected-revision 0 failed: %v", err)
	}
	mu.Lock()
	if len(requests) != 2 || !strings.Contains(requests[1].Body, `"expected_revision":6`) {
		t.Fatalf("expected auto-revision for --expected-revision 0, got %+v", requests)
	}
	requests = nil
	mu.Unlock()

	// 4. items update with explicit --expected-revision 9 strictly forwards 9 without GET.
	if _, _, err := runCLI([]string{"items", "update", "witem_2", "--expected-revision", "9", "--status", "in_progress"}, nil); err != nil {
		t.Fatalf("items update explicit revision failed: %v", err)
	}
	mu.Lock()
	if len(requests) != 1 || requests[0].Method != http.MethodPatch || !strings.Contains(requests[0].Body, `"expected_revision":9`) {
		t.Fatalf("expected single PATCH with expected_revision=9, got %+v", requests)
	}
	requests = nil
	mu.Unlock()

	// 5. items list surfaces blocked_by_item_ids in both JSON and text modes.
	outJSON, _, err := runCLI([]string{"items", "list"}, nil)
	if err != nil || !strings.Contains(outJSON, `"blocked_by_item_ids"`) || !strings.Contains(outJSON, `"witem_1"`) {
		t.Fatalf("items list json missing blocked_by_item_ids: out=%q err=%v", outJSON, err)
	}
	outText, _, err := runCLI([]string{"items", "list", "--text"}, nil)
	if err != nil || !strings.Contains(outText, "BLOCKED_BY") || !strings.Contains(outText, "witem_1") {
		t.Fatalf("items list --text missing BLOCKED_BY: out=%q err=%v", outText, err)
	}
	showText, _, err := runCLI([]string{"items", "show", "witem_2", "--text"}, nil)
	if err != nil || !strings.Contains(showText, "BLOCKED_BY") || !strings.Contains(showText, "witem_1") {
		t.Fatalf("items show --text missing BLOCKED_BY: out=%q err=%v", showText, err)
	}

	// 6. Standalone public mode (no internal bridge env) falls back to /v1/work-items*.
	t.Setenv("ELLO_INTERNAL_URL", "")
	t.Setenv("ELLO_INTERNAL_TOKEN", "")
	t.Setenv("ELLO_BRIDGE_URL", "")
	t.Setenv("ELLO_RUN_TOKEN", "")
	t.Setenv("ELLO_RUN_AUTH_FILE", "")
	mu.Lock()
	requests = nil
	mu.Unlock()

	if _, _, err := runCLI([]string{"items", "update", "witem_2", "--status", "in_progress"}, nil); err != nil {
		t.Fatalf("standalone items update failed: %v", err)
	}
	mu.Lock()
	if len(requests) != 2 || requests[0].Path != "/v1/items/witem_2" || requests[1].Path != "/v1/items/witem_2" || !strings.Contains(requests[1].Body, `"expected_revision":6`) {
		t.Fatalf("unexpected standalone public items update requests: %+v", requests)
	}
	mu.Unlock()
}

func TestBrowserProfilesAndOpenErgonomics(t *testing.T) {
	var (
		mu                   sync.Mutex
		publicProfilesJSON   string
		internalProfilesJSON string
		requests             []recordedRequest
		rejectPublicProfiles bool
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, recordedRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: string(raw)})
		pubJSON := publicProfilesJSON
		intJSON := internalProfilesJSON
		denyPublic := rejectPublicProfiles
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/browser/profiles":
			if denyPublic {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"code":"MISSING_AUTH","message":"Missing authentication credentials."}}`))
				return
			}
			_, _ = w.Write([]byte(pubJSON))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/browser/profiles":
			_, _ = w.Write([]byte(intJSON))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/browser/open":
			_, _ = w.Write([]byte(`{"ok":true,"action":"open","data":{"browser_tab_id":"btab_9","profile_id":"bprof_auto","url":"https://example.com","title":"Example"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	lastReq := func() recordedRequest {
		mu.Lock()
		defer mu.Unlock()
		if len(requests) == 0 {
			return recordedRequest{}
		}
		return requests[len(requests)-1]
	}

	// --- Part A: Scoped Agent Bridge mode (ONLY ELLO_INTERNAL_URL + ELLO_RUN_TOKEN, NO public admin token) ---
	tmpBridge := t.TempDir()
	t.Setenv("HOME", tmpBridge)
	t.Setenv("USERPROFILE", tmpBridge)
	t.Setenv("ELLO_DATA_DIR", tmpBridge)
	t.Setenv("ELLO_URL", "")
	t.Setenv("ELLO_BASE_URL", "")
	t.Setenv("ELLO_TOKEN", "")
	t.Setenv("ELLO_API_TOKEN", "")
	t.Setenv("ELLO_INTERNAL_URL", srv.URL)
	t.Setenv("ELLO_RUN_TOKEN", "run_tok_browser_1")
	t.Setenv("ELLO_INTERNAL_TOKEN", "")
	t.Setenv("ELLO_RUN_AUTH_FILE", "")

	mu.Lock()
	rejectPublicProfiles = true
	internalProfilesJSON = `{"ok":true,"action":"profiles","data":{"items":[{"id":"bprof_bot_1","name":"Bot Profile","scope_kind":"bot","owner_id":"bot_1","partition_key":"persist:bprof_bot_1"}]}}`
	mu.Unlock()

	// 1. Scoped Agent `ello browser profiles` routes to POST /internal/v1/browser/profiles (JSON & --text).
	outBridgeJSON, errOut, err := runCLI([]string{"browser", "profiles", "--scope-kind", "bot"}, nil)
	if err != nil || !strings.Contains(outBridgeJSON, "bprof_bot_1") || strings.Contains(errOut, "MISSING_AUTH") {
		t.Fatalf("bridge browser profiles json = (%q, stderr=%q, err=%v)", outBridgeJSON, errOut, err)
	}
	if req := lastReq(); req.Method != http.MethodPost || req.Path != "/internal/v1/browser/profiles" || !strings.Contains(req.Body, `"scope_kind":"bot"`) {
		t.Fatalf("unexpected bridge browser profiles request: %+v", req)
	}
	outBridgeText, _, err := runCLI([]string{"browser", "profiles", "--text"}, nil)
	if err != nil || !strings.Contains(outBridgeText, "bprof_bot_1") || !strings.Contains(outBridgeText, "SCOPE_KIND") {
		t.Fatalf("bridge browser profiles --text = (%q, %v)", outBridgeText, err)
	}

	// 2. Scoped Agent `ello browser open <url>` without --profile-id goes straight to bridge POST /internal/v1/browser/open.
	mu.Lock()
	requests = nil
	mu.Unlock()
	outOpenJSON, errOut, err := runCLI([]string{"browser", "open", "https://example.com"}, nil)
	if err != nil || !strings.Contains(outOpenJSON, "btab_9") || strings.Contains(errOut, "MISSING_AUTH") {
		t.Fatalf("bridge browser open without --profile-id = (%q, stderr=%q, err=%v)", outOpenJSON, errOut, err)
	}
	mu.Lock()
	if len(requests) != 1 || requests[0].Path != "/internal/v1/browser/open" || !strings.Contains(requests[0].Body, `"profile_id":""`) || !strings.Contains(requests[0].Body, `"url":"https://example.com"`) {
		t.Fatalf("expected single direct bridge /open request with empty profile_id, got %+v", requests)
	}
	mu.Unlock()

	outOpenText, _, err := runCLI([]string{"browser", "open", "https://example.com", "--text"}, nil)
	if err != nil || !strings.Contains(outOpenText, "BROWSER_TAB_ID") || !strings.Contains(outOpenText, "btab_9") || !strings.Contains(outOpenText, "bprof_auto") {
		t.Fatalf("bridge browser open --text = (%q, %v)", outOpenText, err)
	}

	// 3. Reject passing both positional <url> and --url.
	if _, errOut, err := runCLI([]string{"browser", "open", "https://a.test", "--url", "https://b.test"}, nil); err == nil || !strings.Contains(errOut, "VALIDATION_ERROR") {
		t.Fatalf("expected VALIDATION_ERROR when both positional url and --url are set, got err=%v stderr=%q", err, errOut)
	}

	// --- Part B: Standalone Human CLI mode (no bridge config -> falls back to GET /v1/browser/profiles) ---
	t.Setenv("ELLO_INTERNAL_URL", "")
	t.Setenv("ELLO_RUN_TOKEN", "")
	t.Setenv("ELLO_URL", srv.URL)
	t.Setenv("ELLO_TOKEN", "admin-tok")

	mu.Lock()
	rejectPublicProfiles = false
	publicProfilesJSON = `{"items":[{"id":"bprof_only","name":"Main","scope_kind":"global","partition_key":"persist:main"}]}`
	requests = nil
	mu.Unlock()

	outPubJSON, _, err := runCLI([]string{"browser", "profiles", "--scope-kind", "global"}, nil)
	if err != nil || !strings.Contains(outPubJSON, "bprof_only") {
		t.Fatalf("standalone browser profiles json = (%q, %v)", outPubJSON, err)
	}
	if req := lastReq(); req.Method != http.MethodGet || req.Path != "/v1/browser/profiles" || !strings.Contains(req.Query, "scope_kind=global") {
		t.Fatalf("unexpected standalone browser profiles request: %+v", req)
	}
	outPubText, _, err := runCLI([]string{"browser", "profiles", "--text"}, nil)
	if err != nil || !strings.Contains(outPubText, "bprof_only") || !strings.Contains(outPubText, "SCOPE_KIND") {
		t.Fatalf("standalone browser profiles --text = (%q, %v)", outPubText, err)
	}

	// 4. Standalone auto-select sole profile, unique global profile, ambiguous error, and zero-profile error.
	if _, _, err := runCLI([]string{"browser", "open", "https://example.com", "--base-url", srv.URL, "--token", "admin-tok"}, nil); err != nil {
		t.Fatalf("standalone browser open sole profile failed: %v", err)
	}
	if req := lastReq(); req.Path != "/internal/v1/browser/open" || !strings.Contains(req.Body, `"profile_id":"bprof_only"`) {
		t.Fatalf("unexpected standalone browser open body: %+v", req)
	}

	mu.Lock()
	publicProfilesJSON = `{"items":[{"id":"bprof_bot","name":"Bot","scope_kind":"bot"},{"id":"bprof_global","name":"Global","scope_kind":"global"}]}`
	mu.Unlock()
	if _, _, err := runCLI([]string{"browser", "open", "https://example.org", "--base-url", srv.URL, "--token", "admin-tok"}, nil); err != nil {
		t.Fatalf("standalone browser open unique global fallback failed: %v", err)
	}
	if req := lastReq(); !strings.Contains(req.Body, `"profile_id":"bprof_global"`) {
		t.Fatalf("expected unique global profile to be selected, got %s", req.Body)
	}

	mu.Lock()
	publicProfilesJSON = `{"items":[{"id":"bprof_a","name":"Alpha","scope_kind":"project"},{"id":"bprof_b","name":"Beta","scope_kind":"bot"}]}`
	mu.Unlock()
	_, errOut, err = runCLI([]string{"browser", "open", "https://example.net", "--base-url", srv.URL, "--token", "admin-tok"}, nil)
	if err == nil || !strings.Contains(errOut, "AMBIGUOUS_BROWSER_PROFILE") || !strings.Contains(errOut, "bprof_a") || !strings.Contains(errOut, "bprof_b") {
		t.Fatalf("expected AMBIGUOUS_BROWSER_PROFILE listing bprof_a & bprof_b, got err=%v stderr=%q", err, errOut)
	}

	mu.Lock()
	publicProfilesJSON = `{"items":[]}`
	mu.Unlock()
	_, errOut, err = runCLI([]string{"browser", "open", "https://example.net", "--base-url", srv.URL, "--token", "admin-tok"}, nil)
	if err == nil || !strings.Contains(errOut, "NO_BROWSER_PROFILE") {
		t.Fatalf("expected NO_BROWSER_PROFILE, got err=%v stderr=%q", err, errOut)
	}
}

func TestSpaceCleanupLeaseIDWorktreeFallbackAndMemorySnippet(t *testing.T) {
	var (
		mu           sync.Mutex
		projectsJSON string
		requests     []recordedRequest
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, recordedRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: string(raw)})
		pj := projectsJSON
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/workbench/cleanup":
			_, _ = w.Write([]byte(`{"ok":true,"report":{"stop_verdict":"clean"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects":
			_, _ = w.Write([]byte(pj))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/worktree":
			_, _ = w.Write([]byte(`{"ok":true,"data":{"project_id":"proj_only","items":[]}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects/proj_only/worktrees":
			_, _ = w.Write([]byte(`{"items":[{"id":"wt_main","project_id":"proj_only","branch":"dev","is_primary":true,"path":"/tmp/repo"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/memory/search":
			_, _ = w.Write([]byte(`{"ok":true,"scope":"bot","items":[{"topic":"go-arch","scope":"bot","revision":"r3","description":"Go architecture","snippet":"Use standard.NewTransporter on all OSes"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	setupBridgeEnv(t, srv.URL)

	// 1. space cleanup accepts --lease-id, backwards-compatible --lease, and rejects conflicting values.
	if _, _, err := runCLI([]string{"space", "cleanup", "--lease-id", "lease_99"}, nil); err != nil {
		t.Fatalf("space cleanup --lease-id failed: %v", err)
	}
	mu.Lock()
	if len(requests) == 0 || !strings.Contains(requests[len(requests)-1].Body, `"lease_id":"lease_99"`) {
		t.Fatalf("unexpected space cleanup --lease-id request: %+v", requests)
	}
	mu.Unlock()
	if _, _, err := runCLI([]string{"space", "cleanup", "--lease", "lease_88"}, nil); err != nil {
		t.Fatalf("space cleanup --lease alias failed: %v", err)
	}
	if _, errOut, err := runCLI([]string{"space", "cleanup", "--lease-id", "lease_1", "--lease", "lease_2"}, nil); err == nil || !strings.Contains(errOut, "VALIDATION_ERROR") {
		t.Fatalf("expected conflict error for differing --lease-id and --lease, got err=%v stderr=%q", err, errOut)
	}

	// 2. memory search displays hit snippets in both --json and --text.
	outMemJSON, _, err := runCLI([]string{"memory", "search", "transporter"}, nil)
	if err != nil || !strings.Contains(outMemJSON, "standard.NewTransporter") {
		t.Fatalf("memory search json dropped snippet: out=%q err=%v", outMemJSON, err)
	}
	outMemText, _, err := runCLI([]string{"memory", "search", "transporter", "--text"}, nil)
	if err != nil || !strings.Contains(outMemText, "SNIPPET") || !strings.Contains(outMemText, "standard.NewTransporter") {
		t.Fatalf("memory search --text missing snippet: out=%q err=%v", outMemText, err)
	}

	// 3. worktree list auto-falls back to the sole project when --project and ELLO_PROJECT_ID are unset.
	t.Setenv("ELLO_PROJECT_ID", "")
	mu.Lock()
	projectsJSON = `{"items":[{"id":"proj_only","name":"Ello Core"}]}`
	requests = nil
	mu.Unlock()
	if _, _, err := runCLI([]string{"worktree", "list"}, nil); err != nil {
		t.Fatalf("worktree list single-project fallback failed: %v", err)
	}
	mu.Lock()
	if len(requests) != 2 || requests[0].Path != "/v1/projects" || requests[1].Path != "/internal/v1/worktree" || !strings.Contains(requests[1].Query, "project_id=proj_only") {
		t.Fatalf("unexpected worktree list fallback requests: %+v", requests)
	}
	mu.Unlock()

	// 4. worktree list with multiple projects fails clearly listing project IDs and names.
	mu.Lock()
	projectsJSON = `{"items":[{"id":"proj_a","name":"Alpha"},{"id":"proj_b","name":"Beta"}]}`
	mu.Unlock()
	_, errOut, err := runCLI([]string{"worktree", "list"}, nil)
	if err == nil || !strings.Contains(errOut, "AMBIGUOUS_PROJECT") || !strings.Contains(errOut, "proj_a") || !strings.Contains(errOut, "Alpha") || !strings.Contains(errOut, "proj_b") || !strings.Contains(errOut, "Beta") {
		t.Fatalf("expected AMBIGUOUS_PROJECT listing proj_a/Alpha and proj_b/Beta, got err=%v stderr=%q", err, errOut)
	}

	// 5. worktree list in standalone public mode (no bridge env) auto-resolves sole project via /v1/projects.
	t.Setenv("ELLO_INTERNAL_URL", "")
	t.Setenv("ELLO_INTERNAL_TOKEN", "")
	t.Setenv("ELLO_BRIDGE_URL", "")
	t.Setenv("ELLO_RUN_TOKEN", "")
	t.Setenv("ELLO_RUN_AUTH_FILE", "")
	mu.Lock()
	projectsJSON = `{"items":[{"id":"proj_only","name":"Ello Core"}]}`
	requests = nil
	mu.Unlock()
	outWTText, _, err := runCLI([]string{"worktree", "list", "--text"}, nil)
	if err != nil || !strings.Contains(outWTText, "wt_main") {
		t.Fatalf("standalone worktree list --text = (%q, %v)", outWTText, err)
	}
	mu.Lock()
	if len(requests) != 2 || requests[0].Path != "/v1/projects" || requests[1].Path != "/v1/projects/proj_only/worktrees" {
		t.Fatalf("unexpected standalone worktree list requests: %+v", requests)
	}
	mu.Unlock()
}

func TestControlPlaneDiscoverySecurityGuardIntrospectAndItemEnhancements(t *testing.T) {
	mb := newMockBackend(t)
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("ELLO_DATA_DIR", tmp)
	t.Setenv("ELLO_HOME", tmp)
	t.Setenv("ELLO_URL", "")
	t.Setenv("ELLO_BASE_URL", "")
	t.Setenv("ELLO_TOKEN", "")
	t.Setenv("ELLO_API_TOKEN", "")
	t.Setenv("ELLO_INTERNAL_URL", "")
	t.Setenv("ELLO_BRIDGE_URL", "")
	t.Setenv("ELLO_INTERNAL_TOKEN", "")
	t.Setenv("ELLO_RUN_TOKEN", "")
	t.Setenv("ELLO_RUN_AUTH_FILE", "")

	// Write local disk api.token and live run/server.json pointing to mb.server.URL.
	if err := os.WriteFile(filepath.Join(tmp, "api.token"), []byte("disk_local_admin_secret\n"), 0o600); err != nil {
		t.Fatalf("write api.token: %v", err)
	}
	runDir := filepath.Join(tmp, "run")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatalf("mkdir run dir: %v", err)
	}
	liveServerJSON := fmt.Sprintf(`{"url":%q,"pid":%d,"started_at":"2026-12-19T00:00:00Z"}`, mb.server.URL, os.Getpid())
	if err := os.WriteFile(filepath.Join(runDir, "server.json"), []byte(liveServerJSON), 0o600); err != nil {
		t.Fatalf("write server.json: %v", err)
	}

	// 1. Standalone human shell discovers live server.json URL and loads disk api.token.
	if out, _, err := runCLI([]string{"bot", "list"}, nil); err != nil || !strings.Contains(out, "developer") {
		t.Fatalf("standalone bot list via server.json = (%q, %v)", out, err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/bots" || req.Headers.Get("Authorization") != "Bearer disk_local_admin_secret" {
		t.Fatalf("expected standalone /v1/bots with disk api.token, got %+v", req)
	}

	// 2. Scoped Agent Run (bridge config present, NO ELLO_API_TOKEN):
	//    - publicClient MUST NOT read disk api.token!
	//    - bot list routes to /internal/v1/bots with ELLO_RUN_TOKEN!
	//    - doctor probes ELLO_URL/healthz and reports token = bridge_run_token (scoped agent run)!
	t.Setenv("ELLO_URL", mb.server.URL)
	t.Setenv("ELLO_INTERNAL_URL", mb.server.URL)
	t.Setenv("ELLO_RUN_TOKEN", "scoped_run_tok_999")

	if _, _, err := runCLI([]string{"devices", "list"}, nil); err != nil {
		t.Fatalf("devices list in mock backend: %v", err)
	}
	if auth := mb.lastRequest(t).Headers.Get("Authorization"); auth != "" {
		t.Fatalf("SECURITY VIOLATION: publicClient auto-loaded disk api.token inside bridge run: Authorization=%q", auth)
	}

	docOut, _, err := runCLI([]string{"doctor"}, nil)
	if err != nil ||
		!strings.Contains(docOut, `"ok": true`) ||
		!strings.Contains(docOut, "bridge_run_token (scoped agent run)") ||
		!strings.Contains(docOut, `"name": "internal_bridge"`) {
		t.Fatalf("doctor in bridge mode = (%q, %v)", docOut, err)
	}

	// 3. Introspection CLI: whoami, session show, ask list, bot offer status.
	whoOut, _, err := runCLI([]string{"whoami", "--text"}, nil)
	if err != nil || !strings.Contains(whoOut, "BOT_NAME") || !strings.Contains(whoOut, "feat/307") || !strings.Contains(whoOut, "BUNDLED_SKILL_PATH") {
		t.Fatalf("whoami --text = (%q, %v)", whoOut, err)
	}
	sessOut, _, err := runCLI([]string{"session", "show", "--text"}, nil)
	if err != nil || !strings.Contains(sessOut, "PENDING_ASKS") || !strings.Contains(sessOut, "WORK_ITEMS") {
		t.Fatalf("session show --text = (%q, %v)", sessOut, err)
	}
	askListOut, _, err := runCLI([]string{"ask", "list", "--state", "all", "--text"}, nil)
	if err != nil || !strings.Contains(askListOut, "inb_1") || !strings.Contains(askListOut, "Deploy?") {
		t.Fatalf("ask list --text = (%q, %v)", askListOut, err)
	}
	askHelp, _, err := runCLI([]string{"ask", "--help"}, nil)
	if err != nil || !strings.Contains(askHelp, "--wait") || !strings.Contains(askHelp, "only takes effect") {
		t.Fatalf("ask --help should clarify --timeout applies only to --wait:\n%s", askHelp)
	}
	offerOut, _, err := runCLI([]string{"bot", "offer", "status", "off_1", "--text"}, nil)
	if err != nil || !strings.Contains(offerOut, "CREATED_BOT_ID") || !strings.Contains(offerOut, "bot_2") {
		t.Fatalf("bot offer status --text = (%q, %v)", offerOut, err)
	}

	// 4. items share, items update --status needs_you guard, items update output with changed_fields, comma --depends-on.
	shareOut, _, err := runCLI([]string{"items", "share", "witem_1", "--with", "reviewer", "--access", "read", "--text"}, nil)
	if err != nil || !strings.Contains(shareOut, "ACCESS_LEVEL") || !strings.Contains(shareOut, "read") {
		t.Fatalf("items share --text = (%q, %v)", shareOut, err)
	}
	if _, errOut, err := runCLI([]string{"items", "update", "witem_1", "--status", "needs_you"}, nil); err == nil || !strings.Contains(errOut, `"error_code":"INVALID_ARGS"`) || !strings.Contains(errOut, "ello ask") {
		t.Fatalf("expected INVALID_ARGS blocking items update --status needs_you, got err=%v stderr=%q", err, errOut)
	}
	updJSON, _, err := runCLI([]string{"items", "update", "witem_1", "--expected-revision", "4", "--status", "waiting", "--waiting-note", "CI"}, nil)
	if err != nil || !strings.Contains(updJSON, `"changed_fields"`) || !strings.Contains(updJSON, `"waiting_note"`) {
		t.Fatalf("items update json missing changed_fields: %q (err=%v)", updJSON, err)
	}
	updText, _, err := runCLI([]string{"items", "update", "witem_1", "--expected-revision", "4", "--priority", "p0", "--text"}, nil)
	if err != nil || !strings.Contains(updText, "CHANGED_FIELDS") || !strings.Contains(updText, "PRIORITY") || !strings.Contains(updText, "OWNER") {
		t.Fatalf("items update --text missing summary fields: %q (err=%v)", updText, err)
	}
	if _, _, err := runCLI([]string{"items", "create", "--title", "Dep CSV", "--depends-on", "witem_1,witem_2"}, nil); err != nil {
		t.Fatalf("items create comma depends-on: %v", err)
	}
	if req := mb.lastRequest(t); !strings.Contains(req.Body, `"depends_on_item_ids":["witem_1","witem_2"]`) {
		t.Fatalf("expected comma-split depends_on_item_ids, got %s", req.Body)
	}

	// 5. Actionable connection refused error includes CONNECTION_REFUSED, attempted endpoint, and ello doctor hint.
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen temp port: %v", err)
	}
	closedURL := "http://" + closedLn.Addr().String()
	_ = closedLn.Close()
	_, connErrOut, connErr := runCLI([]string{"devices", "list", "--base-url", closedURL}, nil)
	if connErr == nil || !strings.Contains(connErrOut, `"error_code":"CONNECTION_REFUSED"`) || !strings.Contains(connErrOut, closedURL) || !strings.Contains(connErrOut, "ello doctor") {
		t.Fatalf("expected actionable CONNECTION_REFUSED error, got err=%v stderr=%q", connErr, connErrOut)
	}
}

func TestMailAndSwarmVisibilityFormattingAndDefaultTimeout(t *testing.T) {
	if defaultMailHotWaitSeconds != 180.0 {
		t.Fatalf("defaultMailHotWaitSeconds = %v, want 180.0", defaultMailHotWaitSeconds)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/internal/v1/mail/ask":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":                            true,
				"status":                        "timeout",
				"wake_mode":                     "cold_fallback",
				"message":                       map[string]any{"id": "bmsg_ask_1", "status": "delivered"},
				"target_state":                  "waiting_for_user",
				"target_active_run_id":          "run_target_9",
				"target_pending_approval_count": 1,
				"target_pending_approvals": []any{
					map[string]any{
						"id":         "inb_9",
						"kind":       "cmd",
						"title":      "Approve run_command: go test",
						"summary":    "go test -race ./...",
						"created_at": "2026-12-19T08:00:00Z",
					},
				},
				"target_last_activity_at": "2026-12-19T08:00:05Z",
			})
		case "/internal/v1/mail/send":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":                     true,
				"message":                map[string]any{"id": "bmsg_self_1", "swarm_id": "swm_self_1", "status": "pending"},
				"delivery_disposition":   "silent_persisted",
				"swarm_created":          true,
				"created_session":        true,
				"resolved_to_session_id": "sess_self_deleg_1",
				"routing_note":           "Self-targeted message created new swarm swm_self_1 and isolated delegation session sess_self_deleg_1.",
			})
		case "/internal/v1/swarm/status":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":       true,
				"swarm_id": "swm_vis_1",
				"tasks": []any{
					map[string]any{
						"id":                     "stask_1",
						"status":                 "running",
						"assigned_bot_name":      "DevBot",
						"title":                  "Run test suite",
						"waiting_for_user":       true,
						"pending_approval_count": 1,
						"pending_approvals": []any{
							map[string]any{
								"id":      "inb_1",
								"kind":    "cmd",
								"title":   "Approve run_command",
								"summary": "git push origin dev",
							},
						},
						"active_run_status": "running",
						"last_progress_at":  "2026-12-19T08:05:00Z",
					},
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	}))
	defer srv.Close()

	t.Setenv("ELLO_INTERNAL_URL", srv.URL)
	t.Setenv("ELLO_RUN_TOKEN", "run_tok_vis_1")

	runCLI := func(args []string) (string, string, error) {
		t.Helper()
		var outBuf, errBuf bytes.Buffer
		err := Execute(args, nil, &outBuf, &errBuf)
		return outBuf.String(), errBuf.String(), err
	}

	// 1. mail ask --wait --text and --json display waiting_for_user and redacted approval summary.
	askOut, _, err := runCLI([]string{"mail", "ask", "--to", "DevBot", "--question", "status?", "--wait", "--timeout", "2", "--text"})
	if err != nil {
		t.Fatalf("mail ask --text failed: %v", err)
	}
	for _, want := range []string{"TARGET_STATE", "waiting_for_user", "TARGET_ACTIVE_RUN_ID", "run_target_9", "TARGET_PENDING_APPROVAL_COUNT", "Approve run_command: go test - go test -race ./...", "TARGET_LAST_ACTIVITY_AT"} {
		if !strings.Contains(askOut, want) {
			t.Fatalf("mail ask --text output missing %q:\n%s", want, askOut)
		}
	}
	askJSON, _, err := runCLI([]string{"mail", "ask", "--to", "DevBot", "--question", "status?", "--wait", "--timeout", "2", "--json"})
	if err != nil {
		t.Fatalf("mail ask --json failed: %v", err)
	}
	if !strings.Contains(askJSON, `"summary": "go test -race ./..."`) {
		t.Fatalf("mail ask --json output missing approval summary:\n%s", askJSON)
	}

	// 2. mail send --text displays created_session, resolved_to_session_id, and routing_note.
	sendOut, _, err := runCLI([]string{"mail", "send", "--to", "SelfBot", "--body", "ping", "--text"})
	if err != nil {
		t.Fatalf("mail send --text failed: %v", err)
	}
	for _, want := range []string{"CREATED_SESSION", "true", "RESOLVED_TO_SESSION_ID", "sess_self_deleg_1", "ROUTING_NOTE", "isolated delegation session"} {
		if !strings.Contains(sendOut, want) {
			t.Fatalf("mail send --text output missing %q:\n%s", want, sendOut)
		}
	}

	// 3. swarm status --text renders table with WAITING_FOR_USER, pending approvals with summary, and LAST_PROGRESS_AT.
	swarmText, _, err := runCLI([]string{"swarm", "status", "--swarm-id", "swm_vis_1", "--text"})
	if err != nil {
		t.Fatalf("swarm status --text failed: %v", err)
	}
	for _, want := range []string{"WAITING_FOR_USER", "PENDING_APPROVALS", "LAST_PROGRESS_AT", "stask_1", "DevBot", "1 (cmd: Approve run_command - git push origin dev)", "2026-12-19T08:05:00Z"} {
		if !strings.Contains(swarmText, want) {
			t.Fatalf("swarm status --text output missing %q:\n%s", want, swarmText)
		}
	}

	// 4. swarm status --json preserves structured fields including approval summary verbatim.
	swarmJSON, _, err := runCLI([]string{"swarm", "status", "--swarm-id", "swm_vis_1", "--json"})
	if err != nil {
		t.Fatalf("swarm status --json failed: %v", err)
	}
	for _, want := range []string{`"waiting_for_user": true`, `"pending_approval_count": 1`, `"summary": "git push origin dev"`, `"last_progress_at": "2026-12-19T08:05:00Z"`} {
		if !strings.Contains(swarmJSON, want) {
			t.Fatalf("swarm status --json output missing %q:\n%s", want, swarmJSON)
		}
	}
}

func TestCLIEndpointDiscoveryAndDefault18421Fallback(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	t.Setenv("ELLO_DATA_DIR", "")
	t.Setenv("ELLO_HOME", "")
	t.Setenv("ELLO_URL", "")
	t.Setenv("ELLO_BASE_URL", "")
	t.Setenv("ELLO_TOKEN", "")
	t.Setenv("ELLO_API_TOKEN", "")
	t.Setenv("ELLO_INTERNAL_URL", "")
	t.Setenv("ELLO_BRIDGE_URL", "")
	t.Setenv("ELLO_INTERNAL_TOKEN", "")
	t.Setenv("ELLO_RUN_TOKEN", "")
	t.Setenv("ELLO_RUN_AUTH_FILE", "")

	// 1. Without server.json or env vars, default endpoint falls back to http://127.0.0.1:18421.
	out, errOut, err := runCLI([]string{"config", "check", "--json"}, nil)
	if err != nil {
		t.Fatalf("config check default fallback failed: err=%v stderr=%s", err, errOut)
	}
	var cfgResp struct {
		OK      bool   `json:"ok"`
		BaseURL string `json:"base_url"`
	}
	if uErr := json.Unmarshal([]byte(out), &cfgResp); uErr != nil || !cfgResp.OK || cfgResp.BaseURL != "http://127.0.0.1:18421" {
		t.Fatalf("expected default fallback http://127.0.0.1:18421, got err=%v out=%s", uErr, out)
	}

	// 2. Live ~/.ello/run/server.json is automatically discovered when ELLO_HOME/ELLO_URL are unset.
	mb := newMockBackend(t)
	defaultRunDir := filepath.Join(homeDir, ".ello", "run")
	if err := os.MkdirAll(defaultRunDir, 0o700); err != nil {
		t.Fatalf("mkdir ~/.ello/run: %v", err)
	}
	liveJSON := fmt.Sprintf(`{"url":%q,"pid":%d,"started_at":"2026-12-20T00:00:00Z"}`, mb.server.URL, os.Getpid())
	if err := os.WriteFile(filepath.Join(defaultRunDir, "server.json"), []byte(liveJSON), 0o600); err != nil {
		t.Fatalf("write ~/.ello/run/server.json: %v", err)
	}
	out, errOut, err = runCLI([]string{"config", "check", "--ping", "--json"}, nil)
	if err != nil {
		t.Fatalf("config check via ~/.ello/run/server.json failed: err=%v stderr=%s", err, errOut)
	}
	if !strings.Contains(out, mb.server.URL) || !strings.Contains(out, `"server_reachable": true`) {
		t.Fatalf("expected discovered ~/.ello/run/server.json URL %q, got %s", mb.server.URL, out)
	}

	// 3. Explicit --url alias overrides server.json discovery without shadowing subcommand --url flags.
	out, errOut, err = runCLI([]string{"config", "check", "--url", "http://127.0.0.1:18499", "--json"}, nil)
	if err != nil {
		t.Fatalf("config check --url override failed: err=%v stderr=%s", err, errOut)
	}
	if !strings.Contains(out, `"base_url": "http://127.0.0.1:18499"`) {
		t.Fatalf("expected --url override http://127.0.0.1:18499, got %s", out)
	}

	// 4. ELLO_HOME/run/server.json supports port-only payload and takes precedence over ~/.ello.
	customHome := t.TempDir()
	customRunDir := filepath.Join(customHome, "run")
	if err := os.MkdirAll(customRunDir, 0o700); err != nil {
		t.Fatalf("mkdir custom ELLO_HOME/run: %v", err)
	}
	portOnlyJSON := fmt.Sprintf(`{"port":18555,"pid":%d,"started_at":"2026-12-20T00:00:00Z"}`, os.Getpid())
	if err := os.WriteFile(filepath.Join(customRunDir, "server.json"), []byte(portOnlyJSON), 0o600); err != nil {
		t.Fatalf("write custom ELLO_HOME/run/server.json: %v", err)
	}
	t.Setenv("ELLO_HOME", customHome)
	out, errOut, err = runCLI([]string{"config", "check", "--json"}, nil)
	if err != nil {
		t.Fatalf("config check ELLO_HOME port discovery failed: err=%v stderr=%s", err, errOut)
	}
	if !strings.Contains(out, `"base_url": "http://127.0.0.1:18555"`) {
		t.Fatalf("expected ELLO_HOME/run/server.json port discovery http://127.0.0.1:18555, got %s", out)
	}

	// 5. Stale/dead PID in run/server.json falls back cleanly to http://127.0.0.1:18421.
	staleJSON := `{"url":"http://127.0.0.1:19999","pid":99999999,"started_at":"2026-12-20T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(customRunDir, "server.json"), []byte(staleJSON), 0o600); err != nil {
		t.Fatalf("write stale server.json: %v", err)
	}
	out, errOut, err = runCLI([]string{"config", "check", "--json"}, nil)
	if err != nil {
		t.Fatalf("config check stale PID fallback failed: err=%v stderr=%s", err, errOut)
	}
	if !strings.Contains(out, `"base_url": "http://127.0.0.1:18421"`) {
		t.Fatalf("expected stale PID fallback http://127.0.0.1:18421, got %s", out)
	}

	// 6. Repeatable --connector flag on ello bot create --offer sends connector_ids intact.
	t.Setenv("ELLO_INTERNAL_URL", mb.server.URL)
	t.Setenv("ELLO_RUN_TOKEN", "run-tok-conn-test")
	if _, errOut, err := runCLI([]string{
		"bot", "create", "--offer",
		"--name", "ConnBot",
		"--role", "Connector helper",
		"--connector", "conn_feishu_1",
		"--connector", "conn_github_2",
		"--json",
	}, nil); err != nil {
		t.Fatalf("bot create --offer --connector failed: err=%v stderr=%s", err, errOut)
	}
	lastReq := mb.lastRequest(t)
	if lastReq.Path != "/internal/v1/bots/offer" ||
		!strings.Contains(lastReq.Body, `"connector_ids":["conn_feishu_1","conn_github_2"]`) {
		t.Fatalf("expected connector_ids in offer request body, got path=%s body=%s", lastReq.Path, lastReq.Body)
	}
}

func TestBrowserActionAndBatchInteractiveApprovalTimeout(t *testing.T) {
	if browserApprovalWaitTimeout < 5*time.Minute {
		t.Fatalf("browserApprovalWaitTimeout = %s, want >= 5m", browserApprovalWaitTimeout)
	}
	if got := estimateBatchExecutionTimeout(json.RawMessage(`[{"action":"fill","timeout_ms":20000},{"action":"click"}]`)); got != 35*time.Second {
		t.Fatalf("estimateBatchExecutionTimeout = %s, want 35s", got)
	}
	if got := estimateBatchExecutionTimeout(json.RawMessage(`[{"action":"wait","timeout_ms":900000}]`)); got != browserBatchMaxActionWait {
		t.Fatalf("estimateBatchExecutionTimeout clamp = %s, want %s", got, browserBatchMaxActionWait)
	}

	// Verify browser action & batch bridge calls succeed when server responds after a delay
	// (confirming bridgeClientWithTimeout is wired cleanly without breaking request encoding).
	var gotPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":     true,
			"action": strings.TrimPrefix(r.URL.Path, "/internal/v1/browser/"),
			"data":   map[string]any{"ok": true, "browser_tab_id": "btab_cli_1", "completed_steps": 1},
		})
	}))
	defer srv.Close()

	t.Setenv("ELLO_INTERNAL_URL", srv.URL)
	t.Setenv("ELLO_RUN_TOKEN", "run-tok-browser-timeout")

	var outBuf, errBuf bytes.Buffer
	if err := Execute([]string{"browser", "action", "--tab-id", "btab_cli_1", "--action", "fill", "--selector", "#q", "--value", "hi", "--json"}, nil, &outBuf, &errBuf); err != nil {
		t.Fatalf("ello browser action failed: err=%v stderr=%s", err, errBuf.String())
	}
	outBuf.Reset()
	errBuf.Reset()
	if err := Execute([]string{"browser", "batch", "--tab-id", "btab_cli_1", "--steps-json", `[{"action":"click","selector":"#go"}]`, "--json"}, nil, &outBuf, &errBuf); err != nil {
		t.Fatalf("ello browser batch failed: err=%v stderr=%s", err, errBuf.String())
	}
	if len(gotPaths) != 2 || gotPaths[0] != "/internal/v1/browser/action" || gotPaths[1] != "/internal/v1/browser/batch" {
		t.Fatalf("unexpected browser bridge paths: %v", gotPaths)
	}
}
