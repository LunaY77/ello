package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestSessionListAndItemsShowSourceCLI(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []recordedRequest
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, recordedRequest{
			Method:  r.Method,
			Path:    r.URL.Path,
			Query:   r.URL.RawQuery,
			Headers: r.Header.Clone(),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/bots":
			_, _ = w.Write([]byte(`{"items":[{"id":"bot_dev","name":"developer","role":"Dev"},{"id":"bot_lead","name":"lead","role":"Lead"}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sessions":
			_, _ = w.Write([]byte(`{"items":[{"id":"sess_01","session_kind":"delegation","bot_id":"bot_dev","bot_name":"developer","harness_id":"claude","title":"Upgrade contracts","unread_count":2,"last_message_preview":"All tests passing","origin_bot_id":"bot_lead","origin_bot_name":"lead","revision":1,"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T00:01:00Z"}],"has_more":false,"total":1}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/items/witem_src_1":
			_, _ = w.Write([]byte(`{"id":"witem_src_1","owner_bot_id":"bot_dev","owner_bot_name":"developer","title":"Desktop v2 contracts","status":"needs_you","priority":"p1","revision":2,"waiting_since":"2026-12-22T01:00:00Z","source":{"session_id":"sess_01","node_id":"node_42","seq":12,"run_id":"run_7","reachable":true},"comments":[{"id":"wicmt_1","item_id":"witem_src_1","author_kind":"bot","kind":"comment","body":"note","source":{"session_id":"sess_01","node_id":"node_43","seq":13,"reachable":true},"created_at":"2026-12-22T01:05:00Z"}],"links":[],"depends_on":[],"blocked_by_item_ids":[],"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T01:05:00Z"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/items/witem_src_1":
			_, _ = w.Write([]byte(`{"id":"witem_src_1","owner_bot_id":"bot_dev","owner_bot_name":"developer","title":"Desktop v2 contracts","status":"needs_you","priority":"p1","revision":2,"waiting_since":"2026-12-22T01:00:00Z","source":{"session_id":"sess_01","node_id":"node_42","seq":12,"run_id":"run_7","reachable":true},"comments":[],"links":[],"depends_on":[],"blocked_by_item_ids":[],"created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T01:05:00Z"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"NOT_FOUND","message":"unhandled path"}}`))
		}
	}))
	defer srv.Close()

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("ELLO_HOME", filepath.Join(tmpHome, ".ello"))
	t.Setenv("ELLO_URL", srv.URL)
	t.Setenv("ELLO_TOKEN", "pub-token-1")
	t.Setenv("ELLO_INTERNAL_URL", "")
	t.Setenv("ELLO_INTERNAL_TOKEN", "")

	// 1. `ello session list` with --bot name, --from name, --live, --q, --include-archived, --limit, --cursor, --json.
	out, stderr, err := runCLI([]string{
		"session", "list",
		"--bot", "developer",
		"--from", "lead",
		"--live",
		"--q", "contracts",
		"--include-archived",
		"--limit", "10",
		"--cursor", "cur_1",
		"--json",
	}, nil)
	if err != nil {
		t.Fatalf("ello session list --live --json failed: %v (stderr=%s)", err, stderr)
	}
	parsed := assertJSONHasOKTrue(t, out)
	if parsed["total"] != float64(1) {
		t.Fatalf("expected total=1 in JSON output, got %v", parsed["total"])
	}

	mu.Lock()
	lastReq := requests[len(requests)-1]
	mu.Unlock()
	if lastReq.Path != "/v1/sessions" {
		t.Fatalf("expected /v1/sessions, got %s", lastReq.Path)
	}
	for _, wantPart := range []string{
		"bot_id=bot_dev",
		"origin_bot_id=bot_lead",
		"live=true",
		"q=contracts",
		"include_archived=true",
		"limit=10",
		"cursor=cur_1",
	} {
		if !strings.Contains(lastReq.Query, wantPart) {
			t.Fatalf("expected query %q to contain %q", lastReq.Query, wantPart)
		}
	}

	// 2. Alias `ello sessions list --live=false --text` sends live=false and renders table columns.
	txtOut, stderr, err := runCLI([]string{"sessions", "list", "--bot", "bot_dev", "--live=false", "--text"}, nil)
	if err != nil {
		t.Fatalf("ello sessions list --live=false --text failed: %v (stderr=%s)", err, stderr)
	}
	mu.Lock()
	lastReq = requests[len(requests)-1]
	mu.Unlock()
	if !strings.Contains(lastReq.Query, "live=false") {
		t.Fatalf("expected live=false in query, got %q", lastReq.Query)
	}
	for _, wantCol := range []string{"ORIGIN", "PREVIEW", "lead", "All tests passing"} {
		if !strings.Contains(txtOut, wantCol) {
			t.Fatalf("expected --text output to contain %q, got:\n%s", wantCol, txtOut)
		}
	}

	// 3. Omitting --live omits the `live` query param entirely.
	if _, stderr, err := runCLI([]string{"session", "list", "--json"}, nil); err != nil {
		t.Fatalf("ello session list (no --live) failed: %v (stderr=%s)", err, stderr)
	}
	mu.Lock()
	lastReq = requests[len(requests)-1]
	mu.Unlock()
	if strings.Contains(lastReq.Query, "live=") {
		t.Fatalf("expected live query param omitted when --live not passed, got %q", lastReq.Query)
	}

	// 4. `ello items show` --json includes source & waiting_since, and --text renders SOURCE & WAITING_SINCE.
	showJSON, stderr, err := runCLI([]string{"items", "show", "witem_src_1", "--json"}, nil)
	if err != nil {
		t.Fatalf("ello items show --json failed: %v (stderr=%s)", err, stderr)
	}
	var itemResp map[string]any
	if uErr := json.Unmarshal([]byte(showJSON), &itemResp); uErr != nil {
		t.Fatalf("unmarshal items show json: %v", uErr)
	}
	if itemResp["waiting_since"] != "2026-12-22T01:00:00Z" {
		t.Fatalf("expected waiting_since in items show JSON, got %v", itemResp["waiting_since"])
	}
	srcObj, ok := itemResp["source"].(map[string]any)
	if !ok || srcObj["session_id"] != "sess_01" || srcObj["node_id"] != "node_42" || srcObj["reachable"] != true {
		t.Fatalf("expected hydrated source in items show JSON, got %v", itemResp["source"])
	}

	showText, stderr, err := runCLI([]string{"items", "show", "witem_src_1", "--text"}, nil)
	if err != nil {
		t.Fatalf("ello items show --text failed: %v (stderr=%s)", err, stderr)
	}
	for _, want := range []string{"WAITING_SINCE", "2026-12-22T01:00:00Z", "SOURCE", "sess_01#node_42 (seq=12, reachable=true, run=run_7)"} {
		if !strings.Contains(showText, want) {
			t.Fatalf("expected items show --text to include %q, got:\n%s", want, showText)
		}
	}

	// 5. Bridge mode `ello items show --text` also renders SOURCE & WAITING_SINCE.
	t.Setenv("ELLO_INTERNAL_URL", srv.URL)
	t.Setenv("ELLO_INTERNAL_TOKEN", "run-tok-1")
	bridgeText, stderr, err := runCLI([]string{"items", "show", "witem_src_1", "--text"}, nil)
	if err != nil {
		t.Fatalf("bridge items show --text failed: %v (stderr=%s)", err, stderr)
	}
	if !strings.Contains(bridgeText, "sess_01#node_42 (seq=12, reachable=true, run=run_7)") {
		t.Fatalf("expected bridge items show --text to render SOURCE, got:\n%s", bridgeText)
	}
}
