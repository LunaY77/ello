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

	"github.com/LunaY77/ello/cli/internal/clictx"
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
	case r.Method == http.MethodGet && r.URL.Path == "/v1/whoami":
		_, _ = w.Write([]byte(`{"kind":"agent_run","role":"agent_run","scopes":["items:read","items:write"],"bot":{"id":"bot_100","name":"developer","role":"engineer","default_harness_id":"native"},"session":{"id":"sess_100","kind":"project","title":"Main","project_id":"proj_100","worktree_id":"wt_1","worktree_path":"/tmp/wt","branch":"feat/307"},"run_id":"run_100","dispatch_id":"sdsp_100","ello_url":"http://127.0.0.1:18421","bundled_skill_path":"/opt/ello/skills/ello/SKILL.md"}`))
	case r.Method == http.MethodGet && r.URL.Path == "/v1/devices":
		_, _ = w.Write([]byte(`{"items":[{"id":"dev_1","role":"ui_client","platform":"macos","online":true,"name":"Mac"}]}`))
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/devices/"):
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && r.URL.Path == "/v1/bots":
		_, _ = w.Write([]byte(`{"items":[{"id":"bot_1","name":"developer","role":"engineer","default_harness_id":"native"}]}`))
	case r.Method == http.MethodPost && r.URL.Path == "/v1/bots":
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"bot_new_1","name":"qa","role":"tester","default_harness_id":"native"}`))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/bots/") && strings.HasSuffix(r.URL.Path, "/soul"):
		_, _ = w.Write([]byte(`{"bot_id":"bot_1","bot_name":"developer","content":"# Dev\n","sha256":"abc123","revision":1}`))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/bots/offers/"):
		_, _ = w.Write([]byte(`{"offer_id":"offer_1","session_id":"sess_100","proposer_bot_id":"bot_100","proposer_bot_name":"developer","status":"created","proposal":{"name":"qa_bot","role":"QA"},"created_bot_id":"bot_2","created_bot_name":"qa_bot","offered_at":"2026-12-19T00:00:00Z","resolved_at":"2026-12-19T00:01:00Z"}`))
	case r.Method == http.MethodGet && r.URL.Path == "/v1/bots/offers":
		_, _ = w.Write([]byte(`{"items":[{"offer_id":"offer_1","session_id":"sess_100","proposer_bot_id":"bot_100","status":"pending","proposal":{"name":"qa_bot","role":"QA"},"offered_at":"2026-12-19T00:00:00Z"}]}`))
	case r.Method == http.MethodPost && r.URL.Path == "/v1/bots/offer":
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"offer_id":"offer_1","session_id":"sess_100","status":"pending"}`))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/sessions/") && !strings.HasSuffix(r.URL.Path, "/delegations"):
		_, _ = w.Write([]byte(`{"id":"sess_100","session_kind":"project","bot_id":"bot_100","bot_name":"developer","title":"Main","harness_id":"native","project_id":"proj_100","worktree_id":"wt_1","worktree_path":"/tmp/wt","branch":"feat/307","queued_count":0,"pending_inbox_count":1,"pending_ask_count":1,"work_item_count":2,"latest_seq":12,"unread_count":0}`))
	case r.Method == http.MethodGet && r.URL.Path == "/v1/ask":
		_, _ = w.Write([]byte(`{"items":[{"inbox_item_id":"inb_1","state":"pending","question":"Deploy?","options":["Yes","No"],"recommended":"Yes","created_at":"2026-12-19T00:00:00Z"}]}`))
	case r.Method == http.MethodPost && r.URL.Path == "/v1/ask":
		_, _ = w.Write([]byte(`{"ok":true,"inbox_item_id":"inb_1","status":"resolved","approved":true,"choice":"A"}`))
	case r.Method == http.MethodGet && r.URL.Path == "/v1/browser/tabs":
		_, _ = w.Write([]byte(`{"items":[{"id":"btab_1","profile_id":"bprof_1","url":"https://example.com"}]}`))
	case r.Method == http.MethodPost && r.URL.Path == "/v1/memory/search":
		_, _ = w.Write([]byte(`{"ok":true,"scope":"bot","items":[{"topic":"arch","scope":"bot","revision":"r1","description":"notes","snippet":"Use standard.NewTransporter"}]}`))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/bots/") && strings.Contains(r.URL.Path, "/memory/"):
		_, _ = w.Write([]byte(`{"uri":"ello://memory/bot/arch","name":"arch","revision":"r1","body":"# Notes"}`))
	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/v1/bots/") && strings.Contains(r.URL.Path, "/memory/"):
		_, _ = w.Write([]byte(`{"uri":"ello://memory/bot/arch","name":"arch","revision":"r2","body":"# Updated"}`))
	case r.Method == http.MethodGet && r.URL.Path == "/v1/items":
		_, _ = w.Write([]byte(`{"items":[{"id":"witem_1","title":"Ship CLI","status":"in_progress","priority":"p1","owner_bot_name":"developer","revision":3}],"has_more":false}`))
	case r.Method == http.MethodPost && r.URL.Path == "/v1/items":
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"witem_2","title":"Created","status":"planned","priority":"p2","revision":1}`))
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/items/") && strings.HasSuffix(r.URL.Path, "/share"):
		_, _ = w.Write([]byte(`{"item_id":"witem_1","bot_id":"bot_2","bot_name":"reviewer","access_level":"read","granted_by_bot_id":"bot_100","created_at":"2026-12-19T00:00:00Z"}`))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/items/"):
		_, _ = w.Write([]byte(`{"id":"witem_1","title":"Ship CLI","status":"in_progress","priority":"p1","owner_bot_name":"developer","revision":4}`))
	case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/v1/items/"):
		_, _ = w.Write([]byte(`{"id":"witem_1","title":"Ship CLI","status":"done","priority":"p1","owner_bot_name":"developer","waiting_note":"CI","revision":5}`))
	case r.Method == http.MethodGet && r.URL.Path == "/v1/workbench/list":
		_, _ = w.Write([]byte(`{"ok":true,"bot_id":"bot_100","session_id":"sess_100","leases":[{"lease_id":"lease_1","level":"run","terminal_ids":["term_1"],"browser_tabs":1}],"terminals":[]}`))
	case r.Method == http.MethodPost && r.URL.Path == "/v1/workbench/terminals/run":
		_, _ = w.Write([]byte(`{"ok":true,"terminal_id":"term_1","pgid":1234,"lease_id":"lease_1","ack_status":"acked"}`))
	case r.Method == http.MethodPost && r.URL.Path == "/v1/workbench/stage":
		_, _ = w.Write([]byte(`{"ok":true,"terminal_id":"term_2","lease_id":"lease_2","url":"http://127.0.0.1:3000","ack_status":"acked"}`))
	case r.Method == http.MethodPost && r.URL.Path == "/v1/workbench/cleanup":
		_, _ = w.Write([]byte(`{"ok":true,"report":{"stop_verdict":"clean"}}`))
	case r.Method == http.MethodGet && r.URL.Path == "/v1/projects":
		_, _ = w.Write([]byte(`{"items":[{"id":"proj_100","name":"Ello Core","root_path":"/tmp/ello"}]}`))
	case r.Method == http.MethodGet && r.URL.Path == "/v1/worktrees/ps":
		_, _ = w.Write([]byte(`{"items":[{"id":"wt_1","project_id":"proj_100","branch":"feat/cli","path":"/tmp/wt"}]}`))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/projects/") && strings.HasSuffix(r.URL.Path, "/worktrees"):
		_, _ = w.Write([]byte(`{"items":[{"id":"wt_1","project_id":"proj_100","branch":"feat/cli","path":"/tmp/wt"}]}`))
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/projects/") && strings.HasSuffix(r.URL.Path, "/worktrees"):
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"wt_2","project_id":"proj_100","branch":"feat/demo","path":"/tmp/wt2"}`))
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/worktrees/"):
		_, _ = w.Write([]byte(`{"ok":true,"worktree_id":"wt_1","released":true}`))
	default:
		_, _ = w.Write([]byte(`{"ok":true,"path":"` + r.URL.Path + `","status":"ok","browser_tab_id":"btab_1","wait_id":"wait_1","task_id":"stask_1","message_id":"bmsg_1"}`))
	}
}

func runCLI(args []string, stdin io.Reader) (stdout, stderr string, err error) {
	var outBuf, errBuf bytes.Buffer
	err = Execute(args, stdin, &outBuf, &errBuf)
	return outBuf.String(), errBuf.String(), err
}

func clearAllElloEnv(t *testing.T, tmp string) {
	t.Helper()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("ELLO_DATA_DIR", tmp)
	t.Setenv("ELLO_HOME", tmp)
	t.Setenv("ELLO_URL", "")
	t.Setenv("ELLO_BASE_URL", "")
	t.Setenv("ELLO_TOKEN", "")
	t.Setenv("ELLO_API_TOKEN", "")
	t.Setenv("ELLO_RUN_TOKEN", "")
	t.Setenv("ELLO_AGENT_RUN_TOKEN", "")
	t.Setenv("ELLO_RUN_AUTH_FILE", "")
	t.Setenv("ELLO_RUN_ID", "")
	t.Setenv("ELLO_SESSION_ID", "")
	t.Setenv("ELLO_BOT_ID", "")
	t.Setenv("ELLO_PROJECT_ID", "")
	t.Setenv("ELLO_SWARM_ID", "")
	t.Setenv("ELLO_DISPATCH_ID", "")
	t.Setenv("ELLO_ACP_SESSION_ENV_DIR", "")
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "")
}

// setupBridgeEnv configures an isolated scoped Agent Run environment (NO host
// ELLO_TOKEN / ELLO_API_TOKEN, while placing a decoy disk api.token to verify
// Fail-Closed isolation).
func setupBridgeEnv(t *testing.T, baseURL string) string {
	t.Helper()
	tmp := t.TempDir()
	clearAllElloEnv(t, tmp)
	t.Setenv("ELLO_URL", baseURL)
	t.Setenv("ELLO_RUN_TOKEN", "ert_run_tok")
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

// setupHostEnv configures an isolated standalone host operator environment.
func setupHostEnv(t *testing.T, baseURL string) string {
	t.Helper()
	tmp := t.TempDir()
	clearAllElloEnv(t, tmp)
	t.Setenv("ELLO_URL", baseURL)
	if err := os.WriteFile(filepath.Join(tmp, "api.token"), []byte("local-disk-token\n"), 0o600); err != nil {
		t.Fatalf("write api.token: %v", err)
	}
	return tmp
}

func decodeProblemDetail(t *testing.T, stderr string) output.ProblemDetail {
	t.Helper()
	var rawMap map[string]any
	if err := json.Unmarshal([]byte(stderr), &rawMap); err != nil {
		t.Fatalf("expected flat RFC 9457 JSON on stderr, got err=%v raw=%q", err, stderr)
	}
	if _, hasNested := rawMap["error"]; hasNested {
		t.Fatalf("stderr must be flat RFC 9457 without outer error wrapper: %q", stderr)
	}
	if _, hasOK := rawMap["ok"]; hasOK {
		t.Fatalf("stderr must be flat RFC 9457 without ok wrapper: %q", stderr)
	}
	if _, hasRetryable := rawMap["retryable"]; !hasRetryable {
		t.Fatalf("stderr flat RFC 9457 missing required retryable field: %q", stderr)
	}
	if _, hasOrigin := rawMap["origin"]; !hasOrigin {
		t.Fatalf("stderr flat RFC 9457 missing required origin field: %q", stderr)
	}
	var problem output.ProblemDetail
	if err := json.Unmarshal([]byte(stderr), &problem); err != nil {
		t.Fatalf("expected RFC 9457 ProblemDetail on stderr, got err=%v raw=%q", err, stderr)
	}
	if problem.Code == "" || problem.Type == "" || problem.Detail == "" || problem.Title == "" || problem.Origin == "" {
		t.Fatalf("incomplete RFC 9457 ProblemDetail: %+v", problem)
	}
	return problem
}

func TestRootHelpExcludesServerMaintenanceAndRemovedCommands(t *testing.T) {
	out, _, err := runCLI([]string{"--help"}, nil)
	if err != nil {
		t.Fatalf("--help failed: %v", err)
	}
	for _, forbidden := range []string{"\n  serve ", "\n  db ", "\n  swarm ", "\n  space ", "\n  config ", "\n  workflow ", "--text"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("ello --help must not expose %q:\n%s", forbidden, out)
		}
	}
	for _, group := range []string{"token", "doctor", "logs", "devices", "memory", "ask", "approvals", "automation", "browser", "bot", "github", "items", "terminal", "delegate", "wait", "mail", "worktree", "session", "whoami"} {
		if !strings.Contains(out, group) {
			t.Fatalf("expected %q in root --help:\n%s", group, out)
		}
	}
	// Root help stays concise (< 500 tokens ~ < 2000 chars).
	if words := len(strings.Fields(out)); words >= 450 {
		t.Fatalf("root --help too verbose: %d words (must stay well below 500 tokens):\n%s", words, out)
	}
}

func TestDiagnosticsAndDevicesSubcommandsOnHost(t *testing.T) {
	mb := newMockBackend(t)
	setupHostEnv(t, mb.server.URL)

	// 1. token (compact JSON)
	out, _, err := runCLI([]string{"token"}, nil)
	if err != nil || !strings.Contains(out, `"token":"local-disk-token"`) {
		t.Fatalf("token json = (%q, %v)", out, err)
	}

	// 2. doctor --ping (merges config check)
	out, _, err = runCLI([]string{"doctor", "--ping"}, nil)
	if err != nil || !strings.Contains(out, `"ok":true`) || !strings.Contains(out, `"reachable":true`) {
		t.Fatalf("doctor --ping = (%q, %v)", out, err)
	}

	// 3. devices list
	out, _, err = runCLI([]string{"devices", "list", "--all"}, nil)
	if err != nil || !strings.Contains(out, "dev_1") {
		t.Fatalf("devices list = (%q, %v)", out, err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/devices" || !strings.Contains(req.Query, "include_revoked=true") {
		t.Fatalf("unexpected devices list request: %+v", req)
	}

	// 4. devices revoke
	out, _, err = runCLI([]string{"devices", "revoke", "dev_1"}, nil)
	if err != nil || !strings.Contains(out, `"revoked":true`) {
		t.Fatalf("devices revoke = (%q, %v)", out, err)
	}
	if req := mb.lastRequest(t); req.Method != http.MethodDelete || req.Path != "/v1/devices/dev_1" {
		t.Fatalf("unexpected devices revoke request: %+v", req)
	}
}

func TestMemoryAndAskSubcommands(t *testing.T) {
	mb := newMockBackend(t)
	setupBridgeEnv(t, mb.server.URL)

	// memory search over unified /v1/memory/search
	out, _, err := runCLI([]string{"memory", "search", "--query", "hertz", "--scope", "project", "--limit", "5"}, nil)
	if err != nil || !strings.Contains(out, `"arch"`) {
		t.Fatalf("memory search = (%q, %v)", out, err)
	}
	req := mb.lastRequest(t)
	if req.Path != "/v1/memory/search" || req.Headers.Get("Authorization") != "Bearer ert_run_tok" {
		t.Fatalf("unexpected memory search request: %+v", req)
	}
	if _, _, err := runCLI([]string{"memory", "search", "positional", "--query", "both"}, nil); err == nil {
		t.Fatal("expected error when both positional and --query are given")
	}

	// memory read over unified /v1/bots/:id/memory/:topic
	out, _, err = runCLI([]string{"memory", "read", "arch"}, nil)
	if err != nil || !strings.Contains(out, `"arch"`) {
		t.Fatalf("memory read = (%q, %v)", out, err)
	}
	if req := mb.lastRequest(t); req.Method != http.MethodGet || req.Path != "/v1/bots/bot_100/memory/arch" {
		t.Fatalf("unexpected memory read request: %+v", req)
	}

	// memory write over unified PUT /v1/bots/:id/memory/:topic
	out, _, err = runCLI([]string{"memory", "write", "--topic", "arch", "--content", "# Updated", "--expected-revision", "r1"}, nil)
	if err != nil || !strings.Contains(out, `"r2"`) {
		t.Fatalf("memory write = (%q, %v)", out, err)
	}
	if req := mb.lastRequest(t); req.Method != http.MethodPut || req.Path != "/v1/bots/bot_100/memory/arch" {
		t.Fatalf("unexpected memory write request: %+v", req)
	}

	// ask over unified /v1/ask
	out, _, err = runCLI([]string{"ask", "--question", "Deploy?", "--option", "A", "--option", "B", "--recommended", "A", "--wait", "--timeout", "10"}, nil)
	if err != nil || !strings.Contains(out, `"inb_1"`) {
		t.Fatalf("ask = (%q, %v)", out, err)
	}
	if _, errOut, err := runCLI([]string{"ask", "--question", "Bad?", "--option", "A", "--recommended", "Z"}, nil); err == nil {
		t.Fatalf("expected common.validation_error for invalid --recommended, got err=%v stderr=%q", err, errOut)
	} else {
		prob := decodeProblemDetail(t, errOut)
		if prob.Code != output.CodeValidationError {
			t.Fatalf("expected %s, got %+v", output.CodeValidationError, prob)
		}
	}
}

func TestBrowserAndBotAndGitHubSubcommands(t *testing.T) {
	mb := newMockBackend(t)
	setupBridgeEnv(t, mb.server.URL)

	// Browser subcommands over unified /v1/browser/*.
	if _, _, err := runCLI([]string{"browser", "tabs", "--session-id", "sess_1"}, nil); err != nil {
		t.Fatalf("browser tabs failed: %v", err)
	}
	if req := mb.lastRequest(t); req.Method != http.MethodGet || req.Path != "/v1/browser/tabs" || !strings.Contains(req.Query, "session_id=sess_1") {
		t.Fatalf("browser tabs unexpected request: method=%s path=%s query=%s", req.Method, req.Path, req.Query)
	}
	browserCases := []struct {
		args     []string
		wantPath string
		wantBody string
	}{
		{[]string{"browser", "open", "--profile-id", "prof_1", "--url", "https://example.com", "--pinned"}, "/v1/browser/open", `"profile_id":"prof_1"`},
		{[]string{"browser", "snapshot", "--tab-id", "btab_1", "--delta=false", "--selector", "#main"}, "/v1/browser/snapshot", `"browser_tab_id":"btab_1"`},
		{[]string{"browser", "action", "--tab-id", "btab_1", "--action", "fill", "--ref", "@e1", "--secret-ref", "sec_1", "--expect-url", "https://example.com"}, "/v1/browser/action", `"secret_ref":{"secret_ref":"sec_1"}`},
		{[]string{"browser", "batch", "--tab-id", "btab_1", "--steps-json", `[{"action":"click","ref":"@e1"}]`, "--bail=false"}, "/v1/browser/batch", `"browser_tab_id":"btab_1"`},
		{[]string{"browser", "close", "--tab-id", "btab_1", "--force"}, "/v1/browser/close", `"force":true`},
		{[]string{"browser", "handoff-resume", "--tab-id", "btab_1", "--action", "completed", "--note", "done"}, "/v1/browser/handoff-resume", `"action":"completed"`},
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

	// bot create in Agent Run requires --offer (exit code 5).
	_, errOut, err := runCLI([]string{"bot", "create", "--name", "qa"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitConflict {
		t.Fatalf("expected exit 5 common.conflict without --offer in Agent Run, got err=%v stderr=%q", err, errOut)
	}
	if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeConflict || prob.Details["reason"] != "offer_required" {
		t.Fatalf("expected common.conflict with offer_required reason, got %+v", prob)
	}
	if _, _, err := runCLI([]string{"bot", "create", "--offer", "--name", "qa", "--role", "tester", "--engine", "native"}, nil); err != nil {
		t.Fatalf("bot create --offer failed: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/bots/offer" || !strings.Contains(req.Body, `"name":"qa"`) {
		t.Fatalf("unexpected bot create --offer request: %+v", req)
	}

	// GitHub subcommands over unified /v1/github/*.
	if _, _, err := runCLI([]string{"github", "status", "--require-workflow-scope"}, nil); err != nil {
		t.Fatalf("github status: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/github/status" || !strings.Contains(req.Query, "require_workflow_scope=true") {
		t.Fatalf("unexpected github status req: %+v", req)
	}
	if _, _, err := runCLI([]string{"github", "pr-view", "LunaY77/ello#223", "--refresh"}, nil); err != nil {
		t.Fatalf("github pr-view: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/github/pr" || !strings.Contains(req.Query, "refresh=true") {
		t.Fatalf("unexpected github pr-view req: %+v", req)
	}
	if _, _, err := runCLI([]string{"automation", "watch-pr", "LunaY77/ello#223", "--bot", "lead", "--for", "30m", "--max-fix", "2"}, nil); err != nil {
		t.Fatalf("automation watch-pr: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/github/watch-pr" || !strings.Contains(req.Body, `"timeout_seconds":1800`) {
		t.Fatalf("unexpected automation watch-pr req: %+v", req)
	}
	if _, _, err := runCLI([]string{"automation", "unwatch", "wait_1"}, nil); err != nil {
		t.Fatalf("automation unwatch: %v", err)
	}
	if req := mb.lastRequest(t); req.Method != http.MethodDelete || req.Path != "/v1/github/watch-pr/wait_1" {
		t.Fatalf("unexpected automation unwatch req: %+v", req)
	}
}

func TestItemsTerminalDelegateMailAndWorktreeUnifiedV1(t *testing.T) {
	mb := newMockBackend(t)
	_ = setupBridgeEnv(t, mb.server.URL)

	// items over /v1/items*
	if out, _, err := runCLI([]string{"items", "list", "--status", "in_progress", "--root-only"}, nil); err != nil || !strings.Contains(out, `"witem_1"`) {
		t.Fatalf("items list = (%q, %v)", out, err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/items" {
		t.Fatalf("expected /v1/items, got %+v", req)
	}
	if out, _, err := runCLI([]string{"items", "show", "witem_1"}, nil); err != nil || !strings.Contains(out, `"revision":4`) {
		t.Fatalf("items show = (%q, %v)", out, err)
	}
	if _, _, err := runCLI([]string{"items", "create", "--title", "New Task", "--priority", "p1", "--depends-on", "witem_1", "--idempotency-key", "idem-item-1"}, nil); err != nil {
		t.Fatalf("items create: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/items" || req.Headers.Get("Idempotency-Key") != "idem-item-1" {
		t.Fatalf("unexpected items create req: %+v", req)
	}
	if _, _, err := runCLI([]string{"items", "update", "witem_1", "--expected-revision", "4", "--status", "waiting", "--waiting-note", "CI"}, nil); err != nil {
		t.Fatalf("items update: %v", err)
	}
	if _, _, err := runCLI([]string{"items", "done", "witem_1"}, nil); err != nil {
		t.Fatalf("items done: %v", err)
	}
	if req := mb.lastRequest(t); req.Method != http.MethodPatch || req.Path != "/v1/items/witem_1" || !strings.Contains(req.Body, `"status":"done"`) {
		t.Fatalf("unexpected items done req: %+v", req)
	}

	// terminal over /v1/workbench/*
	if _, _, err := runCLI([]string{"terminal", "run", "--command", "echo ok", "--ready-port", "8080", "--lease", "session"}, nil); err != nil {
		t.Fatalf("terminal run: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/workbench/terminals/run" || !strings.Contains(req.Body, `"wait_port":8080`) {
		t.Fatalf("unexpected terminal run req: %+v", req)
	}
	if _, _, err := runCLI([]string{"terminal", "stage", "--command", "pnpm dev", "--ready-port", "5173", "--url", "http://127.0.0.1:5173"}, nil); err != nil {
		t.Fatalf("terminal stage: %v", err)
	}
	if out, _, err := runCLI([]string{"terminal", "list"}, nil); err != nil || !strings.Contains(out, `"lease_1"`) {
		t.Fatalf("terminal list = (%q, %v)", out, err)
	}
	if _, _, err := runCLI([]string{"terminal", "cleanup", "--all-owned"}, nil); err != nil {
		t.Fatalf("terminal cleanup: %v", err)
	}

	// delegate, wait, mail over unified /v1/*
	if _, _, err := runCLI([]string{"delegate", "start", "--to", "bot:developer", "--title", "Non-Git task", "--model", "gpt-5-mini", "--wait-timeout", "300", "--idempotency-key", "idem-del-1"}, nil); err != nil {
		t.Fatalf("delegate start: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/delegate/start" || req.Headers.Get("Idempotency-Key") != "idem-del-1" {
		t.Fatalf("unexpected delegate start req: %+v", req)
	}
	if _, _, err := runCLI([]string{"delegate", "followup", "stask_1", "--instruction", "add tests", "--fresh"}, nil); err != nil {
		t.Fatalf("delegate followup: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/delegate/followup" || !strings.Contains(req.Body, `"fresh":true`) {
		t.Fatalf("unexpected delegate followup req: %+v", req)
	}
	if _, _, err := runCLI([]string{"delegate", "done", "stask_1", "--summary", "all green", "--artifact", "file:items/wi_1/artifacts/report.md:Report"}, nil); err != nil {
		t.Fatalf("delegate done: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/delegate/done" || !strings.Contains(req.Body, `"dispatch_id":"sdsp_100"`) {
		t.Fatalf("unexpected delegate done req: %+v", req)
	}
	if _, _, err := runCLI([]string{"wait", "create", "--kind", "delegate_settled", "--ref", "sdsp_100", "--timeout", "600"}, nil); err != nil {
		t.Fatalf("wait create: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/waits" {
		t.Fatalf("expected /v1/waits, got %+v", req)
	}
	if _, _, err := runCLI([]string{"wait", "list", "--state", "active"}, nil); err != nil {
		t.Fatalf("wait list: %v", err)
	}
	if _, _, err := runCLI([]string{"wait", "cancel", "ewait_1"}, nil); err != nil {
		t.Fatalf("wait cancel: %v", err)
	}
	if _, _, err := runCLI([]string{"mail", "send", "--to", "lead", "--body", "done", "--kind", "handoff", "--idempotency-key", "idem-mail-1"}, nil); err != nil {
		t.Fatalf("mail send: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/mail/send" || req.Headers.Get("Idempotency-Key") != "idem-mail-1" {
		t.Fatalf("unexpected mail send req: %+v", req)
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

	// worktree over unified /v1/*
	if _, _, err := runCLI([]string{"worktree", "ps"}, nil); err != nil {
		t.Fatalf("worktree ps: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/worktrees/ps" {
		t.Fatalf("expected /v1/worktrees/ps, got %+v", req)
	}
	if _, _, err := runCLI([]string{"worktree", "list", "--project", "proj_100"}, nil); err != nil {
		t.Fatalf("worktree list: %v", err)
	}
	if _, _, err := runCLI([]string{"worktree", "create", "--branch", "feat/demo", "--lease=false", "--lease-mode", "shared_readonly"}, nil); err != nil {
		t.Fatalf("worktree create: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/projects/proj_100/worktrees" || !strings.Contains(req.Body, `"acquire_lease":false`) {
		t.Fatalf("worktree create unexpected req: %+v", req)
	}
	if _, _, err := runCLI([]string{"worktree", "release", "wt_1", "--delete", "--delete-branch"}, nil); err != nil {
		t.Fatalf("worktree release: %v", err)
	}
	if _, _, err := runCLI([]string{"worktree", "handover", "wt_1", "--to", "developer", "--instruction", "review", "--expected-revision", "2"}, nil); err != nil {
		t.Fatalf("worktree handover: %v", err)
	}
}

func TestSecurityAntiTokenLeakAndUDSTransportAndErrorEnvelope(t *testing.T) {
	mb := newMockBackend(t)
	tmp := setupHostEnv(t, mb.server.URL)

	// 1. Refuse cleartext non-loopback HTTP with token.
	_, errOut, err := runCLI([]string{"devices", "list", "--base-url", "http://remote.example.com:18421", "--token", "secret"}, nil)
	if err == nil {
		t.Fatal("expected cleartext remote token request to fail")
	}
	prob := decodeProblemDetail(t, errOut)
	if prob.Code != output.CodeInvalidRequest || prob.Details["reason"] != "invalid_base_url" || prob.Hint == "" {
		t.Fatalf("expected common.invalid_request (invalid_base_url) RFC 9457 error, got %+v", prob)
	}

	// 2. Refuse non-loopback Agent Run URL even over HTTPS.
	setupBridgeEnv(t, mb.server.URL)
	t.Setenv("ELLO_URL", "https://remote.example.com")
	_, errOut, err = runCLI([]string{"browser", "tabs"}, nil)
	if err == nil {
		t.Fatal("expected remote Agent Run endpoint to fail")
	}
	if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeAuthUnauthenticated || prob.Details["reason"] != "invalid_agent_endpoint" {
		t.Fatalf("expected auth.unauthenticated (invalid_agent_endpoint), got %+v", prob)
	}

	// 3. Unknown flag yields flat RFC 9457 common.invalid_request JSON with exit code 2.
	_, errOut, err = runCLI([]string{"memory", "search", "--nonexistent-flag"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
		t.Fatalf("expected exit 2 common.invalid_request, got err=%v stderr=%q", err, errOut)
	}
	if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeInvalidRequest || prob.Details["reason"] != "invalid_args" {
		t.Fatalf("expected common.invalid_request (invalid_args), got %+v", prob)
	}

	// 4. UDS transport + ELLO_RUN_AUTH_FILE fallback for unified /v1/ endpoints.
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
	authJSON := `{"url":"unix://` + filepath.ToSlash(sockPath) + `","run_token":"uds-secret","run_id":"run_uds","bot_id":"bot_uds"}`
	if err := os.WriteFile(authFile, []byte(authJSON), 0o600); err != nil {
		t.Fatalf("write run_auth.json: %v", err)
	}
	clearAllElloEnv(t, tmp)
	t.Setenv("ELLO_RUN_AUTH_FILE", authFile)

	out, errOut, err := runCLI([]string{"browser", "tabs"}, nil)
	if err != nil || !strings.Contains(out, `"ok":true`) {
		t.Fatalf("UDS browser tabs via run_auth.json = (%q, stderr=%q, err=%v)", out, errOut, err)
	}
	if mb.requestCount() != 0 {
		t.Fatal("expected UDS request not to touch TCP mock backend")
	}
}

func TestPathGuardBlocksUNCMixedSlashDotDotAndDoctorHardening(t *testing.T) {
	mb := newMockBackend(t)
	tmp := setupHostEnv(t, mb.server.URL)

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
		if err := clictx.ValidateLocalFilePath(bad); err == nil {
			t.Fatalf("expected clictx.ValidateLocalFilePath(%q) to fail", bad)
		}
		if _, _, err := runCLI([]string{"token", "--data-dir", bad}, nil); err == nil {
			t.Fatalf("expected token --data-dir %q to fail", bad)
		}
	}

	// ELLO_RUN_AUTH_FILE rejects UNC paths.
	t.Setenv("ELLO_RUN_AUTH_FILE", `\\127.0.0.1\c$\Windows\win.ini`)
	_, errOut, err := runCLI([]string{"browser", "tabs"}, nil)
	if err == nil {
		t.Fatal("expected UNC ELLO_RUN_AUTH_FILE to fail")
	}
	if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeAuthUnauthenticated || prob.Details["reason"] != "agent_auth_incomplete" {
		t.Fatalf("expected auth.unauthenticated (agent_auth_incomplete), got %+v", prob)
	}
	t.Setenv("ELLO_RUN_AUTH_FILE", "")

	// doctor validates Agent Run endpoint URL and rejects non-loopback hosts.
	if out, _, err := runCLI([]string{"doctor", "--url", "http://192.168.1.10:18421", "--run-token", "ert_tok"}, nil); err == nil || !strings.Contains(out, `"ok":false`) {
		t.Fatalf("expected doctor Agent Run non-loopback to fail, got out=%q err=%v", out, err)
	}

	// doctor allows missing api.token in a safe fresh dir, but fails on empty api.token or '..' data-dir.
	freshDir := filepath.Join(tmp, "fresh_uninit")
	if err := os.MkdirAll(freshDir, 0o700); err != nil {
		t.Fatalf("mkdir freshDir: %v", err)
	}
	if out, _, err := runCLI([]string{"doctor", "--data-dir", freshDir}, nil); err != nil || !strings.Contains(out, `"ok":true`) {
		t.Fatalf("expected doctor with missing api.token in safe dir to pass, got out=%q err=%v", out, err)
	}
	emptyTokDir := filepath.Join(tmp, "empty_tok_dir")
	if err := os.MkdirAll(emptyTokDir, 0o700); err != nil {
		t.Fatalf("mkdir emptyTokDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(emptyTokDir, "api.token"), []byte("   \n"), 0o600); err != nil {
		t.Fatalf("write empty api.token: %v", err)
	}
	if out, _, err := runCLI([]string{"doctor", "--data-dir", emptyTokDir}, nil); err == nil || !strings.Contains(out, `"ok":false`) {
		t.Fatalf("expected doctor to fail on empty api.token, got out=%q err=%v", out, err)
	}

	traversalDir := tmp + string(os.PathSeparator) + "sub" + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "fresh_uninit"
	if out, _, err := runCLI([]string{"doctor", "--data-dir", traversalDir}, nil); err == nil || !strings.Contains(out, `"ok":false`) {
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
	clearAllElloEnv(t, tmp)
	t.Setenv("ELLO_URL", mb.server.URL)
	t.Setenv("ELLO_API_TOKEN", "secret_api_tok_xyz")
	t.Setenv("ELLO_RUN_TOKEN", "secret_run_tok_xyz")

	helpInvocations := [][]string{
		{"--help"},
		{"mail", "--help"},
		{"bot", "--help"},
		{"items", "--help"},
		{"items", "update", "--help"},
		{"browser", "--help"},
		{"browser", "open", "--help"},
		{"worktree", "--help"},
		{"terminal", "cleanup", "--help"},
		{"memory", "search", "--help"},
		{"approvals", "--help"},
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

	// Host token lazy resolution on devices list (requires host shell without Agent Run markers).
	t.Setenv("ELLO_RUN_TOKEN", "")
	if _, _, err := runCLI([]string{"devices", "list"}, nil); err != nil {
		t.Fatalf("devices list with ELLO_API_TOKEN failed: %v", err)
	}
	if got := mb.lastRequest(t).Headers.Get("Authorization"); got != "Bearer secret_api_tok_xyz" {
		t.Fatalf("expected lazy ELLO_API_TOKEN auth header on devices list, got %q", got)
	}

	// Explicit --token flag takes precedence over environment variables.
	if _, _, err := runCLI([]string{"devices", "list", "--token", "explicit_api_tok"}, nil); err != nil {
		t.Fatalf("devices list with explicit --token failed: %v", err)
	}
	if got := mb.lastRequest(t).Headers.Get("Authorization"); got != "Bearer explicit_api_tok" {
		t.Fatalf("expected explicit --token precedence, got %q", got)
	}

	// Scoped Agent Run sends ELLO_RUN_TOKEN to unified /v1/bots and /v1/browser/tabs
	// even if a host token env var were present.
	t.Setenv("ELLO_RUN_TOKEN", "secret_run_tok_xyz")
	if _, _, err := runCLI([]string{"bot", "list"}, nil); err != nil {
		t.Fatalf("bot list in agent env failed: %v", err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/bots" || req.Headers.Get("Authorization") != "Bearer secret_run_tok_xyz" {
		t.Fatalf("expected bot list in agent env to call /v1/bots with ELLO_RUN_TOKEN, got %+v", req)
	}
	if _, _, err := runCLI([]string{"browser", "tabs", "--run-token", "explicit_run_tok"}, nil); err != nil {
		t.Fatalf("browser tabs with explicit --run-token failed: %v", err)
	}
	if got := mb.lastRequest(t).Headers.Get("Authorization"); got != "Bearer explicit_run_tok" {
		t.Fatalf("expected explicit --run-token precedence, got %q", got)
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
		case r.Method == http.MethodGet && r.URL.Path == "/v1/items":
			_, _ = w.Write([]byte(`{"items":[{"id":"witem_2","title":"Blocked Task","status":"planned","priority":"p1","owner_bot_name":"developer","blocked_by_item_ids":["witem_1"],"revision":2}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/items/witem_2":
			_, _ = w.Write([]byte(`{"id":"witem_2","title":"Blocked Task","status":"planned","priority":"p1","owner_bot_name":"developer","blocked_by_item_ids":["witem_1"],"revision":6}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/items/witem_2":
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
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
		t.Fatalf("expected exit code 2 for --status needs_you, got err=%v", err)
	}
	if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeInvalidRequest || !strings.Contains(prob.Hint, "ello ask") {
		t.Fatalf("expected common.invalid_request with ello ask hint, got %+v", prob)
	}
	mu.Lock()
	if len(requests) != 0 {
		t.Fatalf("expected zero HTTP requests for rejected items create, got %d", len(requests))
	}
	mu.Unlock()

	// 2. Agent items update without --expected-revision omits expected_revision so server runs atomic auto-revision CAS.
	if _, _, err := runCLI([]string{"items", "update", "witem_2", "--status", "in_progress"}, nil); err != nil {
		t.Fatalf("items update without --expected-revision failed: %v", err)
	}
	mu.Lock()
	if len(requests) != 1 || requests[0].Method != http.MethodPatch || requests[0].Path != "/v1/items/witem_2" || strings.Contains(requests[0].Body, "expected_revision") {
		t.Fatalf("expected single auto-revision PATCH in Agent Run mode, got %+v", requests)
	}
	requests = nil
	mu.Unlock()

	// 3. items update with explicit --expected-revision 9 strictly forwards 9 without GET.
	if _, _, err := runCLI([]string{"items", "update", "witem_2", "--expected-revision", "9", "--status", "in_progress"}, nil); err != nil {
		t.Fatalf("items update explicit revision failed: %v", err)
	}
	mu.Lock()
	if len(requests) != 1 || requests[0].Method != http.MethodPatch || !strings.Contains(requests[0].Body, `"expected_revision":9`) {
		t.Fatalf("expected single PATCH with expected_revision=9, got %+v", requests)
	}
	requests = nil
	mu.Unlock()

	// 4. items list surfaces blocked_by_item_ids in compact JSON.
	outJSON, _, err := runCLI([]string{"items", "list"}, nil)
	if err != nil || !strings.Contains(outJSON, `"blocked_by_item_ids":["witem_1"]`) {
		t.Fatalf("items list json missing blocked_by_item_ids: out=%q err=%v", outJSON, err)
	}

	// 5. Standalone host mode auto-fetches revision via GET /v1/items/:id then PATCHes with 6.
	setupHostEnv(t, srv.URL)
	mu.Lock()
	requests = nil
	mu.Unlock()

	if _, _, err := runCLI([]string{"items", "update", "witem_2", "--status", "in_progress"}, nil); err != nil {
		t.Fatalf("standalone items update failed: %v", err)
	}
	mu.Lock()
	if len(requests) != 2 || requests[0].Path != "/v1/items/witem_2" || requests[1].Path != "/v1/items/witem_2" || !strings.Contains(requests[1].Body, `"expected_revision":6`) {
		t.Fatalf("unexpected standalone host items update requests: %+v", requests)
	}
	mu.Unlock()
}

func TestBrowserProfilesAndOpenErgonomics(t *testing.T) {
	var (
		mu           sync.Mutex
		profilesJSON string
		requests     []recordedRequest
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, recordedRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Headers: r.Header.Clone(), Body: string(raw)})
		profJSON := profilesJSON
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/browser/profiles":
			_, _ = w.Write([]byte(profJSON))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/browser/open":
			_, _ = w.Write([]byte(`{"id":"btab_9","profile_id":"bprof_auto","url":"https://example.com","title":"Example"}`))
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

	// Part A: Scoped Agent Run mode calls unified /v1/browser/* with ELLO_RUN_TOKEN.
	setupBridgeEnv(t, srv.URL)
	mu.Lock()
	profilesJSON = `{"items":[{"id":"bprof_bot_1","name":"Bot Profile","scope_kind":"bot","owner_id":"bot_1","partition_key":"persist:bprof_bot_1"}]}`
	mu.Unlock()

	outAgentJSON, errOut, err := runCLI([]string{"browser", "profiles", "--scope-kind", "bot"}, nil)
	if err != nil || !strings.Contains(outAgentJSON, "bprof_bot_1") || strings.Contains(errOut, "MISSING_AUTH") {
		t.Fatalf("agent browser profiles json = (%q, stderr=%q, err=%v)", outAgentJSON, errOut, err)
	}
	if req := lastReq(); req.Method != http.MethodGet || req.Path != "/v1/browser/profiles" || !strings.Contains(req.Query, "scope_kind=bot") || req.Headers.Get("Authorization") != "Bearer ert_run_tok" {
		t.Fatalf("unexpected agent browser profiles request: %+v", req)
	}

	mu.Lock()
	requests = nil
	mu.Unlock()
	outOpenJSON, errOut, err := runCLI([]string{"browser", "open", "https://example.com"}, nil)
	if err != nil || !strings.Contains(outOpenJSON, "btab_9") || strings.Contains(errOut, "MISSING_AUTH") {
		t.Fatalf("agent browser open without --profile-id = (%q, stderr=%q, err=%v)", outOpenJSON, errOut, err)
	}
	mu.Lock()
	if len(requests) != 1 || requests[0].Path != "/v1/browser/open" || !strings.Contains(requests[0].Body, `"profile_id":""`) {
		t.Fatalf("expected single /v1/browser/open request with empty profile_id, got %+v", requests)
	}
	mu.Unlock()

	if _, errOut, err := runCLI([]string{"browser", "open", "https://a.test", "--url", "https://b.test"}, nil); err == nil {
		t.Fatalf("expected common.validation_error when both positional url and --url are set")
	} else if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeValidationError {
		t.Fatalf("expected common.validation_error, got %+v", prob)
	}

	// Part B: Standalone Host CLI mode uses the same unified /v1/browser/* endpoints.
	setupHostEnv(t, srv.URL)
	t.Setenv("ELLO_TOKEN", "admin-tok")
	mu.Lock()
	profilesJSON = `{"items":[{"id":"bprof_only","name":"Main","scope_kind":"global","partition_key":"persist:main"}]}`
	requests = nil
	mu.Unlock()

	outPubJSON, _, err := runCLI([]string{"browser", "profiles", "--scope-kind", "global"}, nil)
	if err != nil || !strings.Contains(outPubJSON, "bprof_only") {
		t.Fatalf("standalone browser profiles json = (%q, %v)", outPubJSON, err)
	}
	if req := lastReq(); req.Method != http.MethodGet || req.Path != "/v1/browser/profiles" || !strings.Contains(req.Query, "scope_kind=global") || req.Headers.Get("Authorization") != "Bearer admin-tok" {
		t.Fatalf("unexpected standalone browser profiles request: %+v", req)
	}

	if outHostOpen, errOut, err := runCLI([]string{"browser", "open", "https://example.net", "--base-url", srv.URL, "--token", "admin-tok"}, nil); err != nil || !strings.Contains(outHostOpen, "btab_9") {
		t.Fatalf("standalone host browser open failed: err=%v stderr=%q out=%s", err, errOut, outHostOpen)
	}
	if req := lastReq(); req.Path != "/v1/browser/open" || req.Headers.Get("Authorization") != "Bearer admin-tok" {
		t.Fatalf("unexpected standalone browser open request: %+v", req)
	}
}

func TestControlPlaneDiscoveryAndFailClosedBoundary(t *testing.T) {
	mb := newMockBackend(t)
	tmp := t.TempDir()
	clearAllElloEnv(t, tmp)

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

	// 1. Standalone host discovers live server.json URL and loads disk api.token.
	if out, _, err := runCLI([]string{"bot", "list"}, nil); err != nil || !strings.Contains(out, "developer") {
		t.Fatalf("standalone bot list via server.json = (%q, %v)", out, err)
	}
	if req := mb.lastRequest(t); req.Path != "/v1/bots" || req.Headers.Get("Authorization") != "Bearer disk_local_admin_secret" {
		t.Fatalf("expected standalone /v1/bots with disk api.token, got %+v", req)
	}

	// 2. Scoped Agent Run: devices list & token hard-blocked with HOST_TOKEN_REQUIRED (exit 3).
	t.Setenv("ELLO_URL", mb.server.URL)
	t.Setenv("ELLO_RUN_TOKEN", "ert_scoped_run_999")

	for _, blocked := range [][]string{{"token"}, {"devices", "list"}} {
		_, errOut, err := runCLI(blocked, nil)
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
			t.Fatalf("%v in Agent Run: expected exit 3, got err=%v stderr=%q", blocked, err, errOut)
		}
		if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeAuthHostTokenRequired {
			t.Fatalf("%v in Agent Run: expected auth.host_token_required, got %+v", blocked, prob)
		}
	}

	// 3. doctor in Agent Run reports mode=agent_run and fail-closed credentials boundary.
	docOut, _, err := runCLI([]string{"doctor", "--ping"}, nil)
	if err != nil || !strings.Contains(docOut, `"ok":true`) || !strings.Contains(docOut, `"mode":"agent_run"`) || !strings.Contains(docOut, `"scoped_agent_run_fail_closed"`) {
		t.Fatalf("doctor in agent mode = (%q, %v)", docOut, err)
	}

	// 4. Connection refused yields actionable CONNECTION_REFUSED with ello doctor hint.
	setupHostEnv(t, mb.server.URL)
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen temp port: %v", err)
	}
	closedURL := "http://" + closedLn.Addr().String()
	_ = closedLn.Close()
	_, connErrOut, connErr := runCLI([]string{"devices", "list", "--base-url", closedURL}, nil)
	if connErr == nil {
		t.Fatal("expected connection refused error")
	}
	var connExit *ExitError
	if !errors.As(connErr, &connExit) || connExit.Code != output.ExitRetryable {
		t.Fatalf("expected exit 6 (ExitRetryable) on connection refused, got err=%v stderr=%s", connErr, connErrOut)
	}
	if prob := decodeProblemDetail(t, connErrOut); prob.Code != output.CodeServiceUnavailable || !prob.Retryable || prob.Details["reason"] != "connection_refused" || !strings.Contains(prob.Detail, closedURL) || !strings.Contains(prob.Hint, "ello doctor") {
		t.Fatalf("expected actionable common.service_unavailable (connection_refused) error, got %+v", prob)
	}
}

func TestCLIEndpointDiscoveryAndDefault18421Fallback(t *testing.T) {
	homeDir := t.TempDir()
	clearAllElloEnv(t, homeDir)
	t.Setenv("ELLO_DATA_DIR", "")
	t.Setenv("ELLO_HOME", "")

	// 1. Default endpoint falls back to http://127.0.0.1:18421.
	out, errOut, err := runCLI([]string{"doctor"}, nil)
	if err != nil {
		t.Fatalf("doctor default fallback failed: err=%v stderr=%s", err, errOut)
	}
	var docResp struct {
		OK      bool   `json:"ok"`
		BaseURL string `json:"base_url"`
	}
	if uErr := json.Unmarshal([]byte(out), &docResp); uErr != nil || !docResp.OK || docResp.BaseURL != "http://127.0.0.1:18421" {
		t.Fatalf("expected default fallback http://127.0.0.1:18421, got err=%v out=%s", uErr, out)
	}

	// 2. Live ~/.ello/run/server.json is automatically discovered.
	mb := newMockBackend(t)
	defaultRunDir := filepath.Join(homeDir, ".ello", "run")
	if err := os.MkdirAll(defaultRunDir, 0o700); err != nil {
		t.Fatalf("mkdir ~/.ello/run: %v", err)
	}
	liveJSON := fmt.Sprintf(`{"url":%q,"pid":%d,"started_at":"2026-12-20T00:00:00Z"}`, mb.server.URL, os.Getpid())
	if err := os.WriteFile(filepath.Join(defaultRunDir, "server.json"), []byte(liveJSON), 0o600); err != nil {
		t.Fatalf("write server.json: %v", err)
	}
	out, errOut, err = runCLI([]string{"doctor", "--ping"}, nil)
	if err != nil || !strings.Contains(out, mb.server.URL) || !strings.Contains(out, `"reachable":true`) {
		t.Fatalf("doctor via ~/.ello/run/server.json failed: err=%v stderr=%s out=%s", err, errOut, out)
	}

	// 3. Explicit --url overrides discovery.
	out, errOut, err = runCLI([]string{"doctor", "--url", "http://127.0.0.1:18499"}, nil)
	if err != nil || !strings.Contains(out, `"base_url":"http://127.0.0.1:18499"`) {
		t.Fatalf("doctor --url override failed: err=%v stderr=%s out=%s", err, errOut, out)
	}

	// 4. Stale PID falls back cleanly to 127.0.0.1:18421.
	customHome := t.TempDir()
	customRunDir := filepath.Join(customHome, "run")
	_ = os.MkdirAll(customRunDir, 0o700)
	_ = os.WriteFile(filepath.Join(customRunDir, "server.json"), []byte(`{"url":"http://127.0.0.1:19999","pid":99999999}`), 0o600)
	t.Setenv("ELLO_HOME", customHome)
	out, errOut, err = runCLI([]string{"doctor"}, nil)
	if err != nil || !strings.Contains(out, `"base_url":"http://127.0.0.1:18421"`) {
		t.Fatalf("doctor stale PID fallback failed: err=%v stderr=%s out=%s", err, errOut, out)
	}

	// 5. Repeatable --connector flag on bot create --offer sends connector_ids intact.
	setupBridgeEnv(t, mb.server.URL)
	if _, errOut, err := runCLI([]string{
		"bot", "create", "--offer",
		"--name", "ConnBot",
		"--role", "Connector helper",
		"--connector", "conn_feishu_1",
		"--connector", "conn_github_2",
	}, nil); err != nil {
		t.Fatalf("bot create --offer --connector failed: err=%v stderr=%s", err, errOut)
	}
	if lastReq := mb.lastRequest(t); lastReq.Path != "/v1/bots/offer" || !strings.Contains(lastReq.Body, `"connector_ids":["conn_feishu_1","conn_github_2"]`) {
		t.Fatalf("expected connector_ids in offer request body, got %+v", lastReq)
	}
}

func TestBrowserActionAndBatchInteractiveApprovalTimeout(t *testing.T) {
	var gotPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":              true,
			"browser_tab_id":  "btab_cli_1",
			"completed_steps": 1,
		})
	}))
	defer srv.Close()

	setupBridgeEnv(t, srv.URL)
	if _, errOut, err := runCLI([]string{"browser", "action", "--tab-id", "btab_cli_1", "--action", "fill", "--selector", "#q", "--value", "hi"}, nil); err != nil {
		t.Fatalf("ello browser action failed: err=%v stderr=%s", err, errOut)
	}
	if _, errOut, err := runCLI([]string{"browser", "batch", "--tab-id", "btab_cli_1", "--steps-json", `[{"action":"click","selector":"#go"}]`}, nil); err != nil {
		t.Fatalf("ello browser batch failed: err=%v stderr=%s", err, errOut)
	}
	if len(gotPaths) != 2 || gotPaths[0] != "/v1/browser/action" || gotPaths[1] != "/v1/browser/batch" {
		t.Fatalf("unexpected browser paths: %v", gotPaths)
	}
}
