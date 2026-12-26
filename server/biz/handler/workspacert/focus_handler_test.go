package workspacert_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	wsrthandler "github.com/LunaY77/ello/server/biz/handler/workspacert"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	wsrtrouter "github.com/LunaY77/ello/server/biz/router/workspacert"
	wswb "github.com/LunaY77/ello/server/biz/service/workspacert/workbench"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type stubFocusVerifier struct {
	principals map[string]*middleware.Principal
}

func (v *stubFocusVerifier) VerifyBearerToken(_ context.Context, rawToken, _ string) (*middleware.Principal, error) {
	if p, ok := v.principals[rawToken]; ok {
		return p, nil
	}
	return nil, errno.AuthUnauthenticated
}

func (v *stubFocusVerifier) VerifyStreamTicket(_ context.Context, _, _ string) (*middleware.Principal, error) {
	return nil, errno.AuthUnauthenticated
}

type fakeFocusPeerConn struct {
	network.Conn
	remote net.Addr
}

func (f fakeFocusPeerConn) RemoteAddr() net.Addr { return f.remote }

func TestFocusWorkbenchHandlerPeerLocalityAndRoleEnforcement(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "focus-http.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	if err := db.WriterDB.Create(&model.Bot{
		ID: "bot_1", Name: "Dev", NameKey: "dev", Role: "Dev",
		Enabled: 1, DefaultHarnessID: "native", DefaultEffort: "medium", DefaultPermissionMode: "accept_edits",
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := db.WriterDB.Create(&model.Session{
		ID: "sess_1", SessionKind: "home", BotID: "bot_1", HarnessID: "native", Title: "Home",
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if err := db.WriterDB.Create(&model.WorkItem{
		ID: "witem_1", OwnerBotID: "bot_1", Title: "Task 1", Status: "planned", Priority: "p2", Revision: 1,
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed work item: %v", err)
	}

	wbSvc := wswb.NewService(wswb.ServiceConfig{
		DB:       db,
		ElloHome: filepath.Join(tmp, "ello-home"),
	})
	handler := wsrthandler.NewHandler(nil, nil, nil, nil, nil, wbSvc)

	verifier := &stubFocusVerifier{
		principals: map[string]*middleware.Principal{
			"tok_admin": {
				Kind:   "local_admin",
				Role:   middleware.RoleLocalAdmin,
				Scopes: []string{middleware.ScopeAll},
			},
			"tok_ui": {
				Kind:     "device",
				DeviceID: "dev_lan_ui",
				Role:     middleware.RoleUIClient,
				Scopes:   []string{middleware.ScopeAPIRead, middleware.ScopeAPIWrite},
			},
			"ert_agent": {
				Kind:   "agent_run",
				Role:   middleware.RoleAgentRun,
				Scopes: middleware.DefaultAgentRunScopes(),
				AgentScope: &middleware.AgentScope{
					RunID:     "run_1",
					BotID:     "bot_1",
					SessionID: "sess_1",
				},
			},
		},
	}

	h := server.New(server.WithCustomBinder(pack.NewStrictBinder()))
	wsrtrouter.RegisterProtected(h, handler, middleware.RouteMiddlewareConfig{Verifier: verifier})

	callFocus := func(peer net.Addr, token string) (int, map[string]any) {
		body := []byte(`{"target_type":"work_item","target_id":"witem_1","focus":true}`)
		c := app.NewContext(0)
		c.Request.SetMethod(http.MethodPost)
		c.Request.SetRequestURI("/v1/workbench/focus")
		c.Request.SetBody(body)
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("Authorization", "Bearer "+token)
		c.SetConn(fakeFocusPeerConn{remote: peer})
		h.ServeHTTP(ctx, c)
		var out map[string]any
		_ = json.Unmarshal(c.Response.Body(), &out)
		return c.Response.StatusCode(), out
	}

	loopbackAddr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 54321}
	unixAddr := &net.UnixAddr{Name: "/tmp/ello.sock", Net: "unix"}
	lanAddr := &net.TCPAddr{IP: net.ParseIP("192.168.1.50"), Port: 54321}

	// 1. Loopback and UDS local_admin may set focus=true.
	for name, peer := range map[string]net.Addr{"loopback": loopbackAddr, "uds": unixAddr} {
		code, res := callFocus(peer, "tok_admin")
		if code != http.StatusOK || res["focus"] != true || res["ack_status"] != "no_gui_connected" {
			t.Fatalf("%s local_admin focus = (%d, %+v)", name, code, res)
		}
	}

	// 2. Non-loopback local_admin is downgraded to focus=false.
	code, res := callFocus(lanAddr, "tok_admin")
	if code != http.StatusOK || res["focus"] != false {
		t.Fatalf("LAN local_admin must have focus=false, got (%d, %+v)", code, res)
	}

	// 3. ui_client (even on loopback or LAN) is downgraded to focus=false.
	code, res = callFocus(loopbackAddr, "tok_ui")
	if code != http.StatusOK || res["focus"] != false {
		t.Fatalf("ui_client must have focus=false, got (%d, %+v)", code, res)
	}

	// 4. Loopback agent_run (ert_) is authorized via workbench:focus and forced to focus=false.
	code, res = callFocus(loopbackAddr, "ert_agent")
	if code != http.StatusOK || res["focus"] != false {
		t.Fatalf("agent_run focus = (%d, %+v)", code, res)
	}
}
