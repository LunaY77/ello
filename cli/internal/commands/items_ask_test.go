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
