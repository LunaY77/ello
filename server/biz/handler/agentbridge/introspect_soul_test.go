package agentbridge_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"

	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	bridgehandler "github.com/LunaY77/ello/server/biz/handler/agentbridge"
	bothandler "github.com/LunaY77/ello/server/biz/handler/bot"
	"github.com/LunaY77/ello/server/biz/middleware"
	bridgerouter "github.com/LunaY77/ello/server/biz/router/agentbridge"
	botrouter "github.com/LunaY77/ello/server/biz/router/bot"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
)

type bridgeTestEnv struct {
	bundle     *botsvc.SQLiteBundle
	sessSvc    *sessionsvc.Service
	bridgeBase string
	pubBase    string
	botA       *botsvc.View
	botB       *botsvc.View
	slots      *countingSlotReleaser
	cleanup    func()
}

func setupControlPlaneBridgeEnv(t *testing.T, bindProject bool) *bridgeTestEnv {
	t.Helper()
	middleware.RegisterGoPoolPanicHandler(nil)

	bundle, err := botsvc.OpenSQLiteBundle(context.Background(), botsvc.SQLiteBundleConfig{
		DBPath:         ":memory:",
		HomeDir:        filepath.Join(t.TempDir(), "home"),
		AttachmentsDir: filepath.Join(t.TempDir(), "attachments"),
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}

	seedTestProject(t, bundle, "proj_cp_1", "ello-cp", t.TempDir())
	botA, err := bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "alpha_cp", Role: "Primary"})
	if err != nil {
		t.Fatalf("Create botA: %v", err)
	}
	botB, err := bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "beta_cp", Role: "Peer"})
	if err != nil {
		t.Fatalf("Create botB: %v", err)
	}
	seedTestRun(t, bundle, "run_cp_a", *botA.HomeSessionID, botA.ID)
	seedTestRun(t, bundle, "run_cp_b", *botB.HomeSessionID, botB.ID)

	var projPtr *string
	if bindProject {
		p := "proj_cp_1"
		projPtr = &p
	}
	verifier := mapRunVerifier{
		scopes: map[string]*workitem.InternalCallerScope{
			"run-tok-a": {
				RunID:     "run_cp_a",
				SessionID: *botA.HomeSessionID,
				BotID:     botA.ID,
				ProjectID: projPtr,
			},
			"run-tok-b": {
				RunID:     "run_cp_b",
				SessionID: *botB.HomeSessionID,
				BotID:     botB.ID,
				ProjectID: projPtr,
			},
		},
	}

	sessBus := sse.NewEventBus(sse.BusOptions{})
	jStore, err := journal.NewStore(journal.Options{BaseDir: filepath.Join(t.TempDir(), "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	sessSvc, err := sessionsvc.NewService(sessionsvc.Options{
		DB:           bundle.DB(),
		JournalStore: jStore,
		Bus:          sessBus,
	})
	if err != nil {
		t.Fatalf("sessionsvc.NewService: %v", err)
	}

	slots := &countingSlotReleaser{}
	wtSvc := wsrt.NewInternalWorktreeService(bundle.DB(), nil)
	bh := bridgehandler.NewHandler(
		sessSvc,
		bundle.Memory,
		bundle.Items,
		bundle.Inbox,
		bundle.Waiters,
		bridgehandler.WithBots(bundle.Bots),
		bridgehandler.WithSessions(sessSvc),
		bridgehandler.WithSlotReleaser(slots),
		bridgehandler.WithWorktree(wtSvc),
	)
	botH := bothandler.NewHandler(bundle.Bots, bundle.Folders, bundle.Memory, bundle.Items, bundle.Inbox, bundle.Waiters)

	bridgeBase, stopBridge := startHertz(t, func(h *server.Hertz) {
		bridgerouter.RegisterProtected(h, bh, bridgerouter.MiddlewareConfig{
			RunTokens:   verifier,
			Idempotency: middleware.NewMemoryIdempotencyStore(),
		})
	})
	pubBase, stopPub := startHertz(t, func(h *server.Hertz) {
		botrouter.RegisterWithMiddleware(
			h,
			botH,
			nil,
			middleware.Auth(staticAdminVerifier{token: "admin-tok"}),
			middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleUIClient),
			middleware.Idempotency(middleware.NewMemoryIdempotencyStore()),
		)
	})

	env := &bridgeTestEnv{
		bundle:     bundle,
		sessSvc:    sessSvc,
		bridgeBase: bridgeBase,
		pubBase:    pubBase,
		botA:       botA,
		botB:       botB,
		slots:      slots,
		cleanup: func() {
			stopPub()
			stopBridge()
			sessBus.Close()
			_ = bundle.Close()
		},
	}
	t.Cleanup(env.cleanup)
	return env
}

func TestSoulShowProposeApproveRejectAndConflict(t *testing.T) {
	env := setupControlPlaneBridgeEnv(t, true)

	// 1. Seed SOUL.md and read via GET /internal/v1/bots/soul.
	initialSoul := "# Alpha\nLine 1\nLine 2\n"
	if _, err := env.bundle.Bots.PutSoul(context.Background(), env.botA.ID, initialSoul, "", true); err != nil {
		t.Fatalf("PutSoul seed: %v", err)
	}
	resp, body := doReq(t, http.MethodGet, env.bridgeBase+"/internal/v1/bots/soul", "run-tok-a", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /internal/v1/bots/soul = %d (%s)", resp.StatusCode, string(body))
	}
	var soulDoc struct {
		OK      bool   `json:"ok"`
		BotID   string `json:"bot_id"`
		BotName string `json:"bot_name"`
		Content string `json:"content"`
		SHA256  string `json:"sha256"`
	}
	if err := json.Unmarshal(body, &soulDoc); err != nil || !soulDoc.OK || soulDoc.Content != initialSoul || len(soulDoc.SHA256) != 64 {
		t.Fatalf("unexpected soul response: %+v err=%v (%s)", soulDoc, err, string(body))
	}

	// 2. Identical content or empty content rejected with 422.
	resp, _ = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/bots/soul/propose", "run-tok-a", nil, map[string]any{
		"proposed_content": initialSoul,
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("identical soul propose expected 422, got %d", resp.StatusCode)
	}
	resp, _ = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/bots/soul/propose", "run-tok-a", nil, map[string]any{
		"proposed_content": "   ",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("empty soul propose expected 422, got %d", resp.StatusCode)
	}

	// 3. Propose non-blocking edit and reject via POST /v1/inbox/:id/resolve.
	v2Soul := "# Alpha\nLine 1\nLine 2 updated\nLine 3\n"
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/bots/soul/propose", "run-tok-a", nil, map[string]any{
		"proposed_content": v2Soul,
		"reason":           "Tighten testing guidelines",
		"wait":             false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /internal/v1/bots/soul/propose = %d (%s)", resp.StatusCode, string(body))
	}
	var prop1 struct {
		OK           bool   `json:"ok"`
		InboxItemID  string `json:"inbox_item_id"`
		Status       string `json:"status"`
		BaseSHA256   string `json:"base_sha256"`
		UnifiedDiff  string `json:"unified_diff"`
		AddedLines   int    `json:"added_lines"`
		RemovedLines int    `json:"removed_lines"`
	}
	if err := json.Unmarshal(body, &prop1); err != nil || !prop1.OK || prop1.InboxItemID == "" || prop1.AddedLines != 2 || prop1.RemovedLines != 1 || !strings.Contains(prop1.UnifiedDiff, "+Line 3") {
		t.Fatalf("unexpected proposal 1: %+v err=%v (%s)", prop1, err, string(body))
	}

	resp, body = doReq(t, http.MethodPost, env.pubBase+"/v1/inbox/"+prop1.InboxItemID+"/resolve", "admin-tok", nil, map[string]any{
		"kind":     "soul_edit",
		"decision": "reject",
		"note":     "Keep existing wording",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reject soul_edit = %d (%s)", resp.StatusCode, string(body))
	}
	afterReject, err := env.bundle.Bots.GetSoul(context.Background(), env.botA.ID)
	if err != nil || afterReject.Content != initialSoul {
		t.Fatalf("SOUL.md must remain untouched after rejection, got %q err=%v", afterReject.Content, err)
	}

	// 4. Blocking --wait proposal approved concurrently -> updates SOUL.md atomically and wakes waiter.
	type waitOut struct {
		status int
		body   []byte
	}
	waitCh := make(chan waitOut, 1)
	go func() {
		r, b := doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/bots/soul/propose", "run-tok-a", nil, map[string]any{
			"proposed_content": v2Soul,
			"reason":           "Adopt strict L1 live test standard",
			"wait":             true,
			"timeout_seconds":  10,
		})
		waitCh <- waitOut{status: r.StatusCode, body: b}
	}()

	// Wait until the pending soul_edit card is persisted AND the blocking
	// waiter has released the LLM concurrency slot before resolving.
	var pendingSoulID string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := inbox.StatePending
		kind := inbox.KindSoulEdit
		page, lErr := env.bundle.Inbox.ListItems(context.Background(), inbox.ListOptions{
			State: &st,
			Kind:  &kind,
			Limit: 10,
		})
		if lErr == nil && len(page.Items) > 0 && env.slots.released.Load() >= 1 {
			pendingSoulID = page.Items[0].ID
			break
		}
		runtime.Gosched()
	}
	if pendingSoulID == "" {
		t.Fatal("timed out waiting for pending soul_edit inbox item")
	}

	resp, body = doReq(t, http.MethodPost, env.pubBase+"/v1/inbox/"+pendingSoulID+"/resolve", "admin-tok", nil, map[string]any{
		"kind":     "soul_edit",
		"decision": "approve",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve soul_edit = %d (%s)", resp.StatusCode, string(body))
	}

	resWait := <-waitCh
	if resWait.status != http.StatusOK {
		t.Fatalf("blocking soul propose = %d (%s)", resWait.status, string(resWait.body))
	}
	var waited struct {
		OK        bool   `json:"ok"`
		Status    string `json:"status"`
		Approved  *bool  `json:"approved"`
		NewSHA256 string `json:"new_sha256"`
	}
	if err := json.Unmarshal(resWait.body, &waited); err != nil || !waited.OK || waited.Status != "approved" || waited.Approved == nil || !*waited.Approved || len(waited.NewSHA256) != 64 {
		t.Fatalf("unexpected blocking resolution: %+v err=%v (%s)", waited, err, string(resWait.body))
	}
	if env.slots.released.Load() < 1 || env.slots.reacquired.Load() < 1 {
		t.Fatalf("expected concurrency slot release & reacquire, got released=%d reacquired=%d", env.slots.released.Load(), env.slots.reacquired.Load())
	}
	afterApprove, err := env.bundle.Bots.GetSoul(context.Background(), env.botA.ID)
	if err != nil || afterApprove.Content != v2Soul {
		t.Fatalf("SOUL.md not updated after approve: got %q err=%v", afterApprove.Content, err)
	}

	// Verify session journal received both bot.soul_proposal and bot.soul_proposal.resolved notices.
	recs, err := env.sessSvc.ListRecords(context.Background(), *env.botA.HomeSessionID, sessionsvc.RecordsRequest{
		Branch: sessionsvc.RecordBranchAll,
		Limit:  50,
	})
	if err != nil {
		t.Fatalf("ListRecords: %v", err)
	}
	var sawProposal, sawApproved, sawRejected bool
	for _, r := range recs.Items {
		raw := string(r.Data)
		if strings.Contains(raw, `"bot.soul_proposal"`) {
			sawProposal = true
		}
		if strings.Contains(raw, `"bot.soul_proposal.resolved"`) && strings.Contains(raw, `"approved"`) {
			sawApproved = true
		}
		if strings.Contains(raw, `"bot.soul_proposal.resolved"`) && strings.Contains(raw, `"rejected"`) {
			sawRejected = true
		}
	}
	if !sawProposal || !sawApproved || !sawRejected {
		t.Fatalf("expected proposal + approved + rejected notices in session journal, got proposal=%v approved=%v rejected=%v", sawProposal, sawApproved, sawRejected)
	}

	// 5. Out-of-band SOUL.md edit triggers 409 REVISION_CONFLICT unless force=true.
	v3Soul := "# Alpha\nVersion 3 proposal\n"
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/bots/soul/propose", "run-tok-a", nil, map[string]any{
		"proposed_content": v3Soul,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("propose v3 = %d (%s)", resp.StatusCode, string(body))
	}
	var prop3 struct {
		InboxItemID string `json:"inbox_item_id"`
	}
	_ = json.Unmarshal(body, &prop3)

	// Simulate concurrent edit on disk before owner resolves prop3.
	if _, err := env.bundle.Bots.PutSoul(context.Background(), env.botA.ID, "# Alpha\nConcurrent external edit\n", "", true); err != nil {
		t.Fatalf("PutSoul external edit: %v", err)
	}
	resp, body = doReq(t, http.MethodPost, env.pubBase+"/v1/inbox/"+prop3.InboxItemID+"/resolve", "admin-tok", nil, map[string]any{
		"kind":     "soul_edit",
		"decision": "approve",
	})
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "REVISION_CONFLICT") {
		t.Fatalf("expected 409 REVISION_CONFLICT on stale base_sha256, got %d (%s)", resp.StatusCode, string(body))
	}
	resp, body = doReq(t, http.MethodPost, env.pubBase+"/v1/inbox/"+prop3.InboxItemID+"/resolve", "admin-tok", nil, map[string]any{
		"kind":     "soul_edit",
		"decision": "approve",
		"force":    true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("force approve soul_edit expected 200, got %d (%s)", resp.StatusCode, string(body))
	}
	finalDoc, err := env.bundle.Bots.GetSoul(context.Background(), env.botA.ID)
	if err != nil || finalDoc.Content != v3Soul {
		t.Fatalf("expected SOUL.md force-updated to v3, got %q err=%v", finalDoc.Content, err)
	}
}

func TestBrowserHandoffPayloadEightAttributionFields(t *testing.T) {
	env := setupControlPlaneBridgeEnv(t, false)
	ctx := context.Background()

	// 1. Minimal 4-field payload remains valid.
	minimalRaw := json.RawMessage(`{"browser_tab_id":"tab_1","origin":"https://example.com","reason":"captcha","instruction":"Solve captcha"}`)
	if _, err := env.bundle.Inbox.CreateItem(ctx, inbox.CreateItemInput{
		Kind:    inbox.KindBrowserHandoff,
		BotID:   env.botA.ID,
		Title:   "Minimal handoff",
		Summary: "CAPTCHA",
		Payload: minimalRaw,
	}); err != nil {
		t.Fatalf("minimal 4-field browser_handoff failed: %v", err)
	}

	// 2. Extended payload with all 8 optional non-null string attribution fields succeeds.
	fullRaw := json.RawMessage(`{
		"browser_tab_id":"tab_2",
		"origin":"https://accounts.example.com",
		"reason":"2fa",
		"instruction":"Complete OTP",
		"category":"auth_mfa",
		"reason_label":"Two-Factor Challenge",
		"trigger_action":"click",
		"trigger_selector":"#submit-login",
		"matched_rule":"mfa_prompt",
		"initiated_by_bot_id":"` + env.botA.ID + `",
		"initiated_by_bot_name":"alpha_cp",
		"domain":"accounts.example.com"
	}`)
	created, err := env.bundle.Inbox.CreateItem(ctx, inbox.CreateItemInput{
		Kind:    inbox.KindBrowserHandoff,
		BotID:   env.botA.ID,
		Title:   "Extended handoff",
		Summary: "2FA",
		Payload: fullRaw,
	})
	if err != nil {
		t.Fatalf("extended 12-field browser_handoff failed: %v", err)
	}
	if !strings.Contains(string(created.Payload), `"initiated_by_bot_name":"alpha_cp"`) || !strings.Contains(string(created.Payload), `"domain":"accounts.example.com"`) {
		t.Fatalf("expected attribution fields preserved in stored payload, got %s", string(created.Payload))
	}

	// 3. Explicit JSON null in any optional attribution field is rejected (422).
	nullFieldRaw := json.RawMessage(`{
		"browser_tab_id":"tab_3",
		"origin":"https://example.com",
		"reason":"login",
		"instruction":"Sign in",
		"category":null
	}`)
	if _, err := env.bundle.Inbox.CreateItem(ctx, inbox.CreateItemInput{
		Kind:    inbox.KindBrowserHandoff,
		BotID:   env.botA.ID,
		Title:   "Null category handoff",
		Summary: "Login",
		Payload: nullFieldRaw,
	}); err == nil {
		t.Fatal("expected explicit null on optional attribution field to fail validation")
	}
}

func TestWorkItemMemoryAskOfferAndProjectsBridgeEnhancements(t *testing.T) {
	env := setupControlPlaneBridgeEnv(t, false)

	// --- WorkItem enhancements ---
	resp, body := doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/items", "run-tok-a", nil, map[string]any{
		"title":       "Deliver control plane",
		"description": "Initial scope",
		"priority":    "p1",
		"status":      "in_progress",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create work item = %d (%s)", resp.StatusCode, string(body))
	}
	var createdItem struct {
		ID       string `json:"id"`
		Revision int32  `json:"revision"`
	}
	_ = json.Unmarshal(body, &createdItem)

	// Comment must NOT bump revision.
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/items/"+createdItem.ID+"/comments", "run-tok-a", nil, map[string]any{
		"body": "Progress note without revision bump",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add comment = %d (%s)", resp.StatusCode, string(body))
	}

	// Upload attachment via public API, then verify GET /internal/v1/items/:id includes comments & attachment download works.
	attPayload := []byte("hello attachment payload 0123456789")
	var mpBuf bytes.Buffer
	mpWriter := multipart.NewWriter(&mpBuf)
	fw, err := mpWriter.CreateFormFile("file", "spec.txt")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	_, _ = fw.Write(attPayload)
	_ = mpWriter.Close()
	upReq, _ := http.NewRequest(http.MethodPost, env.pubBase+"/v1/items/"+createdItem.ID+"/attachments", &mpBuf)
	upReq.Header.Set("Authorization", "Bearer admin-tok")
	upReq.Header.Set("Content-Type", mpWriter.FormDataContentType())
	upResp, err := http.DefaultClient.Do(upReq)
	if err != nil {
		t.Fatalf("upload attachment: %v", err)
	}
	upBody, _ := io.ReadAll(upResp.Body)
	_ = upResp.Body.Close()
	if upResp.StatusCode != http.StatusOK && upResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload attachment = %d (%s)", upResp.StatusCode, string(upBody))
	}
	var uploadedAtt struct {
		Filename string `json:"filename"`
	}
	_ = json.Unmarshal(upBody, &uploadedAtt)
	attID := uploadedAtt.Filename

	// Show item: revision still 1, comments included.
	resp, body = doReq(t, http.MethodGet, env.bridgeBase+"/internal/v1/items/"+createdItem.ID, "run-tok-a", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET item = %d (%s)", resp.StatusCode, string(body))
	}
	var itemDetail struct {
		Revision int32 `json:"revision"`
		Comments []struct {
			Body string `json:"body"`
		} `json:"comments"`
	}
	_ = json.Unmarshal(body, &itemDetail)
	if itemDetail.Revision != createdItem.Revision {
		t.Fatalf("comment unexpectedly bumped revision from %d to %d", createdItem.Revision, itemDetail.Revision)
	}
	if len(itemDetail.Comments) != 1 || itemDetail.Comments[0].Body != "Progress note without revision bump" {
		t.Fatalf("expected 1 comment on item detail, got %+v", itemDetail.Comments)
	}

	// Internal attachment download: base64 mode + Range mode + unauthorized botB blocked.
	resp, body = doReq(t, http.MethodGet, env.bridgeBase+"/internal/v1/items/"+createdItem.ID+"/attachments/"+attID+"?encoding=base64", "run-tok-a", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET internal attachment base64 = %d (%s)", resp.StatusCode, string(body))
	}
	var attJSON struct {
		OK         bool   `json:"ok"`
		DataBase64 string `json:"data_base64"`
	}
	_ = json.Unmarshal(body, &attJSON)
	decoded, err := base64.StdEncoding.DecodeString(attJSON.DataBase64)
	if err != nil || !attJSON.OK || !bytes.Equal(decoded, attPayload) {
		t.Fatalf("attachment base64 mismatch: got %q err=%v", string(decoded), err)
	}

	resp, body = doReq(t, http.MethodGet, env.bridgeBase+"/internal/v1/items/"+createdItem.ID+"/attachments/"+attID, "run-tok-a", map[string]string{"Range": "bytes=0-4"}, nil)
	if resp.StatusCode != http.StatusPartialContent || string(body) != "hello" {
		t.Fatalf("expected 206 'hello' on Range request, got %d %q", resp.StatusCode, string(body))
	}

	// Unauthorized botB cannot read attachment before sharing.
	resp, _ = doReq(t, http.MethodGet, env.bridgeBase+"/internal/v1/items/"+createdItem.ID+"/attachments/"+attID+"?encoding=base64", "run-tok-b", nil, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unshared botB attachment read expected 403, got %d", resp.StatusCode)
	}

	// Update omitting expected_revision succeeds; empty no-op does NOT bump revision; --title "" rejected (422).
	resp, body = doReq(t, http.MethodPatch, env.bridgeBase+"/internal/v1/items/"+createdItem.ID, "run-tok-a", nil, map[string]any{
		"title": "   ",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("empty title patch expected 422, got %d (%s)", resp.StatusCode, string(body))
	}
	resp, body = doReq(t, http.MethodPatch, env.bridgeBase+"/internal/v1/items/"+createdItem.ID, "run-tok-a", nil, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("no-op patch = %d (%s)", resp.StatusCode, string(body))
	}
	var noopView struct {
		Revision int32 `json:"revision"`
	}
	_ = json.Unmarshal(body, &noopView)
	if noopView.Revision != 1 {
		t.Fatalf("no-op patch bumped revision to %d", noopView.Revision)
	}

	resp, body = doReq(t, http.MethodPatch, env.bridgeBase+"/internal/v1/items/"+createdItem.ID, "run-tok-a", nil, map[string]any{
		"status": "done",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("done patch omitting expected_revision = %d (%s)", resp.StatusCode, string(body))
	}
	var doneView1 struct {
		Revision int32 `json:"revision"`
	}
	_ = json.Unmarshal(body, &doneView1)
	if doneView1.Revision != 2 {
		t.Fatalf("expected revision 2 after done, got %d", doneView1.Revision)
	}
	// Duplicate done does NOT bump revision.
	resp, body = doReq(t, http.MethodPatch, env.bridgeBase+"/internal/v1/items/"+createdItem.ID, "run-tok-a", nil, map[string]any{
		"status": "done",
	})
	var doneView2 struct {
		Revision int32 `json:"revision"`
	}
	_ = json.Unmarshal(body, &doneView2)
	if resp.StatusCode != http.StatusOK || doneView2.Revision != 2 {
		t.Fatalf("duplicate done should keep revision 2, got status=%d rev=%d", resp.StatusCode, doneView2.Revision)
	}

	// Share with botB, verify botB STILL cannot delete, then unshare and delete by botA.
	resp, _ = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/items/"+createdItem.ID+"/share", "run-tok-a", nil, map[string]any{
		"with":   env.botB.ID,
		"access": "write",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("share with botB = %d", resp.StatusCode)
	}
	resp, _ = doReq(t, http.MethodDelete, env.bridgeBase+"/internal/v1/items/"+createdItem.ID, "run-tok-b", nil, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("shared peer botB delete expected 403, got %d", resp.StatusCode)
	}
	resp, _ = doReq(t, http.MethodDelete, env.bridgeBase+"/internal/v1/items/"+createdItem.ID+"/share/"+env.botB.ID, "run-tok-a", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unshare botB = %d", resp.StatusCode)
	}
	resp, _ = doReq(t, http.MethodDelete, env.bridgeBase+"/internal/v1/items/"+createdItem.ID, "run-tok-a", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("originator botA delete = %d", resp.StatusCode)
	}

	// Human-created item assigned to botA (origin_bot_id == nil) MUST NOT be deletable over internal bridge.
	resp, body = doReq(t, http.MethodPost, env.pubBase+"/v1/items", "admin-tok", nil, map[string]any{
		"title":        "Human assigned task",
		"owner_bot_id": env.botA.ID,
		"priority":     "p0",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("human create work item = %d (%s)", resp.StatusCode, string(body))
	}
	var humanItem struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &humanItem)
	resp, body = doReq(t, http.MethodDelete, env.bridgeBase+"/internal/v1/items/"+humanItem.ID, "run-tok-a", nil, nil)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "WORK_ITEM_SCOPE_FORBIDDEN") {
		t.Fatalf("assigned botA must NOT delete human-created work item, got %d (%s)", resp.StatusCode, string(body))
	}

	// Cross-Bot delegated item created by botB and owned by botA MUST NOT be deletable by botA,
	// while originator botB CAN delete it.
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/items", "run-tok-b", nil, map[string]any{
		"title": "Delegated from botB to botA",
		"owner": env.botA.ID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("botB create delegated item = %d (%s)", resp.StatusCode, string(body))
	}
	var delegatedItem struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &delegatedItem)
	resp, body = doReq(t, http.MethodDelete, env.bridgeBase+"/internal/v1/items/"+delegatedItem.ID, "run-tok-a", nil, nil)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "WORK_ITEM_SCOPE_FORBIDDEN") {
		t.Fatalf("assigned botA must NOT delete botB-originated work item, got %d (%s)", resp.StatusCode, string(body))
	}
	resp, body = doReq(t, http.MethodDelete, env.bridgeBase+"/internal/v1/items/"+delegatedItem.ID, "run-tok-b", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("originator botB delete delegated item = %d (%s)", resp.StatusCode, string(body))
	}

	// --- Memory enhancements ---
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/memory/write", "run-tok-a", nil, map[string]any{
		"scope":   "bot",
		"topic":   "playbook",
		"content": "v1 content",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("memory write v1 = %d (%s)", resp.StatusCode, string(body))
	}
	// Update omitting expected_revision succeeds cleanly.
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/memory/write", "run-tok-a", nil, map[string]any{
		"scope":   "bot",
		"topic":   "playbook",
		"content": "v2 content",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("memory write v2 without expected_revision = %d (%s)", resp.StatusCode, string(body))
	}
	resp, body = doReq(t, http.MethodGet, env.bridgeBase+"/internal/v1/memory?scope=bot", "run-tok-a", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"playbook"`) {
		t.Fatalf("memory list = %d (%s)", resp.StatusCode, string(body))
	}
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/memory/delete", "run-tok-a", nil, map[string]any{
		"scope": "bot",
		"topic": "playbook",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("memory delete = %d (%s)", resp.StatusCode, string(body))
	}

	// --- Ask enhancements ---
	// 1 option or duplicate options rejected with 422.
	resp, _ = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/ask", "run-tok-a", nil, map[string]any{
		"question": "Pick one",
		"options":  []string{"OnlyOne"},
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("single option ask expected 422, got %d", resp.StatusCode)
	}
	resp, _ = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/ask", "run-tok-a", nil, map[string]any{
		"question": "Pick one",
		"options":  []string{"Alpha", "alpha"},
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("duplicate option ask expected 422, got %d", resp.StatusCode)
	}

	// Free-text ask answer: reply_text populated, choice/note omitted, approved omitted.
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/ask", "run-tok-a", nil, map[string]any{
		"question": "Which region?",
		"wait":     false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create open ask = %d (%s)", resp.StatusCode, string(body))
	}
	var openAsk struct {
		InboxItemID string `json:"inbox_item_id"`
		WorkItemID  string `json:"work_item_id"`
		CommentID   string `json:"comment_id"`
	}
	_ = json.Unmarshal(body, &openAsk)
	resp, _ = doReq(t, http.MethodPost, env.pubBase+"/v1/items/"+openAsk.WorkItemID+"/comments", "admin-tok", nil, map[string]any{
		"reply_to_ask_id": openAsk.CommentID,
		"body":            "ap-southeast-1",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("reply free-text ask = %d", resp.StatusCode)
	}
	resp, body = doReq(t, http.MethodGet, env.bridgeBase+"/internal/v1/ask?state=resolved", "run-tok-a", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list resolved asks = %d (%s)", resp.StatusCode, string(body))
	}
	var askList struct {
		Items []struct {
			InboxItemID string  `json:"inbox_item_id"`
			ReplyText   *string `json:"reply_text"`
			Choice      *string `json:"choice"`
			Note        *string `json:"note"`
			Approved    *bool   `json:"approved"`
		} `json:"items"`
	}
	_ = json.Unmarshal(body, &askList)
	if len(askList.Items) == 0 || askList.Items[0].ReplyText == nil || *askList.Items[0].ReplyText != "ap-southeast-1" {
		t.Fatalf("expected reply_text=ap-southeast-1, got %+v (%s)", askList.Items, string(body))
	}
	if askList.Items[0].Choice != nil || askList.Items[0].Note != nil || askList.Items[0].Approved != nil {
		t.Fatalf("free-text ask must not duplicate choice/note or set approved, got %+v", askList.Items[0])
	}

	// Create a multi-select ask with pipe-delimited descriptions and verify ask list preserves multi_select and option_details.
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/ask", "run-tok-a", nil, map[string]any{
		"question":     "Which checks should run?",
		"options":      []string{"Unit | Fast offline suite", "Live | Real binary smoke"},
		"multi_select": true,
		"wait":         false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create multi-select ask = %d (%s)", resp.StatusCode, string(body))
	}
	var multiAsk struct {
		InboxItemID string `json:"inbox_item_id"`
	}
	_ = json.Unmarshal(body, &multiAsk)
	resp, body = doReq(t, http.MethodGet, env.bridgeBase+"/internal/v1/ask?state=pending", "run-tok-a", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list pending asks = %d (%s)", resp.StatusCode, string(body))
	}
	var pendingList struct {
		Items []struct {
			InboxItemID   string   `json:"inbox_item_id"`
			MultiSelect   bool     `json:"multi_select"`
			Options       []string `json:"options"`
			OptionDetails []struct {
				ID          string `json:"id"`
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"option_details"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &pendingList); err != nil {
		t.Fatalf("decode pending ask list: %v (%s)", err, string(body))
	}
	foundMulti := false
	for _, it := range pendingList.Items {
		if it.InboxItemID != multiAsk.InboxItemID {
			continue
		}
		foundMulti = true
		if !it.MultiSelect || len(it.OptionDetails) != 2 ||
			it.OptionDetails[0].Description != "Fast offline suite" ||
			it.OptionDetails[1].Description != "Real binary smoke" {
			t.Fatalf("expected multi_select=true and option_details descriptions preserved, got %+v", it)
		}
	}
	if !foundMulti {
		t.Fatalf("multi-select ask %s missing from pending ask list (%s)", multiAsk.InboxItemID, string(body))
	}

	// Cancel pending ask and verify state=cancelled and state=all.
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/ask", "run-tok-a", nil, map[string]any{
		"question": "Should we cancel this?",
		"options":  []string{"Yes", "No"},
		"wait":     false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create cancelable ask = %d (%s)", resp.StatusCode, string(body))
	}
	var cancelAsk struct {
		InboxItemID string `json:"inbox_item_id"`
	}
	_ = json.Unmarshal(body, &cancelAsk)
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/ask/"+cancelAsk.InboxItemID+"/cancel", "run-tok-a", nil, map[string]any{
		"reason": "No longer needed",
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"cancelled"`) {
		t.Fatalf("cancel ask = %d (%s)", resp.StatusCode, string(body))
	}
	resp, body = doReq(t, http.MethodGet, env.bridgeBase+"/internal/v1/ask?state=cancelled", "run-tok-a", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), cancelAsk.InboxItemID) {
		t.Fatalf("list cancelled asks = %d (%s)", resp.StatusCode, string(body))
	}
	resp, body = doReq(t, http.MethodGet, env.bridgeBase+"/internal/v1/ask?state=all", "run-tok-a", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), cancelAsk.InboxItemID) || !strings.Contains(string(body), openAsk.InboxItemID) {
		t.Fatalf("list all asks = %d (%s)", resp.StatusCode, string(body))
	}

	// --- SOUL proposal expected_revision & cancel -> approve 409 ---
	resp, body = doReq(t, http.MethodGet, env.bridgeBase+"/internal/v1/bots/soul", "run-tok-a", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get soul before propose = %d (%s)", resp.StatusCode, string(body))
	}
	var soulSnap struct {
		Content  string `json:"content"`
		SHA256   string `json:"sha256"`
		Revision string `json:"revision"`
	}
	_ = json.Unmarshal(body, &soulSnap)

	// Stale expected_revision must fail with 409.
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/bots/soul/propose", "run-tok-a", nil, map[string]any{
		"proposed_content":  soulSnap.Content + "\nStale edit.\n",
		"reason":            "stale revision test",
		"expected_revision": "stale-rev-mismatch",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("stale expected_revision soul propose expected 409, got %d (%s)", resp.StatusCode, string(body))
	}

	// Matching expected_revision succeeds; cancelling then attempting approve must return 409 and leave SOUL.md unchanged.
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/bots/soul/propose", "run-tok-a", nil, map[string]any{
		"proposed_content":  soulSnap.Content + "\nCancelled edit.\n",
		"reason":            "cancel race test",
		"expected_revision": soulSnap.Revision,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("matching expected_revision soul propose = %d (%s)", resp.StatusCode, string(body))
	}
	var soulProp struct {
		InboxItemID  string `json:"inbox_item_id"`
		BaseRevision string `json:"base_revision"`
	}
	_ = json.Unmarshal(body, &soulProp)
	if soulProp.InboxItemID == "" || soulProp.BaseRevision != soulSnap.Revision {
		t.Fatalf("unexpected soul propose response: %+v (%s)", soulProp, string(body))
	}
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/bots/soul/proposals/"+soulProp.InboxItemID+"/cancel", "run-tok-a", nil, map[string]any{
		"reason": "withdrawn by agent",
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"cancelled"`) {
		t.Fatalf("cancel soul proposal = %d (%s)", resp.StatusCode, string(body))
	}
	resp, body = doReq(t, http.MethodPost, env.pubBase+"/v1/inbox/"+soulProp.InboxItemID+"/resolve", "admin-tok", nil, map[string]any{
		"kind":     "soul_edit",
		"decision": "allow",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("approve cancelled soul proposal expected 409, got %d (%s)", resp.StatusCode, string(body))
	}
	resp, body = doReq(t, http.MethodGet, env.bridgeBase+"/internal/v1/bots/soul", "run-tok-a", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-read soul after cancelled approve = %d (%s)", resp.StatusCode, string(body))
	}
	var soulAfter struct {
		Content string `json:"content"`
		SHA256  string `json:"sha256"`
	}
	_ = json.Unmarshal(body, &soulAfter)
	if soulAfter.Content != soulSnap.Content || soulAfter.SHA256 != soulSnap.SHA256 {
		t.Fatalf("SOUL.md mutated after cancelled approve: before=%q after=%q", soulSnap.SHA256, soulAfter.SHA256)
	}

	// --- Bot Offer enhancements ---
	// Duplicate case-insensitive name returns 409 CONFLICT.
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/bots/offer", "run-tok-a", nil, map[string]any{
		"name": "ALPHA_CP",
		"role": "Duplicate",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate offer name expected 409, got %d (%s)", resp.StatusCode, string(body))
	}
	// Valid offer creates a pending proposal.
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/bots/offer", "run-tok-a", nil, map[string]any{
		"name": "gamma_cp",
		"role": "Specialist",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create bot offer = %d (%s)", resp.StatusCode, string(body))
	}
	if !strings.Contains(string(body), `"gamma_cp"`) {
		t.Fatalf("expected created offer proposal name in response, got %s", string(body))
	}
	var createdOffer struct {
		OfferID string `json:"offer_id"`
	}
	_ = json.Unmarshal(body, &createdOffer)

	resp, body = doReq(t, http.MethodGet, env.bridgeBase+"/internal/v1/bots/offers", "run-tok-a", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), createdOffer.OfferID) {
		t.Fatalf("list bot offers = %d (%s)", resp.StatusCode, string(body))
	}
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/bots/offers/"+createdOffer.OfferID+"/cancel", "run-tok-a", nil, map[string]any{
		"reason": "Changed plan",
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"cancelled"`) {
		t.Fatalf("cancel bot offer = %d (%s)", resp.StatusCode, string(body))
	}

	// --- Worktree / Internal projects enhancements ---
	// Unbound session can list visible projects over internal bridge.
	resp, body = doReq(t, http.MethodGet, env.bridgeBase+"/internal/v1/projects", "run-tok-a", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"proj_cp_1"`) {
		t.Fatalf("GET /internal/v1/projects = %d (%s)", resp.StatusCode, string(body))
	}
	// Branch name validation runs BEFORE project lookup (422 even with unknown project_id).
	resp, body = doReq(t, http.MethodPost, env.bridgeBase+"/internal/v1/worktree/create", "run-tok-a", nil, map[string]any{
		"project_id": "proj_does_not_exist",
		"branch":     "-leading-dash-invalid",
	})
	if (resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusUnprocessableEntity) || !strings.Contains(string(body), "branch") {
		t.Fatalf("invalid branch name expected 400/422 branch validation before project lookup, got %d (%s)", resp.StatusCode, string(body))
	}

	// Seed a second project to confirm archived projects are hidden from GET /internal/v1/projects.
	archivedAt := env.bundle.DB().NowISO()
	if err := env.bundle.DB().WriterQuery.Project.WithContext(context.Background()).Create(&model.Project{
		ID:         "proj_archived",
		Name:       "archived-repo",
		RootPath:   t.TempDir(),
		HostID:     "local",
		Revision:   1,
		CreatedAt:  archivedAt,
		UpdatedAt:  archivedAt,
		ArchivedAt: &archivedAt,
	}); err != nil {
		t.Fatalf("seed archived project: %v", err)
	}
	resp, body = doReq(t, http.MethodGet, env.bridgeBase+"/internal/v1/projects", "run-tok-a", nil, nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(body), "proj_archived") {
		t.Fatalf("archived project must not appear in GET /internal/v1/projects, got %d (%s)", resp.StatusCode, string(body))
	}
}
