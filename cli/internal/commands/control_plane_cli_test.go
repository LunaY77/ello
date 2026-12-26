package commands

import (
	"encoding/base64"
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

func assertJSONHasOKTrue(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("expected valid JSON output, got err=%v raw=%q", err, raw)
	}
	okVal, exists := m["ok"]
	if !exists || okVal != true {
		t.Fatalf("expected top-level ok=true in JSON output, got %q", raw)
	}
	return m
}

func TestControlPlaneCLICommandsAndGuardrails(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []recordedRequest
	)
	attBytes := []byte("downloaded-attachment-bytes")
	attB64 := base64.StdEncoding.EncodeToString(attBytes)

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
		case r.Method == http.MethodGet && r.URL.Path == "/v1/github/pr":
			_, _ = w.Write([]byte(`{"ok":true,"host":"github.enterprise.local","repo":"LunaY77/ello","number":42,"title":"PR 42","state":"OPEN","url":"https://github.enterprise.local/LunaY77/ello/pull/42"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/connectors/audit-logs":
			_, _ = w.Write([]byte(`{"items":[{"id":"aud_1","connector_kind":"github","bot_id":"bot_100","bot_name":"developer","operation":"pr","target_ref":"LunaY77/ello#42","outcome":"denied","created_at":"2026-12-21T00:00:00Z"}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/connectors/github/policy":
			_, _ = w.Write([]byte(`{"mode":"all","allowed_bot_ids":[],"connector_id":"conn_gh"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/v1/connectors/github/policy":
			_, _ = w.Write([]byte(`{"mode":"allowlist","allowed_bot_ids":["bot_1"],"connector_id":"conn_gh"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/bots/bot_100/soul":
			_, _ = w.Write([]byte(`{"bot_id":"bot_100","bot_name":"developer","content":"# Dev\n","sha256":"abc123","revision":"1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/bots/bot_target/soul":
			_, _ = w.Write([]byte(`{"bot_id":"bot_target","bot_name":"helper","content":"# Helper\n","sha256":"def456","revision":"2"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/bots/soul/propose":
			_, _ = w.Write([]byte(`{"ok":true,"inbox_item_id":"inb_soul_1","status":"approved","approved":true,"bot_id":"bot_100","bot_name":"developer","unified_diff":"--- a\n+++ b\n","added_lines":1,"removed_lines":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/bots/offers":
			_, _ = w.Write([]byte(`{"ok":true,"items":[{"offer_id":"offer_1","session_id":"sess_100","proposer_bot_id":"bot_100","status":"pending","proposal":{"name":"qa","role":"QA"},"offered_at":"2026-12-21T00:00:00Z"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/bots/offers/offer_1/cancel":
			_, _ = w.Write([]byte(`{"offer_id":"offer_1","session_id":"sess_100","proposer_bot_id":"bot_100","status":"cancelled"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/bots/offer":
			_, _ = w.Write([]byte(`{"offer_id":"offer_2","session_id":"sess_100","proposer_bot_id":"bot_100","status":"pending","proposal":{"name":"qa2","role":"QA"},"offered_at":"2026-12-21T00:00:00Z"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/bots":
			if r.URL.Query().Get("cursor") == "cur_page_2" {
				_, _ = w.Write([]byte(`{"items":[{"id":"bot_01DISP","name":"bot_disposable","role":"Temp"}],"has_more":false}`))
			} else {
				_, _ = w.Write([]byte(`{"items":[{"id":"bot_target","name":"helper","role":"Helper"}],"next_cursor":"cur_page_2","has_more":true}`))
			}
		case r.Method == http.MethodDelete && (r.URL.Path == "/v1/bots/bot_target" || r.URL.Path == "/v1/bots/bot_01DISP"):
			_, _ = w.Write([]byte(`{"bot_id":"` + strings.TrimPrefix(r.URL.Path, "/v1/bots/") + `","mode":"archive","bot_archived":true,"hard_deleted":false}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/items/witem_1/comments":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"wicmt_1","item_id":"witem_1","body":"comment body","created_at":"2026-12-21T00:00:00Z"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/items/witem_1":
			_, _ = w.Write([]byte(`{"id":"witem_1","title":"Task","status":"in_progress","priority":"p1","revision":2,"comments":[{"id":"wicmt_1","body":"comment body"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/items/witem_1/attachments/att_1":
			_, _ = w.Write([]byte(`{"ok":true,"item_id":"witem_1","attachment_id":"att_1","filename":"notes.txt","content_type":"text/plain","size_bytes":27,"data_base64":"` + attB64 + `"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/items/witem_1/share/bot_2":
			_, _ = w.Write([]byte(`{"ok":true,"item_id":"witem_1","bot_id":"bot_2","unshared":true}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/items/witem_1":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/bots/bot_100/memory":
			_, _ = w.Write([]byte(`{"bot_id":"bot_100","items":[{"name":"notes","revision":"2","description":"Notes","type":"note"}],"has_more":false}`))
		case r.Method == http.MethodPut && r.URL.Path == "/v1/bots/bot_100/memory/notes":
			_, _ = w.Write([]byte(`{"name":"notes","revision":"3","updated_at":"2026-12-21T00:00:00Z","body":"ok"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/bots/bot_100/memory/notes":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/ask/inb_1/cancel":
			_, _ = w.Write([]byte(`{"ok":true,"inbox_item_id":"inb_1","state":"ignored","reason":"done"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/ask":
			_, _ = w.Write([]byte(`{"items":[{"inbox_item_id":"inb_1","state":"pending","question":"Q","created_at":"2026-12-21T00:00:00Z"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects":
			_, _ = w.Write([]byte(`{"items":[{"id":"proj_internal_1","name":"ello","root_path":"/tmp/ello"}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects/proj_internal_1/worktrees":
			_, _ = w.Write([]byte(`{"items":[{"id":"wt_1","project_id":"proj_internal_1","branch":"dev","path":"/tmp/ello","is_primary":true}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"NOT_FOUND","message":"unhandled mock path: ` + r.Method + " " + r.URL.Path + `"}}`))
		}
	}))
	defer srv.Close()

	// Scoped Agent Run (NO public token).
	setupBridgeEnv(t, srv.URL)
	t.Setenv("ELLO_PROJECT_ID", "")

	// 1. GitHub pr-view & audit over /v1/.
	out, stderr, err := runCLI([]string{"github", "pr-view", "LunaY77/ello#42", "--host", "github.enterprise.local"}, nil)
	if err != nil {
		t.Fatalf("github pr-view failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"github", "audit", "--outcome", "denied", "--limit", "10"}, nil)
	if err != nil {
		t.Fatalf("github audit failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	// Host-only commands reject scoped Agent runs with exit 3 HOST_TOKEN_REQUIRED.
	for _, hostCmd := range [][]string{{"github", "policy", "show"}, {"bot", "delete", "helper", "--yes"}} {
		_, errOut, err := runCLI(hostCmd, nil)
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
			t.Fatalf("%v in Agent Run: want exit 3, got err=%v stderr=%s", hostCmd, err, errOut)
		}
		if env := decodeErrorEnvelope(t, errOut); env.Error.Code != "HOST_TOKEN_REQUIRED" {
			t.Fatalf("%v in Agent Run: want HOST_TOKEN_REQUIRED, got %+v", hostCmd, env)
		}
	}

	// 2. Bot soul show (unified /v1/bots/:id/soul) & propose-edit (bridge).
	out, stderr, err = runCLI([]string{"bot", "soul", "show"}, nil)
	if err != nil {
		t.Fatalf("bot soul show failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	soulFile := filepath.Join(t.TempDir(), "soul.md")
	_ = os.WriteFile(soulFile, []byte("# Updated Dev\n"), 0o600)
	out, stderr, err = runCLI([]string{"bot", "soul", "propose-edit", "--content-file", soulFile, "--reason", "Update soul", "--wait"}, nil)
	if err != nil {
		t.Fatalf("bot soul propose-edit failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	// 3. Bot offer create + unified approvals list/cancel.
	out, stderr, err = runCLI([]string{"bot", "create", "--offer", "--name", "qa2", "--role", "QA"}, nil)
	if err != nil {
		t.Fatalf("bot create --offer failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)
	if !strings.Contains(out, `"offer_id":"offer_2"`) {
		t.Fatalf("expected offer_id in CLI offer output, got:\n%s", out)
	}

	out, stderr, err = runCLI([]string{"approvals", "list", "--kind", "bot_offer"}, nil)
	if err != nil || !strings.Contains(out, `"offer_1"`) {
		t.Fatalf("approvals list --kind bot_offer failed: %v (stderr=%s out=%s)", err, stderr, out)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"approvals", "cancel", "offer_1", "--reason", "cancel"}, nil)
	if err != nil {
		t.Fatalf("approvals cancel offer_1 failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	// 4. WorkItems over unified /v1/items*.
	commentFile := filepath.Join(t.TempDir(), "comment.md")
	_ = os.WriteFile(commentFile, []byte("comment from file"), 0o600)
	out, stderr, err = runCLI([]string{"items", "comment", "witem_1", "--body-file", commentFile}, nil)
	if err != nil {
		t.Fatalf("items comment failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"items", "progress", "witem_1", "--percent", "60", "--note", "halfway"}, nil)
	if err != nil {
		t.Fatalf("items progress failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	if _, _, err := runCLI([]string{"items", "update", "witem_1", "--title", ""}, nil); err == nil {
		t.Fatal("expected items update --title '' to fail validation")
	}

	outFile := filepath.Join(t.TempDir(), "downloaded.txt")
	out, stderr, err = runCLI([]string{"items", "attachment", "get", "/v1/items/witem_1/attachments/att_1", "--out", outFile}, nil)
	if err != nil {
		t.Fatalf("items attachment get failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)
	if gotBytes, rErr := os.ReadFile(outFile); rErr != nil || string(gotBytes) != string(attBytes) {
		t.Fatalf("downloaded attachment content mismatch: got %q err=%v", string(gotBytes), rErr)
	}
	if _, _, err := runCLI([]string{"items", "attachment", "get", "witem_1", "att_1", "--out", "../escape.txt"}, nil); err == nil {
		t.Fatal("expected path traversal --out ../escape.txt to be rejected")
	}

	out, stderr, err = runCLI([]string{"items", "unshare", "witem_1", "--with", "bot_2"}, nil)
	if err != nil {
		t.Fatalf("items unshare failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"items", "delete", "witem_1"}, nil)
	if err != nil {
		t.Fatalf("items delete failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	// 5. Memory over unified /v1/bots/:id/memory*.
	out, stderr, err = runCLI([]string{"memory", "list", "--scope", "bot"}, nil)
	if err != nil {
		t.Fatalf("memory list failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	memFile := filepath.Join(t.TempDir(), "mem.md")
	_ = os.WriteFile(memFile, []byte("from-file"), 0o600)
	out, stderr, err = runCLI([]string{"memory", "write", "--topic", "notes", "--content-file", memFile}, nil)
	if err != nil {
		t.Fatalf("memory write --content-file failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"memory", "write", "--topic", "notes", "--stdin"}, strings.NewReader("from-stdin"))
	if err != nil {
		t.Fatalf("memory write --stdin failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"memory", "delete", "notes", "--scope", "bot"}, nil)
	if err != nil {
		t.Fatalf("memory delete failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	// 6. Ask validation + unified approvals cancel/list for choice_ask.
	if _, _, err := runCLI([]string{"ask", "--question", "Q", "--option", "Single"}, nil); err == nil {
		t.Fatal("expected single --option to fail validation")
	}
	if _, _, err := runCLI([]string{"ask", "--question", "Q", "--option", "Dup", "--option", "dup"}, nil); err == nil {
		t.Fatal("expected duplicate --option to fail validation")
	}
	out, stderr, err = runCLI([]string{"approvals", "cancel", "inb_1", "--reason", "done"}, nil)
	if err != nil {
		t.Fatalf("approvals cancel inb_1 failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"approvals", "list", "--kind", "choice_ask", "--state", "all"}, nil)
	if err != nil {
		t.Fatalf("approvals list --kind choice_ask failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	// 7. Worktree list auto-resolves sole project via GET /v1/projects.
	out, stderr, err = runCLI([]string{"worktree", "list"}, nil)
	if err != nil {
		t.Fatalf("worktree list via /v1/projects failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	// 8. Standalone Host mode: github policy, bot soul show --bot, bot delete --yes across paginated bots.
	setupHostEnv(t, srv.URL)
	t.Setenv("ELLO_TOKEN", "admin-tok")

	out, stderr, err = runCLI([]string{"github", "policy", "show"}, nil)
	if err != nil {
		t.Fatalf("github policy show (host) failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"github", "policy", "set", "--mode", "allowlist", "--allow-bot", "bot_1"}, nil)
	if err != nil {
		t.Fatalf("github policy set (host) failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"bot", "soul", "show", "--bot", "helper"}, nil)
	if err != nil || !strings.Contains(out, `"bot_id":"bot_target"`) {
		t.Fatalf("standalone bot soul show --bot helper failed: err=%v stderr=%s out=%s", err, stderr, out)
	}

	out, stderr, err = runCLI([]string{"bot", "delete", "helper", "--yes"}, nil)
	if err != nil {
		t.Fatalf("bot delete (host) failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"bot", "delete", "bot_disposable", "--yes"}, nil)
	if err != nil {
		t.Fatalf("bot delete bot_disposable (host) failed: %v (stderr=%s)", err, stderr)
	}
	if delDisp := assertJSONHasOKTrue(t, out); delDisp["bot_id"] != "bot_01DISP" {
		t.Fatalf("expected bot_disposable to resolve to bot_01DISP, got %+v", delDisp)
	}

	out, stderr, err = runCLI([]string{"bot", "delete", "bot_01DISP", "--yes"}, nil)
	if err != nil {
		t.Fatalf("bot delete by exact ID failed: %v (stderr=%s)", err, stderr)
	}
	if delByID := assertJSONHasOKTrue(t, out); delByID["bot_id"] != "bot_01DISP" {
		t.Fatalf("expected exact ID bot_01DISP, got %+v", delByID)
	}
	_ = requests
}
