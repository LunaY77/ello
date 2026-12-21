package commands

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestCLIDiscoversACPSessionAuthFallbackAndSecurityValidation(t *testing.T) {
	var (
		mu          sync.Mutex
		gotAuth     string
		gotRunID    string
		gotSwarmID  string
		gotDispatch string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = r.Header.Get("Authorization")
		gotRunID = r.Header.Get("X-Ello-Run-Id")
		gotSwarmID = r.Header.Get("X-Ello-Swarm-Id")
		gotDispatch = r.Header.Get("X-Ello-Dispatch-Id")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"bot":{"id":"bot_acp_1","name":"AgyBot"},"session_id":"sess_acp_1","run_id":"run_acp_1"}`))
	}))
	defer srv.Close()

	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("ELLO_DATA_DIR", filepath.Join(tmp, ".ello"))
	t.Setenv("ELLO_RUN_TOKEN", "")
	t.Setenv("ELLO_INTERNAL_TOKEN", "")
	t.Setenv("ELLO_RUN_AUTH_FILE", "")
	t.Setenv("ELLO_INTERNAL_URL", srv.URL)
	t.Setenv("ELLO_BRIDGE_URL", "")
	t.Setenv("ELLO_TOKEN", "")
	t.Setenv("ELLO_API_TOKEN", "")

	acpDir := filepath.Join(tmp, "acp-sessions")
	if err := os.MkdirAll(acpDir, 0o700); err != nil {
		t.Fatalf("mkdir acp-sessions: %v", err)
	}
	payload := map[string]string{
		"internal_url": srv.URL,
		"run_token":    "ert_acp_file_secret",
		"run_id":       "run_acp_1",
		"session_id":   "sess_acp_1",
		"bot_id":       "bot_acp_1",
		"swarm_id":     "swm_acp_1",
		"dispatch_id":  "sdsp_acp_1",
	}
	raw, _ := json.Marshal(payload)
	if err := os.WriteFile(filepath.Join(acpDir, "conv-abc_123.json"), raw, 0o600); err != nil {
		t.Fatalf("write acp auth file: %v", err)
	}

	t.Setenv("ELLO_ACP_SESSION_ENV_DIR", acpDir)
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "conv-abc_123")

	out, errOut, err := runCLI([]string{"whoami", "--json"}, nil)
	if err != nil {
		t.Fatalf("whoami via ACP session auth failed: err=%v stderr=%q", err, errOut)
	}
	if !strings.Contains(out, "bot_acp_1") {
		t.Fatalf("unexpected whoami output: %s", out)
	}
	mu.Lock()
	if gotAuth != "Bearer ert_acp_file_secret" || gotRunID != "run_acp_1" || gotSwarmID != "swm_acp_1" || gotDispatch != "sdsp_acp_1" {
		mu.Unlock()
		t.Fatalf("unexpected bridge headers: auth=%q run=%q swarm=%q dispatch=%q", gotAuth, gotRunID, gotSwarmID, gotDispatch)
	}
	mu.Unlock()

	// Traversal / reserved Windows device names in ANTIGRAVITY_CONVERSATION_ID MUST be rejected fail-closed.
	for _, badID := range []string{"../evil", `a\b`, "CON", "conv."} {
		t.Setenv("ANTIGRAVITY_CONVERSATION_ID", badID)
		_, _, badErr := runCLI([]string{"whoami", "--json"}, nil)
		if badErr == nil {
			t.Fatalf("expected whoami to fail closed for unsafe ANTIGRAVITY_CONVERSATION_ID=%q", badID)
		}
	}

	// Explicit ELLO_RUN_TOKEN takes precedence over ACP session auth file.
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "conv-abc_123")
	t.Setenv("ELLO_RUN_TOKEN", "ert_explicit_override")
	if _, errOut, err := runCLI([]string{"whoami", "--json"}, nil); err != nil {
		t.Fatalf("whoami with explicit override failed: err=%v stderr=%q", err, errOut)
	}
	mu.Lock()
	if gotAuth != "Bearer ert_explicit_override" {
		mu.Unlock()
		t.Fatalf("expected explicit ELLO_RUN_TOKEN precedence, got %q", gotAuth)
	}
	mu.Unlock()
}

func TestCLISwarmWaitAndMailInboxQueuedFlags(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []recordedRequest
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, recordedRequest{Method: r.Method, Path: r.URL.Path, Body: string(body)})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/internal/v1/swarm/wait":
			_, _ = w.Write([]byte(`{
				"ok": true,
				"task_id": "stask_w1",
				"status": "awaiting_verification",
				"wait_status": "matched",
				"until": "actionable",
				"matched_until": true,
				"timed_out": false,
				"active_receipt_id": "vrc_w1",
				"review_command": "ello swarm review --task stask_w1 --receipt vrc_w1 --verdict approved|changes_requested --notes '...'",
				"inline_consumed_message_id": "bmsg_w1",
				"task": {"id":"stask_w1","status":"awaiting_verification","title":"Deliver feature"}
			}`))
		case "/internal/v1/swarm/status":
			_, _ = w.Write([]byte(`{
				"ok": true,
				"swarm_id": "swm_w1",
				"tasks": [{"id":"stask_w1","status":"awaiting_verification","title":"Deliver","coordinator_wake":{"message_id":"bmsg_w1","state":"queued","queued_at":"2026-12-21T00:00:00.000Z"}}],
				"dispatches": [],
				"counts_by_status": {"awaiting_verification": 1}
			}`))
		case "/internal/v1/mail/inbox":
			_, _ = w.Write([]byte(`{
				"ok": true,
				"items": [{"id":"bmsg_q1","kind":"handoff","status":"pending","delivery_state":"queued","queued_at":"2026-12-21T00:00:00.000Z","queued_reason":"session_busy","queue_item_id":"rqi_1","from_bot_id":"bot_w","swarm_id":"swm_w1","payload":{"body":"hello"}}]
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	// 1. swarm wait --text & --json
	waitText, errOut, err := runCLI([]string{
		"swarm", "wait", "--task", "stask_w1", "--until", "actionable", "--timeout", "30", "--text",
	}, nil)
	if err != nil {
		t.Fatalf("swarm wait --text failed: err=%v stderr=%q", err, errOut)
	}
	for _, want := range []string{"TASK_ID", "stask_w1", "awaiting_verification", "vrc_w1", "ello swarm review --task stask_w1"} {
		if !strings.Contains(waitText, want) {
			t.Fatalf("swarm wait --text missing %q:\n%s", want, waitText)
		}
	}

	// 2. swarm wait invalid --until returns exit error + usage_hint
	_, errOut, err = runCLI([]string{"swarm", "wait", "--task", "stask_w1", "--until", "bogus", "--json"}, nil)
	if err == nil || !strings.Contains(errOut, "VALIDATION_ERROR") {
		t.Fatalf("expected VALIDATION_ERROR for invalid --until, err=%v stderr=%q", err, errOut)
	}

	// 3. swarm status --text displays COORD_WAKE column
	stText, errOut, err := runCLI([]string{"swarm", "status", "--text"}, nil)
	if err != nil {
		t.Fatalf("swarm status --text: err=%v stderr=%q", err, errOut)
	}
	if !strings.Contains(stText, "COORD_WAKE") || !strings.Contains(stText, "queued") {
		t.Fatalf("expected COORD_WAKE queued in swarm status --text:\n%s", stText)
	}

	// 4. mail inbox --mark-consumed --include-queued=false sends consume=true and include_queued=false
	inboxText, errOut, err := runCLI([]string{"mail", "inbox", "--mark-consumed", "--include-queued=false", "--text"}, nil)
	if err != nil {
		t.Fatalf("mail inbox: err=%v stderr=%q", err, errOut)
	}
	if !strings.Contains(inboxText, "DELIVERY_STATE") || !strings.Contains(inboxText, "queued") {
		t.Fatalf("expected DELIVERY_STATE in mail inbox --text:\n%s", inboxText)
	}
	mu.Lock()
	lastBody := requests[len(requests)-1].Body
	mu.Unlock()
	if !strings.Contains(lastBody, `"mark_consumed":true`) || !strings.Contains(lastBody, `"include_queued":false`) {
		t.Fatalf("unexpected mail inbox request body: %s", lastBody)
	}
}
