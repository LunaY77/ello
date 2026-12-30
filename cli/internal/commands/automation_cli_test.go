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

func TestAutomationCLIAllSubcommands(t *testing.T) {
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
		case r.Method == http.MethodGet && r.URL.Path == "/v1/automations/constraints":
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
		case r.Method == http.MethodGet && r.URL.Path == "/v1/automations":
			_, _ = w.Write([]byte(`{"items":[{"id":"auto_1","name":"Patrol","bot_id":"bot_1","trigger_kind":"cron","schedule_expr":"*/15 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_timeout_s":15,"prompt":"check","delivery_policy":"on_non_empty","enabled":true,"last_status":"completed","last_run_at":"2026-12-22T00:00:00Z","revision":2,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:00:00Z"}],"has_more":false}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/automations":
			if strings.Contains(string(raw), `"trigger_kind":"bad"`) {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"error":{"code":"WORKFLOW_VALIDATION_ERROR","message":"Invalid trigger_kind \"bad\". Allowed values: cron|interval|event|manual.","retryable":false,"details":{"allowed":"cron|interval|event|manual","usage_hint":"Use one of: cron|interval|event|manual"}}}`))
				return
			}
			enStr := "true"
			if strings.Contains(string(raw), `"enabled":false`) {
				enStr = "false"
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"auto_1","name":"Patrol","bot_id":"bot_1","trigger_kind":"cron","schedule_expr":"*/15 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_timeout_s":15,"prompt":"check","delivery_policy":"on_non_empty","enabled":` + enStr + `,"last_status":"idle","revision":1,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:00:00Z"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/automations/auto_1":
			_, _ = w.Write([]byte(`{"id":"auto_1","name":"Patrol","bot_id":"bot_1","trigger_kind":"cron","schedule_expr":"*/15 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_timeout_s":15,"prompt":"check","delivery_policy":"on_non_empty","enabled":true,"last_status":"completed","last_run_id":"arun_1","last_run_at":"2026-12-22T00:01:00Z","revision":3,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:01:00Z"}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/automations/auto_1":
			_, _ = w.Write([]byte(`{"id":"auto_1","name":"Patrol Updated","bot_id":"bot_1","trigger_kind":"cron","schedule_expr":"*/15 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_timeout_s":15,"prompt":"check","delivery_policy":"on_non_empty","enabled":true,"last_status":"completed","revision":4,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:02:00Z"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/automations/auto_1/disable":
			_, _ = w.Write([]byte(`{"id":"auto_1","name":"Patrol Updated","bot_id":"bot_1","trigger_kind":"cron","schedule_expr":"*/15 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_timeout_s":15,"prompt":"check","delivery_policy":"on_non_empty","enabled":false,"last_status":"completed","revision":5,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:02:00Z"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/automations/auto_1/enable":
			_, _ = w.Write([]byte(`{"id":"auto_1","name":"Patrol Updated","bot_id":"bot_1","trigger_kind":"cron","schedule_expr":"*/15 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_timeout_s":15,"prompt":"check","delivery_policy":"on_non_empty","enabled":true,"last_status":"completed","revision":6,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:03:00Z"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/automations/auto_1/run":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"automation_id":"auto_1","automation_run_id":"arun_1","status":"queued","accepted":true,"disposition":"queued"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/automations/auto_1/runs":
			_, _ = w.Write([]byte(`{"items":[{"id":"arun_1","automation_id":"auto_1","trigger_source":"manual","status":"completed","delivery_status":"skipped","delivery_reason":"no_target","output_preview":"Preview text","duration_ms":42,"started_at":"2026-12-22T00:00:00Z","ended_at":"2026-12-22T00:01:00Z"}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/automations/auto_1/runs/arun_1":
			_, _ = w.Write([]byte(`{"id":"arun_1","automation_id":"auto_1","session_id":"sess_1","run_id":"run_1","trigger_source":"manual","status":"completed","delivery_status":"skipped","delivery_reason":"no_target","output_preview":"Preview text","output_summary":"Full summary text","duration_ms":42,"started_at":"2026-12-22T00:00:00Z","ended_at":"2026-12-22T00:01:00Z"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/automations/auto_1":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/github/watch-pr":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"wait_id":"wait_pr_1","subject":"LunaY77/ello#223","bot_id":"bot_1","state":"active"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/github/watch-pr/wait_pr_1":
			_, _ = w.Write([]byte(`{"id":"wait_pr_1","state":"cancelled"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"RESOURCE_NOT_FOUND","message":"not found"}}`))
		}
	}))
	defer srv.Close()

	setupHostEnv(t, srv.URL)
	t.Setenv("ELLO_API_TOKEN", "test_api_tok")

	// 0. Removed aliases must fail with exit code 2.
	for _, removed := range [][]string{
		{"workflow", "list"},
		{"github", "watch-pr", "LunaY77/ello#1"},
		{"github", "unwatch", "wait_1"},
	} {
		_, _, err := runCLI(removed, nil)
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("%v should not exist (want exit 2), got err=%v", removed, err)
		}
	}

	// 1. constraints preserves explicit false for native guardrail.
	out, _, err := runCLI([]string{"automation", "constraints"}, nil)
	if err != nil {
		t.Fatalf("automation constraints: %v", err)
	}
	if !strings.Contains(out, `"subscription_guardrail_active":false`) || !strings.Contains(out, `"min_interval_seconds":900`) {
		t.Fatalf("unexpected constraints JSON:\n%s", out)
	}

	// 2. list
	out, _, err = runCLI([]string{"automation", "list", "--bot-id", "bot_1", "--enabled-only"}, nil)
	if err != nil || !strings.Contains(out, `"last_run_at":"2026-12-22T00:00:00Z"`) {
		t.Fatalf("automation list failed: err=%v out=%s", err, out)
	}

	// 3. create (with --prompt-file, --enabled=false, & --idempotency-key)
	promptPath := filepath.Join(t.TempDir(), "prompt.md")
	_ = os.WriteFile(promptPath, []byte("Inspect nightly status"), 0o600)
	out, _, err = runCLI([]string{"automation", "create", "--name", "Patrol", "--bot-id", "bot_1", "--trigger-kind", "cron", "--schedule-expr", "*/15 * * * *", "--prompt-file", promptPath, "--enabled=false", "--idempotency-key", "idem-auto-1"}, nil)
	if err != nil || !strings.Contains(out, `"id":"auto_1"`) || !strings.Contains(out, `"enabled":false`) {
		t.Fatalf("automation create failed: err=%v out=%s", err, out)
	}
	mu.Lock()
	createReq := requests[len(requests)-1]
	mu.Unlock()
	if createReq.Headers.Get("Idempotency-Key") != "idem-auto-1" || !strings.Contains(createReq.Body, `"enabled":false`) {
		t.Fatalf("expected Idempotency-Key and explicit enabled:false on create, got headers=%+v body=%s", createReq.Headers, createReq.Body)
	}

	// 4. invalid trigger_kind surfaces 422 enum list + hint
	_, errOut, err := runCLI([]string{"automation", "create", "--name", "Bad", "--bot-id", "bot_1", "--trigger-kind", "bad", "--prompt", "hi"}, nil)
	if err == nil {
		t.Fatal("expected 422 enum error")
	}
	if prob := decodeProblemDetail(t, errOut); prob.Code != "WORKFLOW_VALIDATION_ERROR" || !strings.Contains(prob.Hint, "cron|interval|event|manual") {
		t.Fatalf("unexpected 422 error problem: %+v", prob)
	}

	// 5. show
	out, _, err = runCLI([]string{"automation", "show", "auto_1"}, nil)
	if err != nil || !strings.Contains(out, `"last_run_at":"2026-12-22T00:01:00Z"`) {
		t.Fatalf("automation show failed: err=%v out=%s", err, out)
	}

	// 6. update (auto-fetches expected_revision=3 and sends explicit null for --clear-precheck-cmd)
	out, _, err = runCLI([]string{"automation", "update", "auto_1", "--name", "Patrol Updated", "--clear-precheck-cmd"}, nil)
	if err != nil || !strings.Contains(out, `"revision":4`) {
		t.Fatalf("automation update failed: err=%v out=%s", err, out)
	}
	mu.Lock()
	lastPatch := requests[len(requests)-1]
	mu.Unlock()
	if lastPatch.Method != http.MethodPatch || !strings.Contains(lastPatch.Body, `"expected_revision":3`) || !strings.Contains(lastPatch.Body, `"precheck_cmd":null`) {
		t.Fatalf("unexpected PATCH payload: %+v", lastPatch)
	}

	// 7. disable & enable call dedicated POST /disable and /enable routes
	out, _, err = runCLI([]string{"automation", "disable", "auto_1"}, nil)
	if err != nil || !strings.Contains(out, `"enabled":false`) {
		t.Fatalf("automation disable failed: err=%v out=%s", err, out)
	}
	mu.Lock()
	disableReq := requests[len(requests)-1]
	mu.Unlock()
	if disableReq.Method != http.MethodPost || disableReq.Path != "/v1/automations/auto_1/disable" {
		t.Fatalf("expected POST /v1/automations/auto_1/disable, got %+v", disableReq)
	}

	out, _, err = runCLI([]string{"automation", "enable", "auto_1", "--expected-revision", "5"}, nil)
	if err != nil || !strings.Contains(out, `"enabled":true`) {
		t.Fatalf("automation enable failed: err=%v out=%s", err, out)
	}
	mu.Lock()
	enableReq := requests[len(requests)-1]
	mu.Unlock()
	if enableReq.Method != http.MethodPost || enableReq.Path != "/v1/automations/auto_1/enable" || !strings.Contains(enableReq.Body, `"expected_revision":5`) {
		t.Fatalf("expected POST /v1/automations/auto_1/enable with expected_revision:5, got %+v", enableReq)
	}

	// 8. run, runs, run-show, watch-pr (with --max-fix 0 wire preservation), unwatch, delete
	out, _, err = runCLI([]string{"automation", "run", "auto_1", "--override-prompt", "Check now"}, nil)
	if err != nil || !strings.Contains(out, `"automation_run_id":"arun_1"`) {
		t.Fatalf("automation run failed: err=%v out=%s", err, out)
	}
	out, _, err = runCLI([]string{"automation", "runs", "auto_1"}, nil)
	if err != nil || !strings.Contains(out, `"delivery_reason":"no_target"`) {
		t.Fatalf("automation runs failed: err=%v out=%s", err, out)
	}
	out, _, err = runCLI([]string{"automation", "run-show", "auto_1", "arun_1"}, nil)
	if err != nil || !strings.Contains(out, `"output_summary":"Full summary text"`) {
		t.Fatalf("automation run-show failed: err=%v out=%s", err, out)
	}
	out, _, err = runCLI([]string{"automation", "watch-pr", "LunaY77/ello#223", "--bot", "lead", "--for", "30m", "--max-fix", "0"}, nil)
	if err != nil || !strings.Contains(out, `"wait_id":"wait_pr_1"`) {
		t.Fatalf("automation watch-pr failed: err=%v out=%s", err, out)
	}
	mu.Lock()
	watchReq := requests[len(requests)-1]
	mu.Unlock()
	if watchReq.Method != http.MethodPost || watchReq.Path != "/v1/github/watch-pr" || !strings.Contains(watchReq.Body, `"timeout_seconds":1800`) || !strings.Contains(watchReq.Body, `"max_fix":0`) {
		t.Fatalf("unexpected automation watch-pr req: %+v", watchReq)
	}
	out, _, err = runCLI([]string{"automation", "unwatch", "wait_pr_1"}, nil)
	if err != nil || !strings.Contains(out, `"state":"cancelled"`) {
		t.Fatalf("automation unwatch failed: err=%v out=%s", err, out)
	}
	out, _, err = runCLI([]string{"automation", "delete", "auto_1"}, nil)
	if err != nil || !strings.Contains(out, `"deleted":true`) {
		t.Fatalf("automation delete failed: err=%v out=%s", err, out)
	}

	// 9. Explicit invalid --expected-revision fails locally with exit 2 (zero HTTP calls).
	mu.Lock()
	reqCountBefore := len(requests)
	mu.Unlock()
	for _, badArgs := range [][]string{
		{"automation", "update", "auto_1", "--name", "Renamed", "--expected-revision", "0"},
		{"automation", "enable", "auto_1", "--expected-revision", "0"},
		{"automation", "disable", "auto_1", "--expected-revision", "-3"},
	} {
		_, errOut, badErr := runCLI(badArgs, nil)
		var exitErr *ExitError
		if !errors.As(badErr, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("expected exit 2 for %v, got err=%v stderr=%s", badArgs, badErr, errOut)
		}
		if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeValidationError {
			t.Fatalf("unexpected error problem for %v: %+v", badArgs, prob)
		}
	}
	mu.Lock()
	if len(requests) != reqCountBefore {
		t.Fatalf("expected zero HTTP calls for invalid --expected-revision, got %d extra", len(requests)-reqCountBefore)
	}
	mu.Unlock()
}

func TestAutomationCLIUnifiedV1WithAGYACPSessionAuth(t *testing.T) {
	var (
		mu    sync.Mutex
		calls []recordedRequest
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, recordedRequest{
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
			_, _ = w.Write([]byte(`{"error":{"code":"INVALID_RUN_TOKEN","message":"bad run token"}}`))
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/automations/constraints":
			_, _ = w.Write([]byte(`{"bot_id":"bot_agy","resolved_harness_id":"agy","cli_min_cadence_seconds":900,"allowed_trigger_kinds":["cron","interval","event","manual"],"allowed_delivery_policies":["always","on_non_empty","on_alert","never"],"allowed_overlap_policies":["skip","queue","parallel"],"harnesses":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/automations":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"auto_int_1","name":"AGY Patrol","bot_id":"bot_agy","trigger_kind":"cron","schedule_expr":"*/15 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_timeout_s":15,"prompt":"check","delivery_policy":"on_non_empty","enabled":true,"last_status":"idle","revision":1,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:00:00Z"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/automations":
			_, _ = w.Write([]byte(`{"items":[{"id":"auto_int_1","name":"AGY Patrol","bot_id":"bot_agy","trigger_kind":"cron","enabled":true,"revision":2}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/automations/auto_int_1":
			_, _ = w.Write([]byte(`{"id":"auto_int_1","name":"AGY Patrol","bot_id":"bot_agy","trigger_kind":"cron","enabled":true,"revision":2}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/automations/auto_other":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"FORBIDDEN","message":"Bot is not authorized to access automation auto_other."}}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/automations/auto_int_1":
			_, _ = w.Write([]byte(`{"id":"auto_int_1","name":"AGY Patrol Updated","bot_id":"bot_agy","trigger_kind":"cron","enabled":true,"revision":3}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/automations/auto_int_1/disable":
			_, _ = w.Write([]byte(`{"id":"auto_int_1","name":"AGY Patrol Updated","bot_id":"bot_agy","trigger_kind":"cron","enabled":false,"revision":4}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/automations/auto_int_1/enable":
			_, _ = w.Write([]byte(`{"id":"auto_int_1","name":"AGY Patrol Updated","bot_id":"bot_agy","trigger_kind":"cron","enabled":true,"revision":5}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/automations/auto_int_1/run":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"automation_id":"auto_int_1","automation_run_id":"arun_int_1","status":"queued","accepted":true,"disposition":"queued"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/automations/auto_int_1/runs":
			_, _ = w.Write([]byte(`{"items":[{"id":"arun_int_1","automation_id":"auto_int_1","trigger_source":"manual","status":"completed"}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/automations/auto_int_1/runs/arun_int_1":
			_, _ = w.Write([]byte(`{"id":"arun_int_1","automation_id":"auto_int_1","trigger_source":"manual","status":"completed","output_summary":"Summary"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/automations/auto_int_1":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	tmpHome := t.TempDir()
	clearAllElloEnv(t, tmpHome)
	elloHome := filepath.Join(tmpHome, ".ello")
	acpDir := filepath.Join(elloHome, "run", "acp-sessions")
	_ = os.MkdirAll(acpDir, 0o700)
	_ = os.WriteFile(filepath.Join(elloHome, "api.token"), []byte("host_admin_secret_must_never_be_read"), 0o600)
	convID := "conv_agy_388"
	authPayload := `{"url":"` + srv.URL + `","run_token":"ert_agy_scoped_token","run_id":"run_agy_1","session_id":"sess_agy_1","bot_id":"bot_agy"}`
	_ = os.WriteFile(filepath.Join(acpDir, convID+".json"), []byte(authPayload), 0o600)

	t.Setenv("ELLO_HOME", elloHome)
	t.Setenv("ELLO_DATA_DIR", elloHome)
	t.Setenv("ELLO_URL", srv.URL)
	t.Setenv("ELLO_ACP_SESSION_ENV_DIR", acpDir)
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", convID)

	steps := [][]string{
		{"automation", "constraints"},
		{"automation", "create", "--name", "AGY Patrol", "--trigger-kind", "cron", "--schedule-expr", "*/15 * * * *", "--prompt", "check"},
		{"automation", "list"},
		{"automation", "show", "auto_int_1"},
		{"automation", "run", "auto_int_1"},
		{"automation", "runs", "auto_int_1"},
		{"automation", "run-show", "auto_int_1", "arun_int_1"},
		{"automation", "update", "auto_int_1", "--name", "AGY Patrol Updated"},
		{"automation", "disable", "auto_int_1"},
		{"automation", "enable", "auto_int_1"},
		{"automation", "delete", "auto_int_1"},
	}
	for _, args := range steps {
		out, errOut, err := runCLI(args, nil)
		if err != nil {
			t.Fatalf("agent CLI %v failed: err=%v stderr=%s stdout=%s", args, err, errOut, out)
		}
		var parsed map[string]any
		if uErr := json.Unmarshal([]byte(out), &parsed); uErr != nil || parsed["ok"] != true {
			t.Fatalf("agent CLI %v expected ok=true JSON, got err=%v out=%s", args, uErr, out)
		}
	}

	mu.Lock()
	for _, c := range calls {
		if !strings.HasPrefix(c.Path, "/v1/automations") {
			mu.Unlock()
			t.Fatalf("expected unified /v1/automations* path, got %s %s", c.Method, c.Path)
		}
		if c.Headers.Get("Authorization") != "Bearer ert_agy_scoped_token" {
			mu.Unlock()
			t.Fatalf("expected ert_agy_scoped_token (never disk api.token), got %q", c.Headers.Get("Authorization"))
		}
	}
	mu.Unlock()

	// Cross-Bot 403 FORBIDDEN maps to semantic exit code 3 (ExitAuth).
	_, errOut, err := runCLI([]string{"automation", "show", "auto_other"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
		t.Fatalf("expected FORBIDDEN exit 3 for cross-Bot show, got err=%v stderr=%s", err, errOut)
	}
	if prob := decodeProblemDetail(t, errOut); prob.Code != "FORBIDDEN" {
		t.Fatalf("expected FORBIDDEN error code, got %+v", prob)
	}

	// Standalone host mode still requires --bot-id locally (exit code 2).
	setupHostEnv(t, srv.URL)
	_, errOut, err = runCLI([]string{"automation", "create", "--name", "Missing Bot", "--trigger-kind", "manual", "--prompt", "hi"}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation || !strings.Contains(errOut, "--bot-id") {
		t.Fatalf("expected local exit 2 validation error for missing --bot-id on host, got err=%v stderr=%s", err, errOut)
	}
}

func TestAutomationRunZeroValuesAndEmptyEventPayload(t *testing.T) {
	var (
		mu          sync.Mutex
		lastRunBody string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/automations/auto_1/run":
			mu.Lock()
			lastRunBody = string(raw)
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"automation_id":"auto_1","automation_run_id":"arun_zero","status":"queued","accepted":true,"disposition":"queued"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/automations/auto_1/runs":
			_, _ = w.Write([]byte(`{"items":[{"id":"arun_zero","automation_id":"auto_1","trigger_source":"manual","status":"completed","precheck_exit":0,"duration_ms":0,"started_at":"2026-12-22T00:00:00Z"}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/automations/auto_empty/runs":
			_, _ = w.Write([]byte(`{"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/automations/auto_1/runs/arun_zero":
			_, _ = w.Write([]byte(`{"id":"arun_zero","automation_id":"auto_1","trigger_source":"manual","status":"completed","precheck_exit":0,"duration_ms":0,"started_at":"2026-12-22T00:00:00Z"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	setupHostEnv(t, srv.URL)
	t.Setenv("ELLO_API_TOKEN", "test_api_tok")

	// 1. automation run --event-payload-json '{}' preserves empty object in --dry-run and live request.
	dryOut, dryErr, err := runCLI([]string{"automation", "run", "auto_1", "--event-payload-json", `{}`, "--dry-run"}, nil)
	if err != nil || !strings.Contains(dryOut, `"event_payload":{}`) {
		t.Fatalf("automation run --dry-run dropped empty event_payload: err=%v stderr=%s out=%s", err, dryErr, dryOut)
	}
	if _, runErr, err := runCLI([]string{"automation", "run", "auto_1", "--event-payload-json", `{}`}, nil); err != nil {
		t.Fatalf("automation run failed: err=%v stderr=%s", err, runErr)
	}
	mu.Lock()
	gotRunBody := lastRunBody
	mu.Unlock()
	if !strings.Contains(gotRunBody, `"event_payload":{}`) {
		t.Fatalf("automation run wire body dropped empty event_payload: %s", gotRunBody)
	}

	// 2. automation runs and run-show preserve explicit precheck_exit: 0 and duration_ms: 0.
	runsOut, runsErr, err := runCLI([]string{"automation", "runs", "auto_1"}, nil)
	if err != nil || !strings.Contains(runsOut, `"precheck_exit":0`) || !strings.Contains(runsOut, `"duration_ms":0`) {
		t.Fatalf("automation runs dropped zero fields: err=%v stderr=%s out=%s", err, runsErr, runsOut)
	}
	emptyRunsOut, emptyRunsErr, err := runCLI([]string{"automation", "runs", "auto_empty"}, nil)
	if err != nil || !strings.Contains(emptyRunsOut, `"items":[]`) {
		t.Fatalf("automation runs missing non-nil items slice: err=%v stderr=%s out=%s", err, emptyRunsErr, emptyRunsOut)
	}
	showOut, showErr, err := runCLI([]string{"automation", "run-show", "auto_1", "arun_zero"}, nil)
	if err != nil || !strings.Contains(showOut, `"precheck_exit":0`) || !strings.Contains(showOut, `"duration_ms":0`) {
		t.Fatalf("automation run-show dropped zero fields: err=%v stderr=%s out=%s", err, showErr, showOut)
	}
}

func TestAutomationCreateAndUpdateSkipOnEmptyStdoutFlag(t *testing.T) {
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
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/automations":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"auto_precheck_1","name":"DirtyCheck","bot_id":"bot_1","trigger_kind":"cron","schedule_expr":"*/30 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_cmd":"git status --porcelain","precheck_timeout_s":15,"skip_on_empty_stdout":true,"prompt":"check","delivery_policy":"on_non_empty","enabled":true,"last_status":"idle","revision":1,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:00:00Z"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/automations/auto_precheck_1":
			_, _ = w.Write([]byte(`{"id":"auto_precheck_1","name":"DirtyCheck","bot_id":"bot_1","trigger_kind":"cron","schedule_expr":"*/30 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_cmd":"git status --porcelain","precheck_timeout_s":15,"skip_on_empty_stdout":true,"prompt":"check","delivery_policy":"on_non_empty","enabled":true,"last_status":"idle","revision":2,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:00:00Z"}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/automations/auto_precheck_1":
			_, _ = w.Write([]byte(`{"id":"auto_precheck_1","name":"DirtyCheck","bot_id":"bot_1","trigger_kind":"cron","schedule_expr":"*/30 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_cmd":"git status --porcelain","precheck_timeout_s":15,"skip_on_empty_stdout":false,"prompt":"check","delivery_policy":"on_non_empty","enabled":true,"last_status":"idle","revision":3,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:00:00Z"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	setupHostEnv(t, srv.URL)
	t.Setenv("ELLO_API_TOKEN", "test_api_tok")

	// 1. Default create sends skip_on_empty_stdout: true.
	if _, errOut, err := runCLI([]string{
		"automation", "create",
		"--name", "DirtyCheck",
		"--bot-id", "bot_1",
		"--trigger-kind", "cron",
		"--schedule-expr", "*/30 * * * *",
		"--precheck-cmd", "git status --porcelain",
		"--prompt", "check dirty files",
	}, nil); err != nil {
		t.Fatalf("automation create default skip_on_empty_stdout failed: %v (stderr=%s)", err, errOut)
	}

	// 2. Explicit --skip-on-empty-stdout=false sends false on create.
	if _, errOut, err := runCLI([]string{
		"automation", "create",
		"--name", "AlwaysExitZero",
		"--bot-id", "bot_1",
		"--trigger-kind", "manual",
		"--precheck-cmd", "true",
		"--skip-on-empty-stdout=false",
		"--prompt", "run on exit 0",
	}, nil); err != nil {
		t.Fatalf("automation create --skip-on-empty-stdout=false failed: %v (stderr=%s)", err, errOut)
	}

	// 3. Update toggles --skip-on-empty-stdout=false in PATCH body.
	if _, errOut, err := runCLI([]string{
		"automation", "update", "auto_precheck_1",
		"--skip-on-empty-stdout=false",
	}, nil); err != nil {
		t.Fatalf("automation update --skip-on-empty-stdout=false failed: %v (stderr=%s)", err, errOut)
	}

	// 4. Update without --skip-on-empty-stdout omits the field from PATCH body.
	if _, errOut, err := runCLI([]string{
		"automation", "update", "auto_precheck_1",
		"--name", "Renamed Only",
	}, nil); err != nil {
		t.Fatalf("automation update --name without --skip-on-empty-stdout failed: %v (stderr=%s)", err, errOut)
	}

	// 5. --help explicitly documents skipping on non-zero exit or empty stdout.
	helpOut, _, err := runCLI([]string{"automation", "create", "--help"}, nil)
	if err != nil {
		t.Fatalf("automation create --help failed: %v", err)
	}
	if !strings.Contains(helpOut, "--skip-on-empty-stdout") || !strings.Contains(strings.ToLower(helpOut), "empty stdout") {
		t.Fatalf("expected --skip-on-empty-stdout default help text, got:\n%s", helpOut)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requests) < 6 {
		t.Fatalf("expected at least 6 HTTP requests, got %d", len(requests))
	}
	if !strings.Contains(requests[0].Body, `"skip_on_empty_stdout":true`) {
		t.Fatalf("expected default skip_on_empty_stdout:true on create, got: %s", requests[0].Body)
	}
	if !strings.Contains(requests[1].Body, `"skip_on_empty_stdout":false`) {
		t.Fatalf("expected explicit skip_on_empty_stdout:false on create, got: %s", requests[1].Body)
	}
	explicitPatch := requests[len(requests)-3]
	if explicitPatch.Method != http.MethodPatch || !strings.Contains(explicitPatch.Body, `"skip_on_empty_stdout":false`) {
		t.Fatalf("expected explicit PATCH with skip_on_empty_stdout:false, got: %+v", explicitPatch)
	}
	renameOnlyPatch := requests[len(requests)-1]
	if renameOnlyPatch.Method != http.MethodPatch || strings.Contains(renameOnlyPatch.Body, "skip_on_empty_stdout") {
		t.Fatalf("expected name-only PATCH to omit skip_on_empty_stdout, got: %+v", renameOnlyPatch)
	}
}
