package commands

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIAskWithItemOpenEndedAndItemsForceDone(t *testing.T) {
	var captured []recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		captured = append(captured, recordedRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.RawQuery,
			Body:   string(raw),
		})
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/ask":
			_, _ = w.Write([]byte(`{"ok":true,"inbox_item_id":"inb_324","work_item_id":"witem_324","comment_id":"wicmt_324","status":"pending"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/ask":
			_, _ = w.Write([]byte(`{"items":[{"inbox_item_id":"inb_324","work_item_id":"witem_324","comment_id":"wicmt_324","state":"pending","question":"Choose target","options":["SQLite","Postgres"],"created_at":"2026-12-20T00:00:00Z"}]}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/items/witem_324":
			_, _ = w.Write([]byte(`{"id":"witem_324","title":"Ship Needs you","status":"done","priority":"p1","owner_bot_id":"bot_1","owner_bot_name":"developer","revision":4}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"NOT_FOUND","message":"not found"}}`))
		}
	}))
	defer srv.Close()

	setupBridgeEnv(t, srv.URL)

	// 1. ello ask --item with 1-based --recommended and pipe-delimited option descriptions.
	out, stderr, err := runCLI([]string{
		"ask",
		"--item", "witem_324",
		"--question", "Choose target",
		"--option", "SQLite | Local WAL engine",
		"--option", "Postgres | External cluster",
		"--recommended", "1",
	}, nil)
	if err != nil {
		t.Fatalf("ello ask --item failed: %v (stderr=%s stdout=%s)", err, stderr, out)
	}
	if len(captured) != 1 {
		t.Fatalf("expected 1 request, got %d", len(captured))
	}
	var askReq struct {
		ItemID      string   `json:"item_id"`
		Question    string   `json:"question"`
		Options     []string `json:"options"`
		Recommended string   `json:"recommended"`
		Wait        bool     `json:"wait"`
	}
	if err := json.Unmarshal([]byte(captured[0].Body), &askReq); err != nil {
		t.Fatalf("decode ask request body: %v (%s)", err, captured[0].Body)
	}
	if askReq.ItemID != "witem_324" || len(askReq.Options) != 2 || askReq.Recommended != "1" || askReq.Wait {
		t.Fatalf("unexpected ask request payload: %+v", askReq)
	}
	if !strings.Contains(out, `"work_item_id":"witem_324"`) || !strings.Contains(out, `"guidance"`) {
		t.Fatalf("expected work_item_id and human-approval guidance in CLI JSON output, got:\n%s", out)
	}

	// 2. Open-ended ello ask WITHOUT --option or --item succeeds cleanly.
	_, stderr, err = runCLI([]string{"ask", "--question", "Share any deployment notes"}, nil)
	if err != nil {
		t.Fatalf("open-ended ello ask failed: %v (stderr=%s)", err, stderr)
	}
	var openReq struct {
		ItemID  *string  `json:"item_id"`
		Options []string `json:"options"`
	}
	if err := json.Unmarshal([]byte(captured[1].Body), &openReq); err != nil {
		t.Fatalf("decode open-ended ask request: %v", err)
	}
	if openReq.ItemID != nil || len(openReq.Options) != 0 {
		t.Fatalf("expected omitted item_id and empty options on open-ended ask, got %+v", openReq)
	}

	// 3. Host `ello items done --force --reason` routes to PATCH /v1/items/:id.
	setupHostEnv(t, srv.URL)
	doneOut, doneErr, err := runCLI([]string{
		"items", "done", "witem_324",
		"--expected-revision", "3",
		"--force",
		"--reason", "Manual sign-off by owner",
	}, nil)
	if err != nil {
		t.Fatalf("ello items done --force --reason failed: %v (stderr=%s stdout=%s)", err, doneErr, doneOut)
	}
	lastReq := captured[len(captured)-1]
	if lastReq.Method != http.MethodPatch || lastReq.Path != "/v1/items/witem_324" {
		t.Fatalf("expected PATCH /v1/items/witem_324, got %s %s", lastReq.Method, lastReq.Path)
	}
	var patchBody struct {
		Status      string `json:"status"`
		Force       bool   `json:"force"`
		ForceReason string `json:"force_reason"`
	}
	if err := json.Unmarshal([]byte(lastReq.Body), &patchBody); err != nil || patchBody.Status != "done" || !patchBody.Force || patchBody.ForceReason != "Manual sign-off by owner" {
		t.Fatalf("unexpected force done body: %+v err=%v (%s)", patchBody, err, lastReq.Body)
	}
}

func TestCLIAskMultiWaitTimeoutEmptyApprovalsAndMemoryReadHint(t *testing.T) {
	var captured []recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		captured = append(captured, recordedRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.RawQuery,
			Body:   string(raw),
		})
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/ask":
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			cancelled, _ := body["cancel_on_timeout"].(bool)
			if wait, _ := body["wait"].(bool); wait {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":            true,
					"status":        "timeout",
					"cancelled":     cancelled,
					"inbox_item_id": "inb_wait_378",
					"work_item_id":  "witem_wait_378",
					"comment_id":    "wicmt_wait_378",
				})
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"inbox_item_id":"inb_multi_378","work_item_id":"witem_multi_378","comment_id":"wicmt_multi_378","status":"pending"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/ask":
			_, _ = w.Write([]byte(`{"items":[],"has_more":false}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	setupBridgeEnv(t, srv.URL)

	// 1. Open-ended --multi without --option fails CLI validation locally.
	_, errOut, err := runCLI([]string{"ask", "--question", "Open multi?", "--multi"}, nil)
	if err == nil || len(captured) != 0 {
		t.Fatalf("expected zero HTTP calls for invalid --multi, got err=%v calls=%d stderr=%s", err, len(captured), errOut)
	}

	// 2. --multi transmits multi_select=true.
	if _, stderr, err := runCLI([]string{"ask", "--question", "Choose targets", "--option", "macOS", "--option", "Linux", "--multi"}, nil); err != nil {
		t.Fatalf("ello ask --multi failed: %v (stderr=%s)", err, stderr)
	}
	var multiReq struct {
		MultiSelect bool `json:"multi_select"`
	}
	if err := json.Unmarshal([]byte(captured[0].Body), &multiReq); err != nil || !multiReq.MultiSelect {
		t.Fatalf("expected multi_select=true in request, got %+v (%s)", multiReq, captured[0].Body)
	}

	// 3. --wait WITHOUT explicit --timeout transmits timeout_seconds=300.
	waitOut, stderr, err := runCLI([]string{"ask", "--question", "Wait default timeout", "--option", "A", "--option", "B", "--wait"}, nil)
	if err != nil {
		t.Fatalf("ello ask --wait failed: %v (stderr=%s)", err, stderr)
	}
	var defaultWaitReq struct {
		Wait            bool    `json:"wait"`
		TimeoutSeconds  float64 `json:"timeout_seconds"`
		CancelOnTimeout bool    `json:"cancel_on_timeout"`
	}
	if err := json.Unmarshal([]byte(captured[1].Body), &defaultWaitReq); err != nil || !defaultWaitReq.Wait || defaultWaitReq.TimeoutSeconds != 300 || defaultWaitReq.CancelOnTimeout {
		t.Fatalf("expected wait=true timeout_seconds=300 cancel_on_timeout=false, got %+v (%s)", defaultWaitReq, captured[1].Body)
	}
	if !strings.Contains(waitOut, `"status":"timeout"`) {
		t.Fatalf("expected status=timeout in wait output, got:\n%s", waitOut)
	}

	// 4. --wait --timeout 2 --cancel-on-timeout transmits timeout_seconds=2 and cancel_on_timeout=true.
	cancelOut, stderr, err := runCLI([]string{"ask", "--question", "Wait cancel timeout", "--option", "A", "--option", "B", "--wait", "--timeout", "2", "--cancel-on-timeout"}, nil)
	if err != nil {
		t.Fatalf("ello ask --wait --cancel-on-timeout failed: %v (stderr=%s)", err, stderr)
	}
	if !strings.Contains(cancelOut, `"cancelled":true`) {
		t.Fatalf("expected cancelled=true in output, got:\n%s", cancelOut)
	}

	// 5. Empty `ello approvals list --kind choice_ask` MUST keep `"items":[]` in JSON output.
	listOut, stderr, err := runCLI([]string{"approvals", "list", "--kind", "choice_ask"}, nil)
	if err != nil {
		t.Fatalf("ello approvals list --kind choice_ask failed: %v (stderr=%s)", err, stderr)
	}
	if !strings.Contains(listOut, `"items":[]`) {
		t.Fatalf("expected explicit '\"items\":[]' in empty approvals list JSON, got:\n%s", listOut)
	}

	// 6. `ello memory read` missing topic documents usage hint.
	_, memErr, err := runCLI([]string{"memory", "read"}, nil)
	if err == nil {
		t.Fatalf("expected validation error when memory read omits topic")
	}
	if prob := decodeProblemDetail(t, memErr); !strings.Contains(prob.Hint, "ello memory read <topic>") {
		t.Fatalf("expected positional <topic> in memory read hint, got %+v", prob)
	}
}

func TestItemsComment16000RuneValidationWithBodyAndBodyFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	tooLong := strings.Repeat("汉", 16001)

	_, errOut, err := runCLI([]string{"items", "comment", "witem_1", "--body", tooLong}, nil)
	if err == nil {
		t.Fatal("expected VALIDATION_ERROR for 16001-rune --body")
	}
	if !strings.Contains(errOut, "16000") || !strings.Contains(errOut, "16001") {
		t.Fatalf("expected untruncated 16000 and 16001 counts in error output:\n%s", errOut)
	}

	bodyFile := filepath.Join(t.TempDir(), "long_comment.txt")
	if wErr := os.WriteFile(bodyFile, []byte(tooLong), 0o600); wErr != nil {
		t.Fatalf("write body file: %v", wErr)
	}
	_, fileErrOut, err := runCLI([]string{"items", "comment", "witem_1", "--body-file", bodyFile}, nil)
	if err == nil {
		t.Fatal("expected VALIDATION_ERROR for 16001-rune --body-file")
	}
	if !strings.Contains(fileErrOut, "16000") || !strings.Contains(fileErrOut, "16001") {
		t.Fatalf("expected untruncated 16000 and 16001 counts for --body-file:\n%s", fileErrOut)
	}
}

func TestCLIAskReplaceFlagConcurrentDefaultAndReplacedEcho(t *testing.T) {
	var captured []recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		captured = append(captured, recordedRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.RawQuery,
			Body:   string(raw),
		})
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/v1/ask" {
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			resp := map[string]any{
				"ok":            true,
				"inbox_item_id": "inb_new_901",
				"work_item_id":  "witem_901",
				"comment_id":    "wicmt_901",
				"status":        "pending",
			}
			if rep, ok := body["replace_inbox_item_id"].(string); ok && rep != "" {
				resp["replaced_inbox_item_id"] = rep
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	setupBridgeEnv(t, srv.URL)

	// 1. Omitting --replace keeps replace_inbox_item_id absent (concurrent queueing by default).
	out, stderr, err := runCLI([]string{"ask", "--item", "witem_901", "--question", "First concurrent ask"}, nil)
	if err != nil {
		t.Fatalf("ello ask without --replace failed: %v (stderr=%s stdout=%s)", err, stderr, out)
	}
	if strings.Contains(captured[0].Body, "replace_inbox_item_id") {
		t.Fatalf("expected omitted replace_inbox_item_id by default, got: %s", captured[0].Body)
	}
	if strings.Contains(out, "replaced_inbox_item_id") {
		t.Fatalf("expected no replaced_inbox_item_id when --replace omitted, got: %s", out)
	}

	// 2. Providing --replace sends replace_inbox_item_id and echoes replaced_inbox_item_id.
	out, stderr, err = runCLI([]string{"ask", "--item", "witem_901", "--question", "Updated ask", "--replace", "inb_prev_888"}, nil)
	if err != nil {
		t.Fatalf("ello ask --replace failed: %v (stderr=%s stdout=%s)", err, stderr, out)
	}
	if !strings.Contains(captured[1].Body, `"replace_inbox_item_id":"inb_prev_888"`) {
		t.Fatalf("expected replace_inbox_item_id on wire, got: %s", captured[1].Body)
	}
	if !strings.Contains(out, `"replaced_inbox_item_id":"inb_prev_888"`) {
		t.Fatalf("expected replaced_inbox_item_id echoed in output, got: %s", out)
	}

	// 3. Invalid --replace fails locally without HTTP request.
	before := len(captured)
	if _, _, err := runCLI([]string{"ask", "--question", "Bad replace", "--replace", "../bad"}, nil); err == nil {
		t.Fatal("expected local validation failure for invalid --replace")
	}
	if len(captured) != before {
		t.Fatalf("expected zero HTTP calls for invalid --replace, got %d extra", len(captured)-before)
	}
}
