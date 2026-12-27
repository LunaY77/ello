package bot_test

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network/standard"

	"github.com/LunaY77/ello/server/biz/dal/model"
	bothandler "github.com/LunaY77/ello/server/biz/handler/bot"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	botrouter "github.com/LunaY77/ello/server/biz/router/bot"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type mapTokenVerifier struct {
	principals map[string]*middleware.Principal
}

func (v mapTokenVerifier) VerifyBearerToken(_ context.Context, rawToken, _ string) (*middleware.Principal, error) {
	if p, ok := v.principals[rawToken]; ok {
		return p, nil
	}
	return nil, errno.AuthUnauthenticated
}

func (v mapTokenVerifier) VerifyStreamTicket(_ context.Context, _, _ string) (*middleware.Principal, error) {
	return nil, errno.AuthUnauthenticated
}

func TestTriggerBotMemoryTidyHTTPDeduplicatesDriftedRefsAndSupportsUndo(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	homeDir := filepath.Join(tmp, "ello-home")
	attDir := filepath.Join(tmp, "attachments")
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o700); err != nil {
		t.Fatalf("mkdir repoDir: %v", err)
	}
	bundle, err := botsvc.OpenSQLiteBundle(context.Background(), botsvc.SQLiteBundleConfig{
		DBPath:         ":memory:",
		HomeDir:        homeDir,
		AttachmentsDir: attDir,
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}
	env := startBotTestServerWithBundle(t, bundle, attDir)
	defer env.cleanup()

	// 1. Create Bot via HTTP and link a project repository.
	r, b := doReq(t, http.MethodPost, env.baseURL+"/v1/bots", env.token, nil, map[string]any{
		"name": "http-tidy-bot",
		"role": "Memory inspector test",
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d (%s)", r.StatusCode, string(b))
	}
	var created botsvc.View
	mustUnmarshal(t, b, &created)
	projID := constants.MustNewPrefixedID(constants.PrefixProject)
	seedTestProject(t, bundle, projID, "TidyProj", repoDir)
	r, b = doReq(t, http.MethodPut, env.baseURL+"/v1/bots/"+created.ID+"/projects/"+projID, env.token, nil, map[string]any{
		"access_role": "member",
	})
	if r.StatusCode != http.StatusOK && r.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots/:id/projects = %d (%s)", r.StatusCode, string(b))
	}

	// 2. Seed a manual topic (must be skipped) and an auto topic with duplicate lines (must be merged).
	r, b = doReq(t, http.MethodPut, env.baseURL+"/v1/bots/"+created.ID+"/memory/manual-protected", env.token, nil, map[string]any{
		"description": "Hand-curated architecture note",
		"type":        "project",
		"body":        "Never overwrite manual topic.",
		"maintenance": "manual",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PUT manual topic = %d (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPut, env.baseURL+"/v1/bots/"+created.ID+"/memory/dup-hygiene", env.token, nil, map[string]any{
		"description": "Hygiene target",
		"type":        "reference",
		"body":        "- Keep main.go concise.\n- Keep main.go concise.\n- Use os.OpenRoot.",
		"maintenance": "auto",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PUT dup-hygiene = %d (%s)", r.StatusCode, string(b))
	}

	// 3. Trigger POST /v1/bots/:bot_id/memory/tidy (HTTP 202) and poll until completed.
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bots/"+created.ID+"/memory/tidy", env.token, nil, map[string]any{})
	if r.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /memory/tidy = %d, want 202 (%s)", r.StatusCode, string(b))
	}
	var trig memory.TidyTriggerView
	mustUnmarshal(t, b, &trig)

	var tidyRun memory.TidyRunView
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/bots/"+created.ID+"/memory/tidy-runs/"+trig.TidyRunID, env.token, nil, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET tidy run = %d (%s)", r.StatusCode, string(b))
		}
		mustUnmarshal(t, b, &tidyRun)
		if tidyRun.Status != memory.TidyStatusRunning {
			break
		}
		runtime.Gosched()
	}
	if tidyRun.Status != memory.TidyStatusCompleted || tidyRun.ChangesCount != 1 {
		t.Fatalf("expected completed tidy run with 1 deduplication change, got %+v", tidyRun)
	}
	if len(tidyRun.DiffSummary.Skipped) != 1 || tidyRun.DiffSummary.Skipped[0].ReasonCode != memory.ReasonManualMaintenance {
		t.Fatalf("expected skipped manual_maintenance reason code, got %+v", tidyRun.DiffSummary.Skipped)
	}

	// 4. Undo tidy run with scope="full" and verify rollback.
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bots/"+created.ID+"/memory/tidy-runs/"+trig.TidyRunID+"/undo", env.token, nil, map[string]any{
		"scope": "full",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("POST undo = %d (%s)", r.StatusCode, string(b))
	}
	var undoRes memory.UndoTidyResult
	mustUnmarshal(t, b, &undoRes)
	if undoRes.Status != memory.TidyStatusUndone || len(undoRes.RestoredTopics) != 1 {
		t.Fatalf("expected undone with 1 restored topic, got %+v", undoRes)
	}
}

func TestMemoryHTTPEndpointsReadonlyTaintCandidateApprovalAndClosureJournal(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	homeDir := filepath.Join(tmp, "ello-home")
	attDir := filepath.Join(tmp, "attachments")
	bundle, err := botsvc.OpenSQLiteBundle(context.Background(), botsvc.SQLiteBundleConfig{
		DBPath:         ":memory:",
		HomeDir:        homeDir,
		AttachmentsDir: attDir,
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}

	ctx := context.Background()
	now := bundle.DB().NowISO()
	botCreated, err := bundle.Bots.Create(ctx, botsvc.CreateBotInput{Name: "gov-bot", Role: "Governance HTTP test"})
	if err != nil {
		t.Fatalf("create bot: %v", err)
	}
	botID := botCreated.ID
	memberProjID := constants.MustNewPrefixedID(constants.PrefixProject)
	readonlyProjID := constants.MustNewPrefixedID(constants.PrefixProject)
	seedTestProject(t, bundle, memberProjID, "MemberRepo", filepath.Join(tmp, "member-repo"))
	seedTestProject(t, bundle, readonlyProjID, "ReadonlyRepo", filepath.Join(tmp, "readonly-repo"))
	for _, g := range []struct{ pid, role string }{
		{memberProjID, "member"},
		{readonlyProjID, "readonly"},
	} {
		if err := bundle.DB().WriterQuery.BotProject.WithContext(ctx).Create(&model.BotProject{
			BotID: botID, ProjectID: g.pid, AccessRole: g.role, CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed bot_project: %v", err)
		}
	}

	taintedSessID := constants.MustNewPrefixedID(constants.PrefixSession)
	taintedRunID := constants.MustNewPrefixedID(constants.PrefixRun)
	if err := bundle.DB().WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID: taintedSessID, SessionKind: "project", BotID: botID, HarnessID: "native", Title: "Tainted", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if err := bundle.DB().WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID: taintedRunID, SessionID: taintedSessID, BotID: botID, TriggerKind: "connector", Status: "running",
		HarnessID: "native", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed run: %v", err)
	}

	const adminTok = "admin-tok"
	const agentTok = "ert_tainted_tok"
	verifier := mapTokenVerifier{
		principals: map[string]*middleware.Principal{
			adminTok: {Kind: "host", DeviceID: "local_admin", Role: middleware.RoleLocalAdmin, Scopes: []string{"*"}},
			agentTok: {
				Kind:   "agent_run",
				Role:   middleware.RoleAgentRun,
				Scopes: []string{middleware.ScopeMemoryRead, middleware.ScopeMemoryWrite, middleware.ScopeAPIWrite},
				AgentScope: &middleware.AgentScope{
					BotID:     botID,
					SessionID: taintedSessID,
					RunID:     taintedRunID,
				},
			},
		},
	}

	middleware.RegisterGoPoolPanicHandler(nil)
	botHandler := bothandler.NewHandler(
		bundle.Bots, bundle.Folders, bundle.Memory, bundle.Items, bundle.Inbox, bundle.Waiters,
	)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	h := server.New(
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithCustomBinder(pack.NewStrictBinder()),
		server.WithExitWaitTime(500*time.Millisecond),
	)
	h.Use(middleware.Recovery(), middleware.RequestID())
	botrouter.RegisterProtected(
		h,
		botHandler,
		middleware.RouteMiddlewareConfig{
			Verifier:    verifier,
			Idempotency: middleware.NewMemoryIdempotencyStore(),
		},
	)
	go func() { _ = h.Run() }()
	t.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = h.Shutdown(shutCtx)
		_ = bundle.Close()
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, dErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dErr == nil {
			_ = conn.Close()
			break
		}
		runtime.Gosched()
	}
	baseURL := "http://" + addr

	// 1. PUT /v1/bots/:id/memory-index was removed (must not return 200).
	r, _ := doReq(t, http.MethodPut, baseURL+"/v1/bots/"+botID+"/memory-index", adminTok, nil, map[string]any{"content": "# hacked"})
	if r.StatusCode != http.StatusMethodNotAllowed && r.StatusCode != http.StatusNotFound {
		t.Fatalf("expected PUT /memory-index removed (404/405), got %d", r.StatusCode)
	}

	// 2. readonly Bot is rejected with 403 auth.forbidden on project write/patch/archive/delete.
	r, b := doReq(t, http.MethodPut, baseURL+"/v1/projects/"+readonlyProjID+"/memory/ro-doc", agentTok, nil, map[string]any{
		"description": "Blocked write",
		"type":        "project",
		"body":        "Should fail with 403.",
	})
	if r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "auth.forbidden") {
		t.Fatalf("readonly PUT project memory = %d (%s), want 403 auth.forbidden", r.StatusCode, string(b))
	}

	// 3. Tainted connector agent run writing to member project downgrades to memory_candidate Inbox item.
	r, b = doReq(t, http.MethodPut, baseURL+"/v1/projects/"+memberProjID+"/memory/feishu-note", agentTok, nil, map[string]any{
		"description": "Connector shared note",
		"type":        "project",
		"body":        "Connector proposed rollout note.",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("tainted PUT member project memory = %d (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodGet, baseURL+"/v1/inbox?state=pending&kind=memory_candidate&bot_id="+botID, adminTok, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/inbox = %d (%s)", r.StatusCode, string(b))
	}
	var inbPage inbox.Page
	mustUnmarshal(t, b, &inbPage)
	if len(inbPage.Items) != 1 {
		t.Fatalf("expected 1 pending memory_candidate inbox item, got %+v", inbPage.Items)
	}

	// Resolve via HTTP POST /v1/inbox/:id/resolve with edit_accept -> promotes active topic!
	r, b = doReq(t, http.MethodPost, baseURL+"/v1/inbox/"+inbPage.Items[0].ID+"/resolve", adminTok, nil, map[string]any{
		"kind":        "memory_candidate",
		"action":      "edit_accept",
		"edited_body": "Owner-verified rollout note.",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/inbox/:id/resolve = %d (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodGet, baseURL+"/v1/projects/"+memberProjID+"/memory/feishu-note", adminTok, nil, nil)
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), "Owner-verified rollout note.") {
		t.Fatalf("GET promoted project topic = %d (%s)", r.StatusCode, string(b))
	}

	// 4. Patch, archive, restore, rebuild over HTTP.
	r, b = doReq(t, http.MethodPut, baseURL+"/v1/bots/"+botID+"/memory/ops-runbook", adminTok, nil, map[string]any{
		"description": "Ops runbook",
		"type":        "reference",
		"body":        "Step 1: Draft release notes.",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PUT ops-runbook = %d (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPost, baseURL+"/v1/bots/"+botID+"/memory/ops-runbook/patch", adminTok, nil, map[string]any{
		"old_text": "Draft release notes",
		"new_text": "Publish release notes",
	})
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), "Publish release notes") {
		t.Fatalf("POST patch = %d (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPost, baseURL+"/v1/bots/"+botID+"/memory/ops-runbook/archive", adminTok, nil, map[string]any{
		"reason": "Retired runbook",
	})
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), `"status":"archived"`) {
		t.Fatalf("POST archive = %d (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPost, baseURL+"/v1/bots/"+botID+"/memory/ops-runbook/restore", adminTok, nil, map[string]any{})
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), `"status":"active"`) {
		t.Fatalf("POST restore = %d (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPost, baseURL+"/v1/bots/"+botID+"/memory/rebuild", adminTok, nil, map[string]any{})
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), `"ok":true`) {
		t.Fatalf("POST rebuild = %d (%s)", r.StatusCode, string(b))
	}

	// 5. Work Item terminal closure appends monthly journal & indexes into FTS5.
	r, b = doReq(t, http.MethodPost, baseURL+"/v1/items", adminTok, nil, map[string]any{
		"title":        "Close HTTP governance integration",
		"owner_bot_id": botID,
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/items = %d (%s)", r.StatusCode, string(b))
	}
	var wi workitem.View
	mustUnmarshal(t, b, &wi)
	r, b = doReq(t, http.MethodPatch, baseURL+"/v1/items/"+wi.ID, adminTok, nil, map[string]any{
		"status":            "done",
		"expected_revision": wi.Revision,
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /v1/items/:id done = %d (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPost, baseURL+"/v1/memory/search", adminTok, nil, map[string]any{
		"query":  "governance integration",
		"scope":  "bot",
		"bot_id": botID,
	})
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), `"kind":"journal"`) {
		t.Fatalf("POST /v1/memory/search journal = %d (%s)", r.StatusCode, string(b))
	}
}
