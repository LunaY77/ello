package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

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
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/internal/v1/items/"):
		_, _ = w.Write([]byte(`{"id":"witem_1","title":"Ship CLI","status":"in_progress","priority":"p1","owner_bot_name":"developer","revision":4}`))
	case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/internal/v1/items/"):
		_, _ = w.Write([]byte(`{"id":"witem_1","title":"Ship CLI","status":"done","revision":5}`))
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
	if _, _, err := runCLI([]string{"bot", "create", "--offer", "--name", "qa", "--role", "tester", "--no-web", "--engine", "native"}, nil); err != nil {
		t.Fatalf("bot create --offer failed: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/internal/v1/bots/offer" || !strings.Contains(req.Body, `"web":false`) {
		t.Fatalf("bot create --no-web did not preserve false: %+v", req)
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
	tmp := setupBridgeEnv(t, mb.server.URL)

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

	// 34-38. swarm status, reassign, submit, review, complete
	if _, _, err := runCLI([]string{"swarm", "status", "--swarm-id", "sw_1", "--status", "running"}, nil); err != nil {
		t.Fatalf("swarm status: %v", err)
	}
	if _, _, err := runCLI([]string{"swarm", "reassign", "--task", "stask_1", "--to", "dev2", "--reason", "rebalance"}, nil); err != nil {
		t.Fatalf("swarm reassign: %v", err)
	}
	handoffPath := filepath.Join(tmp, "handoff.json")
	if err := os.WriteFile(handoffPath, []byte(`{"summary":"ready","head_sha":"abc123"}`), 0o600); err != nil {
		t.Fatalf("write handoff.json: %v", err)
	}
	if _, _, err := runCLI([]string{"swarm", "submit", "--task", "stask_1", "--handoff-file", handoffPath}, nil); err != nil {
		t.Fatalf("swarm submit: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/internal/v1/swarm/submit" || !strings.Contains(req.Body, `"dispatch_id":"sdsp_100"`) {
		t.Fatalf("unexpected swarm submit req: %+v", req)
	}
	if _, _, err := runCLI([]string{"swarm", "review", "--task", "stask_1", "--receipt", "vrc_1", "--verdict", "approved", "--notes", "lgtm"}, nil); err != nil {
		t.Fatalf("swarm review: %v", err)
	}
	if _, _, err := runCLI([]string{"swarm", "complete", "--task", "stask_1", "--status", "completed", "--result-json", `{"ok":true}`}, nil); err != nil {
		t.Fatalf("swarm complete: %v", err)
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
		if _, errOut, err := runCLI([]string{"swarm", "submit", "--task", "stask_1", "--handoff-file", bad}, nil); err == nil || !strings.Contains(errOut, "INVALID_HANDOFF_FILE") {
			t.Fatalf("expected swarm submit --handoff-file %q to fail with INVALID_HANDOFF_FILE, got err=%v stderr=%q", bad, err, errOut)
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
