package agentbridge_test

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"runtime"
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
