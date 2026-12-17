package automation

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/config"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	autorouter "github.com/LunaY77/ello/server/biz/router/automation"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

var (
	_ autorouter.ServiceHandler         = (*Handler)(nil)
	_ autorouter.InternalServiceHandler = (*Handler)(nil)
)

type allowAllPerms struct{}

func (allowAllPerms) Decide(
	_ context.Context,
	_ permission.Policy,
	_ permission.Mode,
	_ string,
	_ permission.ToolInput,
	_ *permission.RiskMetadata,
	_ permission.Mode,
) (permission.Decision, error) {
	return permission.Decision{Action: permission.ActionAllow}, nil
}

func (allowAllPerms) Enforce(
	_ context.Context,
	_ permission.Policy,
	_ permission.Mode,
	_ string,
	_ permission.ToolInput,
	_ *permission.RiskMetadata,
	_ permission.Mode,
) (permission.Decision, error) {
	return permission.Decision{Action: permission.ActionAllow}, nil
}

type stubVerifier struct {
	tokens map[string]*middleware.Principal
}

func (v stubVerifier) VerifyBearerToken(_ context.Context, rawToken, _ string) (*middleware.Principal, error) {
	p, ok := v.tokens[rawToken]
	if !ok {
		return nil, errno.Unauthorized
	}
	cp := *p
	return &cp, nil
}

func (v stubVerifier) VerifyStreamTicket(ctx context.Context, ticket, _ string) (*middleware.Principal, error) {
	return v.VerifyBearerToken(ctx, ticket, "")
}

type stubRunner struct {
	fn func(argv []string, stdin []byte) (browser.SubprocessResult, error)
}

func (r *stubRunner) Run(_ context.Context, argv []string, stdin []byte, _ time.Duration) (browser.SubprocessResult, error) {
	if r.fn != nil {
		return r.fn(argv, stdin)
	}
	return browser.SubprocessResult{ExitCode: 0, Stdout: `{"ok":true,"output":"headless-ok","snapshot":"button \"Go\" [ref=e1]"}`}, nil
}

func (r *stubRunner) Close(_ context.Context) error { return nil }

type mapSecrets map[string]string

func (m mapSecrets) Resolve(_ context.Context, ref ports.SecretRef) (string, error) {
	v, ok := m[ref.SecretRef]
	if !ok {
		return "", errno.SecretRefResolutionFailed
	}
	return v, nil
}

type hertzTestHarness struct {
	engine    *route.Engine
	db        *dal.DBPair
	runner    *stubRunner
	sessionID string
	projectID string
	botID     string
}

func newHertzTestHarness(t *testing.T) *hertzTestHarness {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	ctx := context.Background()
	dbPair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = dbPair.Close() })

	now := dbPair.NowISO()
	botID, sessionID, projectID := "bot_hertz", "sess_hertz", "proj_hertz"
	if err := dbPair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Project.WithContext(ctx).Create(&model.Project{
			ID: projectID, Name: "hertz-proj", RootPath: "/tmp/hp", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: botID, Name: "hertz-bot", NameKey: "hertz-bot", Role: "worker",
			ToolsConfigJSON: "{}", AllowedSkillsJSON: "[]", PatrolConfigJSON: "{}",
			MemTidyConfigJSON: "{}", NotifyPrefsJSON: "{}", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Session.WithContext(ctx).Create(&model.Session{
			ID: sessionID, SessionKind: "project", BotID: botID, ProjectID: &projectID, HarnessID: "native", Title: "hertz-sess", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed db: %v", err)
	}

	inboxSvc, err := inbox.NewService(dbPair, nil)
	if err != nil {
		t.Fatalf("inbox svc: %v", err)
	}
	redactor := eventbus.NewSecretRedactor()
	runner := &stubRunner{}
	driver := browser.NewHeadlessDriver("agent-browser", runner, redactor)
	pool := browser.NewHeadlessBrowserPool(tmp, driver, browser.HeadlessBrowserPoolConfig{}, nil)
	sessionBus := sse.NewEventBus(sse.BusOptions{Redactor: redactor})
	t.Cleanup(sessionBus.Close)

	browserSvc, err := browser.NewBrowserService(browser.ServiceConfig{
		DB:             dbPair,
		Driver:         driver,
		HeadlessPool:   pool,
		Permissions:    allowAllPerms{},
		Inbox:          inboxSvc,
		SessionBus:     sessionBus,
		SecretResolver: mapSecrets{"vault://http/pw": "ultra_secret_http_pw_777"},
		Redactor:       redactor,
	})
	if err != nil {
		t.Fatalf("browser svc: %v", err)
	}

	verifier := stubVerifier{tokens: map[string]*middleware.Principal{
		"admin-tok": {Kind: "local_admin", Role: middleware.RoleLocalAdmin, Scopes: []string{"*"}},
		"ui-tok":    {Kind: "device", DeviceID: "dev_ui", Role: middleware.RoleUIClient},
		"node-tok":  {Kind: "device", DeviceID: "dev_node", Role: middleware.RoleExecutionNode, HostID: "node_1"},
	}}

	opt := config.NewOptions(nil)
	opt.CustomBinder = pack.NewStrictBinder()
	engine := route.NewEngine(opt)

	h := NewHandler(Config{Browser: browserSvc})
	autorouter.RegisterProtected(engine, h, autorouter.MiddlewareConfig{Verifier: verifier})
	autorouter.RegisterInternalProtected(engine, h, func(ctx context.Context, c *app.RequestContext) {
		if string(c.Request.Header.Peek("X-Test-Run-Token")) == "valid-run" {
			pid := projectID
			SetInternalCallerScope(c, &workitem.InternalCallerScope{
				RunID:     "run_1",
				SessionID: sessionID,
				BotID:     botID,
				ProjectID: &pid,
			})
		}
		c.Next(ctx)
	})

	return &hertzTestHarness{
		engine:    engine,
		db:        dbPair,
		runner:    runner,
		sessionID: sessionID,
		projectID: projectID,
		botID:     botID,
	}
}

func doReq(engine *route.Engine, method, path, body string, headers ...ut.Header) *ut.ResponseRecorder {
	var bodyReader *ut.Body
	if body != "" {
		bodyReader = &ut.Body{Body: bytes.NewBufferString(body), Len: len(body)}
	}
	allHeaders := append([]ut.Header{{Key: "Content-Type", Value: "application/json"}}, headers...)
	return ut.PerformRequest(engine, method, path, bodyReader, allHeaders...)
}

func TestHertzAll15AutomationRoutesE2E(t *testing.T) {
	h := newHertzTestHarness(t)
	authAdmin := ut.Header{Key: "Authorization", Value: "Bearer admin-tok"}
	authNode := ut.Header{Key: "Authorization", Value: "Bearer node-tok"}

	// 1. Auth 401 & RBAC 403 (execution_node rejected on public routes).
	if w := doReq(h.engine, http.MethodGet, "/v1/browser/profiles", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", w.Code)
	}
	if w := doReq(h.engine, http.MethodGet, "/v1/browser/profiles", "", authNode); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for execution_node, got %d body=%s", w.Code, w.Body.String())
	}

	// 2. Reject browser_page_id (all case variants), case-variant keys, and JSON null on non-nullable fields -> 422.
	for _, badBody := range []string{
		`{"name":"x","browser_page_id":"btab_1"}`,
		`{"name":"x","Browser_Page_Id":"btab_1"}`,
		`{"Name":"wrong-case"}`,
		`{"name":null}`,
	} {
		if w := doReq(h.engine, http.MethodPost, "/v1/browser/profiles", badBody, authAdmin); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422 for body %s, got %d body=%s", badBody, w.Code, w.Body.String())
		}
	}
	if w := doReq(h.engine, http.MethodGet, "/v1/browser/tabs?Browser_Page_Id=btab_1", "", authAdmin); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for Browser_Page_Id query, got %d", w.Code)
	}

	// 3. Profile CRUD (4 routes) + strict 400 INVALID_PROFILE_ID validation.
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/profiles", `{"name":"Bad","profile_id":"../etc/passwd"}`, authAdmin); w.Code != http.StatusBadRequest {
		t.Fatalf("POST /profiles invalid id expected 400, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodGet, "/v1/browser/profiles/invalid!id", "", authAdmin); w.Code != http.StatusBadRequest {
		t.Fatalf("GET /profiles/invalid!id expected 400, got %d body=%s", w.Code, w.Body.String())
	}
	w := doReq(h.engine, http.MethodPost, "/v1/browser/profiles", `{"name":"Main","scope_kind":"global","profile_id":"bprof_e2e_1"}`, authAdmin)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /profiles expected 201, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodGet, "/v1/browser/profiles", "", authAdmin); w.Code != http.StatusOK {
		t.Fatalf("GET /profiles expected 200, got %d", w.Code)
	}
	if w := doReq(h.engine, http.MethodGet, "/v1/browser/profiles/bprof_e2e_1", "", authAdmin); w.Code != http.StatusOK {
		t.Fatalf("GET /profiles/:id expected 200, got %d", w.Code)
	}

	// 4. Tab Create / List / Get / Patch (with SQL NULL clear!) / Snapshot.
	createTabBody := `{"profile_id":"bprof_e2e_1","session_id":"` + h.sessionID + `","project_id":"` + h.projectID + `","url":"http://127.0.0.1:3000/home","opened_by":"bot:hertz"}`
	w = doReq(h.engine, http.MethodPost, "/v1/browser/tabs", createTabBody, authAdmin)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /tabs expected 201, got %d body=%s", w.Code, w.Body.String())
	}
	var tabView browser.TabView
	if err := json.Unmarshal(w.Body.Bytes(), &tabView); err != nil || tabView.BrowserTabID == "" {
		t.Fatalf("decode tab view: %v body=%s", err, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodGet, "/v1/browser/tabs?session_id="+h.sessionID, "", authAdmin); w.Code != http.StatusOK {
		t.Fatalf("GET /tabs expected 200, got %d", w.Code)
	}
	if w := doReq(h.engine, http.MethodGet, "/v1/browser/tabs/"+tabView.BrowserTabID, "", authAdmin); w.Code != http.StatusOK {
		t.Fatalf("GET /tabs/:id expected 200, got %d", w.Code)
	}

	// PATCH non-nullable field to null -> 422; PATCH nullable session_id/project_id to null -> 200 + SQL NULL!
	if w := doReq(h.engine, http.MethodPatch, "/v1/browser/tabs/"+tabView.BrowserTabID, `{"url":null}`, authAdmin); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PATCH url=null expected 422, got %d", w.Code)
	}
	w = doReq(h.engine, http.MethodPatch, "/v1/browser/tabs/"+tabView.BrowserTabID, `{"title":"Cleared","session_id":null,"project_id":null}`, authAdmin)
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH clear nullable expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	var patched browser.TabView
	_ = json.Unmarshal(w.Body.Bytes(), &patched)
	if patched.SessionID != nil || patched.ProjectID != nil || patched.Title != "Cleared" {
		t.Fatalf("expected SQL NULL cleared in PATCH response, got %+v", patched)
	}

	// Snapshot route (auto-headless when desktop offline).
	if w := doReq(h.engine, http.MethodGet, "/v1/browser/tabs/"+tabView.BrowserTabID+"/snapshot?delta=true", "", authAdmin); w.Code != http.StatusOK {
		t.Fatalf("GET /snapshot expected 200, got %d body=%s", w.Code, w.Body.String())
	}

	// 5. Action + SecretRef zero leak + Batch + Handoff Takeover/Active 409/Resume.
	h.runner.fn = func(_ []string, _ []byte) (browser.SubprocessResult, error) {
		return browser.SubprocessResult{ExitCode: 0, Stdout: `{"ok":true,"output":"secret=ultra_secret_http_pw_777"}`}, nil
	}
	w = doReq(h.engine, http.MethodPost, "/v1/browser/tabs/"+tabView.BrowserTabID+"/action",
		`{"action":"fill","selector":"#pw","secret_ref":{"secret_ref":"vault://http/pw"},"bot_id":"bot_hertz"}`, authAdmin)
	if w.Code != http.StatusOK || bytes.Contains(w.Body.Bytes(), []byte("ultra_secret_http_pw_777")) || !bytes.Contains(w.Body.Bytes(), []byte(`"ok":true`)) {
		t.Fatalf("POST /action secret leak or bad status: code=%d body=%s", w.Code, w.Body.String())
	}
	w = doReq(h.engine, http.MethodPost, "/v1/browser/tabs/"+tabView.BrowserTabID+"/batch",
		`{"steps":[{"action":"click","selector":"#ok"}],"bail":true,"bot_id":"bot_hertz"}`, authAdmin)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /batch expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	// Nested browser_page_id in batch steps -> 422; expect_url mismatch -> 409; missing secret_ref -> 400.
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/tabs/"+tabView.BrowserTabID+"/batch",
		`{"steps":[{"action":"click","browser_page_id":"btab_1"}]}`, authAdmin); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST /batch with nested browser_page_id expected 422, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/tabs/"+tabView.BrowserTabID+"/action",
		`{"action":"click","selector":"#ok","expect_url":"http://127.0.0.1:3000/wrong","bot_id":"bot_hertz"}`, authAdmin); w.Code != http.StatusConflict {
		t.Fatalf("POST /action with expect_url mismatch expected 409, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/tabs/"+tabView.BrowserTabID+"/action",
		`{"action":"fill","selector":"#pw","secret_ref":{"secret_ref":"vault://missing"},"bot_id":"bot_hertz"}`, authAdmin); w.Code != http.StatusBadRequest {
		t.Fatalf("POST /action with missing secret_ref expected 400, got %d body=%s", w.Code, w.Body.String())
	}

	// Non-pointer null fields and nested object case/null strictness -> 422 on public action & batch.
	for _, badActionBody := range []string{
		`{"action":"click","session_permission_mode":null}`,
		`{"action":"click","bot_permission_mode":null}`,
		`{"action":"click","harness":null}`,
		`{"action":"fill","selector":"#pw","secret_ref":{"SECRET_REF":"vault://http/pw"}}`,
		`{"action":"fill","selector":"#pw","secret_ref":{"secret_ref":null}}`,
		`{"action":"click","selector":"#a","cursor":{"X":10,"Y":20}}`,
		`{"action":"click","selector":"#a","cursor":{"x":null,"y":0}}`,
		`{"action":"scroll","extra_args":{"DIRECTION":"up","AMOUNT":10}}`,
		`{"action":"scroll","extra_args":{"direction":null}}`,
	} {
		if w := doReq(h.engine, http.MethodPost, "/v1/browser/tabs/"+tabView.BrowserTabID+"/action", badActionBody, authAdmin); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("POST /action body %s expected 422, got %d body=%s", badActionBody, w.Code, w.Body.String())
		}
	}
	for _, badBatchBody := range []string{
		`{"steps":[{"action":"click"}],"session_permission_mode":null}`,
		`{"steps":[{"action":"click"}],"bot_permission_mode":null}`,
		`{"steps":[{"action":"click"}],"harness":null}`,
		`{"steps":[{"action":"fill","selector":"#pw","secret_ref":{"SECRET_REF":"vault://http/pw"}}]}`,
		`{"steps":[{"action":"click","cursor":{"x":null,"y":0}}]}`,
		`{"steps":[{"action":"scroll","extra_args":{"DIRECTION":"up"}}]}`,
	} {
		if w := doReq(h.engine, http.MethodPost, "/v1/browser/tabs/"+tabView.BrowserTabID+"/batch", badBatchBody, authAdmin); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("POST /batch body %s expected 422, got %d body=%s", badBatchBody, w.Code, w.Body.String())
		}
	}

	// Takeover -> subsequent action & batch return 409 BROWSER_HANDOFF_ACTIVE -> Resume restores agent control!
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/tabs/"+tabView.BrowserTabID+"/handoff/takeover", `{"reason":"manual"}`, authAdmin); w.Code != http.StatusOK {
		t.Fatalf("POST /handoff/takeover expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/tabs/"+tabView.BrowserTabID+"/action", `{"action":"click","selector":"#x"}`, authAdmin); w.Code != http.StatusConflict {
		t.Fatalf("POST /action during handoff expected 409, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/tabs/"+tabView.BrowserTabID+"/batch", `{"steps":[{"action":"click","selector":"#x"}]}`, authAdmin); w.Code != http.StatusConflict {
		t.Fatalf("POST /batch during handoff expected 409, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/tabs/"+tabView.BrowserTabID+"/handoff/resume", `{"action":"completed","decided_via":"app"}`, authAdmin); w.Code != http.StatusOK {
		t.Fatalf("POST /handoff/resume expected 200, got %d body=%s", w.Code, w.Body.String())
	}

	// 6. Internal route POST /internal/v1/browser/:action (anti-forgery headers + full dispatch).
	runHdr := ut.Header{Key: "X-Test-Run-Token", Value: "valid-run"}
	if w := doReq(h.engine, http.MethodPost, "/internal/v1/browser/tabs", `{}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("internal without run scope expected 401, got %d", w.Code)
	}
	forgedHdr := ut.Header{Key: "X-Ello-Session-Id", Value: "sess_forged"}
	if w := doReq(h.engine, http.MethodPost, "/internal/v1/browser/tabs", `{}`, runHdr, forgedHdr); w.Code != http.StatusForbidden {
		t.Fatalf("internal with forged scope header expected 403, got %d body=%s", w.Code, w.Body.String())
	}
	wOpen := doReq(h.engine, http.MethodPost, "/internal/v1/browser/open", `{"profile_id":"bprof_e2e_1","url":"http://127.0.0.1:3000/int"}`, runHdr)
	if wOpen.Code != http.StatusOK {
		t.Fatalf("internal /open expected 200, got %d body=%s", wOpen.Code, wOpen.Body.String())
	}
	var intOpenResp struct {
		OK     bool            `json:"ok"`
		Action string          `json:"action"`
		Data   browser.TabView `json:"data"`
	}
	if err := json.Unmarshal(wOpen.Body.Bytes(), &intOpenResp); err != nil || !intOpenResp.OK || intOpenResp.Data.BrowserTabID == "" {
		t.Fatalf("decode internal opened tab: %v body=%s", err, wOpen.Body.String())
	}
	intTab := intOpenResp.Data
	if w := doReq(h.engine, http.MethodPost, "/internal/v1/browser/tabs", `{}`, runHdr); w.Code != http.StatusOK {
		t.Fatalf("internal /tabs expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/internal/v1/browser/snapshot", `{"browser_tab_id":"`+intTab.BrowserTabID+`"}`, runHdr); w.Code != http.StatusOK {
		t.Fatalf("internal /snapshot expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/internal/v1/browser/action", `{"browser_tab_id":"`+intTab.BrowserTabID+`","action":"click","selector":"#go"}`, runHdr); w.Code != http.StatusOK {
		t.Fatalf("internal /action expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/internal/v1/browser/action", `{"browser_tab_id":"`+intTab.BrowserTabID+`","action":"click","cursor":{"X":1,"Y":2}}`, runHdr); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("internal /action uppercase cursor key expected 422, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/internal/v1/browser/batch", `{"browser_tab_id":"`+intTab.BrowserTabID+`","steps":[{"action":"click","selector":"#go"}]}`, runHdr); w.Code != http.StatusOK {
		t.Fatalf("internal /batch expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/internal/v1/browser/batch", `{"browser_tab_id":"`+intTab.BrowserTabID+`","steps":[{"action":"click","cursor":{"x":null,"y":0}}]}`, runHdr); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("internal /batch null cursor.x expected 422, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/internal/v1/browser/handoff_resume", `{"browser_tab_id":"`+intTab.BrowserTabID+`","action":"completed"}`, runHdr); w.Code != http.StatusOK {
		t.Fatalf("internal /handoff_resume expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/internal/v1/browser/close", `{"browser_tab_id":"`+intTab.BrowserTabID+`"}`, runHdr); w.Code != http.StatusOK {
		t.Fatalf("internal /close expected 200, got %d body=%s", w.Code, w.Body.String())
	}

	// 7. Delete tab ownership 403 + valid delete + delete profile.
	if w := doReq(h.engine, http.MethodDelete, "/v1/browser/tabs/"+tabView.BrowserTabID+"?actor=bot:intruder", "", authAdmin); w.Code != http.StatusForbidden {
		t.Fatalf("DELETE tab by non-owner bot expected 403, got %d", w.Code)
	}
	if w := doReq(h.engine, http.MethodDelete, "/v1/browser/tabs/"+tabView.BrowserTabID+"?actor=user", "", authAdmin); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE tab by user expected 204, got %d", w.Code)
	}
	if w := doReq(h.engine, http.MethodDelete, "/v1/browser/profiles/bprof_e2e_1", "", authAdmin); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE profile expected 204, got %d", w.Code)
	}
}
