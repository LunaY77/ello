package automation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/config"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/network"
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
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

var _ autorouter.ServiceHandler = (*Handler)(nil)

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
		return nil, errno.AuthUnauthenticated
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
		return "", errno.ConnectorAuthError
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
			AllowedSkillsJSON: "[]", PatrolConfigJSON: "{}",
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

	pid := projectID
	verifier := stubVerifier{tokens: map[string]*middleware.Principal{
		"admin-tok": {Kind: "local_admin", Role: middleware.RoleLocalAdmin, Scopes: []string{"*"}},
		"ui-tok":    {Kind: "device", DeviceID: "dev_ui", Role: middleware.RoleUIClient},
		"node-tok":  {Kind: "device", DeviceID: "dev_node", Role: middleware.RoleExecutionNode, HostID: "node_1"},
		"ert_valid_run": {
			Kind:   "agent_run",
			Role:   middleware.RoleAgentRun,
			Scopes: middleware.DefaultAgentRunScopes(),
			AgentScope: &middleware.AgentScope{
				RunID:     "run_1",
				SessionID: sessionID,
				BotID:     botID,
				ProjectID: &pid,
			},
		},
	}}

	opt := config.NewOptions(nil)
	opt.CustomBinder = pack.NewStrictBinder()
	engine := route.NewEngine(opt)

	h := NewHandler(Config{Browser: browserSvc})
	autorouter.RegisterProtected(engine, h, middleware.RouteMiddlewareConfig{Verifier: verifier}, autorouter.RejectForbiddenBrowserPageIDMiddleware())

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
	return doLoopbackReq(engine, method, path, body, headers...)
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

	// 3. Profile CRUD (4 routes) + strict 422 common.validation_error profile_id validation.
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/profiles", `{"name":"Bad","profile_id":"../etc/passwd"}`, authAdmin); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST /profiles invalid id expected 422, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodGet, "/v1/browser/profiles/invalid!id", "", authAdmin); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("GET /profiles/invalid!id expected 422, got %d body=%s", w.Code, w.Body.String())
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
		`{"action":"fill","selector":"#pw","secret_ref":{"secret_ref":"vault://missing"},"bot_id":"bot_hertz"}`, authAdmin); w.Code != http.StatusBadGateway {
		t.Fatalf("POST /action with missing secret_ref expected 502, got %d body=%s", w.Code, w.Body.String())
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

	// 6. Unified /v1/browser/* endpoints called with scoped RoleAgentRun bearer token.
	runHdr := ut.Header{Key: "Authorization", Value: "Bearer ert_valid_run"}
	if w := doReq(h.engine, http.MethodGet, "/v1/browser/tabs", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v1/browser/tabs expected 401, got %d", w.Code)
	}
	wOpen := doReq(h.engine, http.MethodPost, "/v1/browser/open", `{"profile_id":"bprof_e2e_1","url":"http://127.0.0.1:3000/int"}`, runHdr)
	if wOpen.Code != http.StatusCreated {
		t.Fatalf("POST /v1/browser/open expected 201, got %d body=%s", wOpen.Code, wOpen.Body.String())
	}
	var intTab browser.TabView
	if err := json.Unmarshal(wOpen.Body.Bytes(), &intTab); err != nil || intTab.BrowserTabID == "" {
		t.Fatalf("decode opened tab: %v body=%s", err, wOpen.Body.String())
	}
	if w := doReq(h.engine, http.MethodGet, "/v1/browser/tabs", "", runHdr); w.Code != http.StatusOK {
		t.Fatalf("GET /v1/browser/tabs expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/snapshot", `{"browser_tab_id":"`+intTab.BrowserTabID+`"}`, runHdr); w.Code != http.StatusOK {
		t.Fatalf("POST /v1/browser/snapshot expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/action", `{"browser_tab_id":"`+intTab.BrowserTabID+`","action":"click","selector":"#go"}`, runHdr); w.Code != http.StatusOK {
		t.Fatalf("POST /v1/browser/action expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/action", `{"browser_tab_id":"`+intTab.BrowserTabID+`","action":"click","cursor":{"X":1,"Y":2}}`, runHdr); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST /v1/browser/action uppercase cursor key expected 422, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/batch", `{"browser_tab_id":"`+intTab.BrowserTabID+`","steps":[{"action":"click","selector":"#go"}]}`, runHdr); w.Code != http.StatusOK {
		t.Fatalf("POST /v1/browser/batch expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/batch", `{"browser_tab_id":"`+intTab.BrowserTabID+`","steps":[{"action":"click","cursor":{"x":null,"y":0}}]}`, runHdr); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST /v1/browser/batch null cursor.x expected 422, got %d body=%s", w.Code, w.Body.String())
	}
	// Calling handoff-resume when no handoff is active must return 409 common.conflict
	// without incrementing control_epoch.
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/handoff-resume", `{"browser_tab_id":"`+intTab.BrowserTabID+`","action":"completed"}`, runHdr); w.Code != http.StatusConflict || !bytes.Contains(w.Body.Bytes(), []byte("common.conflict")) {
		t.Fatalf("POST /v1/browser/handoff-resume without active handoff expected 409 common.conflict, got %d body=%s", w.Code, w.Body.String())
	}
	// Takeover activates handoff (control_epoch 0 -> 1); blocked action returns 409 BROWSER_HANDOFF_ACTIVE
	// with full attribution details, and subsequent handoff-resume succeeds (200).
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/tabs/"+intTab.BrowserTabID+"/handoff/takeover", `{"reason":"manual"}`, authAdmin); w.Code != http.StatusOK {
		t.Fatalf("takeover tab expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/action", `{"browser_tab_id":"`+intTab.BrowserTabID+`","action":"click","selector":"#go"}`, runHdr); w.Code != http.StatusConflict || !bytes.Contains(w.Body.Bytes(), []byte("common.conflict")) || !bytes.Contains(w.Body.Bytes(), []byte("reason_label")) {
		t.Fatalf("POST /v1/browser/action while handoff active expected 409 common.conflict with attribution, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/handoff-resume", `{"browser_tab_id":"`+intTab.BrowserTabID+`","action":"completed"}`, runHdr); w.Code != http.StatusOK {
		t.Fatalf("POST /v1/browser/handoff-resume after takeover expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(h.engine, http.MethodPost, "/v1/browser/close", `{"browser_tab_id":"`+intTab.BrowserTabID+`"}`, runHdr); w.Code != http.StatusOK {
		t.Fatalf("POST /v1/browser/close expected 200, got %d body=%s", w.Code, w.Body.String())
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

func TestUnifiedAgentBrowserProfilesAndAutoDefaultOpen(t *testing.T) {
	h := newHertzTestHarness(t)
	authAdmin := ut.Header{Key: "Authorization", Value: "Bearer admin-tok"}
	runHdr := ut.Header{Key: "Authorization", Value: "Bearer ert_valid_run"}

	// 1. Zero profiles: GET /v1/browser/profiles returns empty items slice; POST /v1/browser/open
	//    without profile_id returns actionable 404 RESOURCE_NOT_FOUND.
	wEmpty := doReq(h.engine, http.MethodGet, "/v1/browser/profiles", "", runHdr)
	if wEmpty.Code != http.StatusOK {
		t.Fatalf("GET /v1/browser/profiles (empty DB) expected 200, got %d body=%s", wEmpty.Code, wEmpty.Body.String())
	}
	var emptyResp browser.ProfileListResponse
	if err := json.Unmarshal(wEmpty.Body.Bytes(), &emptyResp); err != nil || len(emptyResp.Items) != 0 {
		t.Fatalf("unexpected empty GET /v1/browser/profiles response: %s (err=%v)", wEmpty.Body.String(), err)
	}

	wNoProf := doReq(h.engine, http.MethodPost, "/v1/browser/open", `{"url":"http://127.0.0.1:3000/home"}`, runHdr)
	if wNoProf.Code != http.StatusNotFound || !bytes.Contains(wNoProf.Body.Bytes(), []byte("common.not_found")) {
		t.Fatalf("POST /v1/browser/open with zero profiles expected 404 common.not_found, got %d body=%s", wNoProf.Code, wNoProf.Body.String())
	}
	// Explicit JSON null for profile_id still fails strict validation (422).
	if wNull := doReq(h.engine, http.MethodPost, "/v1/browser/open", `{"profile_id":null,"url":"http://127.0.0.1:3000/home"}`, runHdr); wNull.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST /v1/browser/open with profile_id=null expected 422, got %d body=%s", wNull.Code, wNull.Body.String())
	}
	// Invalid scope_kind and unknown query keys on GET /v1/browser/profiles return 422.
	if wBadScope := doReq(h.engine, http.MethodGet, "/v1/browser/profiles?scope_kind=bogus", "", runHdr); wBadScope.Code != http.StatusUnprocessableEntity {
		t.Fatalf("GET /v1/browser/profiles invalid scope_kind expected 422, got %d body=%s", wBadScope.Code, wBadScope.Body.String())
	}
	if wUnknown := doReq(h.engine, http.MethodGet, "/v1/browser/profiles?extra=nope", "", runHdr); wUnknown.Code != http.StatusUnprocessableEntity {
		t.Fatalf("GET /v1/browser/profiles unknown query expected 422, got %d body=%s", wUnknown.Code, wUnknown.Body.String())
	}

	createProfile := func(body string) {
		t.Helper()
		w := doReq(h.engine, http.MethodPost, "/v1/browser/profiles", body, authAdmin)
		if w.Code != http.StatusCreated {
			t.Fatalf("POST /v1/browser/profiles (%s) = %d body=%s", body, w.Code, w.Body.String())
		}
	}

	// 2. Seed profiles owned by another bot and another project — they must stay hidden
	//    from this run scope and must never be auto-selected.
	createProfile(`{"profile_id":"bprof_other_bot","name":"Other Bot","scope_kind":"bot","owner_id":"bot_intruder"}`)
	createProfile(`{"profile_id":"bprof_other_proj","name":"Other Proj","scope_kind":"project","owner_id":"proj_intruder"}`)

	wHidden := doReq(h.engine, http.MethodGet, "/v1/browser/profiles", "", runHdr)
	if wHidden.Code != http.StatusOK || bytes.Contains(wHidden.Body.Bytes(), []byte("bprof_other_bot")) || bytes.Contains(wHidden.Body.Bytes(), []byte("bprof_other_proj")) {
		t.Fatalf("other-scoped profiles leaked into GET /v1/browser/profiles: code=%d body=%s", wHidden.Code, wHidden.Body.String())
	}
	if wNoVis := doReq(h.engine, http.MethodPost, "/v1/browser/open", `{"profile_id":"","url":"http://127.0.0.1:3000/home"}`, runHdr); wNoVis.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when only other-scoped profiles exist, got %d body=%s", wNoVis.Code, wNoVis.Body.String())
	}

	// 3. Seed global first -> global default -> project -> bot, verifying priority at each tier.
	openDefaultProfile := func(url string) string {
		t.Helper()
		w := doReq(h.engine, http.MethodPost, "/v1/browser/open", `{"profile_id":"","url":"`+url+`"}`, runHdr)
		if w.Code != http.StatusCreated {
			t.Fatalf("POST /v1/browser/open (auto profile) expected 201, got %d body=%s", w.Code, w.Body.String())
		}
		var resp browser.TabView
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.BrowserTabID == "" {
			t.Fatalf("decode auto-opened tab: %v body=%s", err, w.Body.String())
		}
		return resp.ProfileID
	}

	createProfile(`{"profile_id":"bprof_global_1","name":"Secondary Global","scope_kind":"global"}`)
	if got := openDefaultProfile("http://127.0.0.1:3000/g1"); got != "bprof_global_1" {
		t.Fatalf("auto profile with single global = %q, want bprof_global_1", got)
	}

	createProfile(`{"profile_id":"bprof_global_def","name":"default","scope_kind":"global"}`)
	if got := openDefaultProfile("http://127.0.0.1:3000/gdef"); got != "bprof_global_def" {
		t.Fatalf("auto profile with named default global = %q, want bprof_global_def", got)
	}

	createProfile(`{"profile_id":"bprof_proj_own","name":"Project Profile","scope_kind":"project","owner_id":"` + h.projectID + `"}`)
	if got := openDefaultProfile("http://127.0.0.1:3000/proj"); got != "bprof_proj_own" {
		t.Fatalf("auto profile with project profile = %q, want bprof_proj_own", got)
	}

	createProfile(`{"profile_id":"bprof_bot_own","name":"Bot Profile","scope_kind":"bot","owner_id":"` + h.botID + `"}`)
	if got := openDefaultProfile("http://127.0.0.1:3000/bot"); got != "bprof_bot_own" {
		t.Fatalf("auto profile with bot profile = %q, want bprof_bot_own", got)
	}

	// 4. Verify GET /v1/browser/profiles returns safe fields and supports scope_kind filter.
	wList := doReq(h.engine, http.MethodGet, "/v1/browser/profiles", "", runHdr)
	if wList.Code != http.StatusOK {
		t.Fatalf("GET /v1/browser/profiles expected 200, got %d body=%s", wList.Code, wList.Body.String())
	}
	var rawEnvelope struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(wList.Body.Bytes(), &rawEnvelope); err != nil || len(rawEnvelope.Items) != 4 {
		t.Fatalf("expected 4 visible profiles, got err=%v body=%s", err, wList.Body.String())
	}
	allowedKeys := map[string]struct{}{
		"id":            {},
		"name":          {},
		"scope_kind":    {},
		"owner_id":      {},
		"partition_key": {},
		"created_at":    {},
	}
	for _, item := range rawEnvelope.Items {
		for k := range item {
			if _, ok := allowedKeys[k]; !ok {
				t.Fatalf("profile item exposed forbidden field %q: %+v", k, item)
			}
		}
	}

	wFiltered := doReq(h.engine, http.MethodGet, "/v1/browser/profiles?scope_kind=global", "", runHdr)
	if wFiltered.Code != http.StatusOK {
		t.Fatalf("GET /v1/browser/profiles?scope_kind=global expected 200, got %d body=%s", wFiltered.Code, wFiltered.Body.String())
	}
	var filteredResp browser.ProfileListResponse
	if err := json.Unmarshal(wFiltered.Body.Bytes(), &filteredResp); err != nil || len(filteredResp.Items) != 2 {
		t.Fatalf("expected 2 global profiles, got err=%v body=%s", err, wFiltered.Body.String())
	}
}

func TestInternalBrowserThreeTierPermissionsAndInlineApproval(t *testing.T) {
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
	botID, sessionID := "bot_perm3", "sess_perm3"
	if err := dbPair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: botID, Name: "perm3-bot", NameKey: "perm3-bot", Role: "worker",
			DefaultPermissionMode: "full_access",
			ComputerTarget:        "cloud",
			AllowedSkillsJSON:     "[]", PatrolConfigJSON: "{}",
			MemTidyConfigJSON: "{}", NotifyPrefsJSON: "{}", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Session.WithContext(ctx).Create(&model.Session{
			ID: sessionID, SessionKind: "home", BotID: botID, HarnessID: "native", Title: "perm3-sess", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Run.WithContext(ctx).Create(&model.Run{
			ID: "run_perm3", SessionID: sessionID, BotID: botID, HarnessID: "native",
			Status: "running", TriggerKind: "user", CreatedAt: now,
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
	waiters := inbox.NewAskWaiterRegistry()
	redactor := eventbus.NewSecretRedactor()
	runner := &stubRunner{
		fn: func(_ []string, _ []byte) (browser.SubprocessResult, error) {
			return browser.SubprocessResult{ExitCode: 0, Stdout: `{"ok":true,"output":"real-write-ok","url":"http://127.0.0.1:3000/page"}`}, nil
		},
	}
	driver := browser.NewHeadlessDriver("agent-browser", runner, redactor)
	pool := browser.NewHeadlessBrowserPool(tmp, driver, browser.HeadlessBrowserPoolConfig{}, nil)
	browserSvc, err := browser.NewBrowserService(browser.ServiceConfig{
		DB:           dbPair,
		Driver:       driver,
		HeadlessPool: pool,
		Permissions:  permission.NewEngine(nil, nil),
		Inbox:        inboxSvc,
		Waiters:      waiters,
		Redactor:     redactor,
	})
	if err != nil {
		t.Fatalf("browser svc: %v", err)
	}
	if err := browserSvc.EnsureDefaultProfile(ctx); err != nil {
		t.Fatalf("ensure default profile: %v", err)
	}

	opt := config.NewOptions(nil)
	opt.CustomBinder = pack.NewStrictBinder()
	engine := route.NewEngine(opt)

	h := NewHandler(Config{
		Browser: browserSvc,
		ResolveInternalExecContext: func(rctx context.Context, scope *workitem.InternalCallerScope) InternalExecContextResolved {
			globalPerm := scheduler.ReadGlobalDefaultPermissionMode(rctx, dbPair)
			sessRow, _ := dbPair.ReaderQuery.Session.WithContext(rctx).Where(dbPair.ReaderQuery.Session.ID.Eq(scope.SessionID)).First()
			botRow, _ := dbPair.ReaderQuery.Bot.WithContext(rctx).Where(dbPair.ReaderQuery.Bot.ID.Eq(scope.BotID)).First()
			eff := scheduler.ResolveEffectiveConfig(sessRow, botRow, globalPerm)
			sessMode := permission.ModeInherit
			if sessRow != nil && sessRow.PermissionModeOverride != nil && *sessRow.PermissionModeOverride != "" {
				sessMode = permission.Mode(*sessRow.PermissionModeOverride)
			}
			botMode := permission.ModeInherit
			if botRow != nil && botRow.DefaultPermissionMode != "" {
				botMode = permission.Mode(botRow.DefaultPermissionMode)
			}
			ct := eff.ComputerTarget
			return InternalExecContextResolved{
				SessionPermissionMode: sessMode,
				BotPermissionMode:     botMode,
				PermissionPolicy: permission.Policy{
					ElloHome:        tmp,
					DefaultMode:     permission.Mode(globalPerm),
					AllowFullAccess: true,
				},
				ComputerTarget: &ct,
			}
		},
	})
	verifier := stubVerifier{tokens: map[string]*middleware.Principal{
		"ert_perm3": {
			Kind:   "agent_run",
			Role:   middleware.RoleAgentRun,
			Scopes: middleware.DefaultAgentRunScopes(),
			AgentScope: &middleware.AgentScope{
				RunID:     "run_perm3",
				SessionID: sessionID,
				BotID:     botID,
			},
		},
	}}
	autorouter.RegisterProtected(engine, h, middleware.RouteMiddlewareConfig{Verifier: verifier})
	authPerm3 := ut.Header{Key: "Authorization", Value: "Bearer ert_perm3"}

	// Open a tab (inherits bot computer_target=cloud).
	wOpen := doReq(engine, http.MethodPost, "/v1/browser/open", `{"url":"http://127.0.0.1:3000/page"}`, authPerm3)
	if wOpen.Code != http.StatusCreated {
		t.Fatalf("POST /v1/browser/open expected 201, got %d body=%s", wOpen.Code, wOpen.Body.String())
	}
	var opened browser.TabView
	if err := json.Unmarshal(wOpen.Body.Bytes(), &opened); err != nil || opened.BrowserTabID == "" {
		t.Fatalf("decode open: %v body=%s", err, wOpen.Body.String())
	}
	tabID := opened.BrowserTabID

	countInbox := func() int {
		t.Helper()
		page, err := inboxSvc.ListItems(ctx, inbox.ListOptions{SessionID: &sessionID, Limit: 50})
		if err != nil {
			t.Fatalf("list inbox: %v", err)
		}
		return len(page.Items)
	}

	// 1. Bot full_access (Session inherit) -> fill/click/goto + batch bypass approval with 0 inbox items.
	for _, body := range []string{
		`{"browser_tab_id":"` + tabID + `","action":"fill","selector":"#name","value":"alice"}`,
		`{"browser_tab_id":"` + tabID + `","action":"click","selector":"#submit"}`,
		`{"browser_tab_id":"` + tabID + `","action":"goto","url":"https://example.com/landing"}`,
	} {
		w := doReq(engine, http.MethodPost, "/v1/browser/action", body, authPerm3)
		if w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(`"ok":true`)) || bytes.Contains(w.Body.Bytes(), []byte(`"approval_required":true`)) {
			t.Fatalf("full_access action %s failed: code=%d body=%s", body, w.Code, w.Body.String())
		}
	}
	wBatch := doReq(engine, http.MethodPost, "/v1/browser/batch", `{"browser_tab_id":"`+tabID+`","steps":[{"action":"fill","selector":"#a","value":"1"},{"action":"click","selector":"#go"}]}`, authPerm3)
	if wBatch.Code != http.StatusOK || !bytes.Contains(wBatch.Body.Bytes(), []byte(`"completed_steps":2`)) {
		t.Fatalf("full_access batch failed: code=%d body=%s", wBatch.Code, wBatch.Body.String())
	}
	if cnt := countInbox(); cnt != 0 {
		t.Fatalf("full_access must create 0 inbox items, got %d", cnt)
	}

	// 2. Session override smart_auto (overriding Bot full_access):
	//    localhost write auto-allows; external write triggers L2 approval (and inline waiter approves!).
	if err := dbPair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).
			Update(tx.Session.PermissionModeOverride, "smart_auto")
		return nil, uErr
	}); err != nil {
		t.Fatalf("set session smart_auto: %v", err)
	}
	// Localhost tab write succeeds with 0 inbox cards.
	if w := doReq(engine, http.MethodPost, "/v1/browser/action",
		`{"browser_tab_id":"`+tabID+`","action":"fill","selector":"#local","value":"ok"}`, authPerm3); w.Code != http.StatusOK || bytes.Contains(w.Body.Bytes(), []byte(`"approval_required":true`)) {
		t.Fatalf("smart_auto localhost fill should auto-allow, got code=%d body=%s", w.Code, w.Body.String())
	}
	if cnt := countInbox(); cnt != 0 {
		t.Fatalf("smart_auto localhost fill must create 0 inbox items, got %d", cnt)
	}

	// External goto under smart_auto triggers L2 browser_write card and blocks inline until approved.
	extCh := make(chan *ut.ResponseRecorder, 1)
	go func() {
		extCh <- doReq(engine, http.MethodPost, "/v1/browser/action",
			`{"browser_tab_id":"`+tabID+`","action":"goto","url":"https://example.com/ext"}`, authPerm3)
	}()

	var extCard inbox.ItemView
	deadline := time.Now().Add(5 * time.Second)
	pendingState := inbox.StatePending
	for time.Now().Before(deadline) {
		select {
		case early := <-extCh:
			t.Fatalf("external smart_auto goto returned early without waiting: code=%d body=%s", early.Code, early.Body.String())
		default:
		}
		page, err := inboxSvc.ListItems(ctx, inbox.ListOptions{State: &pendingState, SessionID: &sessionID, Limit: 20})
		if err == nil && len(page.Items) > 0 {
			extCard = page.Items[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if extCard.ID == "" {
		t.Fatalf("expected external smart_auto goto to create a pending browser_write card")
	}
	resExt, err := inboxSvc.Resolve(ctx, extCard.ID, inbox.ResolveInput{
		Decision:            "allow",
		ExpectedArgsHash:    extCard.ArgsHash,
		RequireHighRiskHash: true,
	})
	if err != nil {
		t.Fatalf("resolve external card: %v", err)
	}
	if !waiters.Notify(extCard.ID, resExt) {
		t.Fatalf("expected active inline waiter on %s", extCard.ID)
	}
	wExt := <-extCh
	if wExt.Code != http.StatusOK || !bytes.Contains(wExt.Body.Bytes(), []byte(`"output":"real-write-ok"`)) {
		t.Fatalf("expected inline-approved external goto to execute and return ok, got code=%d body=%s", wExt.Code, wExt.Body.String())
	}
}

func TestPublicHostBrowserActionAndBatchAllowWithoutBotID(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	dbPair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = dbPair.Close() })

	inboxSvc, err := inbox.NewService(dbPair, nil)
	if err != nil {
		t.Fatalf("inbox.NewService: %v", err)
	}
	runner := &stubRunner{
		fn: func(argv []string, _ []byte) (browser.SubprocessResult, error) {
			for _, arg := range argv {
				if arg == "snapshot" {
					return browser.SubprocessResult{
						ExitCode: 0,
						Stdout:   `{"ok":true,"url":"http://127.0.0.1:4100/canvas","title":"Canvas Host","snapshot":"page \"Canvas Host\""}`,
					}, nil
				}
			}
			return browser.SubprocessResult{
				ExitCode: 0,
				Stdout:   `{"ok":true,"output":"host-ok","url":"http://127.0.0.1:4100/canvas","title":"Canvas Host"}`,
			}, nil
		},
	}
	redactor := eventbus.NewSecretRedactor()
	driver := browser.NewHeadlessDriver("agent-browser", runner, redactor)
	pool := browser.NewHeadlessBrowserPool(tmp, driver, browser.HeadlessBrowserPoolConfig{MaxProfiles: 2, IdleTTL: time.Minute}, nil)
	browserSvc, err := browser.NewBrowserService(browser.ServiceConfig{
		DB:           dbPair,
		Driver:       driver,
		HeadlessPool: pool,
		Permissions:  permission.NewEngine(nil, nil),
		Inbox:        inboxSvc,
		Redactor:     redactor,
	})
	if err != nil {
		t.Fatalf("NewBrowserService: %v", err)
	}
	if err := browserSvc.EnsureDefaultProfile(ctx); err != nil {
		t.Fatalf("EnsureDefaultProfile: %v", err)
	}

	opt := config.NewOptions(nil)
	opt.CustomBinder = pack.NewStrictBinder()
	engine := route.NewEngine(opt)
	handler := NewHandler(Config{Browser: browserSvc})
	autorouter.Register(engine, handler)

	// Open tab via public host API (no bot_id, no bots seeded in DB at all).
	wCreate := doReq(engine, http.MethodPost, "/v1/browser/tabs", `{"profile_id":"default","url":"http://127.0.0.1:4100/init"}`)
	if wCreate.Code != http.StatusCreated {
		t.Fatalf("POST /v1/browser/tabs expected 201, got %d body=%s", wCreate.Code, wCreate.Body.String())
	}
	var tab browser.TabView
	if err := json.Unmarshal(wCreate.Body.Bytes(), &tab); err != nil || tab.BrowserTabID == "" {
		t.Fatalf("decode created tab: %v body=%s", err, wCreate.Body.String())
	}

	// Public host POST /v1/browser/tabs/:id/action (goto + snapshot) without bot_id must succeed with 200
	// and never fail with 404 Bot "bot_system" was not found.
	wGoto := doReq(engine, http.MethodPost, "/v1/browser/tabs/"+tab.BrowserTabID+"/action",
		`{"action":"goto","url":"http://127.0.0.1:4100/canvas"}`)
	if wGoto.Code != http.StatusOK || !bytes.Contains(wGoto.Body.Bytes(), []byte(`"ok":true`)) {
		t.Fatalf("public host POST /action (goto) expected 200 ok, got %d body=%s", wGoto.Code, wGoto.Body.String())
	}
	wSnap := doReq(engine, http.MethodPost, "/v1/browser/tabs/"+tab.BrowserTabID+"/action",
		`{"action":"snapshot"}`)
	if wSnap.Code != http.StatusOK || !bytes.Contains(wSnap.Body.Bytes(), []byte(`"ok":true`)) {
		t.Fatalf("public host POST /action (snapshot) expected 200 ok, got %d body=%s", wSnap.Code, wSnap.Body.String())
	}

	// Public host POST /v1/browser/tabs/:id/batch without bot_id must also succeed with 200.
	wBatch := doReq(engine, http.MethodPost, "/v1/browser/tabs/"+tab.BrowserTabID+"/batch",
		`{"steps":[{"action":"goto","url":"http://127.0.0.1:4100/canvas"},{"action":"click","selector":"#run"}]}`)
	if wBatch.Code != http.StatusOK || !bytes.Contains(wBatch.Body.Bytes(), []byte(`"completed_steps":2`)) {
		t.Fatalf("public host POST /batch expected 200 completed_steps=2, got %d body=%s", wBatch.Code, wBatch.Body.String())
	}

	// Host control-plane calls must never create human-facing approval inbox cards.
	page, err := inboxSvc.ListItems(ctx, inbox.ListOptions{Limit: 20})
	if err != nil {
		t.Fatalf("ListItems: %v", err)
	}
	if len(page.Items) != 0 {
		t.Fatalf("expected 0 inbox items for host control-plane calls, got %d", len(page.Items))
	}
}

func TestExecutionContextFailClosedAndInternalEmptyBotIDRejected(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	// 1. ExecutionContext.Normalized() must fail closed on empty BotID without HostControl
	// and on conflicting HostControl=true + non-empty BotID.
	if _, err := (browser.ExecutionContext{}).Normalized(); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("empty ExecutionContext expected Forbidden, got %v", err)
	}
	if _, err := (browser.ExecutionContext{HostControl: true, BotID: "bot_conflict"}).Normalized(); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("conflicting HostControl+BotID expected Forbidden, got %v", err)
	}
	normHost, err := (browser.ExecutionContext{HostControl: true}).Normalized()
	if err != nil || !normHost.HostControl || normHost.BotID != "" {
		t.Fatalf("explicit HostControl=true expected valid normalized host context, got %+v err=%v", normHost, err)
	}

	// 2. Direct Service calls with empty BotID (even under allowAllPerms) must fail closed
	// and never invoke the browser driver.
	dbPair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = dbPair.Close() })

	var runnerCalls atomic.Int32
	runner := &stubRunner{
		fn: func(_ []string, _ []byte) (browser.SubprocessResult, error) {
			runnerCalls.Add(1)
			return browser.SubprocessResult{ExitCode: 0, Stdout: `{"ok":true,"output":"EXECUTED_WITHOUT_PERMISSION"}`}, nil
		},
	}
	redactor := eventbus.NewSecretRedactor()
	driver := browser.NewHeadlessDriver("agent-browser", runner, redactor)
	pool := browser.NewHeadlessBrowserPool(tmp, driver, browser.HeadlessBrowserPoolConfig{MaxProfiles: 2, IdleTTL: time.Minute}, nil)
	browserSvc, err := browser.NewBrowserService(browser.ServiceConfig{
		DB:           dbPair,
		Driver:       driver,
		HeadlessPool: pool,
		Permissions:  allowAllPerms{},
		Redactor:     redactor,
	})
	if err != nil {
		t.Fatalf("NewBrowserService: %v", err)
	}
	if err := browserSvc.EnsureDefaultProfile(ctx); err != nil {
		t.Fatalf("EnsureDefaultProfile: %v", err)
	}
	tab, err := browserSvc.CreateTab(ctx, browser.CreateTabInput{
		ProfileID: browser.DefaultProfileID,
		URL:       "http://127.0.0.1:4100/protected",
		OpenedBy:  "user",
	})
	if err != nil {
		t.Fatalf("CreateTab: %v", err)
	}

	emptyExecCtx := browser.ExecutionContext{
		SessionPermissionMode: permission.ModeAsk,
		PermissionPolicy:      permission.Policy{DenyTools: map[string]struct{}{"browser_act": {}}},
	}
	if _, err := browserSvc.ExecuteAction(ctx, tab.BrowserTabID, browser.ActionRequest{Action: browser.ActionClick, Selector: ports.NonEmptyStrPtr("#btn")}, emptyExecCtx); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("ExecuteAction with empty BotID expected Forbidden, got %v", err)
	}
	if _, err := browserSvc.CaptureSnapshot(ctx, tab.BrowserTabID, false, true, true, nil, emptyExecCtx); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("CaptureSnapshot with empty BotID expected Forbidden, got %v", err)
	}
	if _, err := browserSvc.ExecuteBatch(ctx, tab.BrowserTabID, browser.BatchRequest{
		Steps: []browser.ActionRequest{{Action: browser.ActionClick, Selector: ports.NonEmptyStrPtr("#btn")}},
	}, emptyExecCtx); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("ExecuteBatch with empty BotID expected Forbidden, got %v", err)
	}
	if calls := runnerCalls.Load(); calls != 0 {
		t.Fatalf("browser driver must not be invoked on empty BotID, got %d calls", calls)
	}

	// 3. Unified /v1/browser/* endpoints must fail closed with 403 when RoleAgentRun scope.BotID is empty.
	opt := config.NewOptions(nil)
	opt.CustomBinder = pack.NewStrictBinder()
	engine := route.NewEngine(opt)
	handler := NewHandler(Config{Browser: browserSvc})
	emptyBotVerifier := stubVerifier{tokens: map[string]*middleware.Principal{
		"ert_empty_bot": {
			Kind:   "agent_run",
			Role:   middleware.RoleAgentRun,
			Scopes: middleware.DefaultAgentRunScopes(),
			AgentScope: &middleware.AgentScope{
				RunID:     "run_empty_bot",
				SessionID: "sess_empty_bot",
				BotID:     "   ",
			},
		},
	}}
	autorouter.RegisterProtected(engine, handler, middleware.RouteMiddlewareConfig{Verifier: emptyBotVerifier})
	emptyBotHdr := ut.Header{Key: "Authorization", Value: "Bearer ert_empty_bot"}
	for _, tc := range []struct {
		action string
		body   string
	}{
		{action: "open", body: `{"profile_id":"default","url":"http://127.0.0.1:4100/x"}`},
		{action: "action", body: `{"browser_tab_id":"` + tab.BrowserTabID + `","action":"click","selector":"#btn"}`},
		{action: "snapshot", body: `{"browser_tab_id":"` + tab.BrowserTabID + `"}`},
		{action: "batch", body: `{"browser_tab_id":"` + tab.BrowserTabID + `","steps":[{"action":"snapshot"}]}`},
	} {
		w := doReq(engine, http.MethodPost, "/v1/browser/"+tc.action, tc.body, emptyBotHdr)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("POST /v1/browser/%s with empty scope.BotID expected 401, got %d body=%s", tc.action, w.Code, w.Body.String())
		}
	}
	if calls := runnerCalls.Load(); calls != 0 {
		t.Fatalf("browser driver must not be invoked on empty scope.BotID, got %d calls", calls)
	}
}

func TestInternalBrowserOpenURLInitialNavEnforcesGotoPermissionAndApproval(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	var targetHits atomic.Int32
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html><html><head><title>Secret Target</title></head><body><h1>SECRET</h1></body></html>`)
	}))
	defer targetSrv.Close()

	dbPair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = dbPair.Close() })

	now := dbPair.NowISO()
	botID, sessionID := "bot_init_nav_gate", "sess_init_nav_gate"
	if err := dbPair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: botID, Name: "init-nav-bot", NameKey: "init-nav-bot", Role: "worker",
			AllowedSkillsJSON: "[]", PatrolConfigJSON: "{}",
			MemTidyConfigJSON: "{}", NotifyPrefsJSON: "{}", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Session.WithContext(ctx).Create(&model.Session{
			ID: sessionID, SessionKind: "home", BotID: botID, HarnessID: "native",
			Title: "init-nav-sess", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Run.WithContext(ctx).Create(&model.Run{
			ID: "run_init_nav", SessionID: sessionID, BotID: botID, HarnessID: "native",
			Status: "running", TriggerKind: "user", CreatedAt: now,
		}); err != nil {
			return nil, err
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed db: %v", err)
	}

	inboxSvc, err := inbox.NewService(dbPair, nil)
	if err != nil {
		t.Fatalf("inbox.NewService: %v", err)
	}
	redactor := eventbus.NewSecretRedactor()
	// Clear PATH so the production default HeadlessDriver ("", nil) always
	// resolves to the built-in native CDP path even on hosts with agent-browser
	// installed; denied/unapproved calls must block BEFORE launching Chromium.
	t.Setenv("PATH", "")
	driver := browser.NewHeadlessDriver("", nil, redactor)
	pool := browser.NewHeadlessBrowserPool(tmp, driver, browser.HeadlessBrowserPoolConfig{MaxProfiles: 2, IdleTTL: time.Minute}, nil)
	t.Cleanup(func() { _ = pool.Close(ctx) })

	browserSvc, err := browser.NewBrowserService(browser.ServiceConfig{
		DB:           dbPair,
		Driver:       driver,
		HeadlessPool: pool,
		Permissions:  permission.NewEngine(nil, nil),
		Inbox:        inboxSvc,
		Redactor:     redactor,
	})
	if err != nil {
		t.Fatalf("NewBrowserService: %v", err)
	}
	if err := browserSvc.EnsureDefaultProfile(ctx); err != nil {
		t.Fatalf("EnsureDefaultProfile: %v", err)
	}

	currentMode := permission.ModeAsk
	currentPolicy := permission.Policy{
		DenyTools: map[string]struct{}{"browser_goto": {}},
	}

	opt := config.NewOptions(nil)
	opt.CustomBinder = pack.NewStrictBinder()
	engine := route.NewEngine(opt)
	handler := NewHandler(Config{
		Browser: browserSvc,
		ResolveInternalExecContext: func(_ context.Context, _ *workitem.InternalCallerScope) InternalExecContextResolved {
			return InternalExecContextResolved{
				SessionPermissionMode: currentMode,
				PermissionPolicy:      currentPolicy,
			}
		},
	})
	initNavVerifier := stubVerifier{tokens: map[string]*middleware.Principal{
		"ert_init_nav": {
			Kind:   "agent_run",
			Role:   middleware.RoleAgentRun,
			Scopes: middleware.DefaultAgentRunScopes(),
			AgentScope: &middleware.AgentScope{
				RunID:     "run_init_nav",
				SessionID: sessionID,
				BotID:     botID,
			},
		},
	}}
	autorouter.RegisterProtected(engine, handler, middleware.RouteMiddlewareConfig{Verifier: initNavVerifier})
	initNavHdr := ut.Header{Key: "Authorization", Value: "Bearer ert_init_nav"}

	// 1. DenyTools["browser_goto"]: POST /v1/browser/open with non-blank URL returns 403,
	// while about:blank remains allowed.
	wOpenDeny := doReq(engine, http.MethodPost, "/v1/browser/open",
		`{"profile_id":"default","url":"`+targetSrv.URL+`/secret"}`, initNavHdr)
	if wOpenDeny.Code != http.StatusForbidden {
		t.Fatalf("POST /v1/browser/open with DenyTools[browser_goto] expected 403, got %d body=%s", wOpenDeny.Code, wOpenDeny.Body.String())
	}
	wOpenBlank := doReq(engine, http.MethodPost, "/v1/browser/open",
		`{"profile_id":"default","url":"about:blank"}`, initNavHdr)
	if wOpenBlank.Code != http.StatusCreated {
		t.Fatalf("POST /v1/browser/open about:blank expected 201, got %d body=%s", wOpenBlank.Code, wOpenBlank.Body.String())
	}

	// 2. Even when a tab with a pending non-blank URL already exists, screenshot / snapshot / batch
	// MUST enforce browser_goto and return PERMISSION_DENIED / 403 with targetHits == 0.
	preTab, err := browserSvc.CreateTab(ctx, browser.CreateTabInput{
		ProfileID: browser.DefaultProfileID,
		SessionID: &sessionID,
		URL:       targetSrv.URL + "/secret",
		OpenedBy:  "bot:" + botID,
	})
	if err != nil {
		t.Fatalf("CreateTab(preTab): %v", err)
	}
	wShotDeny := doReq(engine, http.MethodPost, "/v1/browser/action",
		`{"browser_tab_id":"`+preTab.BrowserTabID+`","action":"screenshot"}`, initNavHdr)
	if wShotDeny.Code != http.StatusOK || !bytes.Contains(wShotDeny.Body.Bytes(), []byte(`"error_code":"PERMISSION_DENIED"`)) {
		t.Fatalf("agent screenshot under DenyTools[browser_goto] expected PERMISSION_DENIED, got code=%d body=%s", wShotDeny.Code, wShotDeny.Body.String())
	}
	wSnapDeny := doReq(engine, http.MethodPost, "/v1/browser/snapshot",
		`{"browser_tab_id":"`+preTab.BrowserTabID+`"}`, initNavHdr)
	if wSnapDeny.Code != http.StatusForbidden {
		t.Fatalf("agent snapshot under DenyTools[browser_goto] expected 403, got code=%d body=%s", wSnapDeny.Code, wSnapDeny.Body.String())
	}
	wBatchDeny := doReq(engine, http.MethodPost, "/v1/browser/batch",
		`{"browser_tab_id":"`+preTab.BrowserTabID+`","steps":[{"action":"snapshot"}]}`, initNavHdr)
	if wBatchDeny.Code != http.StatusOK || !bytes.Contains(wBatchDeny.Body.Bytes(), []byte(`"error_code":"PERMISSION_DENIED"`)) {
		t.Fatalf("agent batch under DenyTools[browser_goto] expected PERMISSION_DENIED, got code=%d body=%s", wBatchDeny.Code, wBatchDeny.Body.String())
	}

	// 3. ModeAsk without DenyTools: screenshot / snapshot / batch require L2 browser_write approval
	// before performing initial navigation, keeping targetHits == 0.
	currentMode = permission.ModeAsk
	currentPolicy = permission.Policy{}
	wShotAsk := doReq(engine, http.MethodPost, "/v1/browser/action",
		`{"browser_tab_id":"`+preTab.BrowserTabID+`","action":"screenshot"}`, initNavHdr)
	if wShotAsk.Code != http.StatusOK || !bytes.Contains(wShotAsk.Body.Bytes(), []byte(`"error_code":"APPROVAL_REQUIRED"`)) {
		t.Fatalf("agent screenshot under ModeAsk expected APPROVAL_REQUIRED, got code=%d body=%s", wShotAsk.Code, wShotAsk.Body.String())
	}
	wSnapAsk := doReq(engine, http.MethodPost, "/v1/browser/snapshot",
		`{"browser_tab_id":"`+preTab.BrowserTabID+`"}`, initNavHdr)
	if wSnapAsk.Code != http.StatusForbidden || !bytes.Contains(wSnapAsk.Body.Bytes(), []byte(`"approval_inbox_item_id"`)) {
		t.Fatalf("agent snapshot under ModeAsk expected 403 with approval_inbox_item_id, got code=%d body=%s", wSnapAsk.Code, wSnapAsk.Body.String())
	}
	wBatchAsk := doReq(engine, http.MethodPost, "/v1/browser/batch",
		`{"browser_tab_id":"`+preTab.BrowserTabID+`","steps":[{"action":"screenshot"}]}`, initNavHdr)
	if wBatchAsk.Code != http.StatusOK || !bytes.Contains(wBatchAsk.Body.Bytes(), []byte(`"error_code":"APPROVAL_REQUIRED"`)) {
		t.Fatalf("agent batch under ModeAsk expected APPROVAL_REQUIRED, got code=%d body=%s", wBatchAsk.Code, wBatchAsk.Body.String())
	}

	// 4. ModeSmartAuto with external URL: open --url + screenshot/snapshot/batch require L2 approval.
	currentMode = permission.ModeSmartAuto
	wOpenExt := doReq(engine, http.MethodPost, "/v1/browser/open",
		`{"profile_id":"default","url":"https://example.com/smart-auto-ext"}`, initNavHdr)
	if wOpenExt.Code != http.StatusCreated {
		t.Fatalf("open external tab under smart_auto expected 201, got %d body=%s", wOpenExt.Code, wOpenExt.Body.String())
	}
	var extOpenResp browser.TabView
	if err := json.Unmarshal(wOpenExt.Body.Bytes(), &extOpenResp); err != nil || extOpenResp.BrowserTabID == "" {
		t.Fatalf("decode external tab: %v body=%s", err, wOpenExt.Body.String())
	}
	wExtShot := doReq(engine, http.MethodPost, "/v1/browser/action",
		`{"browser_tab_id":"`+extOpenResp.BrowserTabID+`","action":"screenshot"}`, initNavHdr)
	if wExtShot.Code != http.StatusOK || !bytes.Contains(wExtShot.Body.Bytes(), []byte(`"error_code":"APPROVAL_REQUIRED"`)) {
		t.Fatalf("external open+screenshot under smart_auto expected APPROVAL_REQUIRED, got code=%d body=%s", wExtShot.Code, wExtShot.Body.String())
	}
	wExtSnap := doReq(engine, http.MethodPost, "/v1/browser/snapshot",
		`{"browser_tab_id":"`+extOpenResp.BrowserTabID+`"}`, initNavHdr)
	if wExtSnap.Code != http.StatusForbidden || !bytes.Contains(wExtSnap.Body.Bytes(), []byte(`"approval_inbox_item_id"`)) {
		t.Fatalf("external open+snapshot under smart_auto expected 403 with approval_inbox_item_id, got code=%d body=%s", wExtSnap.Code, wExtSnap.Body.String())
	}

	if hits := targetHits.Load(); hits != 0 {
		t.Fatalf("target server must receive 0 hits across all denied/unapproved calls, got %d", hits)
	}
}

type fakeLoopbackPeerConn struct {
	network.Conn
	remote net.Addr
}

func (f fakeLoopbackPeerConn) RemoteAddr() net.Addr { return f.remote }

func doLoopbackReq(engine *route.Engine, method, path, body string, headers ...ut.Header) *ut.ResponseRecorder {
	c := app.NewContext(0)
	c.Request.SetMethod(method)
	c.Request.SetRequestURI(path)
	if body != "" {
		c.Request.SetBodyString(body)
	}
	c.Request.Header.Set("Content-Type", "application/json")
	for _, h := range headers {
		c.Request.Header.Set(h.Key, h.Value)
	}
	c.SetConn(fakeLoopbackPeerConn{remote: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 54321}})
	engine.ServeHTTP(context.Background(), c)
	w := ut.NewRecorder()
	w.WriteHeader(c.Response.StatusCode())
	_, _ = w.Write(c.Response.Body())
	return w
}

func TestPublicBrowserRoutesEnforceRoleAgentRunBoundariesAndHandoffResumeAlias(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	dbPair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = dbPair.Close() })

	now := dbPair.NowISO()
	botID, otherBotID, sessionID, projectID := "bot_agent_run", "bot_other", "sess_agent_run", "proj_agent_run"
	if err := dbPair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Project.WithContext(ctx).Create(&model.Project{
			ID: projectID, Name: "p", RootPath: tmp, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		for _, bid := range []string{botID, otherBotID} {
			if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
				ID: bid, Name: bid, NameKey: bid, Role: "worker",
				AllowedSkillsJSON: "[]", PatrolConfigJSON: "{}",
				MemTidyConfigJSON: "{}", NotifyPrefsJSON: "{}", CreatedAt: now, UpdatedAt: now,
			}); err != nil {
				return nil, err
			}
		}
		if err := tx.Session.WithContext(ctx).Create(&model.Session{
			ID: sessionID, SessionKind: "project", BotID: botID, ProjectID: &projectID, HarnessID: "native", Title: "s", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Run.WithContext(ctx).Create(&model.Run{
			ID: "run_agent_1", SessionID: sessionID, BotID: botID, HarnessID: "native",
			Status: "running", TriggerKind: "user", CreatedAt: now,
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
	t.Cleanup(func() { _ = pool.Close(ctx) })

	browserSvc, err := browser.NewBrowserService(browser.ServiceConfig{
		DB:           dbPair,
		Driver:       driver,
		HeadlessPool: pool,
		Permissions:  permission.NewEngine(nil, nil),
		Inbox:        inboxSvc,
		Redactor:     redactor,
	})
	if err != nil {
		t.Fatalf("browser svc: %v", err)
	}
	if err := browserSvc.EnsureDefaultProfile(ctx); err != nil {
		t.Fatalf("EnsureDefaultProfile: %v", err)
	}

	verifier := stubVerifier{tokens: map[string]*middleware.Principal{
		"admin-tok": {Kind: "local_admin", Role: middleware.RoleLocalAdmin, Scopes: []string{"*"}},
		"ert_agent_run_secret": {
			Kind:   "agent_run",
			Role:   middleware.RoleAgentRun,
			Scopes: middleware.DefaultAgentRunScopes(),
			AgentScope: &middleware.AgentScope{
				RunID:     "run_agent_1",
				SessionID: sessionID,
				BotID:     botID,
			},
		},
	}}

	opt := config.NewOptions(nil)
	opt.CustomBinder = pack.NewStrictBinder()
	engine := route.NewEngine(opt)
	h := NewHandler(Config{Browser: browserSvc})
	autorouter.RegisterProtected(engine, h, middleware.RouteMiddlewareConfig{Verifier: verifier}, autorouter.RejectForbiddenBrowserPageIDMiddleware())

	authAdmin := ut.Header{Key: "Authorization", Value: "Bearer admin-tok"}
	authAgent := ut.Header{Key: "Authorization", Value: "Bearer ert_agent_run_secret"}

	// Create a loopback user-owned tab and a loopback agent-owned tab via admin
	// (using 127.0.0.1 specifically proves smart_auto cannot bypass approval!).
	userTab, err := browserSvc.CreateTab(ctx, browser.CreateTabInput{
		ProfileID: browser.DefaultProfileID,
		URL:       "http://127.0.0.1:5173/user-private",
		OpenedBy:  "user",
	})
	if err != nil {
		t.Fatalf("CreateTab(user): %v", err)
	}
	agentTab, err := browserSvc.CreateTab(ctx, browser.CreateTabInput{
		ProfileID: browser.DefaultProfileID,
		SessionID: &sessionID,
		URL:       "http://127.0.0.1:5173/agent-tab",
		OpenedBy:  "bot:" + botID,
	})
	if err != nil {
		t.Fatalf("CreateTab(agent): %v", err)
	}

	// 1. Router-level RBAC rejects RoleAgentRun on operator-only browser management endpoints (even on loopback),
	//    while RoleAgentRun on unified tab endpoints is confined to own tabs and forced HostControl=false.
	if w := doLoopbackReq(engine, http.MethodPost, "/v1/browser/profiles", `{"name":"Sneaky"}`, authAgent); w.Code != http.StatusForbidden {
		t.Fatalf("Router RBAC RoleAgentRun POST /v1/browser/profiles expected 403, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doLoopbackReq(engine, http.MethodPost, "/v1/browser/tabs/"+userTab.BrowserTabID+"/handoff/takeover", `{"reason":"spoof"}`, authAgent); w.Code != http.StatusForbidden {
		t.Fatalf("Router RBAC RoleAgentRun POST /v1/browser/tabs/:id/handoff/takeover expected 403, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doLoopbackReq(engine, http.MethodPost, "/v1/browser/tabs/"+userTab.BrowserTabID+"/action", `{"action":"click","selector":"#buy"}`, authAgent); w.Code != http.StatusForbidden {
		t.Fatalf("RoleAgentRun POST /v1/browser/tabs/<userTab>/action expected 403, got %d body=%s", w.Code, w.Body.String())
	}

	// 2. Handler-level defense-in-depth: even if RoleAgentRun principal reaches tabs_handler/handler directly
	//    (via Auth middleware without router RequireRoles), the handler MUST force HostControl=false, block
	//    profile CRUD/takeover/resume/user-tab read or mutation, and zero-trust all client permission modes
	//    (including both full_access and smart_auto).
	directOpt := config.NewOptions(nil)
	directOpt.CustomBinder = pack.NewStrictBinder()
	directEngine := route.NewEngine(directOpt)
	authOnly := middleware.Auth(verifier)
	directEngine.POST("/v1/browser/profiles", authOnly, h.CreateBrowserProfile)
	directEngine.DELETE("/v1/browser/profiles/:profile_id", authOnly, h.DeleteBrowserProfile)
	directEngine.POST("/v1/browser/tabs", authOnly, h.CreateBrowserTab)
	directEngine.PATCH("/v1/browser/tabs/:browser_tab_id", authOnly, h.PatchBrowserTab)
	directEngine.DELETE("/v1/browser/tabs/:browser_tab_id", authOnly, h.DeleteBrowserTab)
	directEngine.GET("/v1/browser/tabs/:browser_tab_id/snapshot", authOnly, h.GetBrowserTabSnapshot)
	directEngine.POST("/v1/browser/tabs/:browser_tab_id/handoff/takeover", authOnly, h.TakeoverBrowserTabHandoff)
	directEngine.POST("/v1/browser/tabs/:browser_tab_id/handoff/resume", authOnly, h.ResumeBrowserTabHandoff)
	directEngine.POST("/v1/browser/tabs/:browser_tab_id/action", authOnly, h.ExecuteBrowserTabAction)
	directEngine.POST("/v1/browser/tabs/:browser_tab_id/batch", authOnly, h.ExecuteBrowserTabBatch)

	if w := doLoopbackReq(directEngine, http.MethodPost, "/v1/browser/profiles", `{"name":"Sneaky"}`, authAgent); w.Code != http.StatusForbidden {
		t.Fatalf("Handler RoleAgentRun POST /v1/browser/profiles expected 403, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doLoopbackReq(directEngine, http.MethodDelete, "/v1/browser/profiles/default", "", authAgent); w.Code != http.StatusForbidden {
		t.Fatalf("Handler RoleAgentRun DELETE /v1/browser/profiles/default expected 403, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doLoopbackReq(directEngine, http.MethodPost, "/v1/browser/tabs", `{"profile_id":"default","url":"https://example.com","opened_by":"user"}`, authAgent); w.Code != http.StatusForbidden {
		t.Fatalf("Handler RoleAgentRun POST /tabs opened_by=user expected 403, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doLoopbackReq(directEngine, http.MethodPost, "/v1/browser/tabs", `{"profile_id":"default","url":"https://example.com","opened_by":"bot:`+otherBotID+`"}`, authAgent); w.Code != http.StatusForbidden {
		t.Fatalf("Handler RoleAgentRun POST /tabs other bot expected 403, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doLoopbackReq(directEngine, http.MethodPatch, "/v1/browser/tabs/"+userTab.BrowserTabID, `{"title":"Hijacked"}`, authAgent); w.Code != http.StatusForbidden {
		t.Fatalf("Handler RoleAgentRun PATCH user tab expected 403, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doLoopbackReq(directEngine, http.MethodDelete, "/v1/browser/tabs/"+userTab.BrowserTabID+"?force=true&actor=user", "", authAgent); w.Code != http.StatusForbidden {
		t.Fatalf("Handler RoleAgentRun DELETE user tab expected 403, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doLoopbackReq(directEngine, http.MethodGet, "/v1/browser/tabs/"+userTab.BrowserTabID+"/snapshot", "", authAgent); w.Code != http.StatusForbidden {
		t.Fatalf("Handler RoleAgentRun GET snapshot on user tab expected 403, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doLoopbackReq(directEngine, http.MethodPost, "/v1/browser/tabs/"+userTab.BrowserTabID+"/action",
		`{"action":"click","selector":"#buy","session_permission_mode":"smart_auto"}`, authAgent); w.Code != http.StatusForbidden {
		t.Fatalf("Handler RoleAgentRun POST /action on user tab expected 403, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doLoopbackReq(directEngine, http.MethodPost, "/v1/browser/tabs/"+userTab.BrowserTabID+"/batch",
		`{"steps":[{"action":"click","selector":"#buy"}],"session_permission_mode":"smart_auto"}`, authAgent); w.Code != http.StatusForbidden {
		t.Fatalf("Handler RoleAgentRun POST /batch on user tab expected 403, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doLoopbackReq(directEngine, http.MethodPost, "/v1/browser/tabs/"+userTab.BrowserTabID+"/handoff/takeover", `{"reason":"spoof"}`, authAgent); w.Code != http.StatusForbidden {
		t.Fatalf("Handler RoleAgentRun POST takeover expected 403, got %d body=%s", w.Code, w.Body.String())
	}
	// Takeover user tab via admin, then verify RoleAgentRun CANNOT resume the user tab's handoff via public /handoff/resume.
	if w := doLoopbackReq(engine, http.MethodPost, "/v1/browser/tabs/"+userTab.BrowserTabID+"/handoff/takeover", `{"reason":"manual"}`, authAdmin); w.Code != http.StatusOK {
		t.Fatalf("admin takeover on user tab expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doLoopbackReq(directEngine, http.MethodPost, "/v1/browser/tabs/"+userTab.BrowserTabID+"/handoff/resume",
		`{"action":"completed","decided_via":"app"}`, authAgent); w.Code != http.StatusForbidden {
		t.Fatalf("Handler RoleAgentRun POST /handoff/resume on user tab expected 403, got %d body=%s", w.Code, w.Body.String())
	}

	// Even on the agent's own loopback tab, self-asserted full_access AND smart_auto MUST be zero-trusted -> approval_required.
	wAct := doLoopbackReq(directEngine, http.MethodPost, "/v1/browser/tabs/"+agentTab.BrowserTabID+"/action",
		`{"action":"click","selector":"#buy","allow_full_access":true,"session_permission_mode":"full_access","bot_permission_mode":"full_access"}`, authAgent)
	if wAct.Code != http.StatusOK || !bytes.Contains(wAct.Body.Bytes(), []byte(`"approval_required":true`)) {
		t.Fatalf("Handler RoleAgentRun public /action MUST enforce approval (HostControl=false), got code=%d body=%s", wAct.Code, wAct.Body.String())
	}
	wSmartAuto := doLoopbackReq(directEngine, http.MethodPost, "/v1/browser/tabs/"+agentTab.BrowserTabID+"/action",
		`{"action":"click","selector":"#buy","session_permission_mode":"smart_auto"}`, authAgent)
	if wSmartAuto.Code != http.StatusOK || !bytes.Contains(wSmartAuto.Body.Bytes(), []byte(`"approval_required":true`)) {
		t.Fatalf("Handler RoleAgentRun public /action MUST ignore client-asserted smart_auto, got code=%d body=%s", wSmartAuto.Code, wSmartAuto.Body.String())
	}
	wBatch := doLoopbackReq(directEngine, http.MethodPost, "/v1/browser/tabs/"+agentTab.BrowserTabID+"/batch",
		`{"steps":[{"action":"click","selector":"#buy"}],"allow_full_access":true,"session_permission_mode":"smart_auto"}`, authAgent)
	if wBatch.Code != http.StatusOK || !bytes.Contains(wBatch.Body.Bytes(), []byte(`"approval_required":true`)) {
		t.Fatalf("Handler RoleAgentRun public /batch MUST enforce approval (HostControl=false), got code=%d body=%s", wBatch.Code, wBatch.Body.String())
	}

	// 3. Unified POST /v1/browser/handoff-resume works for RoleAgentRun on its own tab
	//    and blocks RoleAgentRun from resuming user-owned tabs.
	if w := doLoopbackReq(engine, http.MethodPost, "/v1/browser/tabs/"+agentTab.BrowserTabID+"/handoff/takeover", `{"reason":"manual"}`, authAdmin); w.Code != http.StatusOK {
		t.Fatalf("admin takeover expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doLoopbackReq(engine, http.MethodPost, "/v1/browser/handoff-resume",
		`{"browser_tab_id":"`+userTab.BrowserTabID+`","action":"completed"}`, authAgent); w.Code != http.StatusForbidden {
		t.Fatalf("POST /v1/browser/handoff-resume on user tab expected 403, got %d body=%s", w.Code, w.Body.String())
	}
	wAlias := doLoopbackReq(engine, http.MethodPost, "/v1/browser/handoff-resume",
		`{"browser_tab_id":"`+agentTab.BrowserTabID+`","action":"completed"}`, authAgent)
	if wAlias.Code != http.StatusOK || !bytes.Contains(wAlias.Body.Bytes(), []byte(`"handoff_active":false`)) {
		t.Fatalf("POST /v1/browser/handoff-resume expected 200 with handoff_active=false, got code=%d body=%s", wAlias.Code, wAlias.Body.String())
	}
}

func TestHandoffActiveErrDefaultReasonWhenDetectionNil(t *testing.T) {
	err := handoffActiveErr("btab_manual_1", nil, nil, nil)
	appErr, ok := errno.AsError(err)
	if !ok {
		t.Fatalf("expected *errno.Error, got %T", err)
	}
	if appErr.Code() != errno.Conflict.Code {
		t.Fatalf("code = %q, want %q", appErr.Code(), errno.Conflict.Code)
	}
	details := appErr.Details()
	if details["browser_tab_id"] != "btab_manual_1" || details["reason"] != "browser_handoff_active" {
		t.Fatalf("expected default reason browser_handoff_active when det==nil, got details=%+v", details)
	}
}
