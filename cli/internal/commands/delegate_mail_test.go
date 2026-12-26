package commands

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/LunaY77/ello/cli/internal/output"
)

func TestDelegateSwarmRemovalPositionalIDsAndMailWait(t *testing.T) {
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
		switch r.URL.Path {
		case "/v1/delegate/start":
			_, _ = w.Write([]byte(`{"ok":true,"task_id":"stask_327","task":{"id":"stask_327","status":"running","assigned_bot_name":"Worker327","worktree_id":"wt_327","title":"Ship 327"},"dispatch":{"id":"sdsp_327","attempt":1}}`))
		case "/v1/delegate/followup":
			_, _ = w.Write([]byte(`{"ok":true,"task":{"id":"stask_327","status":"running","assigned_bot_id":"bot_new"},"dispatch":{"id":"sdsp_328","attempt":2},"session_reuse_mode":"resumed","delivery_disposition":"started"}`))
		case "/v1/delegate/status":
			_, _ = w.Write([]byte(`{"ok":true,"tasks":[{"id":"stask_327","status":"running","assigned_bot_name":"Worker327","title":"Ship 327","progress_summary":"Step 2/4"}],"dispatches":[]}`))
		case "/v1/delegate/wait":
			_, _ = w.Write([]byte(`{"ok":true,"task_id":"stask_327","status":"completed","wait_status":"matched","until":"terminal","matched_until":true,"timed_out":false,"inline_consumed_message_id":"bmsg_w1"}`))
		case "/v1/delegate/done":
			_, _ = w.Write([]byte(`{"ok":true,"task":{"id":"stask_327","status":"completed"},"dispatch":{"id":"sdsp_327","attempt":1}}`))
		case "/v1/delegate/cancel":
			_, _ = w.Write([]byte(`{"ok":true,"task_id":"stask_327","dispatch_id":"sdsp_327","status":"cancelled","run_cancelled":true,"reason":"No longer needed"}`))
		case "/v1/mail/send":
			_, _ = w.Write([]byte(`{"ok":true,"recorded":true,"delivered":false,"work_item_id":"witem_1","comment_id":"wcmt_1"}`))
		case "/v1/mail/inbox":
			_, _ = w.Write([]byte(`{"ok":true,"items":[{"id":"bmsg_327","kind":"question","status":"delivered","delivery_state":"queued","from_bot_id":"bot_peer","payload":{"question":"Ready?"}}],"mail_unread_count":1}`))
		case "/v1/mail/reply":
			_, _ = w.Write([]byte(`{"ok":true,"message":{"id":"bmsg_328","reply_to_msg_id":"bmsg_327","status":"delivered"},"woke_session_id":"sess_peer","delivery_disposition":"started"}`))
		case "/v1/items":
			_, _ = w.Write([]byte(`{"items":[],"has_more":false}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()

	_ = setupBridgeEnv(t, srv.URL)

	// 1. `ello swarm` is completely removed (exit code 2).
	_, _, err := runCLI([]string{"swarm", "status"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
		t.Fatalf("expected exit 2 for removed `ello swarm`, got err=%v", err)
	}

	// 2. `delegate status` rejects removed --swarm-id and --task flags.
	for _, badArgs := range [][]string{
		{"delegate", "status", "--swarm-id", "swm_1"},
		{"delegate", "status", "--task", "stask_1"},
		{"delegate", "followup", "--task", "stask_1", "--instruction", "hi"},
		{"delegate", "cancel", "--task", "stask_1"},
	} {
		_, errOut, badErr := runCLI(badArgs, nil)
		exitErr = nil
		if !errors.As(badErr, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("%v should reject removed flag with exit 2, got err=%v stderr=%s", badArgs, badErr, errOut)
		}
	}

	// 3. delegate start (single + --stdin-lines + --stdin-jsonl)
	out, _, err := runCLI([]string{
		"delegate", "start",
		"--to", "Worker327",
		"--title", "Ship 327",
		"--worktree-mode", "existing_exclusive",
		"--harness", "claude",
		"--model", "claude-sonnet-4-6",
		"--thinking", "high",
		"--max-attempts", "3",
		"--idempotency-key", "idem-start-1",
	}, nil)
	if err != nil || !strings.Contains(out, `"delegation_id":"stask_327"`) || !strings.Contains(out, `"guidance"`) {
		t.Fatalf("delegate start failed: err=%v out=%s", err, out)
	}
	mu.Lock()
	startReq := requests[len(requests)-1]
	mu.Unlock()
	for _, want := range []string{`"worktree_mode":"existing_exclusive"`, `"harness_id":"claude"`, `"model":"claude-sonnet-4-6"`, `"thinking_effort":"high"`, `"max_attempts":3`} {
		if !strings.Contains(startReq.Body, want) {
			t.Fatalf("delegate start body missing %q: %s", want, startReq.Body)
		}
	}
	if startReq.Path != "/v1/delegate/start" || startReq.Headers.Get("Idempotency-Key") != "idem-start-1" {
		t.Fatalf("unexpected delegate start req: %+v", startReq)
	}

	if _, _, err := runCLI([]string{"delegate", "start", "--to", "Worker327", "--work-item", "witem_batch", "--worktree-mode", "new_child", "--stdin-lines"}, strings.NewReader("slice-a\nslice-b\n")); err != nil {
		t.Fatalf("delegate start --stdin-lines: %v", err)
	}
	if _, _, err := runCLI([]string{"delegate", "start", "--to", "Worker327", "--stdin-jsonl"}, strings.NewReader("{\"title\":\"jsonl-1\",\"spec\":{\"k\":\"v\"}}\n")); err != nil {
		t.Fatalf("delegate start --stdin-jsonl: %v", err)
	}

	// 4. Positional <delegation_id> for status, followup, wait, done, cancel.
	if out, _, err := runCLI([]string{"delegate", "status", "stask_327"}, nil); err != nil || !strings.Contains(out, `"stask_327"`) {
		t.Fatalf("delegate status stask_327 = (%q, %v)", out, err)
	}
	if out, _, err := runCLI([]string{"delegate", "followup", "stask_327", "--instruction", "polish", "--fresh"}, nil); err != nil || !strings.Contains(out, `"resumed"`) {
		t.Fatalf("delegate followup = (%q, %v)", out, err)
	}
	if out, _, err := runCLI([]string{"delegate", "wait", "stask_327", "--until", "terminal", "--timeout", "30"}, nil); err != nil || !strings.Contains(out, `"inline_consumed_message_id":"bmsg_w1"`) {
		t.Fatalf("delegate wait = (%q, %v)", out, err)
	}
	if _, errOut, err := runCLI([]string{"delegate", "wait", "stask_327", "--until", "bogus"}, nil); err == nil {
		t.Fatal("expected VALIDATION_ERROR for invalid --until")
	} else if env := decodeErrorEnvelope(t, errOut); env.Error.Code != "VALIDATION_ERROR" {
		t.Fatalf("expected VALIDATION_ERROR, got %+v", env)
	}
	if out, _, err := runCLI([]string{"delegate", "done", "stask_327", "--summary", "done"}, nil); err != nil || !strings.Contains(out, `"completed"`) {
		t.Fatalf("delegate done = (%q, %v)", out, err)
	}
	if out, _, err := runCLI([]string{"delegate", "cancel", "stask_327", "--reason", "No longer needed"}, nil); err != nil || !strings.Contains(out, `"cancelled"`) {
		t.Fatalf("delegate cancel = (%q, %v)", out, err)
	}

	// 5. mail inbox --mark-consumed --include-queued=false & mail reply & status --new-session guard.
	if _, _, err := runCLI([]string{"mail", "inbox", "--mark-consumed", "--include-queued=false"}, nil); err != nil {
		t.Fatalf("mail inbox: %v", err)
	}
	mu.Lock()
	inboxReq := requests[len(requests)-1]
	mu.Unlock()
	if inboxReq.Path != "/v1/mail/inbox" || !strings.Contains(inboxReq.Body, `"mark_consumed":true`) || !strings.Contains(inboxReq.Body, `"include_queued":false`) {
		t.Fatalf("unexpected mail inbox request: %+v", inboxReq)
	}
	if _, _, err := runCLI([]string{"mail", "reply", "--to-msg", "bmsg_327", "--body", "All set"}, nil); err != nil {
		t.Fatalf("mail reply: %v", err)
	}
	if _, errOut, err := runCLI([]string{"mail", "send", "--to", "bot:dev", "--kind", "status", "--new-session", "--body", "hi"}, nil); err == nil {
		t.Fatal("expected VALIDATION_ERROR for --kind status --new-session")
	} else if env := decodeErrorEnvelope(t, errOut); env.Error.Code != "VALIDATION_ERROR" {
		t.Fatalf("expected VALIDATION_ERROR, got %+v", env)
	}

	// 6. Empty `ello items list` ALWAYS preserves `"items":[]`.
	emptyItemsJSON, _, err := runCLI([]string{"items", "list"}, nil)
	if err != nil || !strings.Contains(emptyItemsJSON, `"items":[]`) {
		t.Fatalf("expected '\"items\":[]' in compact items list JSON, got err=%v out=%s", err, emptyItemsJSON)
	}

	// 7. wait create rejects approval_resolved.
	if _, errOut, err := runCLI([]string{"wait", "create", "--kind", "approval_resolved", "--ref", "inb_1"}, nil); err == nil {
		t.Fatal("expected VALIDATION_ERROR for wait create --kind approval_resolved")
	} else if env := decodeErrorEnvelope(t, errOut); env.Error.Code != "VALIDATION_ERROR" {
		t.Fatalf("expected VALIDATION_ERROR, got %+v", env)
	}
}

func TestCLIDiscoversACPSessionAuthFallbackAndSecurityValidation(t *testing.T) {
	var (
		mu          sync.Mutex
		gotAuth     string
		gotRunID    string
		gotDispatch string
		gotPath     string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = r.Header.Get("Authorization")
		gotRunID = r.Header.Get("X-Ello-Run-Id")
		gotDispatch = r.Header.Get("X-Ello-Dispatch-Id")
		gotPath = r.URL.Path
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"kind":"agent_run","role":"agent_run","scopes":["auth:whoami"],"bot":{"id":"bot_acp_1","name":"AgyBot"},"session":{"id":"sess_acp_1"},"run_id":"run_acp_1"}`))
	}))
	defer srv.Close()

	tmp := t.TempDir()
	clearAllElloEnv(t, tmp)
	t.Setenv("ELLO_DATA_DIR", filepath.Join(tmp, ".ello"))
	t.Setenv("ELLO_INTERNAL_URL", srv.URL)

	acpDir := filepath.Join(tmp, "acp-sessions")
	_ = os.MkdirAll(acpDir, 0o700)
	payload := map[string]string{
		"internal_url": srv.URL,
		"run_token":    "ert_acp_file_secret",
		"run_id":       "run_acp_1",
		"session_id":   "sess_acp_1",
		"bot_id":       "bot_acp_1",
		"dispatch_id":  "sdsp_acp_1",
	}
	raw, _ := json.Marshal(payload)
	_ = os.WriteFile(filepath.Join(acpDir, "conv-abc_123.json"), raw, 0o600)

	t.Setenv("ELLO_ACP_SESSION_ENV_DIR", acpDir)
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "conv-abc_123")

	out, errOut, err := runCLI([]string{"whoami"}, nil)
	if err != nil {
		t.Fatalf("whoami via ACP session auth failed: err=%v stderr=%q", err, errOut)
	}
	if !strings.Contains(out, "bot_acp_1") {
		t.Fatalf("unexpected whoami output: %s", out)
	}
	mu.Lock()
	if gotPath != "/v1/whoami" || gotAuth != "Bearer ert_acp_file_secret" || gotRunID != "run_acp_1" || gotDispatch != "sdsp_acp_1" {
		mu.Unlock()
		t.Fatalf("unexpected unified request: path=%q auth=%q run=%q dispatch=%q", gotPath, gotAuth, gotRunID, gotDispatch)
	}
	mu.Unlock()

	// Traversal / reserved Windows device names in ANTIGRAVITY_CONVERSATION_ID fail closed (exit 3).
	for _, badID := range []string{"../evil", `a\b`, "CON", "conv."} {
		t.Setenv("ANTIGRAVITY_CONVERSATION_ID", badID)
		_, _, badErr := runCLI([]string{"whoami"}, nil)
		var exitErr *ExitError
		if !errors.As(badErr, &exitErr) || exitErr.Code != output.ExitAuth {
			t.Fatalf("expected exit 3 fail-closed for ANTIGRAVITY_CONVERSATION_ID=%q, got %v", badID, badErr)
		}
	}

	// Explicit ELLO_RUN_TOKEN takes precedence over ACP session auth file.
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "conv-abc_123")
	t.Setenv("ELLO_RUN_TOKEN", "ert_explicit_override")
	if _, errOut, err := runCLI([]string{"whoami"}, nil); err != nil {
		t.Fatalf("whoami with explicit override failed: err=%v stderr=%q", err, errOut)
	}
	mu.Lock()
	if gotAuth != "Bearer ert_explicit_override" {
		mu.Unlock()
		t.Fatalf("expected explicit ELLO_RUN_TOKEN precedence, got %q", gotAuth)
	}
	mu.Unlock()
}
