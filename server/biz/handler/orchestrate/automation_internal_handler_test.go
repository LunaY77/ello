package orchestrate_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/network"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	orchhandler "github.com/LunaY77/ello/server/biz/handler/orchestrate"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	orchrouter "github.com/LunaY77/ello/server/biz/router/orchestrate"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/automation"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type testAgentLoopbackConn struct {
	network.Conn
	remote net.Addr
}

func (c testAgentLoopbackConn) RemoteAddr() net.Addr { return c.remote }

type agentAutoVerifier struct {
	bots map[string]bool
}

func (v agentAutoVerifier) VerifyBearerToken(_ context.Context, rawToken, _ string) (*middleware.Principal, error) {
	if !v.bots[rawToken] {
		return nil, errno.AuthUnauthenticated
	}
	return &middleware.Principal{
		Kind:   "agent_run",
		Role:   middleware.RoleAgentRun,
		Scopes: middleware.DefaultAgentRunScopes(),
		AgentScope: &middleware.AgentScope{
			RunID:     "run_" + rawToken,
			SessionID: "sess_" + rawToken,
			BotID:     rawToken,
		},
	}, nil
}

func (v agentAutoVerifier) VerifyStreamTicket(_ context.Context, _, _ string) (*middleware.Principal, error) {
	return nil, errno.AuthUnauthenticated
}

func TestAgentRunAutomationRoutesFullLifecycleAndCrossBotForbidden(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(t.TempDir(), "agent_auto_handler.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	botA := constants.MustNewPrefixedID(constants.PrefixBot)
	botB := constants.MustNewPrefixedID(constants.PrefixBot)
	for _, b := range []*model.Bot{
		{ID: botA, Name: "agent-auto-a", NameKey: "agent-auto-a", DefaultHarnessID: "agy", Enabled: 1, CreatedAt: now, UpdatedAt: now},
		{ID: botB, Name: "agent-auto-b", NameKey: "agent-auto-b", DefaultHarnessID: "claude", Enabled: 1, CreatedAt: now, UpdatedAt: now},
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
		automation.WithAutomationExecutor(stubHandlerAutomationExec{summary: "Agent automation run output."}),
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

	h := server.New(server.WithCustomBinder(pack.NewStrictBinder()))
	handler := orchhandler.NewHandler(orchhandler.Config{Automation: autoEngine})
	orchrouter.RegisterProtected(h, handler, middleware.RouteMiddlewareConfig{
		Verifier: agentAutoVerifier{bots: map[string]bool{botA: true, botB: true}},
	})

	doReq := func(method, path, botToken, body string) *ut.ResponseRecorder {
		c := app.NewContext(0)
		c.Request.SetMethod(method)
		c.Request.SetRequestURI(path)
		if botToken != "" {
			c.Request.Header.Set("Authorization", "Bearer "+botToken)
		}
		if body != "" {
			c.Request.SetBodyString(body)
			c.Request.Header.Set("Content-Type", "application/json")
		}
		c.SetConn(testAgentLoopbackConn{remote: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 54321}})
		h.ServeHTTP(context.Background(), c)
		w := ut.NewRecorder()
		w.WriteHeader(c.Response.StatusCode())
		_, _ = w.Write(c.Response.Body())
		return w
	}

	// 0. Unauthenticated request returns 401.
	unauth := doReq(http.MethodGet, "/v1/automations", "", "")
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d %s", unauth.Code, unauth.Body.String())
	}

	// 1. GET /v1/automations/constraints (static route wins over /:automation_id).
	cResp := doReq(http.MethodGet, "/v1/automations/constraints", botA, "")
	if cResp.Code != http.StatusOK || !strings.Contains(cResp.Body.String(), `"resolved_harness_id":"agy"`) {
		t.Fatalf("GET constraints = %d %s", cResp.Code, cResp.Body.String())
	}
	if crossC := doReq(http.MethodGet, "/v1/automations/constraints?bot_id="+botB, botA, ""); crossC.Code != http.StatusForbidden || !strings.Contains(crossC.Body.String(), `"code":"auth.forbidden"`) {
		t.Fatalf("cross-Bot constraints = %d %s, want 403 auth.forbidden", crossC.Code, crossC.Body.String())
	}

	// 2. POST /v1/automations omitting bot_id binds to botA; cross-Bot & unauthorized project -> 403.
	if crossCreate := doReq(http.MethodPost, "/v1/automations", botA, `{"name":"Cross","bot_id":"`+botB+`","trigger_kind":"manual","prompt":"hi"}`); crossCreate.Code != http.StatusForbidden || !strings.Contains(crossCreate.Body.String(), `"code":"auth.forbidden"`) {
		t.Fatalf("cross-Bot create = %d %s, want 403 auth.forbidden", crossCreate.Code, crossCreate.Body.String())
	}
	if badProj := doReq(http.MethodPost, "/v1/automations", botA, `{"name":"BadProj","project_id":"`+projDenied+`","trigger_kind":"manual","prompt":"hi"}`); badProj.Code != http.StatusForbidden || !strings.Contains(badProj.Body.String(), `"code":"auth.forbidden"`) {
		t.Fatalf("unauthorized project create = %d %s, want 403 auth.forbidden", badProj.Code, badProj.Body.String())
	}
	// Zero-binding default botB can bind an unarchived project in Home Chat, but archived projects still return 403.
	if openProj := doReq(http.MethodPost, "/v1/automations", botB, `{"name":"BotB OpenProj","project_id":"`+projDenied+`","trigger_kind":"manual","prompt":"hi"}`); openProj.Code != http.StatusCreated {
		t.Fatalf("zero-binding default bot create on unarchived project = %d %s, want 201", openProj.Code, openProj.Body.String())
	}
	if archProj := doReq(http.MethodPost, "/v1/automations", botB, `{"name":"BotB ArchProj","project_id":"`+projArchived+`","trigger_kind":"manual","prompt":"hi"}`); archProj.Code != http.StatusForbidden || !strings.Contains(archProj.Body.String(), `"code":"auth.forbidden"`) {
		t.Fatalf("zero-binding default bot create on archived project = %d %s, want 403 auth.forbidden", archProj.Code, archProj.Body.String())
	}

	createResp := doReq(http.MethodPost, "/v1/automations", botA, `{"name":"BotA Cron","trigger_kind":"cron","schedule_expr":"*/15 * * * *","prompt":"Check health"}`)
	if createResp.Code != http.StatusCreated {
		t.Fatalf("POST /v1/automations = %d %s", createResp.Code, createResp.Body.String())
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
	listResp := doReq(http.MethodGet, "/v1/automations", botA, "")
	if listResp.Code != http.StatusOK || !strings.Contains(listResp.Body.String(), created.ID) {
		t.Fatalf("GET /v1/automations = %d %s", listResp.Code, listResp.Body.String())
	}
	showResp := doReq(http.MethodGet, "/v1/automations/"+created.ID, botA, "")
	if showResp.Code != http.StatusOK || !strings.Contains(showResp.Body.String(), created.ID) {
		t.Fatalf("GET show = %d %s", showResp.Code, showResp.Body.String())
	}

	patchResp := doReq(http.MethodPatch, "/v1/automations/"+created.ID, botA, `{"expected_revision":1,"name":"BotA Cron Updated","precheck_cmd":null,"enabled":false}`)
	if patchResp.Code != http.StatusOK || !strings.Contains(patchResp.Body.String(), `"enabled":false`) || !strings.Contains(patchResp.Body.String(), `"revision":2`) {
		t.Fatalf("PATCH automation = %d %s", patchResp.Code, patchResp.Body.String())
	}

	runResp := doReq(http.MethodPost, "/v1/automations/"+created.ID+"/run", botA, `{}`)
	if runResp.Code != http.StatusAccepted {
		t.Fatalf("POST run = %d %s", runResp.Code, runResp.Body.String())
	}
	var trig struct {
		AutomationRunID string `json:"automation_run_id"`
	}
	if err := json.Unmarshal(runResp.Body.Bytes(), &trig); err != nil || trig.AutomationRunID == "" {
		t.Fatalf("decode run trigger: %+v err=%v", trig, err)
	}

	runsResp := doReq(http.MethodGet, "/v1/automations/"+created.ID+"/runs", botA, "")
	if runsResp.Code != http.StatusOK || !strings.Contains(runsResp.Body.String(), trig.AutomationRunID) {
		t.Fatalf("GET runs = %d %s", runsResp.Code, runsResp.Body.String())
	}
	runShowResp := doReq(http.MethodGet, "/v1/automations/"+created.ID+"/runs/"+trig.AutomationRunID, botA, "")
	if runShowResp.Code != http.StatusOK || !strings.Contains(runShowResp.Body.String(), "Agent automation run output.") {
		t.Fatalf("GET run-show = %d %s", runShowResp.Code, runShowResp.Body.String())
	}

	// 4. Bot B attempting any operation on Bot A's automation gets 403 FORBIDDEN.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/v1/automations/" + created.ID, ""},
		{http.MethodPatch, "/v1/automations/" + created.ID, `{"expected_revision":2,"name":"Steal"}`},
		{http.MethodPost, "/v1/automations/" + created.ID + "/run", `{}`},
		{http.MethodGet, "/v1/automations/" + created.ID + "/runs", ""},
		{http.MethodGet, "/v1/automations/" + created.ID + "/runs/" + trig.AutomationRunID, ""},
		{http.MethodDelete, "/v1/automations/" + created.ID, ""},
	} {
		rec := doReq(tc.method, tc.path, botB, tc.body)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"code":"auth.forbidden"`) {
			t.Fatalf("cross-Bot %s %s = %d %s, want 403 auth.forbidden", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 5. DELETE own automation returns 204 No Content.
	delResp := doReq(http.MethodDelete, "/v1/automations/"+created.ID, botA, "")
	if delResp.Code != http.StatusNoContent {
		t.Fatalf("DELETE automation = %d %s, want 204", delResp.Code, delResp.Body.String())
	}
}
