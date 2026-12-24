package commands

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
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
		patchHit int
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
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/github/pr":
			_, _ = w.Write([]byte(`{"ok":true,"host":"github.enterprise.local","repo":"LunaY77/ello","number":42,"title":"PR 42","state":"OPEN","url":"https://github.enterprise.local/LunaY77/ello/pull/42"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/github/audit":
			_, _ = w.Write([]byte(`{"ok":true,"items":[{"id":"aud_1","connector_kind":"github","bot_id":"bot_1","bot_name":"developer","operation":"pr","target_ref":"LunaY77/ello#42","outcome":"denied","created_at":"2026-12-21T00:00:00Z"}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/connectors/github/policy":
			_, _ = w.Write([]byte(`{"mode":"all","allowed_bot_ids":[],"connector_id":"conn_gh"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/v1/connectors/github/policy":
			_, _ = w.Write([]byte(`{"mode":"allowlist","allowed_bot_ids":["bot_1"],"connector_id":"conn_gh"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/bots/soul":
			_, _ = w.Write([]byte(`{"ok":true,"bot_id":"bot_1","bot_name":"developer","content":"# Dev\n","sha256":"abc123","revision":"1"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/bots/soul/propose":
			_, _ = w.Write([]byte(`{"ok":true,"inbox_item_id":"inb_soul_1","status":"approved","approved":true,"bot_id":"bot_1","bot_name":"developer","base_revision":"1","unified_diff":"--- a\n+++ b\n","added_lines":1,"removed_lines":0}`))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/bots/soul/proposals/inb_soul_1/cancel":
			_, _ = w.Write([]byte(`{"ok":true,"inbox_item_id":"inb_soul_1","state":"cancelled","reason":"withdrawn"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/bots/offers":
			_, _ = w.Write([]byte(`{"ok":true,"items":[{"offer_id":"off_1","session_id":"sess_1","proposer_bot_id":"bot_1","status":"pending","proposal":{"name":"qa","role":"QA"},"offered_at":"2026-12-21T00:00:00Z"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/bots/offers/off_1/cancel":
			_, _ = w.Write([]byte(`{"offer_id":"off_1","session_id":"sess_1","proposer_bot_id":"bot_1","status":"cancelled"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/bots/offer":
			_, _ = w.Write([]byte(`{"offer_id":"off_2","session_id":"sess_1","proposer_bot_id":"bot_1","status":"pending","proposal":{"name":"qa2","role":"QA"},"offered_at":"2026-12-21T00:00:00Z"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/bots":
			if r.URL.Query().Get("cursor") == "cur_page_2" {
				_, _ = w.Write([]byte(`{"items":[{"id":"bot_01DISP","name":"bot_disposable","role":"Temp"}],"has_more":false}`))
			} else {
				_, _ = w.Write([]byte(`{"items":[{"id":"bot_target","name":"helper","role":"Helper"}],"next_cursor":"cur_page_2","has_more":true}`))
			}
		case r.Method == http.MethodDelete && (r.URL.Path == "/v1/bots/bot_target" || r.URL.Path == "/v1/bots/bot_01DISP"):
			_, _ = w.Write([]byte(`{"bot_id":"` + strings.TrimPrefix(r.URL.Path, "/v1/bots/") + `","mode":"archive","bot_archived":true,"hard_deleted":false}`))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/items/witem_1/comments":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"wicmt_1","work_item_id":"witem_1","body":"comment body","created_at":"2026-12-21T00:00:00Z"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/items/witem_1":
			_, _ = w.Write([]byte(`{"id":"witem_1","title":"Task","status":"in_progress","priority":"p1","revision":2,"comments":[{"id":"wicmt_1","body":"comment body"}]}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/internal/v1/items/witem_1":
			mu.Lock()
			patchHit++
			hit := patchHit
			mu.Unlock()
			if hit == 1 && strings.Contains(string(raw), `"expected_revision"`) {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"REVISION_CONFLICT","message":"stale"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"witem_1","title":"Updated","status":"in_progress","priority":"p1","revision":3}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/items/witem_1/attachments/att_1":
			_, _ = w.Write([]byte(`{"ok":true,"item_id":"witem_1","attachment_id":"att_1","filename":"notes.txt","content_type":"text/plain","size_bytes":27,"data_base64":"` + attB64 + `"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/internal/v1/items/witem_1/share/bot_2":
			_, _ = w.Write([]byte(`{"ok":true,"item_id":"witem_1","bot_id":"bot_2","unshared":true}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/internal/v1/items/witem_1":
			_, _ = w.Write([]byte(`{"ok":true,"item_id":"witem_1","deleted":true}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/memory":
			_, _ = w.Write([]byte(`{"ok":true,"scope":"bot","items":[{"topic":"notes","revision":"2","description":"Notes","type":"note","scope":"bot"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/memory/write":
			_, _ = w.Write([]byte(`{"ok":true,"topic":"notes","scope":"bot","revision":"3","updated_at":"2026-12-21T00:00:00Z"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/memory/delete":
			_, _ = w.Write([]byte(`{"ok":true,"scope":"bot","topic":"notes","deleted":true}`))
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/ask/inb_1/cancel":
			_, _ = w.Write([]byte(`{"ok":true,"inbox_item_id":"inb_1","state":"cancelled","reason":"done"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/ask":
			_, _ = w.Write([]byte(`{"items":[{"inbox_item_id":"inb_1","state":"cancelled","question":"Q","multi_select":true,"options":["Alpha","Beta"],"option_details":[{"id":"opt_1","label":"Alpha","description":"Fast path","recommended":true},{"id":"opt_2","label":"Beta","description":"Safe path","recommended":false}],"created_at":"2026-12-21T00:00:00Z"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/projects":
			_, _ = w.Write([]byte(`{"ok":true,"items":[{"id":"proj_internal_1","name":"ello","root_path":"/tmp/ello","access_role":"member"}],"has_more":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/worktree":
			_, _ = w.Write([]byte(`{"ok":true,"items":[{"id":"wt_1","project_id":"proj_internal_1","branch":"dev","path":"/tmp/ello","is_main":true}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"NOT_FOUND","message":"unhandled mock path: ` + r.Method + " " + r.URL.Path + `"}}`))
		}
	}))
	defer srv.Close()

	// Scoped internal Agent run (NO public ELLO_TOKEN).
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("ELLO_HOME", filepath.Join(tmpHome, ".ello"))
	t.Setenv("ELLO_URL", "")
	t.Setenv("ELLO_TOKEN", "")
	t.Setenv("ELLO_INTERNAL_URL", srv.URL)
	t.Setenv("ELLO_INTERNAL_TOKEN", "run-tok-1")

	// 1. GitHub pr-view shorthand + --host & audit.
	out, stderr, err := runCLI([]string{"github", "pr-view", "LunaY77/ello#42", "--host", "github.enterprise.local", "--json"}, nil)
	if err != nil {
		t.Fatalf("github pr-view failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"github", "audit", "--outcome", "denied", "--limit", "10", "--json"}, nil)
	if err != nil {
		t.Fatalf("github audit failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	// Host-only commands must reject scoped Agent runs without public token.
	if _, _, err := runCLI([]string{"github", "policy", "show", "--json"}, nil); err == nil {
		t.Fatal("expected github policy show to reject scoped internal agent run")
	}
	if _, _, err := runCLI([]string{"bot", "delete", "helper", "--yes", "--json"}, nil); err == nil {
		t.Fatal("expected bot delete to reject scoped internal agent run")
	}

	// 2. Bot soul show & propose-edit --content-file --wait.
	out, stderr, err = runCLI([]string{"bot", "soul", "show", "--json"}, nil)
	if err != nil {
		t.Fatalf("bot soul show failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	soulFile := filepath.Join(t.TempDir(), "soul.md")
	if err := os.WriteFile(soulFile, []byte("# Updated Dev\n"), 0o600); err != nil {
		t.Fatalf("write soul file: %v", err)
	}
	out, stderr, err = runCLI([]string{"bot", "soul", "propose-edit", "--content-file", soulFile, "--reason", "Update soul", "--expected-revision", "1", "--wait", "--json"}, nil)
	if err != nil {
		t.Fatalf("bot soul propose-edit failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"bot", "soul", "cancel", "inb_soul_1", "--reason", "withdrawn", "--json"}, nil)
	if err != nil {
		t.Fatalf("bot soul cancel failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)
	if !strings.Contains(out, `"cancelled"`) {
		t.Fatalf("expected cancelled state in bot soul cancel output, got:\n%s", out)
	}

	// 3. Bot offer create, list, cancel.
	out, stderr, err = runCLI([]string{"bot", "create", "--offer", "--name", "qa2", "--role", "QA", "--json"}, nil)
	if err != nil {
		t.Fatalf("bot create --offer failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)
	if !strings.Contains(out, `"offer_id": "off_2"`) && !strings.Contains(out, `"offer_id":"off_2"`) {
		t.Fatalf("expected offer_id in CLI offer output, got:\n%s", out)
	}

	out, stderr, err = runCLI([]string{"bot", "offer", "list", "--json"}, nil)
	if err != nil {
		t.Fatalf("bot offer list failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"bot", "offer", "cancel", "off_1", "--reason", "cancel", "--json"}, nil)
	if err != nil {
		t.Fatalf("bot offer cancel failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	// 4. WorkItems: comment --body-file, progress, update auto-retry on 409, empty title reject, attachment get (+ path traversal guard), unshare, delete.
	commentFile := filepath.Join(t.TempDir(), "comment.md")
	_ = os.WriteFile(commentFile, []byte("comment from file"), 0o600)
	out, stderr, err = runCLI([]string{"items", "comment", "witem_1", "--body-file", commentFile, "--json"}, nil)
	if err != nil {
		t.Fatalf("items comment failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"items", "progress", "witem_1", "--percent", "60", "--note", "halfway", "--json"}, nil)
	if err != nil {
		t.Fatalf("items progress failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	if _, _, err := runCLI([]string{"items", "update", "witem_1", "--title", "", "--json"}, nil); err == nil {
		t.Fatal("expected items update --title '' to fail validation")
	}

	// Attachment download to clean file succeeds; path-traversal --out is rejected.
	outFile := filepath.Join(t.TempDir(), "downloaded.txt")
	out, stderr, err = runCLI([]string{"items", "attachment", "get", "/v1/items/witem_1/attachments/att_1", "--out", outFile, "--json"}, nil)
	if err != nil {
		t.Fatalf("items attachment get failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)
	gotBytes, err := os.ReadFile(outFile)
	if err != nil || string(gotBytes) != string(attBytes) {
		t.Fatalf("downloaded attachment content mismatch: got %q err=%v", string(gotBytes), err)
	}
	if _, _, err := runCLI([]string{"items", "attachment", "get", "witem_1", "att_1", "--out", "../escape.txt", "--json"}, nil); err == nil {
		t.Fatal("expected path traversal --out ../escape.txt to be rejected")
	}

	out, stderr, err = runCLI([]string{"items", "unshare", "witem_1", "--with", "bot_2", "--json"}, nil)
	if err != nil {
		t.Fatalf("items unshare failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"items", "delete", "witem_1", "--json"}, nil)
	if err != nil {
		t.Fatalf("items delete failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	// 5. Memory: list, write --content-file & --stdin, delete.
	out, stderr, err = runCLI([]string{"memory", "list", "--scope", "bot", "--json"}, nil)
	if err != nil {
		t.Fatalf("memory list failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	memFile := filepath.Join(t.TempDir(), "mem.md")
	_ = os.WriteFile(memFile, []byte("from-file"), 0o600)
	out, stderr, err = runCLI([]string{"memory", "write", "--topic", "notes", "--content-file", memFile, "--json"}, nil)
	if err != nil {
		t.Fatalf("memory write --content-file failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"memory", "write", "--topic", "notes", "--stdin", "--json"}, strings.NewReader("from-stdin"))
	if err != nil {
		t.Fatalf("memory write --stdin failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"memory", "delete", "notes", "--scope", "bot", "--json"}, nil)
	if err != nil {
		t.Fatalf("memory delete failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	// 6. Ask: cancel (state=cancelled), list --state cancelled (preserving multi_select & option_details), option count / duplicate checks.
	if _, _, err := runCLI([]string{"ask", "--question", "Q", "--option", "Single"}, nil); err == nil {
		t.Fatal("expected single --option to fail validation")
	}
	if _, _, err := runCLI([]string{"ask", "--question", "Q", "--option", "Dup", "--option", "dup"}, nil); err == nil {
		t.Fatal("expected duplicate --option to fail validation")
	}
	out, stderr, err = runCLI([]string{"ask", "cancel", "inb_1", "--reason", "done", "--json"}, nil)
	if err != nil {
		t.Fatalf("ask cancel failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)
	if !strings.Contains(out, `"cancelled"`) {
		t.Fatalf("expected cancelled state in ask cancel output, got:\n%s", out)
	}

	out, stderr, err = runCLI([]string{"ask", "list", "--state", "cancelled", "--json"}, nil)
	if err != nil {
		t.Fatalf("ask list --state cancelled failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)
	if !strings.Contains(out, `"multi_select": true`) && !strings.Contains(out, `"multi_select":true`) {
		t.Fatalf("expected multi_select in ask list output, got:\n%s", out)
	}
	if !strings.Contains(out, `"Fast path"`) {
		t.Fatalf("expected option_details description in ask list output, got:\n%s", out)
	}

	// 7. Worktree list in unbound scoped run resolves via GET /internal/v1/projects (NO 401 MISSING_AUTH).
	out, stderr, err = runCLI([]string{"worktree", "list", "--json"}, nil)
	if err != nil {
		t.Fatalf("worktree list via internal projects failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	// 8. Host public token commands: github policy show/set & bot delete --yes.
	t.Setenv("ELLO_INTERNAL_URL", "")
	t.Setenv("ELLO_INTERNAL_TOKEN", "")
	t.Setenv("ELLO_URL", srv.URL)
	t.Setenv("ELLO_TOKEN", "admin-tok")

	out, stderr, err = runCLI([]string{"github", "policy", "show", "--json"}, nil)
	if err != nil {
		t.Fatalf("github policy show (host) failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"github", "policy", "set", "--mode", "allowlist", "--allow-bot", "bot_1", "--json"}, nil)
	if err != nil {
		t.Fatalf("github policy set (host) failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"bot", "delete", "helper", "--yes", "--json"}, nil)
	if err != nil {
		t.Fatalf("bot delete (host) failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	// Bot name prefixed with "bot_" must resolve across paginated ListBots instead of being treated as a raw ID.
	out, stderr, err = runCLI([]string{"bot", "delete", "bot_disposable", "--yes", "--json"}, nil)
	if err != nil {
		t.Fatalf("bot delete bot_disposable (host) failed: %v (stderr=%s)", err, stderr)
	}
	delDisp := assertJSONHasOKTrue(t, out)
	if delDisp["bot_id"] != "bot_01DISP" {
		t.Fatalf("expected bot_disposable to resolve to bot_01DISP, got %+v", delDisp)
	}

	// Exact Bot ID lookup still resolves directly across pages.
	out, stderr, err = runCLI([]string{"bot", "delete", "bot_01DISP", "--yes", "--json"}, nil)
	if err != nil {
		t.Fatalf("bot delete by exact ID failed: %v (stderr=%s)", err, stderr)
	}
	delByID := assertJSONHasOKTrue(t, out)
	if delByID["bot_id"] != "bot_01DISP" {
		t.Fatalf("expected exact ID bot_01DISP, got %+v", delByID)
	}
}
