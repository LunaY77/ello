package commands

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
		case "/internal/v1/swarm/spawn":
			_, _ = w.Write([]byte(`{"ok":true,"swarm_id":"swm_327","task":{"id":"stask_327","swarm_id":"swm_327","status":"running","assigned_bot_name":"Worker327","worktree_id":"wt_327","title":"Ship 327"},"dispatch":{"id":"sdsp_327","attempt":1}}`))
		case "/internal/v1/swarm/reassign":
			_, _ = w.Write([]byte(`{"ok":true,"task":{"id":"stask_327","swarm_id":"swm_327","status":"running","assigned_bot_id":"bot_new"},"dispatch":{"id":"sdsp_328","attempt":2},"delivery_disposition":"started"}`))
		case "/internal/v1/swarm/submit":
			_, _ = w.Write([]byte(`{"ok":true,"data":{"verdict":"verified_completed","task":{"id":"stask_327","status":"completed"},"dispatch":{"id":"sdsp_327"},"receipt":{"id":"vrc_327","exit_code":0}}}`))
		case "/internal/v1/swarm/review":
			_, _ = w.Write([]byte(`{"ok":true,"data":{"verdict":"verified_completed","task":{"id":"stask_327","status":"completed"},"dispatch":{"id":"sdsp_327"},"receipt":{"id":"vrc_327","independent_verdict":"approved"}}}`))
		case "/internal/v1/swarm/complete":
			_, _ = w.Write([]byte(`{"ok":true,"task":{"id":"stask_327","swarm_id":"swm_327","status":"completed"},"dispatch":{"id":"sdsp_327","attempt":1}}`))
		case "/internal/v1/mail/inbox":
			_, _ = w.Write([]byte(`{"ok":true,"items":[{"id":"bmsg_327","kind":"question","status":"delivered","from_bot_id":"bot_peer","swarm_id":"swm_327","payload":{"question":"Ready?"}}]}`))
		case "/internal/v1/mail/reply":
			_, _ = w.Write([]byte(`{"ok":true,"message":{"id":"bmsg_328","reply_to_msg_id":"bmsg_327","swarm_id":"swm_327","status":"delivered"},"woke_session_id":"sess_peer","delivery_disposition":"started"}`))
		case "/internal/v1/workbench/stage":
			_, _ = w.Write([]byte(`{"ok":true,"terminal_id":"term_327","lease_id":"lease_327","url":"http://127.0.0.1:5173","ack_status":"no_subscriber"}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()

	tmp := setupBridgeEnv(t, srv.URL)
	handoffPath := filepath.Join(tmp, "handoff.json")
	if err := os.WriteFile(handoffPath, []byte(`{"schema_version":"1.0","task_id":"stask_327","dispatch_id":"sdsp_327","summary":"done"}`), 0o600); err != nil {
		t.Fatalf("write handoff.json: %v", err)
	}

	// 1. Single swarm spawn with --worktree-mode, --depends-on, --verification-policy, --max-attempts, and --text output.
	spawnOut, _, err := runCLI([]string{
		"swarm", "spawn",
		"--to", "Worker327",
		"--title", "Ship 327",
		"--worktree-mode", "existing_exclusive",
		"--depends-on", "stask_up_1,stask_up_2",
		"--verification-policy", `{"command":"go test ./..."}`,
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
	for _, wantJSON := range []string{`"worktree_mode":"existing_exclusive"`, `"depends_on_task_ids":["stask_up_1","stask_up_2"]`, `"verification_policy":{"command":"go test ./..."}`, `"max_attempts":3`} {
		if !strings.Contains(spawnBody, wantJSON) {
			t.Fatalf("swarm spawn request body missing %q:\n%s", wantJSON, spawnBody)
		}
	}

	// 2. Batch swarm spawn (--stdin-lines) propagates --work-item and new flags.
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
		t.Fatalf("batch swarm spawn did not propagate work_item_id/worktree_mode to items:\n%s", batchBody)
	}

	// 3. Readable --text output for reassign, submit, review, complete, mail inbox, and mail reply.
	reassignOut, _, err := runCLI([]string{"swarm", "reassign", "--task", "stask_327", "--to", "bot_new", "--text"}, nil)
	if err != nil || !strings.Contains(reassignOut, "sdsp_328") || !strings.Contains(reassignOut, "stask_327") {
		t.Fatalf("swarm reassign --text = (%q, %v)", reassignOut, err)
	}
	submitOut, _, err := runCLI([]string{"swarm", "submit", "--task", "stask_327", "--handoff-file", handoffPath, "--text"}, nil)
	if err != nil || !strings.Contains(submitOut, "verified_completed") || !strings.Contains(submitOut, "vrc_327") {
		t.Fatalf("swarm submit --text = (%q, %v)", submitOut, err)
	}
	reviewOut, _, err := runCLI([]string{"swarm", "review", "--task", "stask_327", "--receipt", "vrc_327", "--verdict", "approved", "--text"}, nil)
	if err != nil || !strings.Contains(reviewOut, "approved") || !strings.Contains(reviewOut, "stask_327") {
		t.Fatalf("swarm review --text = (%q, %v)", reviewOut, err)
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

	// 4. ello space stage without --url defaults lease to acceptance.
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
		// Intentionally omit top-level "ok" from some server payloads to verify CLI normalizes "ok": true.
		switch r.URL.Path {
		case "/internal/v1/swarm/spawn":
			_, _ = w.Write([]byte(`{"swarm_id":"swm_356","task":{"id":"stask_356","swarm_id":"swm_356","status":"pending","assigned_bot_name":"ChatBot","title":"Audit spec"},"dispatch":{"id":"sdsp_356","attempt":1,"status":"pending"}}`))
		case "/internal/v1/swarm/status":
			_, _ = w.Write([]byte(`{"swarm_id":"swm_356","tasks":[{"id":"stask_356","status":"running","assigned_bot_name":"ChatBot","title":"Audit spec","progress_summary":"Step 2/4 verified"}],"dispatches":[{"id":"sdsp_356","task_id":"stask_356","status":"running","progress_note":"Step 2/4 verified"}]}`))
		case "/internal/v1/swarm/complete":
			_, _ = w.Write([]byte(`{"task":{"id":"stask_356","swarm_id":"swm_356","status":"running","progress_summary":"Step 2/4 verified"},"dispatch":{"id":"sdsp_356","attempt":1,"progress_note":"Step 2/4 verified"}}`))
		case "/internal/v1/mail/send":
			_, _ = w.Write([]byte(`{"message":{"id":"bmsg_356","kind":"status","status":"pending"}}`))
		case "/internal/v1/mail/inbox":
			_, _ = w.Write([]byte(`{"items":[]}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()

	_ = setupBridgeEnv(t, srv.URL)

	// 1. Single spawn forwards --spec-json and ensures "ok": true in --json.
	outSingle, _, err := runCLI([]string{
		"swarm", "spawn",
		"--to", "ChatBot",
		"--title", "Audit spec",
		"--spec-json", `{"scope":"docs"}`,
		"--json",
	}, nil)
	if err != nil {
		t.Fatalf("swarm spawn: %v", err)
	}
	if !strings.Contains(outSingle, `"ok": true`) {
		t.Fatalf("expected top-level ok:true in swarm spawn --json, got:\n%s", outSingle)
	}
	mu.Lock()
	singleBody := requests[len(requests)-1].Body
	mu.Unlock()
	if !strings.Contains(singleBody, `"scope":"docs"`) {
		t.Fatalf("expected spec with scope=docs, got:\n%s", singleBody)
	}

	// 2. Batch --stdin-lines and --stdin-jsonl fan out cleanly.
	if _, _, err := runCLI([]string{
		"swarm", "spawn",
		"--to", "ChatBot",
		"--stdin-lines",
		"--json",
	}, strings.NewReader("task-1\ntask-2\n")); err != nil {
		t.Fatalf("swarm spawn --stdin-lines: %v", err)
	}
	mu.Lock()
	linesBody := requests[len(requests)-1].Body
	mu.Unlock()
	if !strings.Contains(linesBody, `"task-1"`) || !strings.Contains(linesBody, `"task-2"`) {
		t.Fatalf("expected both stdin-lines items in payload, got:\n%s", linesBody)
	}

	if _, _, err := runCLI([]string{
		"swarm", "spawn",
		"--to", "ChatBot",
		"--stdin-jsonl",
		"--json",
	}, strings.NewReader("{\"title\":\"jsonl-1\",\"spec\":{\"k\":\"v\"}}\n")); err != nil {
		t.Fatalf("swarm spawn --stdin-jsonl: %v", err)
	}
	mu.Lock()
	jsonlBody := requests[len(requests)-1].Body
	mu.Unlock()
	if !strings.Contains(jsonlBody, `"k":"v"`) {
		t.Fatalf("expected stdin-jsonl item spec, got:\n%s", jsonlBody)
	}

	// 3. swarm complete --status running --summary and swarm status --text showing PROGRESS.
	compOut, _, err := runCLI([]string{
		"swarm", "complete",
		"--task", "stask_356",
		"--status", "running",
		"--summary", "Step 2/4 verified",
		"--json",
	}, nil)
	if err != nil {
		t.Fatalf("swarm complete --status running: %v", err)
	}
	if !strings.Contains(compOut, `"ok": true`) {
		t.Fatalf("expected ok:true in swarm complete --json, got:\n%s", compOut)
	}

	statusText, _, err := runCLI([]string{"swarm", "status", "--swarm-id", "swm_356", "--text"}, nil)
	if err != nil {
		t.Fatalf("swarm status --text: %v", err)
	}
	if !strings.Contains(statusText, "PROGRESS") || !strings.Contains(statusText, "Step 2/4 verified") {
		t.Fatalf("expected PROGRESS summary in swarm status --text, got:\n%s", statusText)
	}

	// 4. mail send / mail inbox --json guarantee top-level "ok": true even if server omits it.
	sendOut, _, err := runCLI([]string{"mail", "send", "--to", "ChatBot", "--kind", "status", "--body", "ping", "--json"}, nil)
	if err != nil || !strings.Contains(sendOut, `"ok": true`) {
		t.Fatalf("mail send --json = (%q, %v), want ok:true", sendOut, err)
	}
	inboxOut, _, err := runCLI([]string{"mail", "inbox", "--json"}, nil)
	if err != nil || !strings.Contains(inboxOut, `"ok": true`) {
		t.Fatalf("mail inbox --json = (%q, %v), want ok:true", inboxOut, err)
	}
}

func TestSwarmCancelAwaitingVerificationStatusAndHelpExamples(t *testing.T) {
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
		case "/internal/v1/swarm/cancel":
			_, _ = w.Write([]byte(`{"ok":true,"task_id":"stask_379","dispatch_id":"sdsp_379","status":"cancelled","run_cancelled":true,"reason":"Superseded"}`))
		case "/internal/v1/swarm/status":
			_, _ = w.Write([]byte(`{"ok":true,"swarm_id":"swm_379","tasks":[{"id":"stask_379","status":"awaiting_verification","assigned_bot_name":"Worker379","active_receipt_id":"vrc_379","title":"Reviewable slice"}],"dispatches":[]}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()

	_ = setupBridgeEnv(t, srv.URL)

	// 1. ello swarm cancel --json and --text.
	cancelJSON, _, err := runCLI([]string{"swarm", "cancel", "--task", "stask_379", "--reason", "Superseded", "--json"}, nil)
	if err != nil {
		t.Fatalf("swarm cancel --json: %v", err)
	}
	for _, want := range []string{`"ok": true`, `"task_id": "stask_379"`, `"status": "cancelled"`, `"run_cancelled": true`} {
		if !strings.Contains(cancelJSON, want) {
			t.Fatalf("swarm cancel --json missing %q:\n%s", want, cancelJSON)
		}
	}
	cancelText, _, err := runCLI([]string{"swarm", "cancel", "--task", "stask_379", "--reason", "Superseded", "--text"}, nil)
	if err != nil {
		t.Fatalf("swarm cancel --text: %v", err)
	}
	for _, want := range []string{"TASK_ID", "stask_379", "STATUS", "cancelled", "RUN_CANCELLED", "true"} {
		if !strings.Contains(cancelText, want) {
			t.Fatalf("swarm cancel --text missing %q:\n%s", want, cancelText)
		}
	}
	mu.Lock()
	cancelBody := requests[len(requests)-1].Body
	mu.Unlock()
	if !strings.Contains(cancelBody, `"task_id":"stask_379"`) || !strings.Contains(cancelBody, `"reason":"Superseded"`) {
		t.Fatalf("unexpected swarm cancel request body: %s", cancelBody)
	}

	// 2. ello swarm status --status awaiting_verification renders ACTIVE_RECEIPT.
	statusOut, _, err := runCLI([]string{"swarm", "status", "--swarm-id", "swm_379", "--status", "awaiting_verification", "--text"}, nil)
	if err != nil {
		t.Fatalf("swarm status --status awaiting_verification: %v", err)
	}
	for _, want := range []string{"ACTIVE_RECEIPT", "vrc_379", "awaiting_verification"} {
		if !strings.Contains(statusOut, want) {
			t.Fatalf("swarm status --text missing %q:\n%s", want, statusOut)
		}
	}

	// 3. ello swarm spawn --help and submit --help document complete JSON schemas and no-policy semantics.
	spawnHelp, _, err := runCLI([]string{"swarm", "spawn", "--help"}, nil)
	if err != nil {
		t.Fatalf("swarm spawn --help: %v", err)
	}
	for _, want := range []string{"expected_outputs", "require_independent_review", "require_clean_git", "completes the task directly"} {
		if !strings.Contains(spawnHelp, want) {
			t.Fatalf("swarm spawn --help missing %q:\n%s", want, spawnHelp)
		}
	}
	submitHelp, _, err := runCLI([]string{"swarm", "submit", "--help"}, nil)
	if err != nil {
		t.Fatalf("swarm submit --help: %v", err)
	}
	for _, want := range []string{"schema_version", "changed_files", "unresolved_risks", "NO verification_policy"} {
		if !strings.Contains(submitHelp, want) {
			t.Fatalf("swarm submit --help missing %q:\n%s", want, submitHelp)
		}
	}
}
