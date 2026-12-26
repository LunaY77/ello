package commands

import (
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

	"github.com/LunaY77/ello/cli/internal/commands/system"
	"github.com/LunaY77/ello/cli/internal/output"
)

func TestAXSemanticExitCodesAndRFC7807RetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/items/item_404":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"RESOURCE_NOT_FOUND","message":"work item not found"}}`))
		case "/v1/items/item_409":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"REVISION_CONFLICT","message":"stale revision"}}`))
		case "/v1/items/item_403":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"FORBIDDEN","message":"scope denied"}}`))
		case "/v1/items/item_429":
			w.Header().Set("Retry-After", "12")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":"RATE_LIMITED","message":"slow down","retryable":true}}`))
		case "/v1/items/item_ok":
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

	// Exit 2: removed --text flag rejected.
	_, errOut, err := runCLI([]string{"items", "show", "item_ok", "--text"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
		t.Fatalf("expected exit 2 for removed --text flag, got err=%v stderr=%q", err, errOut)
	}

	// Exit 3: 403 forbidden.
	_, errOut, err = runCLI([]string{"items", "show", "item_403"}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
		t.Fatalf("expected exit 3 for 403, got err=%v stderr=%q", err, errOut)
	}
	if env := decodeErrorEnvelope(t, errOut); env.Error.Code != "FORBIDDEN" {
		t.Fatalf("expected FORBIDDEN, got %+v", env)
	}

	// Exit 4: 404 not found.
	_, errOut, err = runCLI([]string{"items", "show", "item_404"}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitNotFound {
		t.Fatalf("expected exit 4 for 404, got err=%v stderr=%q", err, errOut)
	}
	if env := decodeErrorEnvelope(t, errOut); env.Error.Code != "RESOURCE_NOT_FOUND" {
		t.Fatalf("expected RESOURCE_NOT_FOUND, got %+v", env)
	}

	// Exit 5: 409 conflict AND missing --yes on bot delete.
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
	if env := decodeErrorEnvelope(t, errOut); env.Error.Code != "CONFIRMATION_REQUIRED" {
		t.Fatalf("expected CONFIRMATION_REQUIRED, got %+v", env)
	}

	// Exit 1 + Retry-After surfaced in RFC 7807 error envelope.
	_, errOut, err = runCLI([]string{"items", "show", "item_429"}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitRuntime {
		t.Fatalf("expected exit 1 for 429, got err=%v stderr=%q", err, errOut)
	}
	env := decodeErrorEnvelope(t, errOut)
	if !env.Error.Retryable || env.Error.RetryAfterSeconds == nil || *env.Error.RetryAfterSeconds != 12 {
		t.Fatalf("expected retryable=true and retry_after_seconds=12, got %+v", env)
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
		{"ELLO_INTERNAL_URL", srv.URL},
		{"ELLO_BRIDGE_URL", srv.URL},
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
			env := decodeErrorEnvelope(t, errOut)
			if env.Error.Code != "MISSING_AUTH" {
				t.Fatalf("expected MISSING_AUTH, got %+v", env)
			}
		})
	}

	// Token-carrying Agent Run aliases MUST also trigger Agent Run isolation and
	// block host-only commands (never falling back to disk api.token).
	for _, tokEnv := range []string{"ELLO_RUN_TOKEN", "ELLO_INTERNAL_TOKEN", "ELLO_BRIDGE_TOKEN", "ELLO_AGENT_RUN_TOKEN"} {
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
			if env := decodeErrorEnvelope(t, errOut); env.Error.Code != "HOST_TOKEN_REQUIRED" {
				t.Fatalf("%s: expected HOST_TOKEN_REQUIRED, got %+v", tokEnv, env)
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
		if env := decodeErrorEnvelope(t, errOut); env.Error.Code != "HOST_TOKEN_REQUIRED" {
			t.Fatalf("Agent Run bypass %v: expected HOST_TOKEN_REQUIRED, got %+v", argv, env)
		}
	}

	// bot create without --offer inside Agent Run MUST still reject with OFFER_REQUIRED (exit 5),
	// even if --token wrong and --dry-run are supplied.
	_, errOut, err := runCLI([]string{"bot", "create", "--name", "BypassBot", "--token", "wrong", "--dry-run"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitConflict {
		t.Fatalf("bot create bypass: expected exit 5 OFFER_REQUIRED, got err=%v stderr=%q", err, errOut)
	}
	if env := decodeErrorEnvelope(t, errOut); env.Error.Code != "OFFER_REQUIRED" {
		t.Fatalf("bot create bypass: expected OFFER_REQUIRED, got %+v", env)
	}

	// 2. Standalone host shell explicitly forbids passing ert_* tokens as host credentials.
	setupHostEnv(t, srv.URL)
	ertHostRejects := [][]string{
		{"token", "--token", "ert_forged_host"},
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
		if env := decodeErrorEnvelope(t, errOut); env.Error.Code != "HOST_TOKEN_REQUIRED" {
			t.Fatalf("host ert_* %v: expected HOST_TOKEN_REQUIRED, got %+v", argv, env)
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

	// browser handoff-resume --dry-run must match /internal/v1/browser/handoff_resume.
	hrOut, hrErr, err := runCLI([]string{"browser", "handoff-resume", "--tab-id", "btab_1", "--dry-run"}, nil)
	if err != nil || !strings.Contains(hrOut, `"/internal/v1/browser/handoff_resume"`) {
		t.Fatalf("browser handoff-resume --dry-run = (%q, stderr=%q, err=%v)", hrOut, hrErr, err)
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
	if env := decodeErrorEnvelope(t, errOut); env.Error.Code != "AMBIGUOUS_PROJECT" || !strings.Contains(env.Error.Message, "Alpha") || !strings.Contains(env.Error.Message, "Beta") {
		t.Fatalf("expected AMBIGUOUS_PROJECT listing Alpha & Beta, got %+v", env)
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
