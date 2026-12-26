package orchestrate_test

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	orchhandler "github.com/LunaY77/ello/server/biz/handler/orchestrate"
	"github.com/LunaY77/ello/server/biz/pack"
	orchrouter "github.com/LunaY77/ello/server/biz/router/orchestrate"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/automation"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
)

func TestInternalAutomationRoutesFullLifecycleAndCrossBotForbidden(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(t.TempDir(), "internal_auto_handler.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	botA := constants.MustNewPrefixedID(constants.PrefixBot)
	botB := constants.MustNewPrefixedID(constants.PrefixBot)
	for _, b := range []*model.Bot{
		{ID: botA, Name: "int-auto-a", NameKey: "int-auto-a", DefaultHarnessID: "agy", Enabled: 1, CreatedAt: now, UpdatedAt: now},
		{ID: botB, Name: "int-auto-b", NameKey: "int-auto-b", DefaultHarnessID: "claude", Enabled: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterQuery.Bot.WithContext(ctx).Create(b); err != nil {
			t.Fatalf("seed bot %s: %v", b.ID, err)
		}
	}

	projAllowed := constants.MustNewPrefixedID(constants.PrefixProject)
	projDenied := constants.MustNewPrefixedID(constants.PrefixProject)
	projArchived := constants.MustNewPrefixedID(constants.PrefixProject)
	archivedAt := now
	for _, p := range []*model.Project{
		{ID: projAllowed, Name: "AllowedProj", RootPath: t.TempDir(), IsGitRepo: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: projDenied, Name: "DeniedProj", RootPath: t.TempDir(), IsGitRepo: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: projArchived, Name: "ArchivedProj", RootPath: t.TempDir(), IsGitRepo: 1, ArchivedAt: &archivedAt, Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterQuery.Project.WithContext(ctx).Create(p); err != nil {
			t.Fatalf("seed project %s: %v", p.ID, err)
		}
	}
	// Restrict botA to projAllowed via bot_projects; leave botB unbound (zero bindings).
	if err := db.WriterQuery.BotProject.WithContext(ctx).Create(&model.BotProject{
		BotID:      botA,
		ProjectID:  projAllowed,
		AccessRole: "member",
		CreatedAt:  now,
	}); err != nil {
		t.Fatalf("seed bot_projects: %v", err)
	}

	autoEngine, err := automation.NewAutomationEngine(
		db,
		automation.WithAutomationSpawner(func(_ context.Context, fn func()) { fn() }),
		automation.WithAutomationExecutor(stubHandlerAutomationExec{summary: "Internal automation run output."}),
		automation.WithAutomationAuthResolver(stubHandlerAuthResolver{
			modes: map[string]ports.AuthMode{
				"agy":    ports.AuthModeSubscription,
				"claude": ports.AuthModeAPIKey,
			},
		}),
	)
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer autoEngine.Close()

	// Route-level test auth middleware injects CallerScope based on X-Test-Bot.
	h := server.New(server.WithCustomBinder(pack.NewStrictBinder()))
	handler := orchhandler.NewHandler(orchhandler.Config{Automation: autoEngine})
	orchrouter.RegisterInternal(h, handler, func(cCtx context.Context, c *app.RequestContext) {
		if botID := strings.TrimSpace(string(c.Request.Header.Peek("X-Test-Bot"))); botID != "" {
			orchhandler.SetCallerScope(c, &ports.CallerScope{
				RunID:     "run_" + botID,
				SessionID: "sess_" + botID,
				BotID:     botID,
			})
		}
		c.Next(cCtx)
	})

	doReq := func(method, path, botHeader, body string) *ut.ResponseRecorder {
		var reqBody *ut.Body
		headers := []ut.Header{}
		if botHeader != "" {
			headers = append(headers, ut.Header{Key: "X-Test-Bot", Value: botHeader})
		}
		if body != "" {
			reqBody = &ut.Body{Body: strings.NewReader(body), Len: len(body)}
			headers = append(headers, ut.Header{Key: "Content-Type", Value: "application/json"})
		}
		return ut.PerformRequest(h.Engine, method, path, reqBody, headers...)
	}

	// 0. Unauthenticated request returns 401 INVALID_RUN_TOKEN.
	unauth := doReq(http.MethodGet, "/internal/v1/automations", "", "")
	if unauth.Code != http.StatusUnauthorized || !strings.Contains(unauth.Body.String(), "INVALID_RUN_TOKEN") {
		t.Fatalf("expected 401 INVALID_RUN_TOKEN, got %d %s", unauth.Code, unauth.Body.String())
	}

	// 1. GET /internal/v1/automations/constraints (static route wins over /:automation_id).
	cResp := doReq(http.MethodGet, "/internal/v1/automations/constraints", botA, "")
	if cResp.Code != http.StatusOK || !strings.Contains(cResp.Body.String(), `"resolved_harness_id":"agy"`) {
		t.Fatalf("GET constraints = %d %s", cResp.Code, cResp.Body.String())
	}
	if crossC := doReq(http.MethodGet, "/internal/v1/automations/constraints?bot_id="+botB, botA, ""); crossC.Code != http.StatusForbidden || !strings.Contains(crossC.Body.String(), `"error_code":"FORBIDDEN"`) {
		t.Fatalf("cross-Bot constraints = %d %s, want 403 FORBIDDEN", crossC.Code, crossC.Body.String())
	}

	// 2. POST /internal/v1/automations omitting bot_id binds to botA; cross-Bot & unauthorized project -> 403.
	if crossCreate := doReq(http.MethodPost, "/internal/v1/automations", botA, `{"name":"Cross","bot_id":"`+botB+`","trigger_kind":"manual","prompt":"hi"}`); crossCreate.Code != http.StatusForbidden || !strings.Contains(crossCreate.Body.String(), `"error_code":"FORBIDDEN"`) {
		t.Fatalf("cross-Bot create = %d %s, want 403 FORBIDDEN", crossCreate.Code, crossCreate.Body.String())
	}
	if badProj := doReq(http.MethodPost, "/internal/v1/automations", botA, `{"name":"BadProj","project_id":"`+projDenied+`","trigger_kind":"manual","prompt":"hi"}`); badProj.Code != http.StatusForbidden || !strings.Contains(badProj.Body.String(), `"error_code":"FORBIDDEN"`) {
		t.Fatalf("unauthorized project create = %d %s, want 403 FORBIDDEN", badProj.Code, badProj.Body.String())
	}
	// Zero-binding default botB can bind an unarchived project in Home Chat, but archived projects still return 403.
	if openProj := doReq(http.MethodPost, "/internal/v1/automations", botB, `{"name":"BotB OpenProj","project_id":"`+projDenied+`","trigger_kind":"manual","prompt":"hi"}`); openProj.Code != http.StatusCreated {
		t.Fatalf("zero-binding default bot create on unarchived project = %d %s, want 201", openProj.Code, openProj.Body.String())
	}
	if archProj := doReq(http.MethodPost, "/internal/v1/automations", botB, `{"name":"BotB ArchProj","project_id":"`+projArchived+`","trigger_kind":"manual","prompt":"hi"}`); archProj.Code != http.StatusForbidden || !strings.Contains(archProj.Body.String(), `"error_code":"FORBIDDEN"`) {
		t.Fatalf("zero-binding default bot create on archived project = %d %s, want 403 FORBIDDEN", archProj.Code, archProj.Body.String())
	}

	createResp := doReq(http.MethodPost, "/internal/v1/automations", botA, `{"name":"BotA Cron","trigger_kind":"cron","schedule_expr":"*/15 * * * *","prompt":"Check health"}`)
	if createResp.Code != http.StatusCreated {
		t.Fatalf("POST /internal/v1/automations = %d %s", createResp.Code, createResp.Body.String())
	}
	var created struct {
		ID       string `json:"id"`
		BotID    string `json:"bot_id"`
		Revision int64  `json:"revision"`
	}
	if err := json.Unmarshal(createResp.Body.Bytes(), &created); err != nil || created.ID == "" || created.BotID != botA {
		t.Fatalf("decode created automation: %+v err=%v", created, err)
	}

	// 3. GET list + GET show + PATCH update (including explicit null) + POST run + GET runs + GET run-show.
	listResp := doReq(http.MethodGet, "/internal/v1/automations", botA, "")
	if listResp.Code != http.StatusOK || !strings.Contains(listResp.Body.String(), created.ID) {
		t.Fatalf("GET /internal/v1/automations = %d %s", listResp.Code, listResp.Body.String())
	}
	showResp := doReq(http.MethodGet, "/internal/v1/automations/"+created.ID, botA, "")
	if showResp.Code != http.StatusOK || !strings.Contains(showResp.Body.String(), created.ID) {
		t.Fatalf("GET show = %d %s", showResp.Code, showResp.Body.String())
	}

	patchResp := doReq(http.MethodPatch, "/internal/v1/automations/"+created.ID, botA, `{"expected_revision":1,"name":"BotA Cron Updated","precheck_cmd":null,"enabled":false}`)
	if patchResp.Code != http.StatusOK || !strings.Contains(patchResp.Body.String(), `"enabled":false`) || !strings.Contains(patchResp.Body.String(), `"revision":2`) {
		t.Fatalf("PATCH automation = %d %s", patchResp.Code, patchResp.Body.String())
	}

	runResp := doReq(http.MethodPost, "/internal/v1/automations/"+created.ID+"/run", botA, `{}`)
	if runResp.Code != http.StatusAccepted {
		t.Fatalf("POST run = %d %s", runResp.Code, runResp.Body.String())
	}
	var trig struct {
		AutomationRunID string `json:"automation_run_id"`
	}
	if err := json.Unmarshal(runResp.Body.Bytes(), &trig); err != nil || trig.AutomationRunID == "" {
		t.Fatalf("decode run trigger: %+v err=%v", trig, err)
	}

	runsResp := doReq(http.MethodGet, "/internal/v1/automations/"+created.ID+"/runs", botA, "")
	if runsResp.Code != http.StatusOK || !strings.Contains(runsResp.Body.String(), trig.AutomationRunID) {
		t.Fatalf("GET runs = %d %s", runsResp.Code, runsResp.Body.String())
	}
	runShowResp := doReq(http.MethodGet, "/internal/v1/automations/"+created.ID+"/runs/"+trig.AutomationRunID, botA, "")
	if runShowResp.Code != http.StatusOK || !strings.Contains(runShowResp.Body.String(), "Internal automation run output.") {
		t.Fatalf("GET run-show = %d %s", runShowResp.Code, runShowResp.Body.String())
	}

	// 4. Bot B attempting any operation on Bot A's automation gets 403 FORBIDDEN.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/internal/v1/automations/" + created.ID, ""},
		{http.MethodPatch, "/internal/v1/automations/" + created.ID, `{"expected_revision":2,"name":"Steal"}`},
		{http.MethodPost, "/internal/v1/automations/" + created.ID + "/run", `{}`},
		{http.MethodGet, "/internal/v1/automations/" + created.ID + "/runs", ""},
		{http.MethodGet, "/internal/v1/automations/" + created.ID + "/runs/" + trig.AutomationRunID, ""},
		{http.MethodDelete, "/internal/v1/automations/" + created.ID, ""},
	} {
		rec := doReq(tc.method, tc.path, botB, tc.body)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"error_code":"FORBIDDEN"`) {
			t.Fatalf("cross-Bot %s %s = %d %s, want 403 FORBIDDEN", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 5. DELETE own automation returns 204 No Content.
	delResp := doReq(http.MethodDelete, "/internal/v1/automations/"+created.ID, botA, "")
	if delResp.Code != http.StatusNoContent {
		t.Fatalf("DELETE automation = %d %s, want 204", delResp.Code, delResp.Body.String())
	}
}
