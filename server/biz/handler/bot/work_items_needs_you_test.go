package bot_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
)

func TestPublicWorkItemNeedsYouCommentsAttachmentsAndReopen(t *testing.T) {
	env := startBotTestServer(t)
	defer env.cleanup()

	botA, err := env.bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{
		Name: "needs_you_alpha",
		Role: "Alpha Engineer",
	})
	if err != nil {
		t.Fatalf("Create botA: %v", err)
	}

	// 1. Create a work item via POST /v1/items.
	createResp, createBody := doReq(t, http.MethodPost, env.baseURL+"/v1/items", env.token, nil, map[string]any{
		"owner_bot_id": botA.ID,
		"session_id":   *botA.HomeSessionID,
		"title":        "Design unified Needs you timeline",
	})
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/items = %d (%s)", createResp.StatusCode, string(createBody))
	}
	var created struct {
		ID       string `json:"id"`
		Revision int64  `json:"revision"`
	}
	if err := json.Unmarshal(createBody, &created); err != nil || created.ID == "" {
		t.Fatalf("decode created item: %v (%s)", err, string(createBody))
	}

	// 2. Upload attachment via JSON base64 (used by UI ApiClient.requestJson) and multipart/form-data,
	// and verify active SVG content is downgraded to application/octet-stream + attachment.
	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x01, 0x02}
	upJSONResp, upJSONBody := doReq(
		t,
		http.MethodPost,
		env.baseURL+"/v1/items/"+created.ID+"/attachments",
		env.token,
		nil,
		map[string]any{
			"filename":     "mockup screen.png",
			"content_type": "image/png",
			"data_base64":  base64.StdEncoding.EncodeToString(pngBytes),
		},
	)
	if upJSONResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/items/:id/attachments (JSON) = %d (%s)", upJSONResp.StatusCode, string(upJSONBody))
	}
	var attJSON struct {
		ItemID      string `json:"item_id"`
		Filename    string `json:"filename"`
		URI         string `json:"uri"`
		ContentType string `json:"content_type"`
		SizeBytes   int64  `json:"size_bytes"`
	}
	if err := json.Unmarshal(upJSONBody, &attJSON); err != nil || attJSON.Filename == "" || !strings.HasPrefix(attJSON.URI, "/v1/items/"+created.ID+"/attachments/") {
		t.Fatalf("unexpected attachment JSON view: %+v err=%v (%s)", attJSON, err, string(upJSONBody))
	}

	// Verify ?encoding=base64 preview fetch returns exact bytes.
	b64Resp, b64Body := doReq(t, http.MethodGet, env.baseURL+attJSON.URI+"?encoding=base64", env.token, nil, nil)
	if b64Resp.StatusCode != http.StatusOK {
		t.Fatalf("GET attachment?encoding=base64 = %d (%s)", b64Resp.StatusCode, string(b64Body))
	}
	var b64View struct {
		DataBase64 string `json:"data_base64"`
	}
	if err := json.Unmarshal(b64Body, &b64View); err != nil {
		t.Fatalf("decode attachment base64: %v", err)
	}
	decodedPNG, err := base64.StdEncoding.DecodeString(b64View.DataBase64)
	if err != nil || !bytes.Equal(decodedPNG, pngBytes) {
		t.Fatalf("decoded base64 mismatch: got %v want %v (err=%v)", decodedPNG, pngBytes, err)
	}

	// Multipart upload of an .svg file -> must downgrade Content-Type to application/octet-stream.
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, err := mw.CreateFormFile("file", "diagram.svg")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	_, _ = fw.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
	_ = mw.Close()
	mpReq, err := http.NewRequestWithContext(context.Background(), http.MethodPost, env.baseURL+"/v1/items/"+created.ID+"/attachments", &mpBuf)
	if err != nil {
		t.Fatalf("NewRequest multipart: %v", err)
	}
	mpReq.Header.Set("Authorization", "Bearer "+env.token)
	mpReq.Header.Set("Content-Type", mw.FormDataContentType())
	mpResp, err := http.DefaultClient.Do(mpReq)
	if err != nil {
		t.Fatalf("multipart upload failed: %v", err)
	}
	mpRaw, _ := io.ReadAll(mpResp.Body)
	_ = mpResp.Body.Close()
	if mpResp.StatusCode != http.StatusOK {
		t.Fatalf("multipart POST /v1/items/:id/attachments = %d (%s)", mpResp.StatusCode, string(mpRaw))
	}
	var svgAtt struct {
		URI string `json:"uri"`
	}
	_ = json.Unmarshal(mpRaw, &svgAtt)
	rawSVGResp, _ := doReq(t, http.MethodGet, env.baseURL+svgAtt.URI, env.token, nil, nil)
	if rawSVGResp.StatusCode != http.StatusOK || !strings.HasPrefix(rawSVGResp.Header.Get("Content-Type"), "application/octet-stream") {
		t.Fatalf("expected active .svg to be served as application/octet-stream, got status=%d ct=%q", rawSVGResp.StatusCode, rawSVGResp.Header.Get("Content-Type"))
	}

	// 3. Trigger AskOnWorkItem and verify active_ask + timeline ask comment on GET /v1/items/:id.
	askRes, err := env.bundle.Items.AskOnWorkItem(context.Background(), workitem.InternalCallerScope{
		BotID:     botA.ID,
		SessionID: *botA.HomeSessionID,
		RunID:     "run_http_1",
	}, workitem.AskOnWorkItemInput{
		ItemID:   &created.ID,
		Question: "Which storage mode should we ship?",
		Options: []workitem.AskOption{
			{ID: "opt_1", Label: "SQLite WAL", Recommended: true},
			{ID: "opt_2", Label: "In-memory"},
		},
	}, env.bundle.Waiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem: %v", err)
	}

	// 4. Plain comment via POST /v1/items/:id/comments with plain=true keeps needs_you open.
	plainResp, plainBody := doReq(t, http.MethodPost, env.baseURL+"/v1/items/"+created.ID+"/comments", env.token, nil, map[string]any{
		"body":  "Context note without answering yet",
		"plain": true,
	})
	if plainResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST plain comment = %d (%s)", plainResp.StatusCode, string(plainBody))
	}

	detailDuringResp, detailDuringBody := doReq(t, http.MethodGet, env.baseURL+"/v1/items/"+created.ID, env.token, nil, nil)
	if detailDuringResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/items/:id = %d (%s)", detailDuringResp.StatusCode, string(detailDuringBody))
	}
	var detailDuring struct {
		Status    string `json:"status"`
		ActiveAsk *struct {
			CommentID string `json:"comment_id"`
			State     string `json:"state"`
		} `json:"active_ask"`
	}
	if err := json.Unmarshal(detailDuringBody, &detailDuring); err != nil || detailDuring.Status != "needs_you" || detailDuring.ActiveAsk == nil || detailDuring.ActiveAsk.CommentID != askRes.Comment.ID {
		t.Fatalf("expected status=needs_you and active_ask intact after plain comment, got %+v err=%v", detailDuring, err)
	}

	// 5. Formal answer via POST /v1/items/:id/comments (reply_to_ask_id + selected_option_id + attachment)
	// folds ask -> answered, resolves inbox card, and restores status -> in_progress; second answer -> 409.
	ansResp, ansBody := doReq(t, http.MethodPost, env.baseURL+"/v1/items/"+created.ID+"/comments", env.token, nil, map[string]any{
		"reply_to_ask_id":    askRes.Comment.ID,
		"selected_option_id": "opt_1",
		"body":               "See attached screenshot",
		"attachments":        []string{attJSON.URI},
	})
	if ansResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST answer comment = %d (%s)", ansResp.StatusCode, string(ansBody))
	}
	var ansView struct {
		Kind             string  `json:"kind"`
		ReplyToCommentID *string `json:"reply_to_comment_id"`
		ReplyToQuestion  *string `json:"reply_to_question"`
	}
	if err := json.Unmarshal(ansBody, &ansView); err != nil || ansView.Kind != "answer" || ansView.ReplyToCommentID == nil || *ansView.ReplyToCommentID != askRes.Comment.ID {
		t.Fatalf("unexpected answer comment response: %+v err=%v (%s)", ansView, err, string(ansBody))
	}

	dupResp, dupBody := doReq(t, http.MethodPost, env.baseURL+"/v1/items/"+created.ID+"/comments", env.token, nil, map[string]any{
		"reply_to_ask_id":    askRes.Comment.ID,
		"selected_option_id": "opt_2",
	})
	if dupResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on duplicate answer, got %d (%s)", dupResp.StatusCode, string(dupBody))
	}

	// 6. Verify human PATCH /v1/items/:id -> done and reopen done -> in_progress.
	detailAfterResp, detailAfterBody := doReq(t, http.MethodGet, env.baseURL+"/v1/items/"+created.ID, env.token, nil, nil)
	if detailAfterResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/items/:id after answer = %d (%s)", detailAfterResp.StatusCode, string(detailAfterBody))
	}
	var detailAfter struct {
		Status   string `json:"status"`
		Revision int64  `json:"revision"`
	}
	_ = json.Unmarshal(detailAfterBody, &detailAfter)
	if detailAfter.Status != "in_progress" {
		t.Fatalf("expected status=in_progress after answer, got %s (%s)", detailAfter.Status, string(detailAfterBody))
	}

	doneResp, doneBody := doReq(t, http.MethodPatch, env.baseURL+"/v1/items/"+created.ID, env.token, nil, map[string]any{
		"expected_revision": detailAfter.Revision,
		"status":            "done",
	})
	if doneResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH done = %d (%s)", doneResp.StatusCode, string(doneBody))
	}
	var doneView struct {
		Status   string `json:"status"`
		Revision int64  `json:"revision"`
	}
	_ = json.Unmarshal(doneBody, &doneView)

	reopenResp, reopenBody := doReq(t, http.MethodPatch, env.baseURL+"/v1/items/"+created.ID, env.token, nil, map[string]any{
		"expected_revision": doneView.Revision,
		"status":            "in_progress",
	})
	if reopenResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH human reopen done -> in_progress = %d (%s)", reopenResp.StatusCode, string(reopenBody))
	}

	// 7. Preset option answer with empty body returns 201 and keeps resolution.note absent (no "Staging · Staging").
	ask2Res, err := env.bundle.Items.AskOnWorkItem(context.Background(), workitem.InternalCallerScope{
		BotID:     botA.ID,
		SessionID: *botA.HomeSessionID,
		RunID:     "run_http_2",
	}, workitem.AskOnWorkItemInput{
		ItemID:   &created.ID,
		Question: "Pick rollout env?",
		Options: []workitem.AskOption{
			{ID: "opt_1", Label: "Staging", Recommended: true},
			{ID: "opt_2", Label: "Prod"},
		},
	}, env.bundle.Waiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem ask2: %v", err)
	}
	ansEmptyBodyResp, ansEmptyBody := doReq(t, http.MethodPost, env.baseURL+"/v1/items/"+created.ID+"/comments", env.token, nil, map[string]any{
		"reply_to_ask_id":    ask2Res.Comment.ID,
		"selected_option_id": "opt_1",
		"body":               "",
	})
	if ansEmptyBodyResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST preset answer with empty body = %d (%s)", ansEmptyBodyResp.StatusCode, string(ansEmptyBody))
	}
	var ansEmptyView struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal(ansEmptyBody, &ansEmptyView); err != nil || ansEmptyView.Body != "Staging" {
		t.Fatalf("expected answer body 'Staging', got %+v (%s)", ansEmptyView, string(ansEmptyBody))
	}
	inb2Resp, inb2Body := doReq(t, http.MethodGet, env.baseURL+"/v1/inbox/"+ask2Res.InboxItem.ID, env.token, nil, nil)
	if inb2Resp.StatusCode != http.StatusOK {
		t.Fatalf("GET resolved choice inbox = %d (%s)", inb2Resp.StatusCode, string(inb2Body))
	}
	var inb2View struct {
		State      string `json:"state"`
		Resolution struct {
			Note *string `json:"note"`
		} `json:"resolution"`
	}
	if err := json.Unmarshal(inb2Body, &inb2View); err != nil || inb2View.State != "resolved" || (inb2View.Resolution.Note != nil && *inb2View.Resolution.Note != "") {
		t.Fatalf("expected resolved inbox with empty/nil note, got %+v (%s)", inb2View, string(inb2Body))
	}

	// 8. Force-done on a needs_you item via HTTP PATCH clears active_ask, closes choice inbox, and wakes waiter.
	waitCh := env.bundle.Waiters.Register("inb_http_force_done")
	defer env.bundle.Waiters.Discard("inb_http_force_done")
	ask3Res, err := env.bundle.Items.AskOnWorkItem(context.Background(), workitem.InternalCallerScope{
		BotID:     botA.ID,
		SessionID: *botA.HomeSessionID,
		RunID:     "run_http_3",
	}, workitem.AskOnWorkItemInput{
		PreInboxItemID: "inb_http_force_done",
		ItemID:         &created.ID,
		Question:       "Confirm emergency bypass?",
		Options:        []workitem.AskOption{{ID: "opt_1", Label: "Yes"}},
	}, env.bundle.Waiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem ask3: %v", err)
	}
	forceResp, forceBody := doReq(t, http.MethodPatch, env.baseURL+"/v1/items/"+created.ID, env.token, nil, map[string]any{
		"expected_revision": ask3Res.Item.Revision,
		"status":            "done",
		"force":             true,
		"force_reason":      "Emergency close by owner",
	})
	if forceResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH force-done = %d (%s)", forceResp.StatusCode, string(forceBody))
	}
	var forceView struct {
		Status            string          `json:"status"`
		PendingInboxCount int             `json:"pending_inbox_count"`
		ActiveAsk         json.RawMessage `json:"active_ask"`
	}
	if err := json.Unmarshal(forceBody, &forceView); err != nil || forceView.Status != "done" || forceView.PendingInboxCount != 0 || (len(forceView.ActiveAsk) > 0 && string(forceView.ActiveAsk) != "null") {
		t.Fatalf("expected force-done response with status=done, pending_inbox_count=0, active_ask=null, got %+v (%s)", forceView, string(forceBody))
	}
	select {
	case <-waitCh:
	default:
		t.Fatalf("expected HTTP PATCH force-done to immediately wake blocked ask waiter")
	}
}
