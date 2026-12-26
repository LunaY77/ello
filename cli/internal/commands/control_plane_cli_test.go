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
		case r.Method == http.MethodPost && r.URL.Path == "/v1/bots/soul/propose":
			_, _ = w.Write([]byte(`{"ok":true,"inbox_item_id":"inb_soul_1","status":"approved","approved":true,"bot_id":"bot_100","bot_name":"developer","base_revision":"1","unified_diff":"--- a\n+++ b\n","added_lines":1,"removed_lines":0}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/bots/soul/proposals/inb_soul_1/cancel":
			_, _ = w.Write([]byte(`{"ok":true,"inbox_item_id":"inb_soul_1","state":"cancelled","bot_id":"bot_100","reason":"withdrawn"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/bots/offers":
			switch r.URL.Query().Get("status") {
			case "", "all", "pending", "created", "accepted", "approved", "resolved", "rejected", "dismissed", "ignored", "cancelled", "expired", "superseded":
				_, _ = w.Write([]byte(`{"ok":true,"items":[{"offer_id":"offer_1","session_id":"sess_100","proposer_bot_id":"bot_100","status":"pending","proposal":{"name":"qa","role":"QA"},"offered_at":"2026-12-21T00:00:00Z"}]}`))
			default:
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"error":{"code":"VALIDATION_ERROR","message":"invalid offer status"}}`))
			}
		case r.Method == http.MethodPost && r.URL.Path == "/v1/bots/offers/offer_1/cancel":
			_, _ = w.Write([]byte(`{"offer_id":"offer_1","session_id":"sess_100","proposer_bot_id":"bot_100","status":"cancelled"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/bots/offer":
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
		case r.Method == http.MethodPost && r.URL.Path == "/v1/ask/inb_1/cancel":
			_, _ = w.Write([]byte(`{"ok":true,"inbox_item_id":"inb_1","state":"cancelled","reason":"done"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/ask":
			_, _ = w.Write([]byte(`{"items":[{"inbox_item_id":"inb_1","state":"cancelled","question":"Q","multi_select":true,"options":["Alpha","Beta"],"option_details":[{"id":"opt_1","label":"Alpha","description":"Fast path","recommended":true},{"id":"opt_2","label":"Beta","description":"Safe path","recommended":false}],"created_at":"2026-12-21T00:00:00Z"}]}`))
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
		if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeAuthHostTokenRequired {
			t.Fatalf("%v in Agent Run: want auth.host_token_required, got %+v", hostCmd, prob)
		}
	}

	// 2. Bot soul show (unified /v1/bots/:id/soul) & propose-edit (bridge).
	out, stderr, err = runCLI([]string{"bot", "soul", "show"}, nil)
	if err != nil {
		t.Fatalf("bot soul show failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	soulFile := filepath.Join(t.TempDir(), "soul.md")
	if err := os.WriteFile(soulFile, []byte("# Updated Dev\n"), 0o600); err != nil {
		t.Fatalf("write soul file: %v", err)
	}
	out, stderr, err = runCLI([]string{"bot", "soul", "propose-edit", "--content-file", soulFile, "--reason", "Update soul", "--expected-revision", "1", "--wait"}, nil)
	if err != nil {
		t.Fatalf("bot soul propose-edit failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)

	out, stderr, err = runCLI([]string{"bot", "soul", "cancel", "inb_soul_1", "--reason", "withdrawn"}, nil)
	if err != nil {
		t.Fatalf("bot soul cancel failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)
	if !strings.Contains(out, `"cancelled"`) {
		t.Fatalf("expected cancelled state in bot soul cancel output, got:\n%s", out)
	}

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

	// 6. Ask validation + unified approvals cancel/list for choice_ask (preserving multi_select & option_details).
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
	if !strings.Contains(out, `"cancelled"`) {
		t.Fatalf("expected cancelled state in ask cancel output, got:\n%s", out)
	}

	out, stderr, err = runCLI([]string{"approvals", "list", "--kind", "choice_ask", "--state", "cancelled"}, nil)
	if err != nil {
		t.Fatalf("approvals list --kind choice_ask --state cancelled failed: %v (stderr=%s)", err, stderr)
	}
	assertJSONHasOKTrue(t, out)
	if !strings.Contains(out, `"multi_select": true`) && !strings.Contains(out, `"multi_select":true`) {
		t.Fatalf("expected multi_select in ask list output, got:\n%s", out)
	}
	if !strings.Contains(out, `"Fast path"`) {
		t.Fatalf("expected option_details description in ask list output, got:\n%s", out)
	}

	// Unfiltered approvals list with unified states --state resolved and --state ignored
	// must query both /v1/ask and /v1/bots/offers cleanly without 422.
	for _, st := range []string{"resolved", "ignored"} {
		out, stderr, err = runCLI([]string{"approvals", "list", "--state", st}, nil)
		if err != nil {
			t.Fatalf("approvals list --state %s failed: %v (stderr=%s)", st, err, stderr)
		}
		assertJSONHasOKTrue(t, out)
	}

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

func TestBotSoulRejectedDeleteReassignErrorsAndGitHubPolicyEmptyAllowlist(t *testing.T) {
	var (
		mu             sync.Mutex
		botListCalls   int
		failSecondWith int
		policyPutBody  string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/bots/soul/propose":
			_, _ = w.Write([]byte(`{"ok":true,"inbox_item_id":"inb_soul_rej","status":"rejected","approved":false,"bot_id":"bot_100","added_lines":0,"removed_lines":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/bots":
			mu.Lock()
			botListCalls++
			callNum := botListCalls
			failCode := failSecondWith
			mu.Unlock()
			if callNum == 2 && failCode != 0 {
				w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
				w.WriteHeader(failCode)
				if failCode == http.StatusForbidden {
					_, _ = w.Write([]byte(`{"type":"urn:ello:error:auth.forbidden","title":"Forbidden","status":403,"detail":"scope denied","code":"auth.forbidden","origin":"client","retryable":false}`))
				} else {
					_, _ = w.Write([]byte(`{"type":"urn:ello:error:common.internal_error","title":"Internal Server Error","status":500,"detail":"boom","code":"common.internal_error","origin":"system","retryable":false}`))
				}
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"id":"bot_src","name":"source","role":"Source"}],"has_more":false}`))
		case r.Method == http.MethodPut && r.URL.Path == "/v1/connectors/github/policy":
			mu.Lock()
			policyPutBody = string(raw)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"mode":"allowlist","allowed_bot_ids":[],"connector_id":"conn_gh","revision":2}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// 1. P1-3: `bot soul propose-edit --wait` preserves `"approved":false` on rejection.
	setupBridgeEnv(t, srv.URL)
	out, errOut, err := runCLI([]string{"bot", "soul", "propose-edit", "--content", "# Rejected\n", "--wait"}, nil)
	if err != nil {
		t.Fatalf("bot soul propose-edit --wait failed: err=%v stderr=%s", err, errOut)
	}
	for _, want := range []string{`"status":"rejected"`, `"approved":false`, `"added_lines":0`, `"removed_lines":0`} {
		if !strings.Contains(out, want) {
			t.Fatalf("bot soul propose-edit output dropped %q: %s", want, out)
		}
	}

	// 2. P2-1: `bot delete --reassign-to` wraps only RESOURCE_NOT_FOUND (exit 4)
	//    and preserves non-404 API errors (403 -> exit 3, 500 -> exit 1).
	setupHostEnv(t, srv.URL)
	t.Setenv("ELLO_TOKEN", "admin-tok")

	mu.Lock()
	botListCalls = 0
	failSecondWith = 0
	mu.Unlock()
	_, errOut, err = runCLI([]string{"bot", "delete", "source", "--yes", "--mode", "hard", "--reassign-to", "missing_bot"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitNotFound {
		t.Fatalf("missing --reassign-to: want exit 4, got err=%v stderr=%s", err, errOut)
	}
	if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeNotFound || prob.Details["reassign_to"] != "missing_bot" {
		t.Fatalf("missing --reassign-to problem mismatch: %+v", prob)
	}

	for _, tc := range []struct {
		httpStatus int
		wantExit   int
		wantCode   string
	}{
		{http.StatusForbidden, output.ExitAuth, output.CodeAuthForbidden},
		{http.StatusInternalServerError, output.ExitRuntime, output.CodeInternalError},
	} {
		mu.Lock()
		botListCalls = 0
		failSecondWith = tc.httpStatus
		mu.Unlock()
		_, errOut, err = runCLI([]string{"bot", "delete", "source", "--yes", "--mode", "hard", "--reassign-to", "target_bot"}, nil)
		exitErr = nil
		if !errors.As(err, &exitErr) || exitErr.Code != tc.wantExit {
			t.Fatalf("reassign-to HTTP %d: want exit %d, got err=%v stderr=%s", tc.httpStatus, tc.wantExit, err, errOut)
		}
		if prob := decodeProblemDetail(t, errOut); prob.Code != tc.wantCode {
			t.Fatalf("reassign-to HTTP %d: want code %s, got %+v", tc.httpStatus, tc.wantCode, prob)
		}
	}

	// 3. P2-2: `github policy set --mode allowlist` (no --allow-bot) preserves
	//    explicit `"allowed_bot_ids":[]` in both --dry-run and live PUT body.
	dryOut, dryErr, err := runCLI([]string{"github", "policy", "set", "--mode", "allowlist", "--dry-run"}, nil)
	if err != nil || !strings.Contains(dryOut, `"allowed_bot_ids":[]`) {
		t.Fatalf("github policy set --dry-run dropped empty allowed_bot_ids: err=%v stderr=%s out=%s", err, dryErr, dryOut)
	}
	liveOut, liveErr, err := runCLI([]string{"github", "policy", "set", "--mode", "allowlist"}, nil)
	if err != nil || !strings.Contains(liveOut, `"allowed_bot_ids":[]`) {
		t.Fatalf("github policy set live failed: err=%v stderr=%s out=%s", err, liveErr, liveOut)
	}
	mu.Lock()
	gotPolicyBody := policyPutBody
	mu.Unlock()
	if !strings.Contains(gotPolicyBody, `"allowed_bot_ids":[]`) {
		t.Fatalf("github policy set PUT wire body dropped empty allowed_bot_ids: %s", gotPolicyBody)
	}
}

func TestWorktreeCreateAndReleaseHelpTextSemantics(t *testing.T) {
	createHelp, _, err := runCLI([]string{"worktree", "create", "--help"}, nil)
	if err != nil {
		t.Fatalf("worktree create --help: %v", err)
	}
	if !strings.Contains(createHelp, "--project") {
		t.Fatalf("worktree create --help missing --project:\n%s", createHelp)
	}

	releaseHelp, _, err := runCLI([]string{"worktree", "release", "--help"}, nil)
	if err != nil {
		t.Fatalf("worktree release --help: %v", err)
	}
	lowerRelease := strings.ToLower(releaseHelp)
	for _, want := range []string{"without --delete", "with --delete", "preserve", "directory"} {
		if !strings.Contains(lowerRelease, want) {
			t.Fatalf("worktree release --help missing %q:\n%s", want, releaseHelp)
		}
	}
}

func TestMemoryWriteInvalidTopicSurfacesServerUsageHint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{
			"ok": false,
			"error_code": "MEMORY_INVALID",
			"message": "Invalid memory topic name \"bad topic\". Allowed format: 1-64 lowercase ASCII characters matching [a-z0-9_-] (no .md suffix).",
			"details": {
				"topic": "bad_topic_hint",
				"usage_hint": "Use a lowercase ASCII topic slug matching [a-z0-9_-] (1-64 chars, no spaces, no .md suffix, e.g. 'project_notes')."
			}
		}`))
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	_, errOut, err := runCLI([]string{"memory", "write", "--topic", "BadTopic.md", "--content", "# Title"}, nil)
	if err == nil {
		t.Fatal("expected MEMORY_INVALID error")
	}
	prob := decodeProblemDetail(t, errOut)
	if prob.Code != "MEMORY_INVALID" || !strings.Contains(prob.Hint, "[a-z0-9_-]") || !strings.Contains(prob.Hint, ".md") {
		t.Fatalf("expected server usage_hint surfaced for invalid memory topic, got %+v", prob)
	}
}
