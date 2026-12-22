package commands

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/ask":
			_, _ = w.Write([]byte(`{"ok":true,"inbox_item_id":"inb_324","work_item_id":"witem_324","comment_id":"wicmt_324","status":"pending"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/ask":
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
		"--json",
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
	if !strings.Contains(out, `"work_item_id": "witem_324"`) && !strings.Contains(out, `"work_item_id":"witem_324"`) {
		t.Fatalf("expected work_item_id in CLI JSON output, got:\n%s", out)
	}

	// 2. Open-ended ello ask WITHOUT --option or --item succeeds cleanly.
	_, stderr, err = runCLI([]string{
		"ask",
		"--question", "Share any deployment notes",
		"--json",
	}, nil)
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

	// 3. Human control-plane `ello items done --force --reason` routes to PATCH /v1/items/:id.
	t.Setenv("ELLO_INTERNAL_TOKEN", "")
	t.Setenv("ELLO_INTERNAL_URL", "")
	doneOut, doneErr, err := runCLI([]string{
		"items", "done", "witem_324",
		"--expected-revision", "3",
		"--force",
		"--reason", "Manual sign-off by owner",
		"--json",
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

func TestCLIAskMultiWaitTimeoutEmptyListAndMemoryReadHint(t *testing.T) {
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
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/ask":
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
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/ask":
			_, _ = w.Write([]byte(`{"items":[],"has_more":false}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	setupBridgeEnv(t, srv.URL)

	// 1. Open-ended --multi without --option fails CLI validation locally before hitting the server.
	_, errOut, err := runCLI([]string{"ask", "--question", "Open multi?", "--multi", "--json"}, nil)
	if err == nil {
		t.Fatalf("expected validation error for open-ended --multi")
	}
	if len(captured) != 0 {
		t.Fatalf("expected zero HTTP calls for invalid --multi, got %d (stderr=%s)", len(captured), errOut)
	}

	// 2. --multi with options transmits multi_select=true.
	_, stderr, err := runCLI([]string{
		"ask",
		"--question", "Choose targets",
		"--option", "macOS",
		"--option", "Linux",
		"--multi",
		"--json",
	}, nil)
	if err != nil {
		t.Fatalf("ello ask --multi failed: %v (stderr=%s)", err, stderr)
	}
	var multiReq struct {
		MultiSelect bool `json:"multi_select"`
	}
	if err := json.Unmarshal([]byte(captured[0].Body), &multiReq); err != nil || !multiReq.MultiSelect {
		t.Fatalf("expected multi_select=true in request, got %+v err=%v (%s)", multiReq, err, captured[0].Body)
	}

	// 3. --wait WITHOUT explicit --timeout MUST transmit timeout_seconds=300 so server enforces deadline.
	waitOut, stderr, err := runCLI([]string{
		"ask",
		"--question", "Wait default timeout",
		"--option", "A",
		"--option", "B",
		"--wait",
		"--json",
	}, nil)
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
	if !strings.Contains(waitOut, `"status": "timeout"`) && !strings.Contains(waitOut, `"status":"timeout"`) {
		t.Fatalf("expected status=timeout in wait output, got:\n%s", waitOut)
	}

	// 4. --wait --timeout 2 --cancel-on-timeout transmits timeout_seconds=2 and cancel_on_timeout=true.
	cancelOut, stderr, err := runCLI([]string{
		"ask",
		"--question", "Wait cancel timeout",
		"--option", "A",
		"--option", "B",
		"--wait",
		"--timeout", "2",
		"--cancel-on-timeout",
		"--json",
	}, nil)
	if err != nil {
		t.Fatalf("ello ask --wait --cancel-on-timeout failed: %v (stderr=%s)", err, stderr)
	}
	var cancelWaitReq struct {
		TimeoutSeconds  float64 `json:"timeout_seconds"`
		CancelOnTimeout bool    `json:"cancel_on_timeout"`
	}
	if err := json.Unmarshal([]byte(captured[2].Body), &cancelWaitReq); err != nil || cancelWaitReq.TimeoutSeconds != 2 || !cancelWaitReq.CancelOnTimeout {
		t.Fatalf("expected timeout_seconds=2 cancel_on_timeout=true, got %+v (%s)", cancelWaitReq, captured[2].Body)
	}
	if !strings.Contains(cancelOut, `"cancelled": true`) && !strings.Contains(cancelOut, `"cancelled":true`) {
		t.Fatalf("expected cancelled=true in output, got:\n%s", cancelOut)
	}

	// 5. Empty `ello ask list --json` MUST keep `"items": []` in JSON output.
	listOut, stderr, err := runCLI([]string{"ask", "list", "--json"}, nil)
	if err != nil {
		t.Fatalf("ello ask list --json failed: %v (stderr=%s)", err, stderr)
	}
	var rawList map[string]any
	if err := json.Unmarshal([]byte(listOut), &rawList); err != nil {
		t.Fatalf("unmarshal ask list JSON: %v (%s)", err, listOut)
	}
	itemsVal, hasItems := rawList["items"]
	if !hasItems {
		t.Fatalf("expected explicit 'items' key in empty ask list JSON, got:\n%s", listOut)
	}
	if arr, ok := itemsVal.([]any); !ok || len(arr) != 0 {
		t.Fatalf("expected empty slice for 'items', got %T (%v)", itemsVal, itemsVal)
	}

	// 6. `ello memory read` validation error usage_hint documents positional <topic> and --topic.
	memOut, memErr, err := runCLI([]string{"memory", "read", "--json"}, nil)
	if err == nil {
		t.Fatalf("expected validation error when memory read omits topic")
	}
	combinedMem := memOut + "\n" + memErr
	if !strings.Contains(combinedMem, "ello memory read <topic>") || !strings.Contains(combinedMem, "--topic") {
		t.Fatalf("expected positional <topic> and --topic in memory read usage_hint, got stdout=%q stderr=%q", memOut, memErr)
	}
}
