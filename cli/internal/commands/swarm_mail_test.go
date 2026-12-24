package commands

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestSwarmMailStageAndGitHubFlagsAndReadableTextOutput(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []recordedRequest
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, recordedRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Body:   string(raw),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/internal/v1/swarm/spawn", "/internal/v1/delegate/start":
			_, _ = w.Write([]byte(`{"ok":true,"swarm_id":"swm_327","task":{"id":"stask_327","swarm_id":"swm_327","status":"running","assigned_bot_name":"Worker327","worktree_id":"wt_327","title":"Ship 327"},"dispatch":{"id":"sdsp_327","attempt":1}}`))
		case "/internal/v1/swarm/reassign", "/internal/v1/delegate/followup":
			_, _ = w.Write([]byte(`{"ok":true,"task":{"id":"stask_327","swarm_id":"swm_327","status":"running","assigned_bot_id":"bot_new"},"dispatch":{"id":"sdsp_328","attempt":2},"session_reuse_mode":"resumed","delivery_disposition":"started"}`))
		case "/internal/v1/swarm/complete", "/internal/v1/delegate/done":
			_, _ = w.Write([]byte(`{"ok":true,"task":{"id":"stask_327","swarm_id":"swm_327","status":"completed"},"dispatch":{"id":"sdsp_327","attempt":1}}`))
		case "/internal/v1/mail/inbox":
			_, _ = w.Write([]byte(`{"ok":true,"items":[{"id":"bmsg_327","kind":"question","status":"delivered","from_bot_id":"bot_peer","payload":{"question":"Ready?"}}],"mail_unread_count":1}`))
		case "/internal/v1/mail/reply":
			_, _ = w.Write([]byte(`{"ok":true,"message":{"id":"bmsg_328","reply_to_msg_id":"bmsg_327","status":"delivered"},"woke_session_id":"sess_peer","delivery_disposition":"started"}`))
		case "/internal/v1/workbench/stage":
			_, _ = w.Write([]byte(`{"ok":true,"terminal_id":"term_327","lease_id":"lease_327","url":"http://127.0.0.1:5173","ack_status":"no_subscriber"}`))
		case "/internal/v1/items":
			_, _ = w.Write([]byte(`{"items":[],"has_more":false}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()

	_ = setupBridgeEnv(t, srv.URL)

	// 1. Single swarm spawn with --worktree-mode, --model, --max-attempts, and --text output.
	spawnOut, _, err := runCLI([]string{
		"swarm", "spawn",
		"--to", "Worker327",
		"--title", "Ship 327",
		"--worktree-mode", "existing_exclusive",
		"--model", "claude-sonnet-4-6",
		"--max-attempts", "3",
		"--text",
	}, nil)
	if err != nil {
		t.Fatalf("swarm spawn --text: %v", err)
	}
	for _, want := range []string{"SWARM_ID", "swm_327", "TASK_ID", "stask_327", "DISPATCH_ID", "sdsp_327", "Worker327", "wt_327"} {
		if !strings.Contains(spawnOut, want) {
			t.Fatalf("swarm spawn --text missing %q:\n%s", want, spawnOut)
		}
	}
	mu.Lock()
	spawnBody := requests[len(requests)-1].Body
	mu.Unlock()
	for _, wantJSON := range []string{`"worktree_mode":"existing_exclusive"`, `"model":"claude-sonnet-4-6"`, `"max_attempts":3`} {
		if !strings.Contains(spawnBody, wantJSON) {
			t.Fatalf("swarm spawn request body missing %q:\n%s", wantJSON, spawnBody)
		}
	}

	// 2. Batch swarm spawn (--stdin-lines) propagates --work-item and --worktree-mode.
	_, _, err = runCLI([]string{
		"swarm", "spawn",
		"--to", "Worker327",
		"--work-item", "witem_batch_327",
		"--worktree-mode", "new_child",
		"--max-attempts", "2",
		"--stdin-lines",
	}, strings.NewReader("slice-a\nslice-b\n"))
	if err != nil {
		t.Fatalf("batch swarm spawn: %v", err)
	}
	mu.Lock()
	batchBody := requests[len(requests)-1].Body
	mu.Unlock()
	if strings.Count(batchBody, `"work_item_id":"witem_batch_327"`) != 2 || strings.Count(batchBody, `"worktree_mode":"new_child"`) != 2 {
		t.Fatalf("batch swarm spawn did not propagate work_item_id/worktree_mode:\n%s", batchBody)
	}

	// 3. Readable --text output for reassign, followup, complete, mail inbox, and mail reply.
	reassignOut, _, err := runCLI([]string{"swarm", "reassign", "--task", "stask_327", "--to", "bot_new", "--text"}, nil)
	if err != nil || !strings.Contains(reassignOut, "sdsp_328") || !strings.Contains(reassignOut, "stask_327") {
		t.Fatalf("swarm reassign --text = (%q, %v)", reassignOut, err)
	}
	followupOut, _, err := runCLI([]string{"delegate", "followup", "--task", "stask_327", "--instruction", "polish", "--text"}, nil)
	if err != nil || !strings.Contains(followupOut, "SESSION_REUSE_MODE") || !strings.Contains(followupOut, "resumed") {
		t.Fatalf("delegate followup --text = (%q, %v)", followupOut, err)
	}
	completeOut, _, err := runCLI([]string{"swarm", "complete", "--task", "stask_327", "--text"}, nil)
	if err != nil || !strings.Contains(completeOut, "completed") || !strings.Contains(completeOut, "sdsp_327") {
		t.Fatalf("swarm complete --text = (%q, %v)", completeOut, err)
	}
	inboxOut, _, err := runCLI([]string{"mail", "inbox", "--text"}, nil)
	if err != nil || !strings.Contains(inboxOut, "bmsg_327") || !strings.Contains(inboxOut, "Ready?") {
		t.Fatalf("mail inbox --text = (%q, %v)", inboxOut, err)
	}
	replyOut, _, err := runCLI([]string{"mail", "reply", "--to-msg", "bmsg_327", "--body", "All set", "--text"}, nil)
	if err != nil || !strings.Contains(replyOut, "bmsg_328") || !strings.Contains(replyOut, "bmsg_327") {
		t.Fatalf("mail reply --text = (%q, %v)", replyOut, err)
	}

	// 4. Empty `ello items list --json` MUST always serialize `"items": []` (never omit the key).
	emptyItemsJSON, _, err := runCLI([]string{"items", "list", "--json"}, nil)
	if err != nil || !strings.Contains(emptyItemsJSON, `"items": []`) {
		t.Fatalf("expected empty items list JSON to contain \"items\": [], got err=%v out:\n%s", err, emptyItemsJSON)
	}

	// 5. Reject `--kind status --new-session` on mail send.
	if _, errOut, err := runCLI([]string{"mail", "send", "--to", "bot:dev", "--kind", "status", "--new-session", "--body", "hi"}, nil); err == nil || !strings.Contains(errOut, "VALIDATION_ERROR") {
		t.Fatalf("expected VALIDATION_ERROR for --kind status --new-session, got err=%v stderr=%q", err, errOut)
	}

	// 6. ello space stage without --url defaults lease to acceptance.
	if _, _, err := runCLI([]string{"space", "stage", "--cmd", "python3 -m http.server 5173", "--wait-port", "5173"}, nil); err != nil {
		t.Fatalf("space stage without --url: %v", err)
	}
	mu.Lock()
	stageBody := requests[len(requests)-1].Body
	mu.Unlock()
	if !strings.Contains(stageBody, `"lease":"acceptance"`) {
		t.Fatalf("expected space stage default lease=acceptance, got:\n%s", stageBody)
	}
}

func TestSwarmSpawnBatchProgressAndJSONOKEnvelope(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []recordedRequest
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, recordedRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Body:   string(raw),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/internal/v1/swarm/spawn":
			_, _ = w.Write([]byte(`{"swarm_id":"swm_356","task":{"id":"stask_356","swarm_id":"swm_356","status":"pending","assigned_bot_name":"ChatBot","title":"Audit spec"},"dispatch":{"id":"sdsp_356","attempt":1,"status":"pending"}}`))
		case "/internal/v1/swarm/status":
			_, _ = w.Write([]byte(`{"swarm_id":"swm_356","tasks":[{"id":"stask_356","status":"running","assigned_bot_name":"ChatBot","title":"Audit spec","progress_summary":"Step 2/4 verified"}],"dispatches":[{"id":"sdsp_356","task_id":"stask_356","status":"running","progress_note":"Step 2/4 verified"}]}`))
		case "/internal/v1/swarm/complete":
			_, _ = w.Write([]byte(`{"task":{"id":"stask_356","swarm_id":"swm_356","status":"running","progress_summary":"Step 2/4 verified"},"dispatch":{"id":"sdsp_356","attempt":1,"progress_note":"Step 2/4 verified"}}`))
		case "/internal/v1/mail/send":
			_, _ = w.Write([]byte(`{"recorded":true,"delivered":false,"work_item_id":"witem_1","comment_id":"wcmt_1"}`))
		case "/internal/v1/mail/inbox":
			_, _ = w.Write([]byte(`{"items":[],"mail_unread_count":0}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()

	_ = setupBridgeEnv(t, srv.URL)

	outSingle, _, err := runCLI([]string{
		"swarm", "spawn",
		"--to", "ChatBot",
		"--title", "Audit spec",
		"--spec-json", `{"scope":"docs"}`,
		"--json",
	}, nil)
	if err != nil || !strings.Contains(outSingle, `"ok": true`) {
		t.Fatalf("swarm spawn = (%q, %v), want ok:true", outSingle, err)
	}

	if _, _, err := runCLI([]string{"swarm", "spawn", "--to", "ChatBot", "--stdin-lines", "--json"}, strings.NewReader("task-1\ntask-2\n")); err != nil {
		t.Fatalf("swarm spawn --stdin-lines: %v", err)
	}
	if _, _, err := runCLI([]string{"swarm", "spawn", "--to", "ChatBot", "--stdin-jsonl", "--json"}, strings.NewReader("{\"title\":\"jsonl-1\",\"spec\":{\"k\":\"v\"}}\n")); err != nil {
		t.Fatalf("swarm spawn --stdin-jsonl: %v", err)
	}

	compOut, _, err := runCLI([]string{"swarm", "complete", "--task", "stask_356", "--status", "running", "--summary", "Step 2/4 verified", "--json"}, nil)
	if err != nil || !strings.Contains(compOut, `"ok": true`) {
		t.Fatalf("swarm complete = (%q, %v)", compOut, err)
	}

	statusText, _, err := runCLI([]string{"swarm", "status", "--swarm-id", "swm_356", "--text"}, nil)
	if err != nil || !strings.Contains(statusText, "PROGRESS") || !strings.Contains(statusText, "Step 2/4 verified") {
		t.Fatalf("swarm status --text = (%q, %v)", statusText, err)
	}

	sendOut, _, err := runCLI([]string{"mail", "send", "--to", "ChatBot", "--kind", "status", "--item", "witem_1", "--body", "ping", "--json"}, nil)
	if err != nil || !strings.Contains(sendOut, `"ok": true`) || !strings.Contains(sendOut, `"delivered": false`) {
		t.Fatalf("mail send --json = (%q, %v)", sendOut, err)
	}
	inboxOut, _, err := runCLI([]string{"mail", "inbox", "--json"}, nil)
	if err != nil || !strings.Contains(inboxOut, `"ok": true`) {
		t.Fatalf("mail inbox --json = (%q, %v)", inboxOut, err)
	}
}

func TestDelegateCancelAndStatusTextOutput(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []recordedRequest
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, recordedRequest{Method: r.Method, Path: r.URL.Path, Body: string(raw)})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/internal/v1/swarm/cancel", "/internal/v1/delegate/cancel":
			_, _ = w.Write([]byte(`{"ok":true,"task_id":"stask_379","dispatch_id":"sdsp_379","status":"cancelled","run_cancelled":true,"reason":"No longer needed"}`))
		case "/internal/v1/swarm/status", "/internal/v1/delegate/status":
			_, _ = w.Write([]byte(`{"ok":true,"swarm_id":"swm_379","tasks":[{"id":"stask_379","status":"running","assigned_bot_name":"Worker379","title":"Active slice"}],"dispatches":[]}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()

	_ = setupBridgeEnv(t, srv.URL)

	cancelJSON, _, err := runCLI([]string{"delegate", "cancel", "--task", "stask_379", "--reason", "No longer needed", "--json"}, nil)
	if err != nil {
		t.Fatalf("delegate cancel --json: %v", err)
	}
	for _, want := range []string{`"ok": true`, `"task_id": "stask_379"`, `"status": "cancelled"`, `"run_cancelled": true`} {
		if !strings.Contains(cancelJSON, want) {
			t.Fatalf("delegate cancel --json missing %q:\n%s", want, cancelJSON)
		}
	}
	cancelText, _, err := runCLI([]string{"swarm", "cancel", "--task", "stask_379", "--reason", "No longer needed", "--text"}, nil)
	if err != nil {
		t.Fatalf("swarm cancel --text: %v", err)
	}
	for _, want := range []string{"TASK_ID", "stask_379", "STATUS", "cancelled", "RUN_CANCELLED", "true"} {
		if !strings.Contains(cancelText, want) {
			t.Fatalf("swarm cancel --text missing %q:\n%s", want, cancelText)
		}
	}
	statusOut, _, err := runCLI([]string{"delegate", "status", "--task", "stask_379", "--text"}, nil)
	if err != nil || !strings.Contains(statusOut, "stask_379") || !strings.Contains(statusOut, "Worker379") {
		t.Fatalf("delegate status --text = (%q, %v)", statusOut, err)
	}

	// approval_resolved is intentionally not accepted by wait create.
	if _, errOut, err := runCLI([]string{"wait", "create", "--kind", "approval_resolved", "--ref", "inb_1", "--json"}, nil); err == nil || !strings.Contains(errOut, "VALIDATION_ERROR") {
		t.Fatalf("expected wait create --kind approval_resolved to fail with VALIDATION_ERROR, got err=%v stderr=%q", err, errOut)
	}
}
