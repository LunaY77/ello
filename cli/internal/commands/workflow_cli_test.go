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
			_, _ = w.Write([]byte(`{"id":"wf_1","name":"Patrol Updated","bot_id":"bot_1","trigger_kind":"cron","schedule_expr":"*/15 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_timeout_s":15,"prompt":"check","delivery_policy":"on_non_empty","enabled":` + enStr + `,"last_status":"completed","revision":4,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:02:00Z"}`))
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

	setupHostEnv(t, srv.URL)
	t.Setenv("ELLO_API_TOKEN", "test_api_tok")

	// 1. constraints preserves explicit false for native guardrail.
	out, _, err := runCLI([]string{"workflow", "constraints"}, nil)
	if err != nil {
		t.Fatalf("workflow constraints: %v", err)
	}
	if !strings.Contains(out, `"subscription_guardrail_active":false`) || !strings.Contains(out, `"min_interval_seconds":900`) {
		t.Fatalf("unexpected constraints JSON:\n%s", out)
	}

	// 2. list
	out, _, err = runCLI([]string{"workflow", "list", "--bot-id", "bot_1", "--enabled-only"}, nil)
	if err != nil || !strings.Contains(out, `"last_run_at":"2026-12-22T00:00:00Z"`) {
		t.Fatalf("workflow list failed: err=%v out=%s", err, out)
	}

	// 3. create (with --prompt-file & --idempotency-key)
	promptPath := filepath.Join(t.TempDir(), "prompt.md")
	_ = os.WriteFile(promptPath, []byte("Inspect nightly status"), 0o600)
	out, _, err = runCLI([]string{"workflow", "create", "--name", "Patrol", "--bot-id", "bot_1", "--trigger-kind", "cron", "--schedule-expr", "*/15 * * * *", "--prompt-file", promptPath, "--idempotency-key", "idem-wf-1"}, nil)
	if err != nil || !strings.Contains(out, `"id":"wf_1"`) {
		t.Fatalf("workflow create failed: err=%v out=%s", err, out)
	}
	mu.Lock()
	createReq := requests[len(requests)-1]
	mu.Unlock()
	if createReq.Headers.Get("Idempotency-Key") != "idem-wf-1" {
		t.Fatalf("expected Idempotency-Key header on workflow create, got %+v", createReq.Headers)
	}

	// 4. invalid trigger_kind surfaces 422 enum list + hint
	_, errOut, err := runCLI([]string{"workflow", "create", "--name", "Bad", "--bot-id", "bot_1", "--trigger-kind", "bad", "--prompt", "hi"}, nil)
	if err == nil {
		t.Fatal("expected 422 enum error")
	}
	if env := decodeErrorEnvelope(t, errOut); env.Error.Code != "WORKFLOW_VALIDATION_ERROR" || !strings.Contains(env.Error.Hint, "cron|interval|event|manual") {
		t.Fatalf("unexpected 422 error envelope: %+v", env)
	}

	// 5. show
	out, _, err = runCLI([]string{"workflow", "show", "wf_1"}, nil)
	if err != nil || !strings.Contains(out, `"last_run_at":"2026-12-22T00:01:00Z"`) {
		t.Fatalf("workflow show failed: err=%v out=%s", err, out)
	}

	// 6. update (auto-fetches expected_revision=3 and sends explicit null for --clear-precheck-cmd)
	out, _, err = runCLI([]string{"workflow", "update", "wf_1", "--name", "Patrol Updated", "--clear-precheck-cmd"}, nil)
	if err != nil || !strings.Contains(out, `"revision":4`) {
		t.Fatalf("workflow update failed: err=%v out=%s", err, out)
	}
	mu.Lock()
	lastPatch := requests[len(requests)-1]
	mu.Unlock()
	if lastPatch.Method != http.MethodPatch || !strings.Contains(lastPatch.Body, `"expected_revision":3`) || !strings.Contains(lastPatch.Body, `"precheck_cmd":null`) {
		t.Fatalf("unexpected PATCH payload: %+v", lastPatch)
	}

	// 7. disable & enable
	out, _, err = runCLI([]string{"workflow", "disable", "wf_1"}, nil)
	if err != nil || !strings.Contains(out, `"enabled":false`) {
		t.Fatalf("workflow disable failed: err=%v out=%s", err, out)
	}
	out, _, err = runCLI([]string{"workflow", "enable", "wf_1", "--expected-revision", "4"}, nil)
	if err != nil || !strings.Contains(out, `"enabled":true`) {
		t.Fatalf("workflow enable failed: err=%v out=%s", err, out)
	}

	// 8. run, runs, run-show, delete
	out, _, err = runCLI([]string{"workflow", "run", "wf_1", "--override-prompt", "Check now"}, nil)
	if err != nil || !strings.Contains(out, `"workflow_run_id":"wfr_1"`) {
		t.Fatalf("workflow run failed: err=%v out=%s", err, out)
	}
	out, _, err = runCLI([]string{"workflow", "runs", "wf_1"}, nil)
	if err != nil || !strings.Contains(out, `"delivery_reason":"no_target"`) {
		t.Fatalf("workflow runs failed: err=%v out=%s", err, out)
	}
	out, _, err = runCLI([]string{"workflow", "run-show", "wf_1", "wfr_1"}, nil)
	if err != nil || !strings.Contains(out, `"output_summary":"Full summary text"`) {
		t.Fatalf("workflow run-show failed: err=%v out=%s", err, out)
	}
	out, _, err = runCLI([]string{"workflow", "delete", "wf_1"}, nil)
	if err != nil || !strings.Contains(out, `"deleted":true`) {
		t.Fatalf("workflow delete failed: err=%v out=%s", err, out)
	}

	// 9. Explicit invalid --expected-revision fails locally with exit 2 (zero HTTP calls).
	mu.Lock()
	reqCountBefore := len(requests)
	mu.Unlock()
	for _, badArgs := range [][]string{
		{"workflow", "update", "wf_1", "--name", "Renamed", "--expected-revision", "0"},
		{"workflow", "enable", "wf_1", "--expected-revision", "0"},
		{"workflow", "disable", "wf_1", "--expected-revision", "-3"},
	} {
		_, errOut, badErr := runCLI(badArgs, nil)
		var exitErr *ExitError
		if !errors.As(badErr, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("expected exit 2 for %v, got err=%v stderr=%s", badArgs, badErr, errOut)
		}
		if env := decodeErrorEnvelope(t, errOut); env.Error.Code != "VALIDATION_ERROR" {
			t.Fatalf("unexpected error envelope for %v: %+v", badArgs, env)
		}
	}
	mu.Lock()
	if len(requests) != reqCountBefore {
		t.Fatalf("expected zero HTTP calls for invalid --expected-revision, got %d extra", len(requests)-reqCountBefore)
	}
	mu.Unlock()
}

func TestWorkflowCLIUnifiedV1WithAGYACPSessionAuth(t *testing.T) {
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
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workflows/constraints":
			_, _ = w.Write([]byte(`{"bot_id":"bot_agy","resolved_harness_id":"agy","cli_min_cadence_seconds":900,"allowed_trigger_kinds":["cron","interval","event","manual"],"allowed_delivery_policies":["always","on_non_empty","on_alert","never"],"allowed_overlap_policies":["skip","queue","parallel"],"harnesses":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/workflows":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"wf_int_1","name":"AGY Patrol","bot_id":"bot_agy","trigger_kind":"cron","schedule_expr":"*/15 * * * *","timezone":"UTC","overlap_policy":"skip","precheck_timeout_s":15,"prompt":"check","delivery_policy":"on_non_empty","enabled":true,"last_status":"idle","revision":1,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:00:00Z"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workflows":
			_, _ = w.Write([]byte(`{"items":[{"id":"wf_int_1","name":"AGY Patrol","bot_id":"bot_agy","trigger_kind":"cron","enabled":true,"revision":2}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workflows/wf_int_1":
			_, _ = w.Write([]byte(`{"id":"wf_int_1","name":"AGY Patrol","bot_id":"bot_agy","trigger_kind":"cron","enabled":true,"revision":2}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workflows/wf_other":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"FORBIDDEN","message":"Bot is not authorized to access workflow wf_other."}}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/workflows/wf_int_1":
			_, _ = w.Write([]byte(`{"id":"wf_int_1","name":"AGY Patrol Updated","bot_id":"bot_agy","trigger_kind":"cron","enabled":true,"revision":3}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/workflows/wf_int_1/run":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"workflow_id":"wf_int_1","workflow_run_id":"wfr_int_1","status":"queued","accepted":true,"disposition":"queued"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workflows/wf_int_1/runs":
			_, _ = w.Write([]byte(`{"items":[{"id":"wfr_int_1","workflow_id":"wf_int_1","trigger_source":"manual","status":"completed"}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workflows/wf_int_1/runs/wfr_int_1":
			_, _ = w.Write([]byte(`{"id":"wfr_int_1","workflow_id":"wf_int_1","trigger_source":"manual","status":"completed","output_summary":"Summary"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/workflows/wf_int_1":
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
	authPayload := `{"internal_url":"` + srv.URL + `","run_token":"ert_agy_scoped_token","run_id":"run_agy_1","session_id":"sess_agy_1","bot_id":"bot_agy"}`
	_ = os.WriteFile(filepath.Join(acpDir, convID+".json"), []byte(authPayload), 0o600)

	t.Setenv("ELLO_HOME", elloHome)
	t.Setenv("ELLO_DATA_DIR", elloHome)
	t.Setenv("ELLO_URL", srv.URL)
	t.Setenv("ELLO_ACP_SESSION_ENV_DIR", acpDir)
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", convID)

	steps := [][]string{
		{"workflow", "constraints"},
		{"workflow", "create", "--name", "AGY Patrol", "--trigger-kind", "cron", "--schedule-expr", "*/15 * * * *", "--prompt", "check"},
		{"workflow", "list"},
		{"workflow", "show", "wf_int_1"},
		{"workflow", "run", "wf_int_1"},
		{"workflow", "runs", "wf_int_1"},
		{"workflow", "run-show", "wf_int_1", "wfr_int_1"},
		{"workflow", "update", "wf_int_1", "--name", "AGY Patrol Updated"},
		{"workflow", "disable", "wf_int_1"},
		{"workflow", "enable", "wf_int_1"},
		{"workflow", "delete", "wf_int_1"},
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
		if !strings.HasPrefix(c.Path, "/v1/workflows") {
			mu.Unlock()
			t.Fatalf("expected unified /v1/workflows* path, got %s %s", c.Method, c.Path)
		}
		if c.Headers.Get("Authorization") != "Bearer ert_agy_scoped_token" {
			mu.Unlock()
			t.Fatalf("expected ert_agy_scoped_token (never disk api.token), got %q", c.Headers.Get("Authorization"))
		}
	}
	mu.Unlock()

	// Cross-Bot 403 FORBIDDEN maps to semantic exit code 3 (ExitAuth).
	_, errOut, err := runCLI([]string{"workflow", "show", "wf_other"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
		t.Fatalf("expected FORBIDDEN exit 3 for cross-Bot show, got err=%v stderr=%s", err, errOut)
	}
	if env := decodeErrorEnvelope(t, errOut); env.Error.Code != "FORBIDDEN" {
		t.Fatalf("expected FORBIDDEN error code, got %+v", env)
	}

	// Standalone host mode still requires --bot-id locally (exit code 2).
	setupHostEnv(t, srv.URL)
	_, errOut, err = runCLI([]string{"workflow", "create", "--name", "Missing Bot", "--trigger-kind", "manual", "--prompt", "hi"}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation || !strings.Contains(errOut, "--bot-id") {
		t.Fatalf("expected local exit 2 validation error for missing --bot-id on host, got err=%v stderr=%s", err, errOut)
	}
}

func TestWorkflowRunZeroValuesAndEmptyEventPayload(t *testing.T) {
	var (
		mu          sync.Mutex
		lastRunBody string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/workflows/wf_1/run":
			mu.Lock()
			lastRunBody = string(raw)
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"workflow_id":"wf_1","workflow_run_id":"wfr_zero","status":"queued","accepted":true,"disposition":"queued"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workflows/wf_1/runs":
			_, _ = w.Write([]byte(`{"items":[{"id":"wfr_zero","workflow_id":"wf_1","trigger_source":"manual","status":"completed","precheck_exit":0,"duration_ms":0,"started_at":"2026-12-22T00:00:00Z"}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workflows/wf_empty/runs":
			_, _ = w.Write([]byte(`{"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workflows/wf_1/runs/wfr_zero":
			_, _ = w.Write([]byte(`{"id":"wfr_zero","workflow_id":"wf_1","trigger_source":"manual","status":"completed","precheck_exit":0,"duration_ms":0,"started_at":"2026-12-22T00:00:00Z"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	setupHostEnv(t, srv.URL)
	t.Setenv("ELLO_API_TOKEN", "test_api_tok")

	// 1. workflow run --event-payload-json '{}' preserves empty object in --dry-run and live request.
	dryOut, dryErr, err := runCLI([]string{"workflow", "run", "wf_1", "--event-payload-json", `{}`, "--dry-run"}, nil)
	if err != nil || !strings.Contains(dryOut, `"event_payload":{}`) {
		t.Fatalf("workflow run --dry-run dropped empty event_payload: err=%v stderr=%s out=%s", err, dryErr, dryOut)
	}
	if _, runErr, err := runCLI([]string{"workflow", "run", "wf_1", "--event-payload-json", `{}`}, nil); err != nil {
		t.Fatalf("workflow run failed: err=%v stderr=%s", err, runErr)
	}
	mu.Lock()
	gotRunBody := lastRunBody
	mu.Unlock()
	if !strings.Contains(gotRunBody, `"event_payload":{}`) {
		t.Fatalf("workflow run wire body dropped empty event_payload: %s", gotRunBody)
	}

	// 2. workflow runs and run-show preserve explicit precheck_exit: 0 and duration_ms: 0.
	runsOut, runsErr, err := runCLI([]string{"workflow", "runs", "wf_1"}, nil)
	if err != nil || !strings.Contains(runsOut, `"precheck_exit":0`) || !strings.Contains(runsOut, `"duration_ms":0`) {
		t.Fatalf("workflow runs dropped zero fields: err=%v stderr=%s out=%s", err, runsErr, runsOut)
	}
	emptyRunsOut, emptyRunsErr, err := runCLI([]string{"workflow", "runs", "wf_empty"}, nil)
	if err != nil || !strings.Contains(emptyRunsOut, `"items":[]`) {
		t.Fatalf("workflow runs missing non-nil items slice: err=%v stderr=%s out=%s", err, emptyRunsErr, emptyRunsOut)
	}
	showOut, showErr, err := runCLI([]string{"workflow", "run-show", "wf_1", "wfr_zero"}, nil)
	if err != nil || !strings.Contains(showOut, `"precheck_exit":0`) || !strings.Contains(showOut, `"duration_ms":0`) {
		t.Fatalf("workflow run-show dropped zero fields: err=%v stderr=%s out=%s", err, showErr, showOut)
	}
}
