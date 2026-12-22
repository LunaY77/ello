package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type recordedSpaceReq struct {
	method string
	path   string
	query  string
	body   map[string]any
}

func TestSpaceTerminalLifecycleAndStageFlags(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []recordedSpaceReq
	)
	record := func(r *http.Request) map[string]any {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		requests = append(requests, recordedSpaceReq{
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
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/workbench/terminal/read":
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
				"tail_output": "line1\nline2",
				"output": "line1\nline2",
				"truncated": true,
				"lease_id": "lease_1",
				"started_at": "2026-12-21T00:00:00Z"
			}`))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/workbench/terminal/wait":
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
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/workbench/terminal/kill":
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
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/workbench/terminal/run":
			record(r)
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
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/workbench/stage":
			body := record(r)
			noOpen, _ := body["no_open"].(bool)
			if noOpen {
				_, _ = w.Write([]byte(`{
					"ok": true,
					"terminal_id": "term_3",
					"pgid": 6161,
					"lease_id": "lease_3",
					"lease_level": "acceptance",
					"url": "http://127.0.0.1:5173",
					"pane": "secondary",
					"ready_ms": 80,
					"reused_terminal": false,
					"reused": false,
					"no_open": true,
					"browser_command_id": "",
					"ack_status": "no_subscriber"
				}`))
			} else {
				_, _ = w.Write([]byte(`{
					"ok": true,
					"terminal_id": "term_3",
					"pgid": 6161,
					"lease_id": "lease_3",
					"lease_level": "acceptance",
					"url": "http://127.0.0.1:5173",
					"pane": "secondary",
					"ready_ms": 80,
					"reused_terminal": false,
					"reused": false,
					"browser_tab_id": "btab_stage_1",
					"browser_command_id": "cmd_2",
					"ack_status": "no_subscriber"
				}`))
			}
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/workbench/browser/open":
			record(r)
			_, _ = w.Write([]byte(`{
				"ok": true,
				"command_id": "cmd_3",
				"url": "http://127.0.0.1:5173",
				"pane": "secondary",
				"tab_kind": "browser",
				"reuse_origin": true,
				"reused": true,
				"browser_tab_id": "btab_stage_1",
				"ack_status": "no_subscriber"
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	// 1. space terminal read --terminal-id --lines --json
	out, _, err := runCLI([]string{"space", "terminal", "read", "--terminal-id", "term_1", "--lines", "40", "--json"}, nil)
	if err != nil {
		t.Fatalf("space terminal read: %v", err)
	}
	if !strings.Contains(out, `"exit_code": 0`) || !strings.Contains(out, `"truncated": true`) || !strings.Contains(out, `"alive": false`) {
		t.Fatalf("space terminal read JSON lost zero/false fields:\n%s", out)
	}

	// 2. space terminal wait --terminal-id --wait-pattern --wait-exit --timeout --lines --json
	out, _, err = runCLI([]string{
		"space", "terminal", "wait", "--terminal-id", "term_1",
		"--wait-pattern", "READY", "--wait-exit", "--timeout", "15", "--lines", "50", "--json",
	}, nil)
	if err != nil {
		t.Fatalf("space terminal wait: %v", err)
	}
	if !strings.Contains(out, `"matched": true`) || !strings.Contains(out, `"exit_code": 0`) || !strings.Contains(out, `"lease_released": true`) {
		t.Fatalf("unexpected space terminal wait JSON:\n%s", out)
	}

	// 3. space terminal kill --terminal-id --json
	out, _, err = runCLI([]string{"space", "terminal", "kill", "--terminal-id", "term_1", "--json"}, nil)
	if err != nil {
		t.Fatalf("space terminal kill: %v", err)
	}
	if !strings.Contains(out, `"killed": true`) || !strings.Contains(out, `"lease_1"`) || !strings.Contains(out, `5173`) {
		t.Fatalf("unexpected space terminal kill JSON:\n%s", out)
	}

	// 4. space terminal run --command --wait-exit --lines --json
	out, _, err = runCLI([]string{"space", "terminal", "run", "--command", "echo hello-exit-zero", "--wait-exit", "--lines", "25", "--json"}, nil)
	if err != nil {
		t.Fatalf("space terminal run --command --wait-exit: %v", err)
	}
	if !strings.Contains(out, `"exited": true`) || !strings.Contains(out, `"exit_code": 0`) || !strings.Contains(out, `"command_ok": true`) || !strings.Contains(out, `"hello-exit-zero"`) {
		t.Fatalf("space terminal run --wait-exit JSON lost exit_code=0, command_ok=true, or tail_output:\n%s", out)
	}

	// 5. space stage --command --url --no-open --json and normal stage with browser_tab_id
	out, _, err = runCLI([]string{"space", "stage", "--command", "pnpm dev", "--url", "http://127.0.0.1:5173", "--no-open", "--json"}, nil)
	if err != nil {
		t.Fatalf("space stage --no-open: %v", err)
	}
	if !strings.Contains(out, `"no_open": true`) || !strings.Contains(out, `"reused": false`) {
		t.Fatalf("unexpected space stage --no-open JSON:\n%s", out)
	}

	out, _, err = runCLI([]string{"space", "stage", "--command", "pnpm dev", "--url", "http://127.0.0.1:5173", "--json"}, nil)
	if err != nil {
		t.Fatalf("space stage: %v", err)
	}
	if !strings.Contains(out, `"browser_tab_id": "btab_stage_1"`) || !strings.Contains(out, `"reused": false`) {
		t.Fatalf("unexpected space stage JSON:\n%s", out)
	}

	out, _, err = runCLI([]string{"space", "browser", "open", "http://127.0.0.1:5173", "--json"}, nil)
	if err != nil {
		t.Fatalf("space browser open: %v", err)
	}
	if !strings.Contains(out, `"browser_tab_id": "btab_stage_1"`) || !strings.Contains(out, `"reused": true`) {
		t.Fatalf("unexpected space browser open JSON:\n%s", out)
	}

	// Verify exact recorded server requests.
	mu.Lock()
	gotReqs := append([]recordedSpaceReq(nil), requests...)
	mu.Unlock()
	if len(gotReqs) != 7 {
		t.Fatalf("recorded %d requests, want 7: %+v", len(gotReqs), gotReqs)
	}
	if gotReqs[0].query != "lines=40&terminal_id=term_1" {
		t.Fatalf("read query = %q, want lines=40&terminal_id=term_1", gotReqs[0].query)
	}
	if gotReqs[1].body["terminal_id"] != "term_1" || gotReqs[1].body["wait_exit"] != true || gotReqs[1].body["timeout_sec"] != float64(15) || gotReqs[1].body["tail_lines"] != float64(50) {
		t.Fatalf("unexpected wait body: %+v", gotReqs[1].body)
	}
	if gotReqs[2].body["terminal_id"] != "term_1" {
		t.Fatalf("unexpected kill body: %+v", gotReqs[2].body)
	}
	if gotReqs[3].body["cmd"] != "echo hello-exit-zero" || gotReqs[3].body["wait_exit"] != true || gotReqs[3].body["tail_lines"] != float64(25) {
		t.Fatalf("unexpected run --wait-exit body: %+v", gotReqs[3].body)
	}
	if gotReqs[4].body["cmd"] != "pnpm dev" || gotReqs[4].body["no_open"] != true {
		t.Fatalf("unexpected stage --no-open body: %+v", gotReqs[4].body)
	}

	// Validation guards: missing terminal-id, missing wait condition, wait-exit + wait-port, conflicting --cmd/--command.
	invalidCases := [][]string{
		{"space", "terminal", "read"},
		{"space", "terminal", "read", "term_1", "--terminal-id", "term_2"},
		{"space", "terminal", "wait", "--terminal-id", "term_1"},
		{"space", "terminal", "wait", "--terminal-id", "term_1", "--wait-exit", "--wait-port", "8080"},
		{"space", "terminal", "kill"},
		{"space", "terminal", "run", "--cmd", "a", "--command", "b"},
		{"space", "terminal", "run", "--command", "echo hi", "--wait-exit", "--wait-port", "8080"},
		{"space", "stage", "--cmd", "a", "--command", "b"},
	}
	for _, argv := range invalidCases {
		if _, errOut, err := runCLI(argv, nil); err == nil || !strings.Contains(errOut, "VALIDATION_ERROR") {
			t.Fatalf("expected VALIDATION_ERROR for %v, got err=%v stderr=%q", argv, err, errOut)
		}
	}
}

func TestSpaceListFilterAllCleanupPruneAndNonZeroCommandOK(t *testing.T) {
	var lastListQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/workbench/terminal/run":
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
				"exit_code": 2,
				"command_ok": false,
				"tail_output": "boom",
				"lease_released": true,
				"ack_status": "headless_ready"
			}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/workbench/list":
			lastListQuery = r.URL.RawQuery
			if strings.Contains(r.URL.RawQuery, "include_exited=true") {
				_, _ = w.Write([]byte(`{
					"ok": true,
					"bot_id": "bot_1",
					"session_id": "sess_1",
					"leases": [],
					"terminals": [{"terminal_id":"term_fail","name":"failing","cmd":"exit 2","alive":false,"pgid":7171,"exit_code":2,"ports":[],"started_at":"2026-12-21T00:00:00Z"}],
					"exited_hidden_count": 0
				}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"ok": true,
				"bot_id": "bot_1",
				"session_id": "sess_1",
				"leases": [],
				"terminals": [],
				"exited_hidden_count": 1
			}`))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/workbench/cleanup":
			_, _ = w.Write([]byte(`{
				"ok": true,
				"report": {
					"cleaned_leases": [],
					"terminated_terminals": [],
					"pruned_exited_terminals": 1,
					"closed_tabs": 0,
					"released_ports": [],
					"errors": [],
					"stopped_count": 0,
					"failed_count": 0
				}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	// 1. Non-zero exit command preserves ok=true and command_ok=false in JSON and text.
	out, _, err := runCLI([]string{"space", "terminal", "run", "--command", "exit 2", "--wait-exit", "--json"}, nil)
	if err != nil {
		t.Fatalf("space terminal run non-zero: %v", err)
	}
	if !strings.Contains(out, `"ok": true`) || !strings.Contains(out, `"exit_code": 2`) || !strings.Contains(out, `"command_ok": false`) || !strings.Contains(out, `"ack_status": "headless_ready"`) {
		t.Fatalf("expected command_ok=false and headless_ready:\n%s", out)
	}

	// 2. space list omits include_exited by default and reports exited_hidden_count.
	listOut, _, err := runCLI([]string{"space", "list", "--json"}, nil)
	if err != nil {
		t.Fatalf("space list default: %v", err)
	}
	if lastListQuery != "" || !strings.Contains(listOut, `"exited_hidden_count": 1`) {
		t.Fatalf("unexpected default space list: query=%q out=%s", lastListQuery, listOut)
	}

	// 3. space list --all passes include_exited=true and returns exited terminals.
	listAllOut, _, err := runCLI([]string{"space", "list", "--all", "--json"}, nil)
	if err != nil {
		t.Fatalf("space list --all: %v", err)
	}
	if lastListQuery != "include_exited=true" || !strings.Contains(listAllOut, `"term_fail"`) {
		t.Fatalf("unexpected space list --all: query=%q out=%s", lastListQuery, listAllOut)
	}

	// 4. space cleanup --all-owned returns report.pruned_exited_terminals.
	cleanOut, _, err := runCLI([]string{"space", "cleanup", "--all-owned", "--json"}, nil)
	if err != nil {
		t.Fatalf("space cleanup: %v", err)
	}
	if !strings.Contains(cleanOut, `"pruned_exited_terminals": 1`) {
		t.Fatalf("space cleanup JSON missing pruned_exited_terminals:\n%s", cleanOut)
	}
}
