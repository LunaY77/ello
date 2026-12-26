package agentbridge_test

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"

	"github.com/LunaY77/ello/server/biz/dal/journal"
	bridgehandler "github.com/LunaY77/ello/server/biz/handler/agentbridge"
	bothandler "github.com/LunaY77/ello/server/biz/handler/bot"
	"github.com/LunaY77/ello/server/biz/middleware"
	bridgerouter "github.com/LunaY77/ello/server/biz/router/agentbridge"
	botrouter "github.com/LunaY77/ello/server/biz/router/bot"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

func TestInternalAskAutoCreatesWorkItemOpenEndedAndWakesFromCommentAnswer(t *testing.T) {
	middleware.RegisterGoPoolPanicHandler(nil)

	bundle, err := botsvc.OpenSQLiteBundle(context.Background(), botsvc.SQLiteBundleConfig{
		DBPath:  ":memory:",
		HomeDir: filepath.Join(t.TempDir(), "home"),
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}
	defer func() { _ = bundle.Close() }()

	seedTestProject(t, bundle, "proj_ask_bridge", "ello", t.TempDir())
	botA, err := bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "ask_alpha", Role: "Alpha"})
	if err != nil {
		t.Fatalf("Create botA: %v", err)
	}
	seedTestRun(t, bundle, "run_ask_a", *botA.HomeSessionID, botA.ID)

	projID := "proj_ask_bridge"
	verifier := mapRunVerifier{
		scopes: map[string]*workitem.InternalCallerScope{
			"run-tok-ask-a": {
				RunID:     "run_ask_a",
				SessionID: *botA.HomeSessionID,
				BotID:     botA.ID,
				ProjectID: &projID,
			},
		},
	}

	sessBus := sse.NewEventBus(sse.BusOptions{})
	t.Cleanup(sessBus.Close)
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

	bh := bridgehandler.NewHandler(sessSvc, bundle.Memory, bundle.Items, bundle.Inbox, bundle.Waiters)
	botH := bothandler.NewHandler(bundle.Bots, bundle.Folders, bundle.Memory, bundle.Items, bundle.Inbox, bundle.Waiters)

	bridgeBase, stopBridge := startHertz(t, func(h *server.Hertz) {
		bridgerouter.RegisterProtected(h, bh, bridgerouter.MiddlewareConfig{
			RunTokens:   verifier,
			Idempotency: middleware.NewMemoryIdempotencyStore(),
		})
	})
	defer stopBridge()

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
	defer stopPub()

	// 1. Non-blocking open-ended ask WITHOUT item_id or options -> auto-creates WorkItem & empty options.
	openResp, openBody := doReq(t, http.MethodPost, bridgeBase+"/internal/v1/ask", "run-tok-ask-a", nil, map[string]any{
		"question": "What target domain should we deploy to?",
		"wait":     false,
	})
	if openResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /internal/v1/ask (open-ended, no-wait) = %d (%s)", openResp.StatusCode, string(openBody))
	}
	var openCreated struct {
		OK          bool   `json:"ok"`
		InboxItemID string `json:"inbox_item_id"`
		WorkItemID  string `json:"work_item_id"`
		CommentID   string `json:"comment_id"`
		Status      string `json:"status"`
	}
	if err := json.Unmarshal(openBody, &openCreated); err != nil || !openCreated.OK || openCreated.WorkItemID == "" || openCreated.CommentID == "" {
		t.Fatalf("expected auto-created work_item_id and comment_id, got %+v err=%v (%s)", openCreated, err, string(openBody))
	}

	// Answer open-ended ask via POST /v1/items/:id/comments with pure free-text body.
	ansOpenResp, ansOpenBody := doReq(t, http.MethodPost, pubBase+"/v1/items/"+openCreated.WorkItemID+"/comments", "admin-tok", nil, map[string]any{
		"reply_to_ask_id": openCreated.CommentID,
		"body":            "deploy to app.ello.local",
	})
	if ansOpenResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST free-text answer comment = %d (%s)", ansOpenResp.StatusCode, string(ansOpenBody))
	}

	// 2. Blocking ask WITH item_id and label|description options -> woken by POST /v1/items/:id/comments!
	type waitResult struct {
		status int
		body   []byte
	}
	resCh := make(chan waitResult, 1)
	go func() {
		r, b := doReq(t, http.MethodPost, bridgeBase+"/internal/v1/ask", "run-tok-ask-a", nil, map[string]any{
			"item_id":         openCreated.WorkItemID,
			"question":        "Confirm TLS mode?",
			"options":         []string{"Strict mTLS | Mutual certificate auth", "Standard TLS | Public CA"},
			"recommended":     "1",
			"wait":            true,
			"timeout_seconds": 15,
		})
		resCh <- waitResult{status: r.StatusCode, body: b}
	}()

	// Poll GET /v1/items/:id until active_ask appears for the blocking ask.
	var blockingCommentID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r, b := doReq(t, http.MethodGet, pubBase+"/v1/items/"+openCreated.WorkItemID, "admin-tok", nil, nil)
		if r.StatusCode == http.StatusOK {
			var d struct {
				Status    string `json:"status"`
				ActiveAsk *struct {
					CommentID string `json:"comment_id"`
					Options   []struct {
						ID          string  `json:"id"`
						Label       string  `json:"label"`
						Description *string `json:"description"`
						Recommended bool    `json:"recommended"`
					} `json:"options"`
				} `json:"active_ask"`
			}
			_ = json.Unmarshal(b, &d)
			if d.Status == "needs_you" && d.ActiveAsk != nil && d.ActiveAsk.CommentID != openCreated.CommentID {
				if len(d.ActiveAsk.Options) != 2 || d.ActiveAsk.Options[0].Label != "Strict mTLS" || d.ActiveAsk.Options[0].Description == nil {
					t.Fatalf("expected label|description split on active_ask options, got %+v", d.ActiveAsk.Options)
				}
				blockingCommentID = d.ActiveAsk.CommentID
				break
			}
		}
		runtime.Gosched()
	}
	if blockingCommentID == "" {
		t.Fatalf("timed out waiting for blocking ask to populate active_ask")
	}

	ansBlockResp, ansBlockBody := doReq(t, http.MethodPost, pubBase+"/v1/items/"+openCreated.WorkItemID+"/comments", "admin-tok", nil, map[string]any{
		"reply_to_ask_id":    blockingCommentID,
		"selected_option_id": "opt_1",
		"body":               "Use internal CA bundle",
	})
	if ansBlockResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST blocking answer comment = %d (%s)", ansBlockResp.StatusCode, string(ansBlockBody))
	}

	select {
	case wr := <-resCh:
		if wr.status != http.StatusOK {
			t.Fatalf("blocking /internal/v1/ask returned %d (%s)", wr.status, string(wr.body))
		}
		var out struct {
			Status           string `json:"status"`
			WorkItemID       string `json:"work_item_id"`
			SelectedOptionID string `json:"selected_option_id"`
			SelectedLabel    string `json:"selected_label"`
			Choice           string `json:"choice"`
			ReplyText        string `json:"reply_text"`
		}
		if err := json.Unmarshal(wr.body, &out); err != nil || out.Status != "resolved" || out.WorkItemID != openCreated.WorkItemID || out.SelectedLabel != "Strict mTLS" || out.ReplyText != "Use internal CA bundle" {
			t.Fatalf("unexpected woken ask response: %+v err=%v (%s)", out, err, string(wr.body))
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("blocking /internal/v1/ask was not woken after answering on /v1/items/:id/comments")
	}

	// 3. GET /internal/v1/ask?state=all lists both asks with work_item_id populated.
	listResp, listBody := doReq(t, http.MethodGet, bridgeBase+"/internal/v1/ask?state=all", "run-tok-ask-a", nil, nil)
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /internal/v1/ask?state=all = %d (%s)", listResp.StatusCode, string(listBody))
	}
	var listed struct {
		Items []struct {
			WorkItemID string `json:"work_item_id"`
			State      string `json:"state"`
		} `json:"items"`
	}
	if err := json.Unmarshal(listBody, &listed); err != nil || len(listed.Items) != 2 {
		t.Fatalf("expected 2 ask items in list, got %+v err=%v (%s)", listed, err, string(listBody))
	}
	for _, it := range listed.Items {
		if it.WorkItemID != openCreated.WorkItemID || it.State != "resolved" {
			t.Fatalf("expected resolved ask bound to %s, got %+v", openCreated.WorkItemID, it)
		}
	}
}

type controlledSlotReleaser struct {
	released      atomic.Int32
	reacquired    atomic.Int32
	reacqCanceled atomic.Int32
	onRelease     func(inboxItemID string)
	onReacquire   func(ctx context.Context, inboxItemID string) error
}

func (s *controlledSlotReleaser) ReleaseSlot(_ context.Context, _ workitem.InternalCallerScope, inboxItemID string) error {
	s.released.Add(1)
	if s.onRelease != nil {
		s.onRelease(inboxItemID)
	}
	return nil
}

func (s *controlledSlotReleaser) ReacquireSlot(ctx context.Context, _ workitem.InternalCallerScope, inboxItemID string) error {
	s.reacquired.Add(1)
	if s.onReacquire != nil {
		err := s.onReacquire(ctx, inboxItemID)
		if ctx.Err() != nil {
			s.reacqCanceled.Add(1)
		}
		return err
	}
	return nil
}

type askTestWakeRecorder struct {
	ch chan workitem.CommentWakeRequest
}

func (w *askTestWakeRecorder) WakeSession(_ context.Context, req workitem.CommentWakeRequest) (workitem.CommentWakeResult, error) {
	w.ch <- req
	return workitem.CommentWakeResult{SessionID: req.SessionID}, nil
}

func TestInternalAskMultiSelectShortWaitSkipsSlotChurnAndCancelOnTimeout(t *testing.T) {
	middleware.RegisterGoPoolPanicHandler(nil)

	bundle, err := botsvc.OpenSQLiteBundle(context.Background(), botsvc.SQLiteBundleConfig{
		DBPath:  ":memory:",
		HomeDir: filepath.Join(t.TempDir(), "home"),
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}
	defer func() { _ = bundle.Close() }()

	botA, err := bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "ask_multi", Role: "Multi"})
	if err != nil {
		t.Fatalf("Create botA: %v", err)
	}
	seedTestRun(t, bundle, "run_ask_multi", *botA.HomeSessionID, botA.ID)

	verifier := mapRunVerifier{
		scopes: map[string]*workitem.InternalCallerScope{
			"run-tok-multi": {
				RunID:     "run_ask_multi",
				SessionID: *botA.HomeSessionID,
				BotID:     botA.ID,
			},
		},
	}

	slots := &controlledSlotReleaser{}
	bh := bridgehandler.NewHandler(
		nil,
		bundle.Memory,
		bundle.Items,
		bundle.Inbox,
		bundle.Waiters,
		bridgehandler.WithSlotReleaser(slots),
	)
	botH := bothandler.NewHandler(bundle.Bots, bundle.Folders, bundle.Memory, bundle.Items, bundle.Inbox, bundle.Waiters)

	bridgeBase, stopBridge := startHertz(t, func(h *server.Hertz) {
		bridgerouter.RegisterProtected(h, bh, bridgerouter.MiddlewareConfig{
			RunTokens:   verifier,
			Idempotency: middleware.NewMemoryIdempotencyStore(),
		})
	})
	defer stopBridge()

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
	defer stopPub()

	// 1. Empty GET /internal/v1/ask returns explicit JSON `"items":[]`.
	emptyResp, emptyBody := doReq(t, http.MethodGet, bridgeBase+"/internal/v1/ask?state=pending", "run-tok-multi", nil, nil)
	if emptyResp.StatusCode != http.StatusOK || !strings.Contains(string(emptyBody), `"items":[]`) {
		t.Fatalf("GET empty /internal/v1/ask = %d (%s), want items:[]", emptyResp.StatusCode, string(emptyBody))
	}

	// 2. Open-ended multi_select=true without options is rejected with 422.
	badResp, badBody := doReq(t, http.MethodPost, bridgeBase+"/internal/v1/ask", "run-tok-multi", nil, map[string]any{
		"question":     "Invalid open multi?",
		"multi_select": true,
		"wait":         false,
	})
	if badResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("open-ended multi_select = %d (%s), want 422", badResp.StatusCode, string(badBody))
	}

	// 3. Multi-select ask persists multi_select=true on both WorkItem ActiveAsk and Inbox choice card,
	// and deduplicates/sorts multiple selected_option_ids in option-definition order.
	multiResp, multiBody := doReq(t, http.MethodPost, bridgeBase+"/internal/v1/ask", "run-tok-multi", nil, map[string]any{
		"question":     "Select target platforms",
		"options":      []string{"macOS", "Windows", "Linux"},
		"multi_select": true,
		"wait":         false,
	})
	if multiResp.StatusCode != http.StatusOK {
		t.Fatalf("POST multi_select ask = %d (%s)", multiResp.StatusCode, string(multiBody))
	}
	var multiCreated struct {
		InboxItemID string `json:"inbox_item_id"`
		WorkItemID  string `json:"work_item_id"`
	}
	if err := json.Unmarshal(multiBody, &multiCreated); err != nil || multiCreated.InboxItemID == "" {
		t.Fatalf("decode multiCreated: %v (%s)", err, string(multiBody))
	}
	wiResp, wiBody := doReq(t, http.MethodGet, pubBase+"/v1/items/"+multiCreated.WorkItemID, "admin-tok", nil, nil)
	if wiResp.StatusCode != http.StatusOK || !strings.Contains(string(wiBody), `"multi_select":true`) {
		t.Fatalf("expected active_ask.multi_select=true on work item, got %d (%s)", wiResp.StatusCode, string(wiBody))
	}
	resResp, resBody := doReq(t, http.MethodPost, pubBase+"/v1/inbox/"+multiCreated.InboxItemID+"/resolve", "admin-tok", nil, map[string]any{
		"kind":                "choice",
		"decision":            "selected",
		"selected_option_ids": []string{"opt_3", "opt_1", "opt_3"},
		"note":                "Ship macOS + Linux first",
	})
	if resResp.StatusCode != http.StatusOK {
		t.Fatalf("resolve multi_select inbox = %d (%s)", resResp.StatusCode, string(resBody))
	}
	var resolved struct {
		Resolution struct {
			SelectedOptionIDs []string `json:"selected_option_ids"`
		} `json:"resolution"`
	}
	if err := json.Unmarshal(resBody, &resolved); err != nil {
		t.Fatalf("decode resolved multi_select: %v (%s)", err, string(resBody))
	}
	if len(resolved.Resolution.SelectedOptionIDs) != 2 || resolved.Resolution.SelectedOptionIDs[0] != "opt_1" || resolved.Resolution.SelectedOptionIDs[1] != "opt_3" {
		t.Fatalf("expected normalized [opt_1 opt_3], got %+v", resolved.Resolution.SelectedOptionIDs)
	}

	// 4. Short wait (<5s) skips ReleaseSlot to avoid unnecessary slot churn and
	// returns HTTP 200 status="timeout" cleanly, keeping the card pending by default.
	toResp, toBody := doReq(t, http.MethodPost, bridgeBase+"/internal/v1/ask", "run-tok-multi", nil, map[string]any{
		"question":        "Will stay open on timeout?",
		"options":         []string{"Keep", "Drop"},
		"wait":            true,
		"timeout_seconds": 0.15,
	})
	if toResp.StatusCode != http.StatusOK {
		t.Fatalf("timeout ask (default keep) = %d (%s)", toResp.StatusCode, string(toBody))
	}
	var toOut struct {
		OK          bool   `json:"ok"`
		Status      string `json:"status"`
		Cancelled   bool   `json:"cancelled"`
		InboxItemID string `json:"inbox_item_id"`
		WorkItemID  string `json:"work_item_id"`
		CommentID   string `json:"comment_id"`
	}
	if err := json.Unmarshal(toBody, &toOut); err != nil || !toOut.OK || toOut.Status != "timeout" || toOut.Cancelled || toOut.InboxItemID == "" || toOut.WorkItemID == "" || toOut.CommentID == "" {
		t.Fatalf("unexpected default timeout output: %+v err=%v (%s)", toOut, err, string(toBody))
	}
	if slots.released.Load() != 0 || slots.reacquired.Load() != 0 {
		t.Fatalf("expected short wait (<5s) to skip ReleaseSlot/ReacquireSlot, got rel=%d reacq=%d",
			slots.released.Load(), slots.reacquired.Load())
	}
	// Card must remain pending / work item remains needs_you.
	keptWIResp, keptWIBody := doReq(t, http.MethodGet, pubBase+"/v1/items/"+toOut.WorkItemID, "admin-tok", nil, nil)
	if keptWIResp.StatusCode != http.StatusOK || !strings.Contains(string(keptWIBody), `"status":"needs_you"`) {
		t.Fatalf("expected work item to remain needs_you when cancel_on_timeout=false, got %d (%s)", keptWIResp.StatusCode, string(keptWIBody))
	}

	// 5. --wait with cancel_on_timeout=true auto-cancels the ask card on timeout and returns cancelled=true.
	cancelResp, cancelBody := doReq(t, http.MethodPost, bridgeBase+"/internal/v1/ask", "run-tok-multi", nil, map[string]any{
		"question":          "Auto-cancel on timeout?",
		"options":           []string{"Yes", "No"},
		"wait":              true,
		"timeout_seconds":   0.15,
		"cancel_on_timeout": true,
	})
	if cancelResp.StatusCode != http.StatusOK {
		t.Fatalf("timeout ask (cancel_on_timeout=true) = %d (%s)", cancelResp.StatusCode, string(cancelBody))
	}
	var cancelOut struct {
		OK          bool   `json:"ok"`
		Status      string `json:"status"`
		Cancelled   bool   `json:"cancelled"`
		InboxItemID string `json:"inbox_item_id"`
		WorkItemID  string `json:"work_item_id"`
	}
	if err := json.Unmarshal(cancelBody, &cancelOut); err != nil || !cancelOut.OK || cancelOut.Status != "timeout" || !cancelOut.Cancelled {
		t.Fatalf("unexpected cancel_on_timeout output: %+v err=%v (%s)", cancelOut, err, string(cancelBody))
	}
	closedWIResp, closedWIBody := doReq(t, http.MethodGet, pubBase+"/v1/items/"+cancelOut.WorkItemID, "admin-tok", nil, nil)
	if closedWIResp.StatusCode != http.StatusOK || !strings.Contains(string(closedWIBody), `"status":"in_progress"`) {
		t.Fatalf("expected work item to transition back to in_progress after cancel_on_timeout, got %d (%s)", closedWIResp.StatusCode, string(closedWIBody))
	}
	inbResp, inbBody := doReq(t, http.MethodGet, pubBase+"/v1/inbox/"+cancelOut.InboxItemID, "admin-tok", nil, nil)
	if inbResp.StatusCode != http.StatusOK || !strings.Contains(string(inbBody), `"state":"cancelled"`) {
		t.Fatalf("expected inbox card to be cancelled after cancel_on_timeout, got %d (%s)", inbResp.StatusCode, string(inbBody))
	}
}

// TestInternalAskTimeoutConcurrentResolveZeroLostAnswer proves that once
// waitCtx expires (even while ReacquireSlot is still waiting for a concurrency
// slot), the inline waiter has already been unregistered atomically under
// AskWaiterRegistry.mu so a human answer arriving during ReacquireSlot receives
// resumed_via="durable_resume" and wakes the session instead of being swallowed
// into an unread channel.
func TestInternalAskTimeoutConcurrentResolveZeroLostAnswer(t *testing.T) {
	middleware.RegisterGoPoolPanicHandler(nil)

	bundle, err := botsvc.OpenSQLiteBundle(context.Background(), botsvc.SQLiteBundleConfig{
		DBPath:  ":memory:",
		HomeDir: filepath.Join(t.TempDir(), "home"),
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}
	defer func() { _ = bundle.Close() }()

	wakeRec := &askTestWakeRecorder{ch: make(chan workitem.CommentWakeRequest, 4)}
	bundle.Items.SetCommentWakePort(wakeRec)

	botA, err := bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "ask_race_bot", Role: "Race"})
	if err != nil {
		t.Fatalf("Create botA: %v", err)
	}
	seedTestRun(t, bundle, "run_ask_race", *botA.HomeSessionID, botA.ID)

	verifier := mapRunVerifier{
		scopes: map[string]*workitem.InternalCallerScope{
			"run-tok-race-zero-loss": {
				RunID:     "run_ask_race",
				SessionID: *botA.HomeSessionID,
				BotID:     botA.ID,
			},
		},
	}

	enteredReacquire := make(chan string, 1)
	unblockReacquire := make(chan struct{})
	slots := &controlledSlotReleaser{
		onReacquire: func(ctx context.Context, inboxItemID string) error {
			enteredReacquire <- inboxItemID
			select {
			case <-unblockReacquire:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}

	bh := bridgehandler.NewHandler(
		nil,
		bundle.Memory,
		bundle.Items,
		bundle.Inbox,
		bundle.Waiters,
		bridgehandler.WithSlotReleaser(slots),
	)
	botH := bothandler.NewHandler(bundle.Bots, bundle.Folders, bundle.Memory, bundle.Items, bundle.Inbox, bundle.Waiters)

	bridgeBase, stopBridge := startHertz(t, func(h *server.Hertz) {
		bridgerouter.RegisterProtected(h, bh, bridgerouter.MiddlewareConfig{
			RunTokens:   verifier,
			Idempotency: middleware.NewMemoryIdempotencyStore(),
		})
	})
	defer stopBridge()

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
	defer stopPub()

	type askOutcome struct {
		status int
		body   []byte
	}
	askDone := make(chan askOutcome, 1)
	go func() {
		// Use timeout_seconds=5 (at threshold) so ReleaseSlot/ReacquireSlot engage,
		// and trigger a real waitCtx timeout while ReacquireSlot blocks.
		r, b := doReq(t, http.MethodPost, bridgeBase+"/internal/v1/ask", "run-tok-race-zero-loss", nil, map[string]any{
			"question":        "Race between timeout and human answer?",
			"options":         []string{"Proceed", "Hold"},
			"wait":            true,
			"timeout_seconds": 5,
		})
		askDone <- askOutcome{status: r.StatusCode, body: b}
	}()

	var inboxItemID string
	select {
	case inboxItemID = <-enteredReacquire:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for ask --wait to time out and enter ReacquireSlot")
	}

	// While ask_offer.go is blocked inside ReacquireSlot after waitCtx expired,
	// resolve the ask as a human user. Because cancelWaiter() ran BEFORE
	// ReacquireSlot, Notify MUST return false so ResolveChoiceInbox wakes the
	// session via durable_resume instead of swallowing the answer.
	resResp, resBody := doReq(t, http.MethodPost, pubBase+"/v1/inbox/"+inboxItemID+"/resolve", "admin-tok", nil, map[string]any{
		"kind":                "choice",
		"decision":            "selected",
		"selected_option_ids": []string{"opt_1"},
	})
	if resResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/inbox/%s/resolve = %d (%s)", inboxItemID, resResp.StatusCode, string(resBody))
	}
	var resParsed struct {
		ResumedVia string `json:"resumed_via"`
	}
	if err := json.Unmarshal(resBody, &resParsed); err != nil || resParsed.ResumedVia != "durable_resume" {
		t.Fatalf("expected resumed_via=durable_resume when answering during post-timeout ReacquireSlot, got %+v err=%v (%s)",
			resParsed, err, string(resBody))
	}

	select {
	case wake := <-wakeRec.ch:
		if wake.SourceKind != "work_item_ask_answered" || !strings.Contains(wake.Text, "Selected option: Proceed") {
			t.Fatalf("unexpected durable wake payload: %+v", wake)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected durable_resume wake after concurrent answer during post-timeout ReacquireSlot")
	}

	// Verify ask HTTP request is still waiting for full ReacquireSlot before returning.
	select {
	case premature := <-askDone:
		t.Fatalf("ask returned prematurely before ReacquireSlot finished: status=%d body=%s", premature.status, string(premature.body))
	default:
	}

	// Allow ReacquireSlot to complete -> CLI receives clean HTTP 200 status="timeout".
	close(unblockReacquire)
	select {
	case got := <-askDone:
		if got.status != http.StatusOK || !strings.Contains(string(got.body), `"status":"timeout"`) {
			t.Fatalf("expected HTTP 200 status=timeout after ReacquireSlot completes, got %d (%s)", got.status, string(got.body))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ask HTTP response after unblocking ReacquireSlot")
	}
}

func TestInternalListBotOffersNormalizesUnifiedStatesAndRejectsInvalid(t *testing.T) {
	middleware.RegisterGoPoolPanicHandler(nil)
	ctx := context.Background()

	bundle, err := botsvc.OpenSQLiteBundle(ctx, botsvc.SQLiteBundleConfig{
		DBPath:  ":memory:",
		HomeDir: filepath.Join(t.TempDir(), "home"),
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}
	defer func() { _ = bundle.Close() }()

	botA, err := bundle.Bots.Create(ctx, botsvc.CreateBotInput{Name: "offer_lister", Role: "Proposer"})
	if err != nil || botA.HomeSessionID == nil {
		t.Fatalf("Create botA: %v", err)
	}
	createdTarget, err := bundle.Bots.Create(ctx, botsvc.CreateBotInput{Name: "offer_target", Role: "Target"})
	if err != nil {
		t.Fatalf("Create createdTarget: %v", err)
	}
	homeSID := *botA.HomeSessionID
	seedTestRun(t, bundle, "run_offer_list", homeSID, botA.ID)

	sessBus := sse.NewEventBus(sse.BusOptions{})
	t.Cleanup(sessBus.Close)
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

	createdOffer, err := sessSvc.CreateBotOffer(ctx, homeSID, botA.ID, nil, sessionsvc.BotCreateOfferRequest{
		Name: "AcceptedBot",
		Role: "QA",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer createdOffer: %v", err)
	}
	if _, err := sessSvc.ResolveBotOffer(ctx, homeSID, createdOffer.OfferID, sessionsvc.ResolveBotOfferRequest{
		Status:         sessionsvc.BotOfferCreated,
		CreatedBotID:   &createdTarget.ID,
		CreatedBotName: &createdTarget.Name,
	}); err != nil {
		t.Fatalf("ResolveBotOffer created: %v", err)
	}

	dismissedOffer, err := sessSvc.CreateBotOffer(ctx, homeSID, botA.ID, nil, sessionsvc.BotCreateOfferRequest{
		Name: "DismissedBot",
		Role: "Ignored QA",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer dismissedOffer: %v", err)
	}
	if _, err := sessSvc.ResolveBotOffer(ctx, homeSID, dismissedOffer.OfferID, sessionsvc.ResolveBotOfferRequest{
		Action: "dismiss",
	}); err != nil {
		t.Fatalf("ResolveBotOffer dismiss: %v", err)
	}

	// Service-layer ListBotOffers alias normalization: resolved -> created, ignored -> dismissed.
	svcResolved, err := sessSvc.ListBotOffers(ctx, homeSID, "resolved", 20)
	if err != nil || len(svcResolved) != 1 || svcResolved[0].OfferID != createdOffer.OfferID {
		t.Fatalf("ListBotOffers(resolved) = (%+v, %v), want [%s]", svcResolved, err, createdOffer.OfferID)
	}
	svcIgnored, err := sessSvc.ListBotOffers(ctx, homeSID, "ignored", 20)
	if err != nil || len(svcIgnored) != 1 || svcIgnored[0].OfferID != dismissedOffer.OfferID {
		t.Fatalf("ListBotOffers(ignored) = (%+v, %v), want [%s]", svcIgnored, err, dismissedOffer.OfferID)
	}

	verifier := mapRunVerifier{
		scopes: map[string]*workitem.InternalCallerScope{
			"run-tok-offer-list": {
				RunID:     "run_offer_list",
				SessionID: homeSID,
				BotID:     botA.ID,
			},
		},
	}
	bh := bridgehandler.NewHandler(
		sessSvc,
		bundle.Memory,
		bundle.Items,
		bundle.Inbox,
		bundle.Waiters,
	)
	bridgeBase, stopBridge := startHertz(t, func(h *server.Hertz) {
		bridgerouter.RegisterProtected(h, bh, bridgerouter.MiddlewareConfig{
			RunTokens:   verifier,
			Idempotency: middleware.NewMemoryIdempotencyStore(),
		})
	})
	defer stopBridge()

	// Handler GET /internal/v1/bots/offers?status=resolved -> 200 with created offer.
	resResp, resBody := doReq(t, http.MethodGet, bridgeBase+"/internal/v1/bots/offers?status=resolved", "run-tok-offer-list", nil, nil)
	if resResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /internal/v1/bots/offers?status=resolved = %d (%s)", resResp.StatusCode, string(resBody))
	}
	var resList struct {
		OK    bool `json:"ok"`
		Items []struct {
			OfferID string `json:"offer_id"`
			Status  string `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(resBody, &resList); err != nil || !resList.OK || len(resList.Items) != 1 || resList.Items[0].OfferID != createdOffer.OfferID {
		t.Fatalf("unexpected resolved offer list: %+v err=%v (%s)", resList, err, string(resBody))
	}

	// Handler GET /internal/v1/bots/offers?status=ignored -> 200 with dismissed offer.
	ignResp, ignBody := doReq(t, http.MethodGet, bridgeBase+"/internal/v1/bots/offers?status=ignored", "run-tok-offer-list", nil, nil)
	if ignResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /internal/v1/bots/offers?status=ignored = %d (%s)", ignResp.StatusCode, string(ignBody))
	}
	var ignList struct {
		OK    bool `json:"ok"`
		Items []struct {
			OfferID string `json:"offer_id"`
			Status  string `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(ignBody, &ignList); err != nil || !ignList.OK || len(ignList.Items) != 1 || ignList.Items[0].OfferID != dismissedOffer.OfferID {
		t.Fatalf("unexpected ignored offer list: %+v err=%v (%s)", ignList, err, string(ignBody))
	}

	// Invalid status MUST still fail with 422 VALIDATION_ERROR.
	badResp, badBody := doReq(t, http.MethodGet, bridgeBase+"/internal/v1/bots/offers?status=bogus", "run-tok-offer-list", nil, nil)
	if badResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("GET /internal/v1/bots/offers?status=bogus = %d (%s), want 422", badResp.StatusCode, string(badBody))
	}
}
