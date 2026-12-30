package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/cli/internal/clictx"
	"github.com/LunaY77/ello/cli/internal/commands/system"
	"github.com/LunaY77/ello/cli/internal/output"
	"github.com/LunaY77/ello/cli/internal/transport"
)

func TestAXSemanticExitCodesAndRFC9457RetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
		switch r.URL.Path {
		case "/v1/items/item_404":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"type":"urn:ello:error:common.not_found","title":"Not Found","status":404,"detail":"work item not found","code":"common.not_found","origin":"client","retryable":false}`))
		case "/v1/items/item_405":
			w.Header().Set("X-Trace-ID", "4bf92f3577b34da6a3ce929d0e0e4736")
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = w.Write([]byte(`{"type":"urn:ello:error:common.method_not_allowed","title":"Method Not Allowed","status":405,"detail":"method not allowed","code":"common.method_not_allowed","origin":"client","retryable":false}`))
		case "/v1/items/item_409":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"type":"urn:ello:error:common.revision_conflict","title":"Revision Conflict","status":409,"detail":"stale revision","code":"common.revision_conflict","origin":"client","retryable":true}`))
		case "/v1/items/item_403":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"type":"urn:ello:error:auth.forbidden","title":"Forbidden","status":403,"detail":"scope denied","code":"auth.forbidden","origin":"client","retryable":false}`))
		case "/v1/items/item_429":
			w.Header().Set("Retry-After", "12")
			w.Header().Set("X-Request-ID", "req_429")
			w.Header().Set("X-Trace-ID", "abcdef0123456789abcdef0123456789")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"type":"urn:ello:error:common.rate_limited","title":"Rate Limited","status":429,"detail":"slow down","code":"common.rate_limited","origin":"client","retryable":true,"retry_after_seconds":5}`))
		case "/v1/items/item_502_auth":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"type":"urn:ello:error:harness.auth_required","title":"Harness Auth Required","status":502,"detail":"sign in required","code":"harness.auth_required","origin":"upstream","retryable":false}`))
		case "/v1/items/item_503":
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"type":"urn:ello:error:common.service_unavailable","title":"Service Unavailable","status":503,"detail":"server draining","code":"common.service_unavailable","origin":"system","retryable":true}`))
		case "/v1/items/item_ok":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"item_ok","title":"Ready","status":"planned","revision":1}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	setupHostEnv(t, srv.URL)

	// Exit 0: success compact single-line JSON.
	out, stderr, err := runCLI([]string{"items", "show", "item_ok"}, nil)
	if err != nil || stderr != "" {
		t.Fatalf("expected exit 0 clean stdout, got err=%v stderr=%q", err, stderr)
	}
	if strings.Count(strings.TrimRight(out, "\n"), "\n") != 0 {
		t.Fatalf("expected compact single-line JSON, got multiline:\n%s", out)
	}

	// Exit 2: removed --text flag rejected AND HTTP 405 Method Not Allowed.
	_, errOut, err := runCLI([]string{"items", "show", "item_ok", "--text"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
		t.Fatalf("expected exit 2 for removed --text flag, got err=%v stderr=%q", err, errOut)
	}
	_, errOut, err = runCLI([]string{"items", "show", "item_405"}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
		t.Fatalf("expected exit 2 for HTTP 405, got err=%v stderr=%q", err, errOut)
	}
	if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeMethodNotAllowed || prob.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("expected common.method_not_allowed with X-Trace-ID fallback, got %+v", prob)
	}

	// Exit 3: 403 forbidden AND 502 harness.auth_required.
	_, errOut, err = runCLI([]string{"items", "show", "item_403"}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
		t.Fatalf("expected exit 3 for 403, got err=%v stderr=%q", err, errOut)
	}
	if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeAuthForbidden {
		t.Fatalf("expected auth.forbidden, got %+v", prob)
	}
	_, errOut, err = runCLI([]string{"items", "show", "item_502_auth"}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
		t.Fatalf("expected exit 3 for 502 harness.auth_required, got err=%v stderr=%q", err, errOut)
	}
	if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeHarnessAuthRequired || prob.Origin != output.OriginUpstream {
		t.Fatalf("expected harness.auth_required upstream problem, got %+v", prob)
	}

	// Exit 4: 404 not found.
	_, errOut, err = runCLI([]string{"items", "show", "item_404"}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitNotFound {
		t.Fatalf("expected exit 4 for 404, got err=%v stderr=%q", err, errOut)
	}
	if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeNotFound {
		t.Fatalf("expected common.not_found, got %+v", prob)
	}

	// Exit 5: 409 revision_conflict (even though retryable:true) AND missing --yes on bot delete.
	_, errOut, err = runCLI([]string{"items", "update", "item_409", "--expected-revision", "1", "--title", "Race"}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitConflict {
		t.Fatalf("expected exit 5 for 409 conflict, got err=%v stderr=%q", err, errOut)
	}
	_, errOut, err = runCLI([]string{"bot", "delete", "bot_1"}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitConflict {
		t.Fatalf("expected exit 5 for bot delete missing --yes, got err=%v stderr=%q", err, errOut)
	}
	if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeConflict || prob.Details["reason"] != "confirmation_required" {
		t.Fatalf("expected common.conflict (confirmation_required), got %+v", prob)
	}

	// Exit 6: 429 rate limited + Retry-After header precedence + X-Request-ID/X-Trace-ID fallback, and 503 unavailable.
	_, errOut, err = runCLI([]string{"items", "show", "item_429"}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitRetryable {
		t.Fatalf("expected exit 6 for 429, got err=%v stderr=%q", err, errOut)
	}
	prob := decodeProblemDetail(t, errOut)
	if !prob.Retryable || prob.RetryAfterSeconds == nil || *prob.RetryAfterSeconds != 12 || prob.RequestID != "req_429" || prob.TraceID != "abcdef0123456789abcdef0123456789" {
		t.Fatalf("expected retryable=true, retry_after_seconds=12, request_id, trace_id, got %+v", prob)
	}
	_, errOut, err = runCLI([]string{"items", "show", "item_503"}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitRetryable {
		t.Fatalf("expected exit 6 for 503, got err=%v stderr=%q", err, errOut)
	}
}

func TestAXFailClosedAgentRunEnvNeverReadsHostAPIToken(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer srv.Close()

	// Every single Agent Run marker WITHOUT a valid run token must fail closed
	// with exit code 3 and NEVER fall back to reading disk api.token.
	markers := [][2]string{
		{"ELLO_SESSION_ID", "sess_only"},
		{"ELLO_BOT_ID", "bot_only"},
		{"ELLO_RUN_ID", "run_only"},
		{"ELLO_DISPATCH_ID", "sdsp_only"},
		{"ELLO_SWARM_ID", "swarm_only"},
		{"ELLO_ACP_SESSION_ENV_DIR", t.TempDir()},
	}
	for _, m := range markers {
		t.Run(m[0], func(t *testing.T) {
			hits = 0
			setupHostEnv(t, srv.URL) // writes disk api.token!
			t.Setenv(m[0], m[1])

			_, errOut, err := runCLI([]string{"items", "list"}, nil)
			var exitErr *ExitError
			if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
				t.Fatalf("marker %s=%s: expected exit 3 fail-closed, got err=%v stderr=%q", m[0], m[1], err, errOut)
			}
			if hits != 0 {
				t.Fatalf("SECURITY VIOLATION: marker %s=%s contacted server using host api.token (%d hits)", m[0], m[1], hits)
			}
			prob := decodeProblemDetail(t, errOut)
			if prob.Code != output.CodeAuthUnauthenticated || prob.Details["reason"] != "missing_auth" {
				t.Fatalf("expected auth.unauthenticated (missing_auth), got %+v", prob)
			}
		})
	}

	// Token-carrying Agent Run aliases MUST also trigger Agent Run isolation and
	// block host-only commands (never falling back to disk api.token).
	for _, tokEnv := range []string{"ELLO_RUN_TOKEN", "ELLO_AGENT_RUN_TOKEN"} {
		t.Run("host_block_"+tokEnv, func(t *testing.T) {
			hits = 0
			setupHostEnv(t, srv.URL)
			t.Setenv(tokEnv, "ert_scoped_alias")

			_, errOut, err := runCLI([]string{"devices", "list"}, nil)
			var exitErr *ExitError
			if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
				t.Fatalf("%s: expected exit 3 HOST_TOKEN_REQUIRED, got err=%v stderr=%q", tokEnv, err, errOut)
			}
			if hits != 0 {
				t.Fatalf("SECURITY VIOLATION: %s reached server on host-only devices list (%d hits)", tokEnv, hits)
			}
			if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeAuthHostTokenRequired {
				t.Fatalf("%s: expected auth.host_token_required, got %+v", tokEnv, prob)
			}
		})
	}
}

func TestAXHostOnlyCommandsBlockedInAgentRunEvenWithTokenOrDryRun(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	// 1. Inside an Agent Run, host-only commands MUST fail with exit 3 +
	//    HOST_TOKEN_REQUIRED even when attempting to bypass with --token or --dry-run.
	setupBridgeEnv(t, srv.URL)
	bypassAttempts := [][]string{
		{"token"},
		{"token", "--token", "wrong"},
		{"token", "--token", "ert_fake"},
		{"devices", "list", "--token", "wrong"},
		{"devices", "list", "--token", "ert_fake"},
		{"devices", "revoke", "dev_1", "--token", "wrong", "--dry-run"},
		{"devices", "revoke", "dev_1", "--dry-run"},
		{"bot", "delete", "bot_1", "--yes", "--token", "wrong", "--dry-run"},
		{"bot", "delete", "bot_1", "--yes", "--token", "ert_fake", "--dry-run"},
		{"session", "new", "--bot", "developer", "--token", "wrong", "--dry-run"},
		{"session", "send", "sess_1", "--body", "hi", "--token", "wrong", "--dry-run"},
		{"session", "stop", "sess_1", "--token", "wrong", "--dry-run"},
		{"session", "list", "--token", "wrong"},
		{"github", "policy", "show", "--token", "wrong"},
		{"github", "policy", "set", "--mode", "all", "--token", "wrong", "--dry-run"},
	}
	for _, argv := range bypassAttempts {
		_, errOut, err := runCLI(argv, nil)
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
			t.Fatalf("Agent Run bypass %v: expected exit 3, got err=%v stderr=%q", argv, err, errOut)
		}
		if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeAuthHostTokenRequired {
			t.Fatalf("Agent Run bypass %v: expected auth.host_token_required, got %+v", argv, prob)
		}
	}

	// bot create without --offer inside Agent Run MUST still reject with common.conflict (exit 5),
	// even if --token wrong and --dry-run are supplied.
	_, errOut, err := runCLI([]string{"bot", "create", "--name", "BypassBot", "--token", "wrong", "--dry-run"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitConflict {
		t.Fatalf("bot create bypass: expected exit 5 common.conflict, got err=%v stderr=%q", err, errOut)
	}
	if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeConflict || prob.Details["reason"] != "offer_required" {
		t.Fatalf("bot create bypass: expected common.conflict (offer_required), got %+v", prob)
	}

	// 2. Standalone host shell explicitly forbids passing ert_* tokens as host credentials.
	setupHostEnv(t, srv.URL)
	ertHostRejects := [][]string{
		{"token", "--token", "ert_forged_host"},
		{"logs", "--token", "ert_forged_host"},
		{"devices", "list", "--token", "ert_forged_host"},
		{"devices", "revoke", "dev_1", "--token", "ert_forged_host", "--dry-run"},
		{"bot", "delete", "bot_1", "--yes", "--token", "ert_forged_host", "--dry-run"},
		{"session", "new", "--bot", "developer", "--token", "ert_forged_host", "--dry-run"},
		{"items", "list", "--token", "ert_forged_host"},
	}
	for _, argv := range ertHostRejects {
		_, errOut, err := runCLI(argv, nil)
		exitErr = nil
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
			t.Fatalf("host ert_* %v: expected exit 3, got err=%v stderr=%q", argv, err, errOut)
		}
		if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeAuthHostTokenRequired {
			t.Fatalf("host ert_* %v: expected auth.host_token_required, got %+v", argv, prob)
		}
	}

	if hits != 0 {
		t.Fatalf("expected ZERO HTTP calls during bypass rejection tests, got %d", hits)
	}
}

func TestAXUntrustedInputDefenseAndDryRunZeroNetwork(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	setupHostEnv(t, srv.URL)

	// 1. Untrusted input patterns MUST fail locally with exit code 2 and 0 HTTP calls.
	badInputs := [][]string{
		{"items", "show", "../secret"},
		{"items", "show", "witem_1?admin=1"},
		{"items", "show", "witem_1#frag"},
		{"items", "show", "witem_1%252f"},
		{"items", "create", "--title", "hello\x07bell"},
		{"terminal", "run", "--command", "echo hi", "--cwd", "../escape"},
		{"memory", "list", "--scope", "personal"},
		{"memory", "read", "notes", "--scope", "personal"},
		{"worktree", "create", "--branch", "feat/x", "--project", "../evil", "--dry-run"},
		{"memory", "write", "notes", "--content", "hi", "--bot", "../evil", "--dry-run"},
		{"memory", "write", "notes", "--content", "hi", "--scope", "project", "--project", "../evil", "--dry-run"},
		{"memory", "delete", "notes", "--bot", "../evil", "--dry-run"},
		{"memory", "delete", "notes", "--scope", "project", "--project", "p%2f1", "--dry-run"},
		{"session", "new", "--bot", "../evil", "--dry-run"},
	}
	for _, argv := range badInputs {
		_, errOut, err := runCLI(argv, nil)
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("%v: expected exit 2 validation failure, got err=%v stderr=%q", argv, err, errOut)
		}
	}

	// 2. --dry-run across mutating commands MUST emit plan JSON with 0 HTTP calls.
	dryRunCmds := [][]string{
		{"items", "create", "--title", "Dry Item", "--idempotency-key", "k1", "--dry-run"},
		{"items", "delete", "witem_1", "--dry-run"},
		{"mail", "send", "--to", "developer", "--body", "hi", "--idempotency-key", "k2", "--dry-run"},
		{"delegate", "start", "--to", "developer", "--title", "Dry Task", "--idempotency-key", "k3", "--dry-run"},
		{"terminal", "run", "--command", "echo dry", "--dry-run"},
		{"session", "send", "sess_1", "--body", "ping", "--idempotency-key", "k4", "--dry-run"},
		{"automation", "delete", "auto_1", "--dry-run"},
		{"automation", "unwatch", "wait_1", "--dry-run"},
	}
	for _, argv := range dryRunCmds {
		out, errOut, err := runCLI(argv, nil)
		if err != nil {
			t.Fatalf("%v failed: err=%v stderr=%q", argv, err, errOut)
		}
		var plan map[string]any
		if uErr := json.Unmarshal([]byte(out), &plan); uErr != nil || plan["ok"] != true || plan["dry_run"] != true {
			t.Fatalf("%v expected dry_run=true JSON, got %q (err=%v)", argv, out, uErr)
		}
	}

	if hits != 0 {
		t.Fatalf("expected ZERO HTTP calls across all bad inputs and --dry-run tests, got %d", hits)
	}
}

func TestAX16KiBTruncationAndFieldsProjection(t *testing.T) {
	items := make([]map[string]any, 0, 80)
	for i := range 80 {
		items = append(items, map[string]any{
			"id":             fmt.Sprintf("witem_%03d", i),
			"title":          fmt.Sprintf("Item %03d", i),
			"status":         "in_progress",
			"priority":       "p1",
			"owner_bot_name": "developer",
			"description":    strings.Repeat("payload-chunk-", 25),
			"revision":       i + 1,
		})
	}
	payloadBytes, _ := json.Marshal(map[string]any{
		"items":       items,
		"next_cursor": "cur_next_page",
		"has_more":    true,
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payloadBytes)
	}))
	defer srv.Close()
	setupHostEnv(t, srv.URL)

	// 1. Default output exceeds 16 KiB -> auto-truncated cleanly to <= 16 KiB with continuation metadata.
	out, stderr, err := runCLI([]string{"items", "list"}, nil)
	if err != nil {
		t.Fatalf("items list failed: err=%v stderr=%q", err, stderr)
	}
	if len(out) > output.MaxOutputBytes {
		t.Fatalf("truncated output %d bytes exceeds 16 KiB (%d)", len(out), output.MaxOutputBytes)
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("truncated output is not valid JSON: %v", err)
	}
	if env["truncated"] != true || env["next_cursor"] != "cur_next_page" {
		t.Fatalf("expected truncated=true and next_cursor, got %+v", env)
	}

	// 2. --fields projects only requested columns so all 80 items fit well under 16 KiB.
	projOut, stderr, err := runCLI([]string{"items", "list", "--fields", "id,title"}, nil)
	if err != nil {
		t.Fatalf("items list --fields failed: err=%v stderr=%q", err, stderr)
	}
	if strings.Contains(projOut, "payload-chunk-") {
		t.Fatalf("projected output leaked unrequested description field:\n%s", projOut)
	}
	var projEnv struct {
		OK    bool             `json:"ok"`
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal([]byte(projOut), &projEnv); err != nil || !projEnv.OK || len(projEnv.Items) != 80 {
		t.Fatalf("expected all 80 projected items, got err=%v count=%d", err, len(projEnv.Items))
	}
	if _, hasDesc := projEnv.Items[0]["description"]; hasDesc {
		t.Fatalf("unexpected unrequested field in projected item: %+v", projEnv.Items[0])
	}
}

func TestWorktreeThreeTierProjectResolutionAndApprovalsHostMode(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []recordedRequest
	)
	cwdDir := t.TempDir()
	resolvedCwd, _ := filepath.EvalSymlinks(cwdDir)
	if resolvedCwd == "" {
		resolvedCwd = cwdDir
	}

	projectsResp := fmt.Sprintf(`{"items":[{"id":"proj_alpha","name":"Alpha","root_path":%q},{"id":"proj_beta","name":"Beta","root_path":"/nonexistent/beta"}]}`, resolvedCwd)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, recordedRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects":
			_, _ = w.Write([]byte(projectsResp))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/projects/proj_alpha/worktrees":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"project_id":"proj_alpha","worktree":{"id":"wt_alpha_1","project_id":"proj_alpha","branch":"feat/cwd","path":"/tmp/wt"},"items":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/worktrees/wt_alpha_1":
			_, _ = w.Write([]byte(`{"id":"wt_alpha_1","project_id":"proj_alpha","branch":"feat/cwd","path":"/tmp/wt"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/inbox":
			_, _ = w.Write([]byte(`{"items":[{"id":"inb_choice_1","kind":"choice","state":"pending","title":"Deploy?","payload":{"question":"Deploy?"}},{"id":"inb_cmd_1","kind":"cmd","state":"pending","title":"Run cmd"}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/inbox/inb_choice_1":
			_, _ = w.Write([]byte(`{"id":"inb_choice_1","kind":"choice","state":"pending","title":"Deploy?","payload":{"question":"Deploy?"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/inbox/inb_choice_1/resolve":
			_, _ = w.Write([]byte(`{"id":"inb_choice_1","state":"dismissed","outcome":"dismissed"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/bots":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"bot_host_1","name":"StandaloneBot","role":"Engineer"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	setupHostEnv(t, srv.URL)

	// 1. worktree create resolves project by CWD match (tier 2) when multiple projects exist.
	origWD, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := os.Chdir(resolvedCwd); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	out, errOut, err := runCLI([]string{"worktree", "create", "--branch", "feat/cwd"}, nil)
	if err != nil || !strings.Contains(out, `"wt_alpha_1"`) {
		t.Fatalf("worktree create CWD resolution failed: err=%v stderr=%q out=%s", err, errOut, out)
	}

	// 2. When CWD doesn't match any project and multiple projects exist -> exit 2 listing project names.
	otherDir := t.TempDir()
	_ = os.Chdir(otherDir)
	_, errOut, err = runCLI([]string{"worktree", "create", "--branch", "feat/ambig"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
		t.Fatalf("expected exit 2 AMBIGUOUS_PROJECT, got err=%v stderr=%q", err, errOut)
	}
	if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeValidationError || prob.Details["reason"] != "ambiguous_project" || !strings.Contains(prob.Detail, "Alpha") || !strings.Contains(prob.Detail, "Beta") {
		t.Fatalf("expected common.validation_error (ambiguous_project) listing Alpha & Beta, got %+v", prob)
	}

	// 3. worktree show on host.
	out, _, err = runCLI([]string{"worktree", "show", "wt_alpha_1"}, nil)
	if err != nil || !strings.Contains(out, `"wt_alpha_1"`) {
		t.Fatalf("worktree show failed: err=%v out=%s", err, out)
	}

	// 4. Host `bot create` calls POST /v1/bots directly without requiring --offer.
	out, _, err = runCLI([]string{"bot", "create", "--name", "StandaloneBot", "--role", "Engineer"}, nil)
	if err != nil || !strings.Contains(out, `"bot_host_1"`) {
		t.Fatalf("host bot create failed: err=%v out=%s", err, out)
	}

	// 5. Host `approvals list --kind tool_approval`, `approvals show`, and `approvals cancel`.
	out, _, err = runCLI([]string{"approvals", "list", "--kind", "tool_approval"}, nil)
	if err != nil || !strings.Contains(out, `"inb_cmd_1"`) || strings.Contains(out, `"inb_choice_1"`) {
		t.Fatalf("approvals list --kind tool_approval = (%q, %v)", out, err)
	}
	out, _, err = runCLI([]string{"approvals", "show", "inb_choice_1"}, nil)
	if err != nil || !strings.Contains(out, `"choice_ask"`) {
		t.Fatalf("approvals show = (%q, %v)", out, err)
	}
	out, _, err = runCLI([]string{"approvals", "cancel", "inb_choice_1", "--reason", "not needed"}, nil)
	if err != nil || !strings.Contains(out, `"cancelled":true`) {
		t.Fatalf("approvals cancel (host) = (%q, %v)", out, err)
	}
	_ = requests
}

func TestDoctorRemoteEndpointRequiresExplicitTokenAndApprovalsAgentGuidance(t *testing.T) {
	// 1. Host doctor targeting a remote non-loopback URL without --token / ELLO_API_TOKEN
	//    MUST report credentials ok=false (exit 1) even when local disk api.token exists.
	tmp := t.TempDir()
	clearAllElloEnv(t, tmp)
	if err := os.WriteFile(filepath.Join(tmp, "api.token"), []byte("local_only_secret\n"), 0o600); err != nil {
		t.Fatalf("write api.token: %v", err)
	}

	out, _, err := runCLI([]string{"doctor", "--base-url", "https://remote.example.com"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitRuntime {
		t.Fatalf("remote doctor without token: expected exit 1, got err=%v out=%s", err, out)
	}
	var doc system.DoctorReport
	if decErr := json.Unmarshal([]byte(out), &doc); decErr != nil {
		t.Fatalf("decode doctor report: %v (%s)", decErr, out)
	}
	if doc.OK || doc.LocalEndpoint || doc.Credentials.Present || doc.Credentials.Source != "none" || doc.Credentials.Boundary != "remote_explicit_token_required" {
		t.Fatalf("unexpected remote doctor report without token: %+v", doc)
	}
	credOK := true
	for _, c := range doc.Checks {
		if c.Name == "credentials" {
			credOK = c.OK
		}
	}
	if credOK {
		t.Fatalf("expected credentials check ok=false for remote endpoint without explicit token: %+v", doc.Checks)
	}

	// Remote doctor with explicit host token passes credentials check.
	outOK, _, err := runCLI([]string{"doctor", "--base-url", "https://remote.example.com", "--token", "host_bearer_tok"}, nil)
	if err != nil {
		t.Fatalf("remote doctor with explicit token failed: err=%v out=%s", err, outOK)
	}
	var docOK system.DoctorReport
	if decErr := json.Unmarshal([]byte(outOK), &docOK); decErr != nil || !docOK.OK || docOK.Credentials.Source != "explicit_token" {
		t.Fatalf("unexpected remote doctor report with token: %+v err=%v", docOK, decErr)
	}

	// Host doctor rejects ert_* passed via --token.
	outErt, _, err := runCLI([]string{"doctor", "--token", "ert_agent_tok"}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitRuntime {
		t.Fatalf("doctor --token ert_*: expected exit 1, got err=%v out=%s", err, outErt)
	}
	if !strings.Contains(outErt, `"host_token_required"`) {
		t.Fatalf("expected host_token_required boundary in doctor --token ert_* output: %s", outErt)
	}

	// 2. Agent Run approvals list with --kind soul_edit or tool_approval emits clear guidance.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	for _, kind := range []string{"soul_edit", "tool_approval"} {
		aOut, aErr, err := runCLI([]string{"approvals", "list", "--kind", kind}, nil)
		if err != nil {
			t.Fatalf("approvals list --kind %s in Agent Run failed: err=%v stderr=%q", kind, err, aErr)
		}
		var resp map[string]any
		if decErr := json.Unmarshal([]byte(aOut), &resp); decErr != nil {
			t.Fatalf("decode approvals list: %v (%s)", decErr, aOut)
		}
		guidance, _ := resp["guidance"].(string)
		if !strings.Contains(guidance, "choice_ask") || !strings.Contains(guidance, "bot_offer") {
			t.Fatalf("expected Agent Run guidance for --kind %s mentioning choice_ask & bot_offer, got: %s", kind, aOut)
		}
	}
}

func TestNonAPISubcommandJQFlagEmitsSelfRecoveryHint(t *testing.T) {
	tmp := t.TempDir()
	clearAllElloEnv(t, tmp)
	t.Setenv("ELLO_URL", "http://127.0.0.1:1")

	for _, argv := range [][]string{
		{"bot", "list", "--jq", ".items"},
		{"items", "list", "--jq=.items"},
		{"session", "list", "--jq", ".items[].id"},
	} {
		_, errOut, err := runCLI(argv, nil)
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("%v: expected exit 2, got err=%v stderr=%q", argv, err, errOut)
		}
		prob := decodeProblemDetail(t, errOut)
		if prob.Code != output.CodeInvalidRequest {
			t.Fatalf("%v: code=%q, want %q", argv, prob.Code, output.CodeInvalidRequest)
		}
		if !strings.Contains(prob.Hint, "ello api") || !strings.Contains(prob.Hint, "--fields") {
			t.Fatalf("%v: expected self-recovery hint mentioning 'ello api' and '--fields', got %q", argv, prob.Hint)
		}
	}
}

func TestStandaloneHostIdentityHintsMatchExactCommandFlags(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/bots":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"id":"bot_alpha","name":"alpha"}]}`))
		case "/v1/workbench/list":
			// Simulate generic server 422 catalog hint to verify command-specific CLI hint is not swallowed.
			w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"type":"urn:ello:error:common.validation_error","title":"Validation Error","status":422,"detail":"bot_id is required","code":"common.validation_error","origin":"client","retryable":false,"hint":"Inspect the invalid fields and fix the request payload before retrying."}`))
		default:
			w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"type":"urn:ello:error:auth.forbidden","title":"Forbidden","status":403,"detail":"bot identity required","code":"auth.forbidden","origin":"client","retryable":false,"hint":"Authenticate with a credential that holds the required role or scope."}`))
		}
	}))
	defer srv.Close()
	setupHostEnv(t, srv.URL)

	cases := []struct {
		name         string
		argv         []string
		wantExit     int
		wantSubstrs  []string
		forbidSubstr string
	}{
		{
			name:        "terminal list requires --bot",
			argv:        []string{"terminal", "list"},
			wantExit:    output.ExitValidation,
			wantSubstrs: []string{"--bot <name>", "ello terminal list --bot"},
		},
		{
			name:        "terminal run requires --bot and --session",
			argv:        []string{"terminal", "run", "--cmd", "echo hi"},
			wantExit:    output.ExitValidation,
			wantSubstrs: []string{"--bot <name>", "--session <session_id>"},
		},
		{
			name:        "delegate start requires --from-bot and --from-session",
			argv:        []string{"delegate", "start", "--to", "developer", "--title", "Fix", "--instruction", "Run"},
			wantExit:    output.ExitValidation,
			wantSubstrs: []string{"--from-bot <name>", "--from-session <session_id>"},
		},
		{
			name:        "delegate cancel requires --from-bot and --from-session",
			argv:        []string{"delegate", "cancel", "stask_1"},
			wantExit:    output.ExitValidation,
			wantSubstrs: []string{"--from-bot <name>", "--from-session <session_id>", "ello delegate cancel"},
		},
		{
			name:        "mail send requires --from-bot and --from-session",
			argv:        []string{"mail", "send", "--to", "developer", "--body", "Body"},
			wantExit:    output.ExitValidation,
			wantSubstrs: []string{"--from-bot <name>", "--from-session <session_id>"},
		},
		{
			name:        "mail inbox requires --bot and --session",
			argv:        []string{"mail", "inbox"},
			wantExit:    output.ExitValidation,
			wantSubstrs: []string{"--bot <name>", "--session <session_id>"},
		},
		{
			name:        "wait create requires --bot and --session",
			argv:        []string{"wait", "create", "--kind", "timer", "--ref", "r1", "--timeout", "60"},
			wantExit:    output.ExitValidation,
			wantSubstrs: []string{"--bot <name>", "--session <session_id>"},
		},
		{
			name:        "bot soul show requires --bot",
			argv:        []string{"bot", "soul", "show"},
			wantExit:    output.ExitValidation,
			wantSubstrs: []string{"--bot <name>", "ello bot soul show --bot"},
		},
		{
			name:        "memory list requires --bot",
			argv:        []string{"memory", "list"},
			wantExit:    output.ExitValidation,
			wantSubstrs: []string{"--bot <name>", "ello memory list --bot"},
		},
		{
			name:        "automation create requires --bot-id",
			argv:        []string{"automation", "create", "--name", "nightly", "--trigger-kind", "cron", "--schedule-expr", "0 9 * * *", "--prompt", "run"},
			wantExit:    output.ExitValidation,
			wantSubstrs: []string{"--bot-id <bot_id>", "ello automation create --bot-id"},
		},
		{
			name:         "ask requires ELLO_RUN_TOKEN or --run-token",
			argv:         []string{"ask", "--question", "Proceed?"},
			wantExit:     output.ExitAuth,
			wantSubstrs:  []string{"ELLO_RUN_TOKEN", "--run-token <ert_token>"},
			forbidSubstr: "--from-bot <name>",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, errOut, err := runCLI(tc.argv, nil)
			var exitErr *ExitError
			if !errors.As(err, &exitErr) || exitErr.Code != tc.wantExit {
				t.Fatalf("%v: exit=%v err=%v, want exit %d (stderr=%q)", tc.argv, exitErr, err, tc.wantExit, errOut)
			}
			prob := decodeProblemDetail(t, errOut)
			for _, sub := range tc.wantSubstrs {
				if !strings.Contains(prob.Hint, sub) {
					t.Fatalf("%v: hint %q missing required substring %q", tc.argv, prob.Hint, sub)
				}
			}
			if tc.forbidSubstr != "" && strings.Contains(prob.Hint, tc.forbidSubstr) {
				t.Fatalf("%v: hint %q must not contain %q", tc.argv, prob.Hint, tc.forbidSubstr)
			}
		})
	}

	// Verify generic server 422 catalog hint is overridden by the command's exact CLI flag hint.
	_, errOut, err := runCLI([]string{"terminal", "list", "--bot", "bot_alpha"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
		t.Fatalf("terminal list 422: expected exit 2, got err=%v stderr=%q", err, errOut)
	}
	prob := decodeProblemDetail(t, errOut)
	if !strings.Contains(prob.Hint, "ello terminal list") || !strings.Contains(prob.Hint, "--bot <name>") {
		t.Fatalf("expected command-specific CLI hint to override generic server catalog hint, got %q", prob.Hint)
	}
}

func TestDefaultSyncTimeoutTightenedTo8SecondsWithLongWaitExemption(t *testing.T) {
	if transport.DefaultTimeout != 8*time.Second {
		t.Fatalf("transport.DefaultTimeout = %v, want 8s", transport.DefaultTimeout)
	}
	defaultTr, err := transport.NewClient(transport.Config{
		BaseURL: "http://127.0.0.1:18421",
		Token:   "tok_test_timeout",
	})
	if err != nil {
		t.Fatalf("transport.NewClient: %v", err)
	}
	if defaultTr.Timeout() != 8*time.Second {
		t.Fatalf("default transport client timeout = %v, want 8s", defaultTr.Timeout())
	}
	longTr := defaultTr.WithTimeout(45 * time.Second)
	if longTr.Timeout() != 45*time.Second {
		t.Fatalf("long transport client timeout = %v, want 45s", longTr.Timeout())
	}

	// Verify Runtime V1Client & V1ClientWithTimeout succeed with the tightened default
	// and explicit long-wait overrides.
	tmp := t.TempDir()
	clearAllElloEnv(t, tmp)
	t.Setenv("ELLO_URL", "http://127.0.0.1:18421")
	t.Setenv("ELLO_API_TOKEN", "tok_test_timeout")

	rt := clictx.NewRuntime(&bytes.Buffer{}, &bytes.Buffer{}, &clictx.GlobalFlags{}, "test")
	if _, _, err := rt.V1Client(nil, ""); err != nil {
		t.Fatalf("V1Client: %v", err)
	}
	if _, _, err := rt.V1ClientWithTimeout(nil, "", 45*time.Second); err != nil {
		t.Fatalf("V1ClientWithTimeout: %v", err)
	}
}

func TestCollabHostBotNameResolutionAcrossDelegateMailAndWait(t *testing.T) {
	var (
		mu       sync.Mutex
		captured = make(map[string]map[string]any)
		queries  = make(map[string]string)
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/v1/bots" {
			_, _ = w.Write([]byte(`{"items":[{"id":"bot_dev_real","name":"developer"},{"id":"bot_lead_real","name":"lead"}],"has_more":false}`))
			return
		}
		var body map[string]any
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		mu.Lock()
		captured[r.Method+" "+r.URL.Path] = body
		queries[r.Method+" "+r.URL.Path] = r.URL.RawQuery
		mu.Unlock()

		switch r.URL.Path {
		case "/v1/delegate/start":
			_, _ = w.Write([]byte(`{"ok":true,"task_id":"stask_1","task":{"id":"stask_1","status":"running"}}`))
		case "/v1/delegate/followup", "/v1/delegate/wait", "/v1/delegate/done", "/v1/delegate/cancel":
			_, _ = w.Write([]byte(`{"ok":true,"task_id":"stask_1"}`))
		case "/v1/mail/send", "/v1/mail/ask", "/v1/mail/reply":
			_, _ = w.Write([]byte(`{"ok":true,"message_id":"msg_1"}`))
		case "/v1/mail/inbox":
			_, _ = w.Write([]byte(`{"items":[],"has_more":false}`))
		case "/v1/waits":
			if r.Method == http.MethodPost {
				_, _ = w.Write([]byte(`{"id":"wait_1","state":"active"}`))
			} else {
				_, _ = w.Write([]byte(`{"items":[],"has_more":false}`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	setupHostEnv(t, srv.URL)

	// 1. All standalone host collab commands resolve bot names (including @Name and exact ID) to canonical bot_id.
	commands := [][]string{
		{"delegate", "start", "--from-bot", "developer", "--from-session", "sess_1", "--to", "lead", "--title", "Audit"},
		{"delegate", "followup", "stask_1", "--from-bot", "@Developer", "--from-session", "sess_1", "--instruction", "Continue"},
		{"delegate", "wait", "stask_1", "--from-bot", "developer", "--from-session", "sess_1", "--timeout", "10"},
		{"delegate", "done", "stask_1", "--from-bot", "bot_dev_real", "--from-session", "sess_1", "--dispatch", "disp_1", "--summary", "Done"},
		{"delegate", "cancel", "stask_1", "--from-bot", "developer", "--from-session", "sess_1"},
		{"mail", "send", "--from-bot", "developer", "--from-session", "sess_1", "--to", "lead", "--body", "Hi"},
		{"mail", "ask", "--from-bot", "developer", "--from-session", "sess_1", "--to", "lead", "--question", "Ready?"},
		{"mail", "inbox", "--bot", "developer", "--session", "sess_1"},
		{"mail", "reply", "msg_1", "--from-bot", "developer", "--from-session", "sess_1", "--body", "Yes"},
		{"wait", "create", "--bot", "developer", "--session", "sess_1", "--kind", "timer", "--timeout", "60"},
		{"wait", "list", "--bot", "developer"},
	}
	for _, argv := range commands {
		out, errOut, err := runCLI(argv, nil)
		if err != nil || errOut != "" {
			t.Fatalf("%v failed: err=%v stderr=%q out=%s", argv, err, errOut, out)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	for _, key := range []string{
		"POST /v1/delegate/start",
		"POST /v1/delegate/followup",
		"POST /v1/delegate/wait",
		"POST /v1/delegate/done",
		"POST /v1/delegate/cancel",
		"POST /v1/mail/send",
		"POST /v1/mail/ask",
		"POST /v1/mail/reply",
	} {
		if got, _ := captured[key]["from_bot_id"].(string); got != "bot_dev_real" {
			t.Fatalf("%s: from_bot_id = %q, want %q (body=%+v)", key, got, "bot_dev_real", captured[key])
		}
	}
	if got, _ := captured["POST /v1/waits"]["bot_id"].(string); got != "bot_dev_real" {
		t.Fatalf("POST /v1/waits: bot_id = %q, want bot_dev_real", got)
	}
	if got, _ := captured["POST /v1/mail/inbox"]["bot_id"].(string); got != "bot_dev_real" {
		t.Fatalf("POST /v1/mail/inbox: bot_id = %q, want bot_dev_real", got)
	}
	if !strings.Contains(queries["GET /v1/waits"], "bot_id=bot_dev_real") {
		t.Fatalf("GET /v1/waits query = %q, want bot_id=bot_dev_real", queries["GET /v1/waits"])
	}

	// 2. Unknown Bot name fails cleanly with exit 4 (common.not_found) instead of sending raw name.
	_, nfErr, err := runCLI([]string{"delegate", "cancel", "stask_1", "--from-bot", "ghost_bot", "--from-session", "sess_1"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitNotFound {
		t.Fatalf("unknown --from-bot: expected exit 4, got err=%v stderr=%q", err, nfErr)
	}
}
