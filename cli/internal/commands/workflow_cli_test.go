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

	// Verify JSON validity of a sample output and exact CLI command counts (18 groups / 88 leaf commands).
	var parsed map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil || parsed["ok"] != true {
		t.Fatalf("expected valid JSON with ok=true, got err=%v out=%s", err, out)
	}

	root := NewRootCmd(io.Discard, io.Discard)
	topGroups := len(root.Commands())
	leafCount := countExecutableLeafCommands(root)
	if topGroups != 18 || leafCount != 88 {
		t.Fatalf("expected 18 top-level command groups and 88 executable leaf subcommands, got groups=%d leaves=%d", topGroups, leafCount)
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

func TestWorkflowCLIDualChannelBridgeRoutingAndAGYSessionEnv(t *testing.T) {
	var (
		mu          sync.Mutex
		publicHits  int
		bridgeCalls []recordedRequest
	)

	// Public control plane MUST receive zero requests when running inside a scoped Agent session.
	publicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		publicHits++
		mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"code":"UNEXPECTED_PUBLIC_HIT","message":"public route must not be hit in bridge mode"}}`))
	}))
	defer publicSrv.Close()

	bridgeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bridgeCalls = append(bridgeCalls, recordedRequest{
			Method:  r.Method,
			Path:    r.URL.Path,
			Query:   r.URL.RawQuery,
			Body:    string(raw),
			Headers: r.Header.Clone(),
		})
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if r.Header.Get("Authorization") != "Bearer ert_agy_scoped_token" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":"INVALID_RUN_TOKEN","message":"bad run token"}`))
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/workflows/constraints":
			_, _ = w.Write([]byte(`{"bot_id":"bot_agy","resolved_harness_id":"agy","cli_min_cadence_seconds":900,"allowed_trigger_kinds":["cron","interval","event","manual"],"allowed_delivery_policies":["always","on_non_empty","on_alert","never"],"allowed_overlap_policies":["skip","queue","parallel"],"harnesses":[{"harness_id":"agy","auth_mode":"personal_subscription","subscription_guardrail_active":true,"min_interval_seconds":900,"allowed_overlap_policies":["skip","queue"]}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/workflows":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"wf_int_1","name":"AGY Patrol","bot_id":"bot_agy","trigger_kind":"cron","schedule_expr":"*/15 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_timeout_s":15,"prompt":"check","delivery_policy":"on_non_empty","enabled":true,"last_status":"idle","revision":1,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:00:00Z"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/workflows":
			_, _ = w.Write([]byte(`{"items":[{"id":"wf_int_1","name":"AGY Patrol","bot_id":"bot_agy","trigger_kind":"cron","schedule_expr":"*/15 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_timeout_s":15,"prompt":"check","delivery_policy":"on_non_empty","enabled":true,"last_status":"completed","revision":2,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:00:00Z"}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/workflows/wf_int_1":
			_, _ = w.Write([]byte(`{"id":"wf_int_1","name":"AGY Patrol","bot_id":"bot_agy","trigger_kind":"cron","schedule_expr":"*/15 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_timeout_s":15,"prompt":"check","delivery_policy":"on_non_empty","enabled":true,"last_status":"completed","revision":2,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:00:00Z"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/workflows/wf_other":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":"FORBIDDEN","message":"Bot is not authorized to access workflow wf_other."}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/internal/v1/workflows/wf_int_1":
			enStr := "true"
			if strings.Contains(string(raw), `"enabled":false`) {
				enStr = "false"
			}
			_, _ = w.Write([]byte(`{"id":"wf_int_1","name":"AGY Patrol v2","bot_id":"bot_agy","trigger_kind":"cron","schedule_expr":"*/15 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_timeout_s":15,"prompt":"check","delivery_policy":"on_non_empty","enabled":` + enStr + `,"last_status":"completed","revision":3,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:01:00Z"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/workflows/wf_int_1/run":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"workflow_id":"wf_int_1","workflow_run_id":"wfr_int_1","status":"queued","accepted":true,"disposition":"queued"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/workflows/wf_int_1/runs":
			_, _ = w.Write([]byte(`{"items":[{"id":"wfr_int_1","workflow_id":"wf_int_1","trigger_source":"manual","status":"completed","delivery_status":"skipped","delivery_reason":"no_target","output_preview":"Bridge preview","duration_ms":18,"started_at":"2026-12-22T00:00:00Z","ended_at":"2026-12-22T00:00:01Z"}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/workflows/wf_int_1/runs/wfr_int_1":
			_, _ = w.Write([]byte(`{"id":"wfr_int_1","workflow_id":"wf_int_1","trigger_source":"manual","status":"completed","delivery_status":"skipped","delivery_reason":"no_target","output_preview":"Bridge preview","output_summary":"Bridge summary","duration_ms":18,"started_at":"2026-12-22T00:00:00Z","ended_at":"2026-12-22T00:00:01Z"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/internal/v1/workflows/wf_int_1":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":"RESOURCE_NOT_FOUND","message":"not found"}`))
		}
	}))
	defer bridgeSrv.Close()

	// Seed an isolated ELLO_HOME containing a real api.token on disk AND an AGY
	// per-session ACP credentials file, without setting ELLO_API_TOKEN.
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)
	elloHome := filepath.Join(tmpHome, ".ello")
	acpDir := filepath.Join(elloHome, "run", "acp-sessions")
	if err := os.MkdirAll(acpDir, 0o700); err != nil {
		t.Fatalf("mkdir acpDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(elloHome, "api.token"), []byte("host_admin_secret_must_never_be_read"), 0o600); err != nil {
		t.Fatalf("write api.token: %v", err)
	}
	convID := "conv_agy_388"
	authPayload := `{"internal_url":"` + bridgeSrv.URL + `","run_token":"ert_agy_scoped_token","run_id":"run_agy_1","session_id":"sess_agy_1","bot_id":"bot_agy"}`
	if err := os.WriteFile(filepath.Join(acpDir, convID+".json"), []byte(authPayload), 0o600); err != nil {
		t.Fatalf("write acp auth file: %v", err)
	}

	t.Setenv("ELLO_HOME", elloHome)
	t.Setenv("ELLO_DATA_DIR", elloHome)
	t.Setenv("ELLO_URL", publicSrv.URL)
	t.Setenv("ELLO_API_TOKEN", "")
	t.Setenv("ELLO_TOKEN", "")
	t.Setenv("ELLO_INTERNAL_URL", "")
	t.Setenv("ELLO_RUN_TOKEN", "")
	t.Setenv("ELLO_RUN_AUTH_FILE", "")
	t.Setenv("ELLO_ACP_SESSION_ENV_DIR", acpDir)
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", convID)

	// 1. All 11 subcommands route over /internal/v1/workflows* (create omits --bot-id).
	steps := [][]string{
		{"workflow", "constraints", "--json"},
		{"workflow", "create", "--name", "AGY Patrol", "--trigger-kind", "cron", "--schedule-expr", "*/15 * * * *", "--prompt", "check", "--json"},
		{"workflow", "list", "--json"},
		{"workflow", "show", "wf_int_1", "--json"},
		{"workflow", "run", "wf_int_1", "--json"},
		{"workflow", "runs", "wf_int_1", "--json"},
		{"workflow", "run-show", "wf_int_1", "wfr_int_1", "--json"},
		{"workflow", "update", "wf_int_1", "--name", "AGY Patrol v2", "--json"},
		{"workflow", "disable", "wf_int_1", "--json"},
		{"workflow", "enable", "wf_int_1", "--json"},
		{"workflow", "delete", "wf_int_1", "--json"},
	}
	for _, args := range steps {
		out, errOut, err := runCLI(args, nil)
		if err != nil {
			t.Fatalf("bridge CLI %v failed: err=%v stderr=%s stdout=%s", args, err, errOut, out)
		}
		var parsed map[string]any
		if uErr := json.Unmarshal([]byte(out), &parsed); uErr != nil || parsed["ok"] != true {
			t.Fatalf("bridge CLI %v expected ok=true JSON, got err=%v out=%s", args, uErr, out)
		}
	}

	// Verify create omitted bot_id in JSON body and update auto-fetched revision via internal GET.
	mu.Lock()
	gotPublicHits := publicHits
	callsCopy := append([]recordedRequest(nil), bridgeCalls...)
	mu.Unlock()
	if gotPublicHits != 0 {
		t.Fatalf("expected 0 hits to public server in bridge mode, got %d", gotPublicHits)
	}
	foundCreateWithoutBotID := false
	foundInternalPatchRev2 := false
	for _, c := range callsCopy {
		if !strings.HasPrefix(c.Path, "/internal/v1/workflows") {
			t.Fatalf("expected /internal/v1/workflows* path, got %s %s", c.Method, c.Path)
		}
		if c.Headers.Get("X-Ello-Bot-Id") != "bot_agy" {
			t.Fatalf("expected X-Ello-Bot-Id=bot_agy header, got %q", c.Headers.Get("X-Ello-Bot-Id"))
		}
		if c.Method == http.MethodPost && c.Path == "/internal/v1/workflows" && !strings.Contains(c.Body, `"bot_id"`) {
			foundCreateWithoutBotID = true
		}
		if c.Method == http.MethodPatch && c.Path == "/internal/v1/workflows/wf_int_1" && strings.Contains(c.Body, `"expected_revision":2`) {
			foundInternalPatchRev2 = true
		}
	}
	if !foundCreateWithoutBotID {
		t.Fatal("expected bridge create request to omit bot_id when --bot-id flag was not provided")
	}
	if !foundInternalPatchRev2 {
		t.Fatal("expected bridge update/toggle to auto-fetch expected_revision via GET /internal/v1/workflows/:wf_id")
	}

	// 2. Cross-Bot 403 FORBIDDEN surfaces structured error_code=FORBIDDEN with exit code 1.
	_, errOut, err := runCLI([]string{"workflow", "show", "wf_other", "--json"}, nil)
	var exitErr *ExitError
	var errEnv struct {
		OK        bool   `json:"ok"`
		ErrorCode string `json:"error_code"`
	}
	if !errors.As(err, &exitErr) || exitErr.Code != 1 || json.Unmarshal([]byte(errOut), &errEnv) != nil || errEnv.OK || errEnv.ErrorCode != "FORBIDDEN" {
		t.Fatalf("expected FORBIDDEN exit 1 for cross-Bot show, got err=%v stderr=%s", err, errOut)
	}

	// 3. Explicit --internal-url / --internal-token forces bridge even if ELLO_API_TOKEN is set.
	t.Setenv("ELLO_API_TOKEN", "explicit_public_tok")
	t.Setenv("ELLO_ACP_SESSION_ENV_DIR", "")
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "")
	out, errOut, err := runCLI([]string{
		"--internal-url", bridgeSrv.URL,
		"--internal-token", "ert_agy_scoped_token",
		"workflow", "create", "--name", "Forced Bridge", "--trigger-kind", "manual", "--prompt", "hi", "--json",
	}, nil)
	if err != nil || !strings.Contains(out, `"id": "wf_int_1"`) {
		t.Fatalf("explicit --internal-* bridge override failed: err=%v stderr=%s stdout=%s", err, errOut, out)
	}

	// 4. Standalone public mode (no bridge config) still requires --bot-id locally (exit code 2).
	_, errOut, err = runCLI([]string{"workflow", "create", "--name", "Missing Bot", "--trigger-kind", "manual", "--prompt", "hi", "--json"}, nil)
	if !errors.As(err, &exitErr) || exitErr.Code != 2 || !strings.Contains(errOut, "--bot-id") {
		t.Fatalf("expected local exit 2 validation error for missing --bot-id in public mode, got err=%v stderr=%s", err, errOut)
	}
	mu.Lock()
	if publicHits != 0 {
		t.Fatalf("expected zero public HTTP calls for missing --bot-id local validation, got %d", publicHits)
	}
	mu.Unlock()
}
