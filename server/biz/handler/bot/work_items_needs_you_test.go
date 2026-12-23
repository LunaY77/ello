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

func TestResolveInboxChoiceAttachmentsSessionFilterAndDetailGraph(t *testing.T) {
	ctx := context.Background()
	env := startBotTestServer(t)
	defer env.cleanup()

	botA, err := env.bundle.Bots.Create(ctx, botsvc.CreateBotInput{
		Name: "contract_alpha",
		Role: "Alpha Engineer",
	})
	if err != nil {
		t.Fatalf("Create botA: %v", err)
	}
	sessA := *botA.HomeSessionID
	sessB := "sess_other_items_filter"
	if err := env.bundle.DB().WriterDB.WithContext(ctx).Exec(
		`INSERT INTO sessions (id, session_kind, bot_id, harness_id, title, revision, created_at, updated_at)
		 VALUES (?, 'project', ?, 'native', 'Other Session', 1, '2026-12-23T00:00:00Z', '2026-12-23T00:00:00Z')`,
		sessB, botA.ID,
	).Error; err != nil {
		t.Fatalf("insert sessB: %v", err)
	}

	// Create upstream, middle, downstream, and source-session-only work items.
	createItem := func(title string, sessionID *string) string {
		t.Helper()
		payload := map[string]any{
			"owner_bot_id": botA.ID,
			"title":        title,
			"status":       "in_progress",
		}
		if sessionID != nil {
			payload["session_id"] = *sessionID
		}
		resp, body := doReq(t, http.MethodPost, env.baseURL+"/v1/items", env.token, nil, payload)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("POST /v1/items (%s) = %d (%s)", title, resp.StatusCode, string(body))
		}
		var out struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(body, &out); err != nil || out.ID == "" {
			t.Fatalf("decode created item: %v (%s)", err, string(body))
		}
		return out.ID
	}

	upstreamID := createItem("Upstream prerequisite", &sessA)
	middleID := createItem("Middle target task", &sessA)
	downstreamID := createItem("Downstream blocked task", &sessB)
	sourceOnlyID := createItem("Originating source session task", nil)

	// Bind source_session_id = sessA on sourceOnlyID without setting session_id.
	if err := env.bundle.DB().WriterDB.WithContext(ctx).Exec(
		`UPDATE work_items SET source_session_id = ? WHERE id = ?`,
		sessA, sourceOnlyID,
	).Error; err != nil {
		t.Fatalf("set source_session_id: %v", err)
	}

	// Wire dependencies: middle depends on upstream; downstream depends on middle.
	depResp, depBody := doReq(t, http.MethodPost, env.baseURL+"/v1/items/"+middleID+"/dependencies", env.token, nil, map[string]any{
		"depends_on_item_id": upstreamID,
	})
	if depResp.StatusCode != http.StatusCreated {
		t.Fatalf("add dep middle->upstream = %d (%s)", depResp.StatusCode, string(depBody))
	}
	var depCreated struct {
		DependsOnItemID string  `json:"depends_on_item_id"`
		Title           *string `json:"title"`
		Status          *string `json:"status"`
	}
	if err := json.Unmarshal(depBody, &depCreated); err != nil || depCreated.Title == nil || *depCreated.Title != "Upstream prerequisite" || depCreated.Status == nil || *depCreated.Status != "in_progress" {
		t.Fatalf("expected dependency create response to include upstream title/status, got %+v (%s)", depCreated, string(depBody))
	}
	dep2Resp, dep2Body := doReq(t, http.MethodPost, env.baseURL+"/v1/items/"+downstreamID+"/dependencies", env.token, nil, map[string]any{
		"depends_on_item_id": middleID,
	})
	if dep2Resp.StatusCode != http.StatusCreated {
		t.Fatalf("add dep downstream->middle = %d (%s)", dep2Resp.StatusCode, string(dep2Body))
	}

	// Link a Swarm task to middleID via swarm_tasks.work_item_id so detail resolves swarm_id.
	const wantSwarmID = "swarm_detail_graph_1"
	const swarmTaskID = "stask_detail_graph_1"
	if err := env.bundle.DB().WriterDB.WithContext(ctx).Exec(
		`INSERT INTO swarm_tasks (id, swarm_id, coordinator_session_id, title, spec_json, status, assigned_bot_id, work_item_id, revision, created_at, updated_at)
		 VALUES (?, ?, ?, 'Swarm Task for Middle', '{}', 'running', ?, ?, 1, '2026-12-23T00:00:00Z', '2026-12-23T00:01:00Z')`,
		swarmTaskID, wantSwarmID, sessA, botA.ID, middleID,
	).Error; err != nil {
		t.Fatalf("insert swarm_task: %v", err)
	}

	// Req 6: Verify GET /v1/items/:id returns dependencies with title/status, reverse dependents, and swarm_id.
	detResp, detBody := doReq(t, http.MethodGet, env.baseURL+"/v1/items/"+middleID, env.token, nil, nil)
	if detResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/items/%s = %d (%s)", middleID, detResp.StatusCode, string(detBody))
	}
	var detail struct {
		SwarmID      *string `json:"swarm_id"`
		Dependencies []struct {
			ItemID          string  `json:"item_id"`
			DependsOnItemID string  `json:"depends_on_item_id"`
			Title           *string `json:"title"`
			Status          *string `json:"status"`
		} `json:"dependencies"`
		Dependents []struct {
			ItemID          string  `json:"item_id"`
			DependsOnItemID string  `json:"depends_on_item_id"`
			Title           *string `json:"title"`
			Status          *string `json:"status"`
		} `json:"dependents"`
	}
	if err := json.Unmarshal(detBody, &detail); err != nil {
		t.Fatalf("decode detail: %v (%s)", err, string(detBody))
	}
	if detail.SwarmID == nil || *detail.SwarmID != wantSwarmID {
		t.Fatalf("detail.swarm_id = %v, want %q", detail.SwarmID, wantSwarmID)
	}
	if len(detail.Dependencies) != 1 || detail.Dependencies[0].DependsOnItemID != upstreamID ||
		detail.Dependencies[0].Title == nil || *detail.Dependencies[0].Title != "Upstream prerequisite" ||
		detail.Dependencies[0].Status == nil || *detail.Dependencies[0].Status != "in_progress" {
		t.Fatalf("unexpected dependencies: %+v", detail.Dependencies)
	}
	if len(detail.Dependents) != 1 || detail.Dependents[0].ItemID != downstreamID ||
		detail.Dependents[0].DependsOnItemID != middleID ||
		detail.Dependents[0].Title == nil || *detail.Dependents[0].Title != "Downstream blocked task" ||
		detail.Dependents[0].Status == nil || *detail.Dependents[0].Status != "in_progress" {
		t.Fatalf("unexpected dependents: %+v", detail.Dependents)
	}

	// Req 2: Verify GET /v1/items?session_id=<sessA>&limit=2 paginates across both session_id and source_session_id.
	seen := make(map[string]bool)
	cursor := ""
	for pageNum := range 5 {
		url := env.baseURL + "/v1/items?session_id=" + sessA + "&limit=2"
		if cursor != "" {
			url += "&cursor=" + cursor
		}
		lResp, lBody := doReq(t, http.MethodGet, url, env.token, nil, nil)
		if lResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /v1/items?session_id (page %d) = %d (%s)", pageNum, lResp.StatusCode, string(lBody))
		}
		var page struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
			NextCursor *string `json:"next_cursor"`
			HasMore    bool    `json:"has_more"`
		}
		if err := json.Unmarshal(lBody, &page); err != nil {
			t.Fatalf("decode items page: %v", err)
		}
		for _, it := range page.Items {
			if seen[it.ID] {
				t.Fatalf("duplicate item %q across paginated session_id query", it.ID)
			}
			seen[it.ID] = true
		}
		if !page.HasMore || page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		cursor = *page.NextCursor
	}
	for _, wantID := range []string{upstreamID, middleID, sourceOnlyID} {
		if !seen[wantID] {
			t.Fatalf("session_id filter missed item %q; got %v", wantID, seen)
		}
	}
	if seen[downstreamID] {
		t.Fatalf("session_id filter leaked unrelated session item %q", downstreamID)
	}

	// Req 1: Upload real attachment, ask a multi-select question, reject bad attachments, then resolve atomically.
	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x01, 0x02}
	upResp, upBody := doReq(t, http.MethodPost, env.baseURL+"/v1/items/"+middleID+"/attachments", env.token, nil, map[string]any{
		"filename":     "decision-proof.png",
		"content_type": "image/png",
		"data_base64":  base64.StdEncoding.EncodeToString(pngBytes),
	})
	if upResp.StatusCode != http.StatusOK {
		t.Fatalf("upload attachment = %d (%s)", upResp.StatusCode, string(upBody))
	}
	var uploaded struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(upBody, &uploaded); err != nil || uploaded.URI == "" {
		t.Fatalf("decode uploaded attachment: %v (%s)", err, string(upBody))
	}

	askRes, err := env.bundle.Items.AskOnWorkItem(ctx, workitem.InternalCallerScope{
		BotID:     botA.ID,
		SessionID: sessA,
		RunID:     "run_multi_att_1",
	}, workitem.AskOnWorkItemInput{
		ItemID:      &middleID,
		Question:    "Select target platforms?",
		MultiSelect: true,
		Options: []workitem.AskOption{
			{ID: "opt_mac", Label: "macOS", Recommended: true},
			{ID: "opt_win", Label: "Windows"},
			{ID: "opt_lin", Label: "Linux"},
		},
	}, env.bundle.Waiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem multi-select: %v", err)
	}

	badAttachments := []struct {
		name string
		body map[string]any
	}{
		{"empty_entry", map[string]any{"kind": "choice", "selected_option_ids": []string{"opt_mac"}, "attachments": []string{""}}},
		{"traversal", map[string]any{"kind": "choice", "selected_option_ids": []string{"opt_mac"}, "attachments": []string{"../secret.png"}}},
		{"cross_item_uri", map[string]any{"kind": "choice", "selected_option_ids": []string{"opt_mac"}, "attachments": []string{"/v1/items/" + upstreamID + "/attachments/a.png"}}},
		{"windows_reserved", map[string]any{"kind": "choice", "selected_option_ids": []string{"opt_mac"}, "attachments": []string{"CON.png"}}},
		{"trailing_dot", map[string]any{"kind": "choice", "selected_option_ids": []string{"opt_mac"}, "attachments": []string{"proof.png."}}},
		{"ntfs_ads", map[string]any{"kind": "choice", "selected_option_ids": []string{"opt_mac"}, "attachments": []string{"proof.png::$DATA"}}},
		{"query_smuggling", map[string]any{"kind": "choice", "selected_option_ids": []string{"opt_mac"}, "attachments": []string{uploaded.URI + "?x=1"}}},
		{"null_attachments", map[string]any{"kind": "choice", "selected_option_ids": []string{"opt_mac"}, "attachments": nil}},
	}
	for _, tc := range badAttachments {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			r, b := doReq(t, http.MethodPost, env.baseURL+"/v1/inbox/"+askRes.InboxItem.ID+"/resolve", env.token, nil, tc.body)
			if r.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("case %s: status = %d, want 422 (%s)", tc.name, r.StatusCode, string(b))
			}
		})
	}

	resolveResp, resolveBody := doReq(t, http.MethodPost, env.baseURL+"/v1/inbox/"+askRes.InboxItem.ID+"/resolve", env.token, nil, map[string]any{
		"kind":                "choice",
		"selected_option_ids": []string{"opt_mac", "opt_win"},
		"note":                "Ship desktop targets with attached spec",
		"attachments":         []string{uploaded.URI},
	})
	if resolveResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/inbox/:id/resolve with attachments = %d (%s)", resolveResp.StatusCode, string(resolveBody))
	}
	var resolved struct {
		Outcome    string `json:"outcome"`
		Resolution struct {
			SelectedOptionIDs []string `json:"selected_option_ids"`
			Attachments       []string `json:"attachments"`
		} `json:"resolution"`
	}
	if err := json.Unmarshal(resolveBody, &resolved); err != nil {
		t.Fatalf("decode resolve response: %v (%s)", err, string(resolveBody))
	}
	if resolved.Outcome != "selected" || len(resolved.Resolution.SelectedOptionIDs) != 2 ||
		len(resolved.Resolution.Attachments) != 1 || resolved.Resolution.Attachments[0] != uploaded.URI {
		t.Fatalf("unexpected resolve response: %+v (%s)", resolved, string(resolveBody))
	}

	// Verify the answer comment on the work item echoes the attachment.
	afterResp, afterBody := doReq(t, http.MethodGet, env.baseURL+"/v1/items/"+middleID, env.token, nil, nil)
	if afterResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/items/%s after resolve = %d", middleID, afterResp.StatusCode)
	}
	var afterItem struct {
		Status   string `json:"status"`
		Comments []struct {
			Kind        string   `json:"kind"`
			Attachments []string `json:"attachments"`
		} `json:"comments"`
	}
	if err := json.Unmarshal(afterBody, &afterItem); err != nil {
		t.Fatalf("decode afterItem: %v", err)
	}
	if afterItem.Status != "in_progress" {
		t.Fatalf("expected status=in_progress after resolve, got %s", afterItem.Status)
	}
	foundAnswerAttachment := false
	for _, c := range afterItem.Comments {
		if c.Kind == "answer" && len(c.Attachments) == 1 && c.Attachments[0] == uploaded.URI {
			foundAnswerAttachment = true
			break
		}
	}
	if !foundAnswerAttachment {
		t.Fatalf("expected answer comment to echo attachment %q, got comments=%+v", uploaded.URI, afterItem.Comments)
	}
}
