package automation_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/network"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	autohandler "github.com/LunaY77/ello/server/biz/handler/automation"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	autorouter "github.com/LunaY77/ello/server/biz/router/automation"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type stubDefaultTabRunner struct{}

func (r *stubDefaultTabRunner) Run(_ context.Context, _ []string, _ []byte, _ time.Duration) (browser.SubprocessResult, error) {
	return browser.SubprocessResult{
		ExitCode: 0,
		Stdout:   `{"ok":true,"output":"iVBORw0KGgo=","snapshot":"button \"OK\" [ref=e1]"}`,
	}, nil
}

func (r *stubDefaultTabRunner) Close(_ context.Context) error { return nil }

type defaultTabLoopbackConn struct {
	network.Conn
	remote net.Addr
}

func (c defaultTabLoopbackConn) RemoteAddr() net.Addr { return c.remote }

type defaultTabVerifier struct {
	scope *middleware.AgentScope
}

func (v defaultTabVerifier) VerifyBearerToken(_ context.Context, rawToken, _ string) (*middleware.Principal, error) {
	if rawToken != "ert_br_def_1" {
		return nil, errno.AuthUnauthenticated
	}
	return &middleware.Principal{
		Kind:       "agent_run",
		Role:       middleware.RoleAgentRun,
		Scopes:     middleware.DefaultAgentRunScopes(),
		AgentScope: v.scope,
	}, nil
}

func (v defaultTabVerifier) VerifyStreamTicket(_ context.Context, _, _ string) (*middleware.Principal, error) {
	return nil, errno.AuthUnauthenticated
}

func TestAgentBrowserSnapshotAndScreenshotDefaultToLatestSessionTab(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	now := db.NowISO()
	if err := db.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID:                    "bot_br_def_1",
		Name:                  "BrowserDefaultBot",
		NameKey:               "browserdefaultbot",
		Role:                  "Tester",
		DefaultHarnessID:      "native",
		DefaultEffort:         "medium",
		DefaultPermissionMode: "full_access",
		ComputerTarget:        "local",
		WhoCanAsk:             "owner_only",
		Enabled:               1,
		Revision:              1,
		CreatedAt:             now,
		UpdatedAt:             now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID:          "sess_br_def_1",
		SessionKind: "home",
		BotID:       "bot_br_def_1",
		HarnessID:   "native",
		Title:       "Browser Default Session",
		Revision:    1,
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	driver := browser.NewHeadlessDriver("/usr/bin/fake-agent-browser", &stubDefaultTabRunner{}, nil)
	pool := browser.NewHeadlessBrowserPool(tmp, driver, browser.HeadlessBrowserPoolConfig{}, nil)
	svc, err := browser.NewBrowserService(browser.ServiceConfig{
		DB:           db,
		Driver:       driver,
		HeadlessPool: pool,
	})
	if err != nil {
		t.Fatalf("NewBrowserService: %v", err)
	}
	if err := svc.EnsureDefaultProfile(ctx); err != nil {
		t.Fatalf("EnsureDefaultProfile: %v", err)
	}

	h := autohandler.NewHandler(autohandler.Config{
		Browser: svc,
		ResolveInternalExecContext: func(_ context.Context, _ *workitem.InternalCallerScope) autohandler.InternalExecContextResolved {
			return autohandler.InternalExecContextResolved{
				SessionPermissionMode: permission.ModeFullAccess,
				PermissionPolicy:      permission.Policy{AllowFullAccess: true},
			}
		},
	})
	srv := server.New(server.WithCustomBinder(pack.NewStrictBinder()))
	autorouter.RegisterProtected(srv.Engine, h, middleware.RouteMiddlewareConfig{
		Verifier: defaultTabVerifier{
			scope: &middleware.AgentScope{
				RunID:     "run_br_def_1",
				SessionID: "sess_br_def_1",
				BotID:     "bot_br_def_1",
			},
		},
	})

	postAgent := func(path, body string) *ut.ResponseRecorder {
		c := app.NewContext(0)
		c.Request.SetMethod(http.MethodPost)
		c.Request.SetRequestURI(path)
		if body != "" {
			c.Request.SetBodyString(body)
		}
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("Authorization", "Bearer ert_br_def_1")
		c.SetConn(defaultTabLoopbackConn{remote: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 54321}})
		srv.ServeHTTP(context.Background(), c)
		w := ut.NewRecorder()
		w.WriteHeader(c.Response.StatusCode())
		_, _ = w.Write(c.Response.Body())
		return w
	}

	// 1. Omitting browser_tab_id when session has no open tabs -> 400 common.invalid_request + ello browser open hint.
	recNoTab := postAgent("/v1/browser/snapshot", `{}`)
	if recNoTab.Code != http.StatusBadRequest ||
		!strings.Contains(recNoTab.Body.String(), "common.invalid_request") ||
		!strings.Contains(recNoTab.Body.String(), "ello browser open --url") {
		t.Fatalf("snapshot without open tab = (%d, %s), want 400 common.invalid_request with open hint", recNoTab.Code, recNoTab.Body.String())
	}

	recNoTabShot := postAgent("/v1/browser/action", `{"action":"screenshot"}`)
	if recNoTabShot.Code != http.StatusBadRequest ||
		!strings.Contains(recNoTabShot.Body.String(), "common.invalid_request") ||
		!strings.Contains(recNoTabShot.Body.String(), "ello browser open --url") {
		t.Fatalf("screenshot without open tab = (%d, %s), want 400 common.invalid_request with open hint", recNoTabShot.Code, recNoTabShot.Body.String())
	}

	// 2. Open file:// without workspace roots -> 403 PATH_ACCESS_DENIED with 127.0.0.1 HTTP server alternative.
	recFile := postAgent("/v1/browser/open", `{"url":"file:///tmp/demo.html"}`)
	if recFile.Code != http.StatusForbidden ||
		!strings.Contains(recFile.Body.String(), "127.0.0.1") ||
		!strings.Contains(recFile.Body.String(), "http.server") {
		t.Fatalf("open file:// without roots = (%d, %s), want 403 with 127.0.0.1 HTTP alternative", recFile.Code, recFile.Body.String())
	}

	// 3. Open two tabs in this session; snapshot and screenshot without browser_tab_id auto-select the most recent tab.
	recOpen1 := postAgent("/v1/browser/open", `{"url":"http://127.0.0.1:18080/first"}`)
	if recOpen1.Code != http.StatusCreated {
		t.Fatalf("open tab 1 = %d %s", recOpen1.Code, recOpen1.Body.String())
	}
	var open1 browser.TabView
	_ = json.Unmarshal(recOpen1.Body.Bytes(), &open1)

	recOpen2 := postAgent("/v1/browser/open", `{"url":"http://127.0.0.1:18080/second"}`)
	if recOpen2.Code != http.StatusCreated {
		t.Fatalf("open tab 2 = %d %s", recOpen2.Code, recOpen2.Body.String())
	}
	var open2 browser.TabView
	_ = json.Unmarshal(recOpen2.Body.Bytes(), &open2)

	// Force deterministic past timestamps so tab 2 is strictly most recently active
	// and subsequent touchTabActivity updates (using real UTC clock) remain strictly newer.
	if err := db.WriterDB.Exec("UPDATE browser_tabs SET last_active_at = ? WHERE id = ?", "2025-01-01T11:00:01Z", open1.BrowserTabID).Error; err != nil {
		t.Fatalf("update tab1 ts: %v", err)
	}
	if err := db.WriterDB.Exec("UPDATE browser_tabs SET last_active_at = ? WHERE id = ?", "2025-01-01T11:00:02Z", open2.BrowserTabID).Error; err != nil {
		t.Fatalf("update tab2 ts: %v", err)
	}

	recSnap := postAgent("/v1/browser/snapshot", `{}`)
	if recSnap.Code != http.StatusOK {
		t.Fatalf("default snapshot = %d %s", recSnap.Code, recSnap.Body.String())
	}
	var snapResp browser.SnapshotResult
	if err := json.Unmarshal(recSnap.Body.Bytes(), &snapResp); err != nil || snapResp.BrowserTabID != open2.BrowserTabID {
		t.Fatalf("default snapshot hit %q, want %q (body=%s)", snapResp.BrowserTabID, open2.BrowserTabID, recSnap.Body.String())
	}

	recShot := postAgent("/v1/browser/action", `{"action":"screenshot"}`)
	if recShot.Code != http.StatusOK {
		t.Fatalf("default screenshot = %d %s", recShot.Code, recShot.Body.String())
	}
	var shotResp browser.ActionResult
	if err := json.Unmarshal(recShot.Body.Bytes(), &shotResp); err != nil || !shotResp.OK || shotResp.BrowserTabID != open2.BrowserTabID {
		t.Fatalf("default screenshot hit %q, want %q (body=%s)", shotResp.BrowserTabID, open2.BrowserTabID, recShot.Body.String())
	}
}
