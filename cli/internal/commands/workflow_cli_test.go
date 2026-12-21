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

	"github.com/spf13/cobra"
)

func TestWorkflowCLIAllElevenSubcommands(t *testing.T) {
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
			Body:    string(raw),
			Headers: r.Header.Clone(),
		})
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workflows/constraints":
			_, _ = w.Write([]byte(`{
				"cli_min_cadence_seconds": 900,
				"allowed_trigger_kinds": ["cron","interval","event","manual"],
				"allowed_delivery_policies": ["always","on_non_empty","on_alert","never"],
				"allowed_overlap_policies": ["skip","queue","parallel"],
				"harnesses": [
					{"harness_id":"native","auth_mode":"api_key","subscription_guardrail_active":false,"min_interval_seconds":1,"allowed_overlap_policies":["skip","queue","parallel"]},
					{"harness_id":"agy","auth_mode":"personal_subscription","subscription_guardrail_active":true,"min_interval_seconds":900,"allowed_overlap_policies":["skip","queue"]}
				]
			}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workflows":
			_, _ = w.Write([]byte(`{"items":[{"id":"wf_1","name":"Patrol","bot_id":"bot_1","trigger_kind":"cron","schedule_expr":"*/15 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_timeout_s":15,"prompt":"check","delivery_policy":"on_non_empty","enabled":true,"last_status":"completed","last_run_at":"2026-12-22T00:00:00Z","revision":2,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:00:00Z"}],"has_more":false}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/workflows":
			if strings.Contains(string(raw), `"trigger_kind":"bad"`) {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"error":{"code":"WORKFLOW_VALIDATION_ERROR","message":"Invalid trigger_kind \"bad\". Allowed values: cron|interval|event|manual.","retryable":false,"details":{"allowed":"cron|interval|event|manual","usage_hint":"Use one of: cron|interval|event|manual"}}}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"wf_1","name":"Patrol","bot_id":"bot_1","trigger_kind":"cron","schedule_expr":"*/15 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_timeout_s":15,"prompt":"check","delivery_policy":"on_non_empty","enabled":true,"last_status":"idle","revision":1,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:00:00Z"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workflows/wf_1":
			_, _ = w.Write([]byte(`{"id":"wf_1","name":"Patrol","bot_id":"bot_1","trigger_kind":"cron","schedule_expr":"*/15 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_timeout_s":15,"prompt":"check","delivery_policy":"on_non_empty","enabled":true,"last_status":"completed","last_run_id":"wfr_1","last_run_at":"2026-12-22T00:01:00Z","revision":3,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:01:00Z"}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/workflows/wf_1":
			enabled := !strings.Contains(string(raw), `"enabled":false`)
			enStr := "true"
			if !enabled {
				enStr = "false"
			}
			_, _ = w.Write([]byte(`{"id":"wf_1","name":"Patrol v2","bot_id":"bot_1","trigger_kind":"cron","schedule_expr":"*/15 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_timeout_s":15,"prompt":"check","delivery_policy":"on_non_empty","enabled":` + enStr + `,"last_status":"completed","revision":4,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:02:00Z"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/workflows/wf_1/run":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"workflow_id":"wf_1","workflow_run_id":"wfr_1","status":"queued","accepted":true,"disposition":"queued"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workflows/wf_1/runs":
			_, _ = w.Write([]byte(`{"items":[{"id":"wfr_1","workflow_id":"wf_1","trigger_source":"manual","status":"completed","delivery_status":"skipped","delivery_reason":"no_target","output_preview":"Preview text","duration_ms":42,"started_at":"2026-12-22T00:00:00Z","ended_at":"2026-12-22T00:01:00Z"}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workflows/wf_1/runs/wfr_1":
			_, _ = w.Write([]byte(`{"id":"wfr_1","workflow_id":"wf_1","session_id":"sess_1","run_id":"run_1","trigger_source":"manual","status":"completed","delivery_status":"skipped","delivery_reason":"no_target","output_preview":"Preview text","output_summary":"Full summary text","duration_ms":42,"started_at":"2026-12-22T00:00:00Z","ended_at":"2026-12-22T00:01:00Z"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/workflows/wf_1":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"RESOURCE_NOT_FOUND","message":"not found"}}`))
		}
	}))
	defer srv.Close()

	t.Setenv("ELLO_URL", srv.URL)
	t.Setenv("ELLO_API_TOKEN", "test_api_tok")
	t.Setenv("ELLO_INTERNAL_URL", "")
	t.Setenv("ELLO_RUN_TOKEN", "")
	t.Setenv("ELLO_RUN_AUTH_FILE", "")
	t.Setenv("ELLO_ACP_SESSION_ENV_DIR", "")

	// 1. constraints (JSON preserves explicit false for native guardrail)
	out, _, err := runCLI([]string{"workflow", "constraints", "--json"}, nil)
	if err != nil {
		t.Fatalf("workflow constraints: %v", err)
	}
	if !strings.Contains(out, `"subscription_guardrail_active": false`) || !strings.Contains(out, `"min_interval_seconds": 900`) {
		t.Fatalf("unexpected constraints JSON:\n%s", out)
	}

	// 2. list (--json and --text)
	out, _, err = runCLI([]string{"workflow", "list", "--bot-id", "bot_1", "--enabled-only", "--json"}, nil)
	if err != nil || !strings.Contains(out, `"last_run_at": "2026-12-22T00:00:00Z"`) {
		t.Fatalf("workflow list json failed: err=%v out=%s", err, out)
	}
	textOut, _, err := runCLI([]string{"workflow", "list", "--text"}, nil)
	if err != nil || !strings.Contains(textOut, "LAST_RUN_AT") {
		t.Fatalf("workflow list text failed: err=%v out=%s", err, textOut)
	}

	// 3. create (with --prompt-file)
	promptPath := filepath.Join(t.TempDir(), "prompt.md")
	if wErr := os.WriteFile(promptPath, []byte("Inspect nightly status"), 0o600); wErr != nil {
		t.Fatalf("write prompt file: %v", wErr)
	}
	out, _, err = runCLI([]string{"workflow", "create", "--name", "Patrol", "--bot-id", "bot_1", "--trigger-kind", "cron", "--schedule-expr", "*/15 * * * *", "--prompt-file", promptPath, "--json"}, nil)
	if err != nil || !strings.Contains(out, `"id": "wf_1"`) {
		t.Fatalf("workflow create failed: err=%v out=%s", err, out)
	}

	// 4. create with invalid trigger_kind surfaces server 422 enum list + usage_hint
	_, errOut, err := runCLI([]string{"workflow", "create", "--name", "Bad", "--bot-id", "bot_1", "--trigger-kind", "bad", "--prompt", "hi", "--json"}, nil)
	if err == nil || !strings.Contains(errOut, "WORKFLOW_VALIDATION_ERROR") || !strings.Contains(errOut, "cron|interval|event|manual") {
		t.Fatalf("expected structured 422 enum error, got err=%v stderr=%s", err, errOut)
	}

	// 5. show
	out, _, err = runCLI([]string{"workflow", "show", "wf_1", "--json"}, nil)
	if err != nil || !strings.Contains(out, `"last_run_at": "2026-12-22T00:01:00Z"`) {
		t.Fatalf("workflow show failed: err=%v out=%s", err, out)
	}

	// 6. update (auto-fetches expected_revision=3 and sends explicit null for --clear-precheck-cmd)
	out, _, err = runCLI([]string{"workflow", "update", "wf_1", "--name", "Patrol v2", "--clear-precheck-cmd", "--json"}, nil)
	if err != nil || !strings.Contains(out, `"revision": 4`) {
		t.Fatalf("workflow update failed: err=%v out=%s", err, out)
	}
	mu.Lock()
	lastPatch := requests[len(requests)-1]
	mu.Unlock()
	if lastPatch.Method != http.MethodPatch || !strings.Contains(lastPatch.Body, `"expected_revision":3`) || !strings.Contains(lastPatch.Body, `"precheck_cmd":null`) {
		t.Fatalf("unexpected PATCH payload: %+v", lastPatch)
	}

	// 7. disable (explicitly sends enabled:false and renders enabled:false)
	out, _, err = runCLI([]string{"workflow", "disable", "wf_1", "--json"}, nil)
	if err != nil || !strings.Contains(out, `"enabled": false`) {
		t.Fatalf("workflow disable failed: err=%v out=%s", err, out)
	}
	mu.Lock()
	disableReq := requests[len(requests)-1]
	mu.Unlock()
	if !strings.Contains(disableReq.Body, `"enabled":false`) {
		t.Fatalf("expected enabled:false in disable PATCH body, got %s", disableReq.Body)
	}

	// 8. enable
	out, _, err = runCLI([]string{"workflow", "enable", "wf_1", "--expected-revision", "4", "--json"}, nil)
	if err != nil || !strings.Contains(out, `"enabled": true`) {
		t.Fatalf("workflow enable failed: err=%v out=%s", err, out)
	}

	// 9. run
	out, _, err = runCLI([]string{"workflow", "run", "wf_1", "--override-prompt", "Check now", "--json"}, nil)
	if err != nil || !strings.Contains(out, `"workflow_run_id": "wfr_1"`) {
		t.Fatalf("workflow run failed: err=%v out=%s", err, out)
	}

	// 10. runs & run-show
	out, _, err = runCLI([]string{"workflow", "runs", "wf_1", "--json"}, nil)
	if err != nil || !strings.Contains(out, `"delivery_reason": "no_target"`) || !strings.Contains(out, `"output_preview": "Preview text"`) {
		t.Fatalf("workflow runs failed: err=%v out=%s", err, out)
	}
	out, _, err = runCLI([]string{"workflow", "run-show", "wf_1", "wfr_1", "--json"}, nil)
	if err != nil || !strings.Contains(out, `"output_summary": "Full summary text"`) {
		t.Fatalf("workflow run-show failed: err=%v out=%s", err, out)
	}

	// 11. delete
	out, _, err = runCLI([]string{"workflow", "delete", "wf_1", "--json"}, nil)
	if err != nil || !strings.Contains(out, `"deleted": true`) {
		t.Fatalf("workflow delete failed: err=%v out=%s", err, out)
	}

	// 12. Explicit invalid --expected-revision (0 or negative) must fail locally with exit code 2 (no HTTP call).
	mu.Lock()
	reqCountBeforeInvalid := len(requests)
	mu.Unlock()
	for _, badArgs := range [][]string{
		{"workflow", "update", "wf_1", "--name", "Renamed", "--expected-revision", "0", "--json"},
		{"workflow", "enable", "wf_1", "--expected-revision", "0", "--json"},
		{"workflow", "disable", "wf_1", "--expected-revision", "-3", "--json"},
	} {
		_, errOut, badErr := runCLI(badArgs, nil)
		var exitErr *ExitError
		if !errors.As(badErr, &exitErr) || exitErr.Code != 2 {
			t.Fatalf("expected ExitError(code=2) for %v, got err=%v stderr=%s", badArgs, badErr, errOut)
		}
		var errEnv struct {
			OK        bool   `json:"ok"`
			ErrorCode string `json:"error_code"`
			Message   string `json:"message"`
		}
		if uErr := json.Unmarshal([]byte(errOut), &errEnv); uErr != nil {
			t.Fatalf("expected valid JSON error envelope for %v: err=%v stderr=%s", badArgs, uErr, errOut)
		}
		if errEnv.OK || errEnv.ErrorCode != "VALIDATION_ERROR" || !strings.Contains(errEnv.Message, "--expected-revision must be >= 1") {
			t.Fatalf("unexpected error envelope for %v: %+v", badArgs, errEnv)
		}
	}
	mu.Lock()
	reqCountAfterInvalid := len(requests)
	mu.Unlock()
	if reqCountAfterInvalid != reqCountBeforeInvalid {
		t.Fatalf("expected zero HTTP requests for invalid --expected-revision, got %d extra requests", reqCountAfterInvalid-reqCountBeforeInvalid)
	}

	// Verify JSON validity of a sample output and exact CLI command counts (18 groups / 87 leaf commands).
	var parsed map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil || parsed["ok"] != true {
		t.Fatalf("expected valid JSON with ok=true, got err=%v out=%s", err, out)
	}

	root := NewRootCmd(io.Discard, io.Discard)
	topGroups := len(root.Commands())
	leafCount := countExecutableLeafCommands(root)
	if topGroups != 18 || leafCount != 87 {
		t.Fatalf("expected 18 top-level command groups and 87 executable leaf subcommands, got groups=%d leaves=%d", topGroups, leafCount)
	}
}

func countExecutableLeafCommands(cmd *cobra.Command) int {
	total := 0
	for _, sub := range cmd.Commands() {
		if sub.Hidden {
			continue
		}
		if sub.Runnable() {
			total++
		}
		total += countExecutableLeafCommands(sub)
	}
	return total
}
