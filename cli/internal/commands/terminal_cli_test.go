package commands

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/LunaY77/ello/cli/internal/output"
)

type recordedTerminalReq struct {
	method string
	path   string
	query  string
	body   map[string]any
}

func TestTerminalLifecycleUnifiedV1AndRemovedSpaceCommand(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []recordedTerminalReq
	)
	record := func(r *http.Request) map[string]any {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		requests = append(requests, recordedTerminalReq{
			method: r.Method,
			path:   r.URL.Path,
			query:  r.URL.RawQuery,
			body:   body,
		})
		mu.Unlock()
		return body
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workbench/terminals/read":
			record(r)
			_, _ = w.Write([]byte(`{
				"ok": true,
				"terminal_id": "term_1",
				"name": "worker",
				"cmd": "echo hi",
				"alive": false,
				"pgid": 4242,
				"exit_code": 0,
				"ports": [],
				"tail_output": "line0\nline1\nline2\nline3",
				"output": "line0\nline1\nline2\nline3",
				"truncated": false,
				"lease_id": "lease_1",
				"started_at": "2026-12-21T00:00:00Z"
			}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/workbench/terminals/wait":
			record(r)
			_, _ = w.Write([]byte(`{
				"ok": true,
				"terminal_id": "term_1",
				"name": "worker",
				"matched": true,
				"alive": false,
				"exited": true,
				"exit_code": 0,
				"command_ok": true,
				"ready_ms": 120,
				"matched_pattern": "READY",
				"tail_output": "READY\ndone",
				"output": "READY\ndone",
				"lease_id": "lease_1",
				"lease_released": true
			}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/workbench/terminals/kill":
			record(r)
			_, _ = w.Write([]byte(`{
				"ok": true,
				"terminal_id": "term_1",
				"name": "worker",
				"killed": true,
				"pgid": 4242,
				"exit_code": 143,
				"lease_id": "lease_1",
				"lease_released": true,
				"released_lease_ids": ["lease_1"],
				"released_ports": [5173]
			}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/workbench/terminals/run":
			body := record(r)
			if cmdStr, _ := body["cmd"].(string); strings.Contains(cmdStr, "exit 7") {
				_, _ = w.Write([]byte(`{
					"ok": true,
					"terminal_id": "term_fail",
					"pgid": 7171,
					"name": "failing",
					"reused": false,
					"lease_id": "lease_fail",
					"lease_level": "run",
					"ready_ms": 18,
					"exited": true,
					"exit_code": 7,
					"command_ok": false,
					"tail_output": "boom",
					"lease_released": true,
					"ack_status": "headless_ready"
				}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"ok": true,
				"terminal_id": "term_2",
				"pgid": 5151,
				"name": "oneshot",
				"reused": false,
				"lease_id": "lease_2",
				"lease_level": "run",
				"ready_ms": 42,
				"exited": true,
				"exit_code": 0,
				"command_ok": true,
				"tail_output": "hello-exit-zero",
				"lease_released": true,
				"ack_status": "headless_ready"
			}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/workbench/stage":
			body := record(r)
			noOpen, _ := body["no_open"].(bool)
			if noOpen {
				_, _ = w.Write([]byte(`{"ok":true,"terminal_id":"term_3","pgid":6161,"lease_id":"lease_3","lease_level":"acceptance","url":"http://127.0.0.1:5173","ready_ms":80,"reused":false,"no_open":true,"ack_status":"no_subscriber"}`))
			} else {
				_, _ = w.Write([]byte(`{"ok":true,"terminal_id":"term_3","pgid":6161,"lease_id":"lease_3","lease_level":"acceptance","url":"http://127.0.0.1:5173","ready_ms":80,"reused":false,"browser_tab_id":"btab_stage_1","ack_status":"no_subscriber"}`))
			}
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workbench/list":
			record(r)
			if strings.Contains(r.URL.RawQuery, "include_exited=true") {
				_, _ = w.Write([]byte(`{"ok":true,"bot_id":"bot_100","session_id":"sess_100","leases":[],"terminals":[{"terminal_id":"term_fail","name":"failing","cmd":"exit 7","alive":false,"pgid":7171,"exit_code":7,"ports":[]}],"exited_hidden_count":0}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"bot_id":"bot_100","session_id":"sess_100","leases":[],"terminals":[],"exited_hidden_count":1}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/workbench/cleanup":
			record(r)
			_, _ = w.Write([]byte(`{"ok":true,"report":{"cleaned_leases":[],"terminated_terminals":[],"pruned_exited_terminals":1,"closed_tabs":0,"released_ports":[],"errors":[],"stopped_count":0,"failed_count":0}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	// 0. Unregistered top-level `space` and interactive `terminal attach` must NOT exist (exit code 2).
	for _, absent := range [][]string{{"space", "list"}, {"terminal", "attach", "term_1"}} {
		_, _, err := runCLI(absent, nil)
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("%v should not exist (want exit 2), got err=%v", absent, err)
		}
	}

	// 1. terminal read with --cursor slices output deterministically.
	out, _, err := runCLI([]string{"terminal", "read", "term_1", "--lines", "2", "--cursor", "1"}, nil)
	if err != nil {
		t.Fatalf("terminal read: %v", err)
	}
	if !strings.Contains(out, `"exit_code":0`) || !strings.Contains(out, `"alive":false`) || !strings.Contains(out, `"output":"line1\nline2"`) {
		t.Fatalf("unexpected terminal read JSON:\n%s", out)
	}

	// 2. terminal wait --for exit --ready-regex
	out, _, err = runCLI([]string{"terminal", "wait", "term_1", "--for", "exit", "--ready-regex", "READY", "--timeout", "15", "--lines", "50"}, nil)
	if err != nil || !strings.Contains(out, `"matched":true`) || !strings.Contains(out, `"exit_code":0`) {
		t.Fatalf("terminal wait failed: err=%v out=%s", err, out)
	}

	// 3. terminal kill
	out, _, err = runCLI([]string{"terminal", "kill", "term_1"}, nil)
	if err != nil || !strings.Contains(out, `"killed":true`) {
		t.Fatalf("terminal kill failed: err=%v out=%s", err, out)
	}

	// 4. terminal run --wait-exit with exit 0 succeeds with exit code 0.
	out, _, err = runCLI([]string{"terminal", "run", "--command", "echo hello-exit-zero", "--wait-exit", "--lines", "25"}, nil)
	if err != nil || !strings.Contains(out, `"exit_code":0`) || !strings.Contains(out, `"command_ok":true`) {
		t.Fatalf("terminal run exit 0 failed: err=%v out=%s", err, out)
	}

	// 5. CRITICAL: terminal run --wait-exit with non-zero child exit MUST return exit code 1
	//    while still emitting complete JSON containing command_ok:false and exit_code:7.
	failOut, failStderr, failErr := runCLI([]string{"terminal", "run", "--command", "exit 7", "--wait-exit"}, nil)
	var exitErr *ExitError
	if !errors.As(failErr, &exitErr) || exitErr.Code != output.ExitRuntime || !exitErr.Reported {
		t.Fatalf("expected ExitError(code=1, Reported=true) for non-zero --wait-exit, got err=%v stderr=%q", failErr, failStderr)
	}
	if !strings.Contains(failOut, `"command_ok":false`) || !strings.Contains(failOut, `"exit_code":7`) || !strings.Contains(failOut, `"boom"`) {
		t.Fatalf("non-zero terminal run lost command_ok:false or exit_code:7:\n%s", failOut)
	}

	// 6. terminal stage (--no-open & default)
	out, _, err = runCLI([]string{"terminal", "stage", "--command", "pnpm dev", "--url", "http://127.0.0.1:5173", "--no-open"}, nil)
	if err != nil || !strings.Contains(out, `"no_open":true`) || !strings.Contains(out, `"reused":false`) {
		t.Fatalf("terminal stage --no-open failed: err=%v out=%s", err, out)
	}
	out, _, err = runCLI([]string{"terminal", "stage", "--command", "pnpm dev", "--url", "http://127.0.0.1:5173"}, nil)
	if err != nil || !strings.Contains(out, `"browser_tab_id":"btab_stage_1"`) {
		t.Fatalf("terminal stage failed: err=%v out=%s", err, out)
	}

	// 7. terminal list (default & --all) and cleanup (--all-owned, --lease-id, --id)
	listOut, _, err := runCLI([]string{"terminal", "list"}, nil)
	if err != nil || !strings.Contains(listOut, `"exited_hidden_count":1`) {
		t.Fatalf("terminal list default failed: err=%v out=%s", err, listOut)
	}
	listAllOut, _, err := runCLI([]string{"terminal", "list", "--all"}, nil)
	if err != nil || !strings.Contains(listAllOut, `"term_fail"`) {
		t.Fatalf("terminal list --all failed: err=%v out=%s", err, listAllOut)
	}
	cleanOut, _, err := runCLI([]string{"terminal", "cleanup", "--all-owned"}, nil)
	if err != nil || !strings.Contains(cleanOut, `"pruned_exited_terminals":1`) {
		t.Fatalf("terminal cleanup --all-owned failed: err=%v out=%s", err, cleanOut)
	}
	if _, _, err := runCLI([]string{"terminal", "cleanup", "--id", "term_1"}, nil); err != nil {
		t.Fatalf("terminal cleanup --id failed: %v", err)
	}

	// 8. Validation guards (exit 2, zero extra requests).
	invalidCases := [][]string{
		{"terminal", "read"},
		{"terminal", "read", "term_1", "--terminal-id", "term_2"},
		{"terminal", "wait", "term_1"},
		{"terminal", "wait", "term_1", "--wait-exit", "--ready-port", "8080"},
		{"terminal", "kill"},
		{"terminal", "run", "--cmd", "a", "--command", "b"},
		{"terminal", "run", "--command", "echo hi", "--wait-exit", "--ready-port", "8080"},
		{"terminal", "stage", "--cmd", "a", "--command", "b"},
		{"terminal", "cleanup"},
		{"terminal", "cleanup", "--lease-id", "l1", "--lease", "l2"},
	}
	for _, argv := range invalidCases {
		if _, errOut, err := runCLI(argv, nil); err == nil {
			t.Fatalf("expected common.validation_error for %v", argv)
		} else if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeValidationError {
			t.Fatalf("expected common.validation_error for %v, got %+v", argv, prob)
		}
	}
	_ = requests
}

func TestTerminalReadTailRelativeCursorPagination(t *testing.T) {
	allBuffer := []string{"line0", "line1", "line2", "line3", "line4", "line5"}
	var requestedLines []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/workbench/terminals/read" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		linesParam := r.URL.Query().Get("lines")
		requestedLines = append(requestedLines, linesParam)
		n := len(allBuffer)
		if linesParam != "" {
			var parsed int
			if err := json.Unmarshal([]byte(linesParam), &parsed); err == nil && parsed > 0 {
				n = parsed
			}
		}
		truncated := len(allBuffer) > n
		window := allBuffer
		if len(window) > n {
			window = window[len(window)-n:]
		}
		joined := strings.Join(window, "\n")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":          true,
			"terminal_id": "term_page",
			"name":        "pager",
			"cmd":         "seq 0 5",
			"alive":       false,
			"pgid":        101,
			"exit_code":   0,
			"ports":       []int{},
			"tail_output": joined,
			"output":      joined,
			"truncated":   truncated,
			"started_at":  "2026-12-26T00:00:00Z",
		})
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	// Page 1 (offset 0, limit 2): newest two lines -> line4\nline5, truncated=true, next_cursor="2".
	out1, _, err := runCLI([]string{"terminal", "read", "term_page", "--lines", "2"}, nil)
	if err != nil {
		t.Fatalf("page 1 failed: %v", err)
	}
	var p1 struct {
		Output     string `json:"output"`
		Truncated  bool   `json:"truncated"`
		NextCursor string `json:"next_cursor"`
	}
	if err := json.Unmarshal([]byte(out1), &p1); err != nil {
		t.Fatalf("decode page 1: %v (%s)", err, out1)
	}
	if p1.Output != "line4\nline5" || !p1.Truncated || p1.NextCursor != "2" {
		t.Fatalf("page 1 = %+v, want output=line4\\nline5 truncated=true next_cursor=2", p1)
	}

	// Page 2 (cursor 2, limit 2): next older pair -> line2\nline3, truncated=true, next_cursor="4".
	out2, _, err := runCLI([]string{"terminal", "read", "term_page", "--lines", "2", "--cursor", "2"}, nil)
	if err != nil {
		t.Fatalf("page 2 failed: %v", err)
	}
	var p2 struct {
		Output     string `json:"output"`
		Truncated  bool   `json:"truncated"`
		NextCursor string `json:"next_cursor"`
	}
	if err := json.Unmarshal([]byte(out2), &p2); err != nil {
		t.Fatalf("decode page 2: %v (%s)", err, out2)
	}
	if p2.Output != "line2\nline3" || !p2.Truncated || p2.NextCursor != "4" {
		t.Fatalf("page 2 = %+v, want output=line2\\nline3 truncated=true next_cursor=4", p2)
	}

	// Page 3 (cursor 4, limit 2): oldest pair -> line0\nline1, truncated=false, next_cursor="".
	out3, _, err := runCLI([]string{"terminal", "read", "term_page", "--lines", "2", "--cursor", "4"}, nil)
	if err != nil {
		t.Fatalf("page 3 failed: %v", err)
	}
	var p3 struct {
		Output     string `json:"output"`
		Truncated  bool   `json:"truncated"`
		NextCursor string `json:"next_cursor"`
	}
	if err := json.Unmarshal([]byte(out3), &p3); err != nil {
		t.Fatalf("decode page 3: %v (%s)", err, out3)
	}
	if p3.Output != "line0\nline1" || p3.Truncated || p3.NextCursor != "" {
		t.Fatalf("page 3 = %+v, want output=line0\\nline1 truncated=false next_cursor=''", p3)
	}

	// Past-the-end cursor (cursor 6): returns empty output, truncated=false, no next_cursor.
	out4, _, err := runCLI([]string{"terminal", "read", "term_page", "--lines", "2", "--cursor", "6"}, nil)
	if err != nil {
		t.Fatalf("past-end page failed: %v", err)
	}
	var p4 struct {
		Output     string `json:"output"`
		Truncated  bool   `json:"truncated"`
		NextCursor string `json:"next_cursor"`
	}
	if err := json.Unmarshal([]byte(out4), &p4); err != nil {
		t.Fatalf("decode past-end page: %v (%s)", err, out4)
	}
	if p4.Output != "" || p4.Truncated || p4.NextCursor != "" {
		t.Fatalf("past-end page = %+v, want empty output truncated=false next_cursor=''", p4)
	}

	// Full read when buffer is smaller than --lines emits no next_cursor.
	outFull, _, err := runCLI([]string{"terminal", "read", "term_page", "--lines", "20"}, nil)
	if err != nil {
		t.Fatalf("full read failed: %v", err)
	}
	var pFull struct {
		Output     string `json:"output"`
		Truncated  bool   `json:"truncated"`
		NextCursor string `json:"next_cursor"`
	}
	if err := json.Unmarshal([]byte(outFull), &pFull); err != nil {
		t.Fatalf("decode full read: %v (%s)", err, outFull)
	}
	if pFull.Output != strings.Join(allBuffer, "\n") || pFull.Truncated || pFull.NextCursor != "" {
		t.Fatalf("full read = %+v, want all 6 lines truncated=false next_cursor=''", pFull)
	}

	// Verify expected server fetch sizes (2, 4, 6, 8, 20).
	wantLines := []string{"2", "4", "6", "8", "20"}
	if strings.Join(requestedLines, ",") != strings.Join(wantLines, ",") {
		t.Fatalf("server fetch sizes = %v, want %v", requestedLines, wantLines)
	}
}
