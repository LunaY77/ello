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

	"github.com/LunaY77/ello/cli/internal/output"
)

func TestSessionStandaloneLifecycleAndDelegations(t *testing.T) {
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
		case r.Method == http.MethodGet && r.URL.Path == "/v1/bots":
			_, _ = w.Write([]byte(`{"items":[{"id":"bot_dev","name":"developer","role":"Dev"},{"id":"bot_lead","name":"lead","role":"Lead"}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sessions":
			_, _ = w.Write([]byte(`{"items":[{"id":"sess_01","session_kind":"delegation","bot_id":"bot_dev","bot_name":"developer","harness_id":"claude","title":"Upgrade contracts","unread_count":2,"last_message_preview":"All tests passing","origin_bot_id":"bot_lead","origin_bot_name":"lead","revision":1,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:01:00Z"}],"has_more":false,"total":1}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"sess_new_1","session_kind":"chat","bot_id":"bot_dev","bot_name":"developer","title":"CLI Run","worktree_id":"wt_9","revision":1,"created_at":"2026-12-25T00:00:00Z","updated_at":"2026-12-25T00:00:00Z"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions/sess_new_1/messages":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"accepted":true,"session_id":"sess_new_1","run_id":"run_new_1","delivery_mode":"steer"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions/sess_new_1/stop":
			_, _ = w.Write([]byte(`{"session_id":"sess_new_1","stopped":true,"cancelled_runs":1}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sessions/sess_parent_1/delegations":
			_, _ = w.Write([]byte(`{"items":[{"id":"stask_1","session_id":"sess_child_1","task_id":"stask_1","bot_id":"bot_dev","bot_name":"developer","origin_bot_name":"lead","title":"Implement delegations","status":"running","current_activity":"Running go test","started_at":"2026-12-23T00:00:00Z","elapsed_seconds":42,"branch":"feat/cli","sub_worker_count":1,"brief":"Wire API"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/items":
			_, _ = w.Write([]byte(`{"items":[{"id":"witem_src_1","owner_bot_id":"bot_dev","owner_bot_name":"developer","title":"Session item","status":"in_progress","priority":"p1","revision":1,"blocked_by_item_ids":[]}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/items/witem_src_1":
			_, _ = w.Write([]byte(`{"id":"witem_src_1","owner_bot_id":"bot_dev","owner_bot_name":"developer","title":"Desktop contracts","status":"needs_you","priority":"p1","revision":2,"waiting_since":"2026-12-22T01:00:00Z","source":{"session_id":"sess_01","node_id":"node_42","seq":12,"run_id":"run_7","reachable":true},"comments":[],"links":[],"dependencies":[],"dependents":[{"item_id":"witem_down_1","depends_on_item_id":"witem_src_1","title":"Downstream task","status":"planned","created_at":"2026-12-22T01:00:00Z"}],"blocked_by_item_ids":[],"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T01:05:00Z"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"NOT_FOUND","message":"unhandled path"}}`))
		}
	}))
	defer srv.Close()

	setupHostEnv(t, srv.URL)
	t.Setenv("ELLO_TOKEN", "pub-token-1")

	// 1. session new --bot developer --title 'CLI Run' --worktree wt_9
	out, stderr, err := runCLI([]string{"session", "new", "--bot", "developer", "--title", "CLI Run", "--worktree", "wt_9"}, nil)
	if err != nil {
		t.Fatalf("ello session new failed: %v (stderr=%s)", err, stderr)
	}
	if parsed := assertJSONHasOKTrue(t, out); parsed["id"] != "sess_new_1" {
		t.Fatalf("unexpected session new response: %+v", parsed)
	}
	mu.Lock()
	newReq := requests[len(requests)-1]
	mu.Unlock()
	if newReq.Method != http.MethodPost || newReq.Path != "/v1/sessions" || !strings.Contains(newReq.Body, `"bot_id":"bot_dev"`) || !strings.Contains(newReq.Body, `"worktree_id":"wt_9"`) {
		t.Fatalf("unexpected session new request: %+v", newReq)
	}

	// 2. session send with --body-file, --behavior steer, and --idempotency-key
	bodyFile := filepath.Join(t.TempDir(), "msg.md")
	_ = os.WriteFile(bodyFile, []byte("Run tests now"), 0o600)
	out, stderr, err = runCLI([]string{
		"session", "send", "sess_new_1",
		"--body-file", bodyFile,
		"--behavior", "steer",
		"--idempotency-key", "idem-sess-send-1",
	}, nil)
	if err != nil {
		t.Fatalf("ello session send failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)
	mu.Lock()
	sendReq := requests[len(requests)-1]
	mu.Unlock()
	if sendReq.Path != "/v1/sessions/sess_new_1/messages" || sendReq.Headers.Get("Idempotency-Key") != "idem-sess-send-1" || !strings.Contains(sendReq.Body, `"delivery_mode":"steer"`) || !strings.Contains(sendReq.Body, `"Run tests now"`) {
		t.Fatalf("unexpected session send request: %+v", sendReq)
	}

	// 3. session stop
	out, stderr, err = runCLI([]string{"session", "stop", "sess_new_1"}, nil)
	if err != nil {
		t.Fatalf("ello session stop failed: %v (stderr=%s)", err, stderr)
	}
	if parsed := assertJSONHasOKTrue(t, out); parsed["stopped"] != true {
		t.Fatalf("unexpected session stop response: %+v", parsed)
	}

	// 4. session list with filters
	out, stderr, err = runCLI([]string{
		"session", "list",
		"--bot", "developer",
		"--from", "lead",
		"--parent-session", "sess_parent_1",
		"--automation", "auto_nightly_1",
		"--live",
		"--q", "contracts",
		"--include-archived",
		"--limit", "10",
		"--cursor", "cur_1",
	}, nil)
	if err != nil {
		t.Fatalf("ello session list failed: %v (stderr=%s)", err, stderr)
	}
	if parsed := assertJSONHasOKTrue(t, out); parsed["total"] != float64(1) {
		t.Fatalf("expected total=1 in JSON output, got %v", parsed["total"])
	}
	mu.Lock()
	listReq := requests[len(requests)-1]
	mu.Unlock()
	for _, wantPart := range []string{"bot_id=bot_dev", "origin_bot_id=bot_lead", "parent_session_id=sess_parent_1", "origin_automation_id=auto_nightly_1", "live=true", "q=contracts", "include_archived=true", "limit=10", "cursor=cur_1"} {
		if !strings.Contains(listReq.Query, wantPart) {
			t.Fatalf("expected query %q to contain %q", listReq.Query, wantPart)
		}
	}

	// 5. items show includes source & waiting_since in compact JSON.
	showJSON, stderr, err := runCLI([]string{"items", "show", "witem_src_1"}, nil)
	if err != nil {
		t.Fatalf("ello items show failed: %v (stderr=%s)", err, stderr)
	}
	var itemResp map[string]any
	if uErr := json.Unmarshal([]byte(showJSON), &itemResp); uErr != nil {
		t.Fatalf("unmarshal items show json: %v", uErr)
	}
	if itemResp["waiting_since"] != "2026-12-22T01:00:00Z" {
		t.Fatalf("expected waiting_since in items show JSON, got %v", itemResp["waiting_since"])
	}
	if srcObj, ok := itemResp["source"].(map[string]any); !ok || srcObj["session_id"] != "sess_01" || srcObj["node_id"] != "node_42" {
		t.Fatalf("expected hydrated source in items show JSON, got %v", itemResp["source"])
	}

	// 6. session delegations works cleanly and --help contains zero Swarm wording.
	delHelp, _, err := runCLI([]string{"session", "delegations", "--help"}, nil)
	if err != nil || strings.Contains(strings.ToLower(delHelp), "swarm") {
		t.Fatalf("session delegations --help must not mention Swarm:\n%s", delHelp)
	}
	delOut, stderr, err := runCLI([]string{"session", "delegations", "sess_parent_1"}, nil)
	if err != nil {
		t.Fatalf("ello session delegations failed: %v (stderr=%s)", err, stderr)
	}
	delParsed := assertJSONHasOKTrue(t, delOut)
	if items, ok := delParsed["items"].([]any); !ok || len(items) != 1 {
		t.Fatalf("expected 1 delegation item, got %v", delParsed["items"])
	}

	// Missing session_id on host returns validation error.
	if _, errOut, err := runCLI([]string{"session", "delegations"}, nil); err == nil {
		t.Fatal("expected common.validation_error when session_id is omitted outside Agent Run")
	} else if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeValidationError {
		t.Fatalf("expected common.validation_error, got %+v", prob)
	}
}
