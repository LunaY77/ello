package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/LunaY77/ello/cli/internal/output"
)

func TestSchemaCommandOfflineQueriesAndErrors(t *testing.T) {
	// Point to an unreachable port with no token to prove 100% offline zero-network execution.
	tmp := t.TempDir()
	clearAllElloEnv(t, tmp)
	t.Setenv("ELLO_URL", "http://127.0.0.1:1")

	// 1. Overview list with --limit and --fields.
	out, stderr, err := runCLI([]string{"schema", "--limit", "5", "--fields", "method,path"}, nil)
	if err != nil || stderr != "" {
		t.Fatalf("ello schema overview failed: err=%v stderr=%q", err, stderr)
	}
	var listEnv struct {
		OK      bool             `json:"ok"`
		Items   []map[string]any `json:"items"`
		HasMore bool             `json:"has_more"`
	}
	if uErr := json.Unmarshal([]byte(out), &listEnv); uErr != nil || !listEnv.OK || len(listEnv.Items) != 5 || !listEnv.HasMore {
		t.Fatalf("unexpected schema list output: %+v err=%v raw=%s", listEnv, uErr, out)
	}

	// 2. Keyword query for items + recursive schema query (TreeNodeView).
	itemsOut, itemsErr, err := runCLI([]string{"schema", "items", "--limit", "5"}, nil)
	if err != nil || itemsErr != "" || !strings.Contains(itemsOut, "/v1/items") {
		t.Fatalf("ello schema items failed: err=%v stderr=%q out=%s", err, itemsErr, itemsOut)
	}
	if len(itemsOut) > output.MaxOutputBytes {
		t.Fatalf("schema output exceeded 16 KiB budget: %d bytes", len(itemsOut))
	}

	treeOut, treeErr, err := runCLI([]string{"schema", "TreeNodeView"}, nil)
	if err != nil || treeErr != "" || !strings.Contains(treeOut, `"$cycle":true`) {
		t.Fatalf("ello schema TreeNodeView failed: err=%v stderr=%q out=%s", err, treeErr, treeOut)
	}

	// 3. Unknown query -> exit 4 + flat RFC 9457 stderr with Top-5 edit-distance candidates.
	_, nfErr, err := runCLI([]string{"schema", "CreateBotInput"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitNotFound {
		t.Fatalf("expected exit 4 for unknown schema query, got err=%v stderr=%q", err, nfErr)
	}
	prob := decodeProblemDetail(t, nfErr)
	if prob.Code != output.CodeNotFound || prob.Details["entity"] != "schema" || prob.Hint == "" {
		t.Fatalf("unexpected common.not_found schema problem: %+v", prob)
	}
	rawCands, ok := prob.Details["candidates"].([]any)
	if !ok || len(rawCands) != 5 {
		t.Fatalf("expected 5 candidates in details.candidates, got %#v", prob.Details["candidates"])
	}
	foundCreateBot := false
	for _, c := range rawCands {
		if s, _ := c.(string); s == "CreateBotRequest" {
			foundCreateBot = true
			break
		}
	}
	if !foundCreateBot || !strings.Contains(prob.Hint, "CreateBotRequest") {
		t.Fatalf("expected CreateBotRequest in Top-5 candidates & hint, got candidates=%v hint=%q", rawCands, prob.Hint)
	}
	rawSuggs, ok := prob.Details["suggestions"].([]any)
	if !ok || len(rawSuggs) != len(rawCands) {
		t.Fatalf("expected details.suggestions to mirror details.candidates: %+v", prob.Details)
	}
}

func TestAPICommandValidationJQDryRunAndAuthBoundary(t *testing.T) {
	var hits atomic.Int32
	var lastMethod, lastPath, lastQuery, lastCustomHeader, lastIdemKey, lastBody string
	var mu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		mu.Lock()
		lastMethod = r.Method
		lastPath = r.URL.Path
		lastQuery = r.URL.RawQuery
		lastCustomHeader = r.Header.Get("X-Trace-Tag")
		lastIdemKey = r.Header.Get("Idempotency-Key")
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b != nil {
			rawB, _ := json.Marshal(b)
			lastBody = string(rawB)
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/bots":
			_, _ = w.Write([]byte(`{"items":[{"id":"bot_1","name":"alpha"},{"id":"bot_2","name":"beta"}],"has_more":false}`))
		case r.URL.Path == "/v1/items" && r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"witem_1","title":"Created"}`))
		case r.URL.Path == "/v1/devices" && strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ert_"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"FORBIDDEN","message":"devices restricted to host"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"RESOURCE_NOT_FOUND","message":"not found"}}`))
		}
	}))
	defer srv.Close()
	setupHostEnv(t, srv.URL)

	// 1. Validation failures MUST exit 2 with ZERO network calls.
	badCases := [][]string{
		{"api", "TRACE", "/v1/bots"},
		{"api", "GET", "/internal/secret"},
		{"api", "GET", "/v1/../internal/secret"},
		{"api", "GET", "https://evil.example.com/v1/bots"},
		{"api", "GET", "/v1/bots%252f.."},
		{"api", "GET", "/v1/bots?limit=1"},
		{"api", "GET", "/v1/bots", "--jq", ".items | ["},
		{"api", "GET", "/v1/bots", "--jq", ".items | [", "--dry-run"},
		{"api", "GET", "/v1/bots", "--jq", ".items", "--fields", "id"},
		{"api", "POST", "/v1/items", "-d", `{"a":1}`, "--input-file", "x.json"},
		{"api", "POST", "/v1/items", "-H", "X-Ello-Bot-Id: forged"},
		{"api", "POST", "/v1/items", "-H", "Authorization: Bearer forged"},
		{"api", "POST", "/v1/items", "-H", "idempotency-key: keyA", "--idempotency-key", "keyB"},
		{"api", "POST", "/v1/items", "-H", "idempotency-key: keyA", "-H", "Idempotency-Key: keyB"},
		{"api", "GET", "/v1/bots", "-d", `{"unexpected":true}`},
		{"api", "GET", "/v1/bots", "--timeout", "0"},
		{"api", "GET", "/v1/bots", "--timeout", "-5"},
	}
	for _, argv := range badCases {
		_, errOut, err := runCLI(argv, nil)
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("%v: expected exit 2, got err=%v stderr=%q", argv, err, errOut)
		}
	}

	// 2. --dry-run succeeds with ZERO network calls (including matching case-insensitive Idempotency-Key).
	dryOut, dryErr, err := runCLI([]string{"api", "POST", "/v1/items", "-d", `{"title":"Dry"}`, "-H", "idempotency-key: idem-1", "--idempotency-key", "idem-1", "--dry-run"}, nil)
	if err != nil || dryErr != "" || !strings.Contains(dryOut, `"dry_run":true`) || !strings.Contains(dryOut, `"/v1/items"`) || !strings.Contains(dryOut, `"Idempotency-Key":"idem-1"`) {
		t.Fatalf("api --dry-run failed: err=%v out=%s stderr=%s", err, dryOut, dryErr)
	}
	if strings.Contains(dryOut, `"idempotency-key"`) {
		t.Fatalf("expected canonical Idempotency-Key header without lowercase duplicate: %s", dryOut)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 network calls for validation & --dry-run, got %d", hits.Load())
	}

	// 3. Live GET with --jq scalar, --fields container preservation, --timeout, and multi-value array results.
	lenOut, stderr, err := runCLI([]string{"api", "GET", "/v1/bots", "--timeout", "5", "--jq", ".items | length"}, nil)
	if err != nil || stderr != "" || strings.TrimSpace(lenOut) != "2" {
		t.Fatalf("api --jq length = (%q, stderr=%q, err=%v)", lenOut, stderr, err)
	}
	fieldsContainerOut, stderr, err := runCLI([]string{"api", "GET", "/v1/bots", "--fields", "items,has_more"}, nil)
	if err != nil || stderr != "" || !strings.Contains(fieldsContainerOut, `"bot_1"`) || !strings.Contains(fieldsContainerOut, `"alpha"`) || !strings.Contains(fieldsContainerOut, `"has_more":false`) {
		t.Fatalf("api --fields items,has_more must preserve container elements verbatim: out=%q stderr=%q err=%v", fieldsContainerOut, stderr, err)
	}
	namesOut, stderr, err := runCLI([]string{"api", "GET", "/v1/bots", "--jq", ".items[].name"}, nil)
	if err != nil || stderr != "" || strings.TrimSpace(namesOut) != `["alpha","beta"]` {
		t.Fatalf("api --jq multi-value = (%q, stderr=%q, err=%v)", namesOut, stderr, err)
	}

	// 3b. Non-finite gojq results (NaN / ±Inf) map cleanly to exit code 2 + flat RFC 9457 stderr.
	for _, expr := range []string{"nan", "infinite", "{v: (-infinite)}"} {
		_, nfErr, err := runCLI([]string{"api", "GET", "/v1/bots", "--jq", expr}, nil)
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("api --jq %q: expected exit 2, got err=%v stderr=%q", expr, err, nfErr)
		}
		if prob := decodeProblemDetail(t, nfErr); prob.Code != output.CodeValidationError {
			t.Fatalf("api --jq %q: expected common.validation_error problem, got %+v", expr, prob)
		}
	}

	// 4. Live POST with --input-file, -q, -H, and --idempotency-key.
	bodyPath := filepath.Join(t.TempDir(), "payload.json")
	if err := os.WriteFile(bodyPath, []byte(`{"title":"FromFile"}`), 0o600); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	postOut, postErr, err := runCLI([]string{
		"api", "POST", "/v1/items",
		"-q", "scope=all",
		"-H", "X-Trace-Tag: hybrid-test",
		"--idempotency-key", "idem-api-2",
		"--input-file", bodyPath,
	}, nil)
	if err != nil || postErr != "" || !strings.Contains(postOut, `"witem_1"`) {
		t.Fatalf("api POST --input-file failed: err=%v out=%s stderr=%s", err, postOut, postErr)
	}
	mu.Lock()
	if lastMethod != http.MethodPost || lastPath != "/v1/items" || lastQuery != "scope=all" ||
		lastCustomHeader != "hybrid-test" || lastIdemKey != "idem-api-2" || !strings.Contains(lastBody, `"FromFile"`) {
		t.Fatalf("unexpected server request: method=%s path=%s q=%s hdr=%s idem=%s body=%s",
			lastMethod, lastPath, lastQuery, lastCustomHeader, lastIdemKey, lastBody)
	}
	mu.Unlock()

	// 5. Agent Run calling forbidden /v1/devices maps 403 -> exit 3.
	setupBridgeEnv(t, srv.URL)
	_, errOut, err := runCLI([]string{"api", "GET", "/v1/devices"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
		t.Fatalf("Agent Run api GET /v1/devices: expected exit 3, got err=%v stderr=%q", err, errOut)
	}
}

func TestEventsWatchAndSessionStreamAndSendStream(t *testing.T) {
	var (
		mu             sync.Mutex
		eventsQuery    string
		sessionQuery   string
		sessionLastID  string
		connectedFirst atomic.Bool
		postReceived   = make(chan string, 1)
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, _ := w.(http.Flusher)
		switch r.URL.Path {
		case "/v1/events/stream":
			mu.Lock()
			eventsQuery = r.URL.RawQuery
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprint(w, ":connected\n")
			if r.URL.Query().Get("after") == "999" {
				_, _ = fmt.Fprint(w, "event: resync_required\ndata: {\"event\":\"resync_required\",\"reason\":\"cursor_evicted\",\"latest_seq\":5}\n\n")
				if flusher != nil {
					flusher.Flush()
				}
				return
			}
			_, _ = fmt.Fprint(w, "id: 10\nevent: entity.changed\ndata: {\"seq\":10,\"event\":\"entity.changed\",\"entity\":\"bot\",\"entity_id\":\"bot_1\",\"op\":\"updated\"}\n\n")
			_, _ = fmt.Fprint(w, "id: 11\nevent: entity.changed\ndata: {\"seq\":11,\"event\":\"entity.changed\",\"entity\":\"work_item\",\"entity_id\":\"witem_42\",\"op\":\"created\"}\n\n")
			if flusher != nil {
				flusher.Flush()
			}

		case "/v1/sessions/sess_eof/stream":
			mu.Lock()
			sessionQuery = r.URL.RawQuery
			sessionLastID = r.Header.Get("Last-Event-ID")
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprint(w, ":connected\n")
			_, _ = fmt.Fprint(w, "id: 7\nevent: text.delta\ndata: {\"seq\":7,\"event\":\"text.delta\",\"session_id\":\"sess_eof\",\"payload\":{\"text\":\"hi\"}}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			// Close immediately to simulate slow_consumer unexpected EOF.

		case "/v1/sessions/sess_live/stream":
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprint(w, ":connected\n")
			if flusher != nil {
				flusher.Flush()
			}
			connectedFirst.Store(true)
			// Wait for POST /messages to arrive, then emit text.delta + terminal run.state.
			select {
			case runID := <-postReceived:
				_, _ = fmt.Fprintf(w, "id: 1\nevent: text.delta\ndata: {\"seq\":1,\"event\":\"text.delta\",\"session_id\":\"sess_live\",\"run_id\":%q,\"payload\":{\"text\":\"hello\"}}\n\n", runID)
				_, _ = fmt.Fprintf(w, "id: 2\nevent: run.state\ndata: {\"seq\":2,\"event\":\"run.state\",\"session_id\":\"sess_live\",\"run_id\":%q,\"payload\":{\"status\":\"completed\"}}\n\n", runID)
				if flusher != nil {
					flusher.Flush()
				}
			case <-r.Context().Done():
			}

		case "/v1/sessions/sess_live/messages":
			if !connectedFirst.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":{"code":"ORDER_VIOLATION","message":"POST arrived before SSE :connected"}}`))
				return
			}
			// Emit early event BEFORE returning 202 to verify zero-missed-first-frame buffering!
			postReceived <- "run_stream_1"
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"session_id":"sess_live","disposition":"started","delivery_mode":"auto","input_id":"in_1","run_id":"run_stream_1"}`))

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// 1. Agent Run blocks `events watch` and `session stream` with exit 3 + HOST_TOKEN_REQUIRED.
	setupBridgeEnv(t, srv.URL)
	for _, argv := range [][]string{
		{"events", "watch", "--once"},
		{"events", "watch", "--dry-run"},
		{"session", "stream", "sess_eof"},
		{"session", "stream", "sess_eof", "--dry-run"},
	} {
		_, errOut, err := runCLI(argv, nil)
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
			t.Fatalf("Agent Run %v: expected exit 3, got err=%v stderr=%q", argv, err, errOut)
		}
		if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeAuthHostTokenRequired {
			t.Fatalf("Agent Run %v: expected auth.host_token_required, got %+v", argv, prob)
		}
	}

	// 2. Host `events watch --filter work_item --once`: no client=gui, filters out bot, outputs work_item NDJSON.
	setupHostEnv(t, srv.URL)
	evOut, evErr, err := runCLI([]string{"events", "watch", "--filter", "work_item", "--once", "--timeout", "5"}, nil)
	if err != nil || evErr != "" {
		t.Fatalf("events watch failed: err=%v stderr=%q out=%s", err, evErr, evOut)
	}
	if !strings.Contains(evOut, `"witem_42"`) || strings.Contains(evOut, `"bot_1"`) {
		t.Fatalf("events watch filter mismatch: %s", evOut)
	}
	mu.Lock()
	if strings.Contains(eventsQuery, "client=gui") {
		t.Fatalf("CLI events watch MUST NOT send client=gui: %q", eventsQuery)
	}
	mu.Unlock()

	// 3. `events watch` handles resync_required gracefully and exits 0.
	rsOut, rsErr, err := runCLI([]string{"events", "watch", "--after", "999", "--timeout", "5"}, nil)
	if err != nil || rsErr != "" || !strings.Contains(rsOut, `"resync_required":true`) {
		t.Fatalf("events watch resync_required = (%q, stderr=%q, err=%v)", rsOut, rsErr, err)
	}

	// 4. `session stream` passes ?last_event_id= and Last-Event-ID (never ?after) and reports unexpected EOF with exit 6 + resume hint.
	stOut, stErr, err := runCLI([]string{"session", "stream", "sess_eof", "--after", "5", "--timeout", "5"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitRetryable {
		t.Fatalf("session stream EOF: expected exit 6, got err=%v out=%s stderr=%s", err, stOut, stErr)
	}
	if !strings.Contains(stOut, `"text.delta"`) {
		t.Fatalf("expected received frame before EOF on stdout, got %s", stOut)
	}
	if prob := decodeProblemDetail(t, stErr); prob.Code != output.CodeServiceUnavailable || !prob.Retryable || prob.Details["reason"] != "stream_closed" || !strings.Contains(prob.Hint, "--after 7") {
		t.Fatalf("expected common.service_unavailable (stream_closed) with --after 7 resume hint, got %+v", prob)
	}
	mu.Lock()
	if sessionQuery != "last_event_id=5" || sessionLastID != "5" {
		t.Fatalf("session stream cursor mismatch: query=%q header=%q", sessionQuery, sessionLastID)
	}
	mu.Unlock()

	// 5. `session send --stream` waits for :connected before POST, buffers early frames, and exits 0 on completed.
	sendOut, sendErr, err := runCLI([]string{"session", "send", "sess_live", "--body", "hi", "--stream", "--timeout", "5"}, nil)
	if err != nil || sendErr != "" {
		t.Fatalf("session send --stream failed: err=%v stderr=%q out=%s", err, sendErr, sendOut)
	}
	if !strings.Contains(sendOut, `"text.delta"`) || !strings.Contains(sendOut, `"completed"`) {
		t.Fatalf("session send --stream missing streamed frames:\n%s", sendOut)
	}

	// 6. `session send --stream --dry-run` performs zero network calls.
	dryOut, dryErr, err := runCLI([]string{"session", "send", "sess_live", "--body", "dry", "--stream", "--dry-run"}, nil)
	if err != nil || dryErr != "" || !strings.Contains(dryOut, `"dry_run":true`) {
		t.Fatalf("session send --stream --dry-run failed: err=%v out=%s stderr=%s", err, dryOut, dryErr)
	}
}

func TestOpenCommandValidationDryRunAndGuidance(t *testing.T) {
	var (
		mu      sync.Mutex
		lastReq map[string]any
		hits    atomic.Int32
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method == http.MethodPost && r.URL.Path == "/v1/workbench/focus" {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			lastReq = body
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"request_id":"nav_1","target_type":"work_item","target_id":"witem_1","focus":false,"delivered_to_gui":false,"ack_status":"no_gui_connected"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	setupHostEnv(t, srv.URL)

	// 1. Invalid inputs rejected locally with exit 2 and ZERO network calls.
	badOpen := [][]string{
		{"open", "url", "javascript:alert(1)"},
		{"open", "url", "data:text/html,<h1>x</h1>"},
		{"open", "url", "/etc/passwd"},
		{"open", "file", "../etc/passwd"},
		{"open", "file", "foo.go:10", "--line", "20"},
		{"open", "item", "../witem_1"},
		{"open", "bot", "alpha", "--tab", "invalid"},
	}
	for _, argv := range badOpen {
		_, errOut, err := runCLI(argv, nil)
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("%v: expected exit 2, got err=%v stderr=%q", argv, err, errOut)
		}
	}

	// 3. --dry-run across open subcommands -> zero network calls.
	for _, argv := range [][]string{
		{"open", "file", "src/app.go:18", "--worktree", "wt_1", "--dry-run"},
		{"open", "url", "https://example.com", "--dry-run"},
		{"open", "session", "sess_1", "--dry-run"},
		{"open", "item", "witem_1", "--dry-run"},
		{"open", "diff", "src/app.go", "--worktree", "wt_1", "--dry-run"},
		{"open", "bot", "developer", "--tab", "items", "--dry-run"},
		{"open", "terminal", "term_1", "--dry-run"},
	} {
		out, errOut, err := runCLI(argv, nil)
		if err != nil || errOut != "" || !strings.Contains(out, `"dry_run":true`) || !strings.Contains(out, `"/v1/workbench/focus"`) {
			t.Fatalf("%v failed: err=%v out=%s stderr=%s", argv, err, out, errOut)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 network calls for invalid open inputs and --dry-run, got %d", hits.Load())
	}

	// 4. Live call when no GUI connected -> exit 0 + guidance.
	out, stderr, err := runCLI([]string{"open", "item", "witem_1"}, nil)
	if err != nil || stderr != "" {
		t.Fatalf("open item failed: err=%v stderr=%q out=%s", err, stderr, out)
	}
	if !strings.Contains(out, `"ack_status":"no_gui_connected"`) || !strings.Contains(out, `"delivered_to_gui":false`) || !strings.Contains(out, `"guidance":`) {
		t.Fatalf("unexpected open item output: %s", out)
	}
	mu.Lock()
	if lastReq["target_type"] != "work_item" || lastReq["target_id"] != "witem_1" {
		t.Fatalf("unexpected focus request payload: %+v", lastReq)
	}
	mu.Unlock()

	// 5. Agent Run passing --focus gets explicit guidance that server enforced focus=false.
	setupBridgeEnv(t, srv.URL)
	agentOut, agentErr, err := runCLI([]string{"open", "item", "witem_1", "--focus"}, nil)
	if err != nil || agentErr != "" {
		t.Fatalf("Agent Run open item --focus failed: err=%v stderr=%q out=%s", err, agentErr, agentOut)
	}
	if !strings.Contains(agentOut, "focus=false") {
		t.Fatalf("expected focus=false guidance for Agent Run, got %s", agentOut)
	}
}
