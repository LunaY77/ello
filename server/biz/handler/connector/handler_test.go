package connector_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/config"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	handler "github.com/LunaY77/ello/server/biz/handler/connector"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	connrouter "github.com/LunaY77/ello/server/biz/router/connector"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/biz/service/connector/feishu"
	"github.com/LunaY77/ello/server/biz/service/connector/github"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

var (
	_ connrouter.ServiceHandler         = (*handler.Handler)(nil)
	_ connrouter.InternalServiceHandler = (*handler.Handler)(nil)
)

type testVerifier struct{}

func (testVerifier) VerifyBearerToken(_ context.Context, rawToken, _ string) (*middleware.Principal, error) {
	switch rawToken {
	case "admin-token":
		return middleware.LocalAdminPrincipal(), nil
	case "ui-token":
		return &middleware.Principal{Kind: "device", DeviceID: "dev_ui", Role: middleware.RoleUIClient, Scopes: []string{"*"}}, nil
	case "node-token":
		return &middleware.Principal{Kind: "device", DeviceID: "dev_node", Role: middleware.RoleExecutionNode, Scopes: []string{"host_bridge"}}, nil
	default:
		return nil, errno.Unauthorized
	}
}

func (testVerifier) VerifyStreamTicket(_ context.Context, _, _ string) (*middleware.Principal, error) {
	return nil, errno.Unauthorized
}

type testCmdRunner struct{}

func (testCmdRunner) Run(_ context.Context, argv []string, _ []string, _ time.Duration) (github.CommandResult, error) {
	if len(argv) >= 3 && argv[1] == "auth" && argv[2] == "status" {
		return github.CommandResult{
			ExitCode: 0,
			Stdout:   "github.com\n  ✓ Logged in to github.com account LunaY77 (keyring)\n  - Active account: true\n  - Token scopes: 'repo', 'read:org'\n",
		}, nil
	}
	if len(argv) >= 3 && argv[1] == "auth" && argv[2] == "token" {
		return github.CommandResult{ExitCode: 0, Stdout: "gho_handler_token_999\n"}, nil
	}
	return github.CommandResult{ExitCode: 1}, nil
}

type rtFunc func(req *http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func httpJSON(status int, body string, headers ...[2]string) *http.Response {
	h := http.Header{"Content-Type": []string{"application/json"}}
	for _, kv := range headers {
		h.Set(kv[0], kv[1])
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(bytes.NewBufferString(body))}
}

type fakeSocketRunner struct{}

func (fakeSocketRunner) Run(ctx context.Context, params feishu.SocketParams) error {
	if params.OnReady != nil {
		params.OnReady()
	}
	<-ctx.Done()
	return nil
}

type fakeFeishuAPI struct{}

func (fakeFeishuAPI) IsConfigured() bool { return true }
func (fakeFeishuAPI) Probe(_ context.Context) core.AdapterProbeResult {
	d := "ok"
	return core.AdapterProbeResult{OK: true, Kind: feishu.KindFeishu, Detail: &d, Capabilities: []string{"dm"}}
}

func (fakeFeishuAPI) SendMessage(_ context.Context, _ string, _ core.OutboundPayload) (core.DeliveryReceipt, error) {
	id := "om_1"
	return core.DeliveryReceipt{ExternalMessageID: &id}, nil
}
func (fakeFeishuAPI) AddReaction(_ context.Context, _, _ string) error { return nil }
func (fakeFeishuAPI) Close() error                                     { return nil }

func setupTestEngine(t *testing.T) (*route.Engine, *dal.DBPair, *core.Manager, *[]*model.ChangeEvent, *sync.Mutex) {
	t.Helper()
	db, err := dal.Open(context.Background(), dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	var outboxMu sync.Mutex
	var events []*model.ChangeEvent
	db.SetOnCommittedChange(func(ev *model.ChangeEvent) {
		outboxMu.Lock()
		events = append(events, ev)
		outboxMu.Unlock()
	})

	httpClient := &http.Client{
		Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/rate_limit":
				return httpJSON(200, `{"resources":{"core":{"limit":5000,"remaining":4995,"used":5,"reset":1900000000}}}`), nil
			case "/repos/LunaY77/ello/pulls/221":
				if req.Header.Get("If-None-Match") == `"etag-h-221"` {
					return &http.Response{StatusCode: 304, Header: http.Header{"ETag": []string{`"etag-h-221"`}}, Body: io.NopCloser(bytes.NewReader(nil))}, nil
				}
				return httpJSON(200, `{"number":221,"title":"Route Test","html_url":"https://github.com/LunaY77/ello/pull/221","state":"open","mergeable":true,"head":{"sha":"sha111"},"base":{"ref":"dev"}}`, [2]string{"ETag", `"etag-h-221"`}), nil
			case "/repos/LunaY77/ello/commits/sha111/check-runs":
				if req.Header.Get("If-None-Match") == `"etag-chk-221"` {
					return &http.Response{StatusCode: 304, Header: http.Header{"ETag": []string{`"etag-chk-221"`}}, Body: io.NopCloser(bytes.NewReader(nil))}, nil
				}
				return httpJSON(200, `{"check_runs":[{"status":"completed","conclusion":"success"}]}`, [2]string{"ETag", `"etag-chk-221"`}), nil
			case "/repos/LunaY77/ello/pulls/221/reviews":
				if req.Header.Get("If-None-Match") == `"etag-rev-221"` {
					return &http.Response{StatusCode: 304, Header: http.Header{"ETag": []string{`"etag-rev-221"`}}, Body: io.NopCloser(bytes.NewReader(nil))}, nil
				}
				return httpJSON(200, `[]`, [2]string{"ETag", `"etag-rev-221"`}), nil
			default:
				return httpJSON(404, `{}`), nil
			}
		}),
	}

	authSvc := github.NewGhAuthService(testCmdRunner{}, httpClient, db.Now)
	ghClient := github.NewGitHubHTTPClient(httpClient, github.NewGitHubRateLimitTracker(50, db.Now), nil)
	ghSvc := github.NewGitHubService(db, authSvc, ghClient, nil)

	reg := core.NewAdapterRegistry()
	_ = feishu.RegisterFeishuAdapter(reg, &feishu.AdapterFactory{
		APIFactory: func(_, _, _ string) feishu.API { return fakeFeishuAPI{} },
		Runner:     fakeSocketRunner{},
	}, false)
	_ = github.RegisterGitHubAdapter(reg, &github.AdapterFactory{GitHubService: ghSvc}, false)

	mgr, err := core.NewManager(db, reg, core.WithMasterKey([]byte("handler-e2e-key")))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })

	opts := config.NewOptions(nil)
	opts.CustomBinder = pack.NewStrictBinder()
	engine := route.NewEngine(opts)

	secretReg := eventbus.NewInMemorySecretRegistry(64, eventbus.DefaultMinSecretLength)
	secretReg.Register("handler-leaked-secret-999")
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(secretReg))

	h := handler.NewHandler(handler.Config{
		Manager:  mgr,
		GitHub:   ghSvc,
		Redactor: redactor,
	})
	connrouter.RegisterProtected(engine, h, middleware.RouteMiddlewareConfig{
		Verifier: testVerifier{},
	})

	// Mount internal routes with a test middleware that resolves scope from test headers.
	connrouter.RegisterInternal(engine, h, func(ctx context.Context, c *app.RequestContext) {
		if c.Request.Header.Peek("X-Test-Empty-Bot") != nil {
			handler.SetCallerScope(c, &core.CallerScope{RunID: "run_empty", BotID: "   "})
		} else if raw := strings.TrimSpace(string(c.Request.Header.Peek("X-Test-Bot"))); raw != "" {
			handler.SetCallerScope(c, &core.CallerScope{
				RunID:     "run_test_1",
				SessionID: strings.TrimSpace(string(c.Request.Header.Peek("X-Test-Session"))),
				BotID:     raw,
			})
		}
		c.Next(ctx)
	})
	return engine, db, mgr, &events, &outboxMu
}

func seedBot(t *testing.T, db *dal.DBPair, name string) string {
	t.Helper()
	id := constants.MustNewPrefixedID(constants.PrefixBot)
	now := db.NowISO()
	if err := db.WriteTx(context.Background(), func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Bot.WithContext(context.Background()).Create(&model.Bot{
			ID: id, Name: name, NameKey: strings.ToLower(name), Enabled: 1,
			DefaultHarnessID: "native", WhoCanAsk: "any_connector_peer", CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seedBot: %v", err)
	}
	return id
}

func seedSession(t *testing.T, db *dal.DBPair, botID string) string {
	t.Helper()
	id := constants.MustNewPrefixedID(constants.PrefixSession)
	now := db.NowISO()
	if err := db.WriteTx(context.Background(), func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Session.WithContext(context.Background()).Create(&model.Session{
			ID: id, SessionKind: "home", BotID: botID, HarnessID: "native",
			Title: "Test Home", Revision: 1, CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seedSession: %v", err)
	}
	return id
}

func doReq(engine *route.Engine, method, path, body string, headers ...ut.Header) *ut.ResponseRecorder {
	var bodyArg *ut.Body
	if body != "" {
		bodyArg = &ut.Body{Body: bytes.NewBufferString(body), Len: len(body)}
	}
	return ut.PerformRequest(engine, method, path, bodyArg, headers...)
}

func authHdr(token string) ut.Header {
	return ut.Header{Key: "Authorization", Value: "Bearer " + token}
}

func jsonHdr() ut.Header {
	return ut.Header{Key: "Content-Type", Value: "application/json"}
}

func TestAll18PublicRoutesRBACStrictBindingAndWebhook(t *testing.T) {
	engine, db, _, events, outboxMu := setupTestEngine(t)
	botID := seedBot(t, db, "route-bot")

	// 1. RBAC: unauthenticated -> 401, execution_node -> 403, ui_client -> 200.
	if w := doReq(engine, "GET", "/v1/connectors", ""); w.Code != 401 {
		t.Fatalf("unauth GET /v1/connectors = %d, want 401", w.Code)
	}
	if w := doReq(engine, "GET", "/v1/connectors", "", authHdr("node-token")); w.Code != 403 {
		t.Fatalf("execution_node GET /v1/connectors = %d, want 403", w.Code)
	}
	if w := doReq(engine, "GET", "/v1/connectors", "", authHdr("ui-token")); w.Code != 200 {
		t.Fatalf("ui_client GET /v1/connectors = %d, want 200", w.Code)
	}

	// 2. Strict binder: case-variant key & non-nullable null rejected with 422.
	if w := doReq(engine, "POST", "/v1/connectors", `{"Kind":"feishu","name":"bad"}`, authHdr("admin-token"), jsonHdr()); w.Code != 422 {
		t.Fatalf("case-variant key POST = %d, want 422 (%s)", w.Code, w.Body.String())
	}
	if w := doReq(engine, "POST", "/v1/connectors", `{"kind":null,"name":"bad"}`, authHdr("admin-token"), jsonHdr()); w.Code != 422 {
		t.Fatalf("null kind POST = %d, want 422 (%s)", w.Code, w.Body.String())
	}

	// 3. Create Feishu connector with secret -> zero plaintext leak in response.
	const feishuSecret = "feishu-plain-secret-007"
	createBody := `{"kind":"feishu","name":"Feishu Main","transport_mode":"websocket","endpoint":"https://open.feishu.cn","app_id":"cli_007","app_secret":"` + feishuSecret + `","default_bot_id":"` + botID + `"}`
	wCreate := doReq(engine, "POST", "/v1/connectors", createBody, authHdr("admin-token"), jsonHdr())
	if wCreate.Code != 201 {
		t.Fatalf("POST /v1/connectors = %d (%s), want 201", wCreate.Code, wCreate.Body.String())
	}
	if strings.Contains(wCreate.Body.String(), feishuSecret) {
		t.Fatalf("POST response leaked plaintext secret")
	}
	var created core.View
	_ = json.Unmarshal(wCreate.Body.Bytes(), &created)

	// 4. GET single + List + Start + Probe + Reconnect + Stop.
	if w := doReq(engine, "GET", "/v1/connectors/"+created.ID, "", authHdr("admin-token")); w.Code != 200 || strings.Contains(w.Body.String(), feishuSecret) {
		t.Fatalf("GET /v1/connectors/:cid = %d, body=%s", w.Code, w.Body.String())
	}
	if w := doReq(engine, "POST", "/v1/connectors/"+created.ID+"/start", "", authHdr("admin-token")); w.Code != 200 {
		t.Fatalf("POST start = %d (%s)", w.Code, w.Body.String())
	}
	if w := doReq(engine, "POST", "/v1/connectors/"+created.ID+"/probe", "", authHdr("admin-token")); w.Code != 200 {
		t.Fatalf("POST probe = %d (%s)", w.Code, w.Body.String())
	}
	if w := doReq(engine, "POST", "/v1/connectors/"+created.ID+"/reconnect", "", authHdr("admin-token")); w.Code != 200 {
		t.Fatalf("POST reconnect = %d (%s)", w.Code, w.Body.String())
	}
	wStop := doReq(engine, "POST", "/v1/connectors/"+created.ID+"/stop", "", authHdr("admin-token"))
	if wStop.Code != 200 {
		t.Fatalf("POST stop = %d (%s)", wStop.Code, wStop.Body.String())
	}
	var stopped core.View
	_ = json.Unmarshal(wStop.Body.Bytes(), &stopped)

	// 5. PATCH SQL NULL clearing + cid body-smuggling rejection.
	if w := doReq(engine, "PATCH", "/v1/connectors/"+created.ID, `{"cid":"evil","expected_revision":1}`, authHdr("admin-token"), jsonHdr()); w.Code != 422 {
		t.Fatalf("PATCH body-smuggled cid = %d, want 422", w.Code)
	}
	patchBody := `{"expected_revision":` + itoa(stopped.Revision) + `,"endpoint":null,"app_id":null,"transport_mode":null,"default_bot_id":null}`
	wPatch := doReq(engine, "PATCH", "/v1/connectors/"+created.ID, patchBody, authHdr("admin-token"), jsonHdr())
	if wPatch.Code != 200 {
		t.Fatalf("PATCH clear NULL = %d (%s)", wPatch.Code, wPatch.Body.String())
	}
	var patched core.View
	_ = json.Unmarshal(wPatch.Body.Bytes(), &patched)
	if patched.Endpoint != nil || patched.AppID != nil || patched.TransportMode != nil || patched.DefaultBotID != nil {
		t.Fatalf("PATCH did not clear nullable fields to NULL: %+v", patched)
	}

	// 6. Whitelist CRUD (POST 201, GET 200, DELETE 204).
	if w := doReq(engine, "POST", "/v1/connectors/"+created.ID+"/whitelist", `{"peer_id":"ou_1","peer_kind":"dm","display_name":"Alice"}`, authHdr("admin-token"), jsonHdr()); w.Code != 201 {
		t.Fatalf("POST whitelist = %d (%s)", w.Code, w.Body.String())
	}
	if w := doReq(engine, "GET", "/v1/connectors/"+created.ID+"/whitelist", "", authHdr("admin-token")); w.Code != 200 || !strings.Contains(w.Body.String(), "ou_1") {
		t.Fatalf("GET whitelist = %d (%s)", w.Code, w.Body.String())
	}
	if w := doReq(engine, "DELETE", "/v1/connectors/"+created.ID+"/whitelist/ou_1", "", authHdr("admin-token")); w.Code != 204 {
		t.Fatalf("DELETE whitelist = %d (%s)", w.Code, w.Body.String())
	}

	// 7. Bot ACL CRUD (POST 201, PUT 200, GET 200, DELETE 204).
	bot2 := seedBot(t, db, "route-bot-2")
	if w := doReq(engine, "POST", "/v1/connectors/"+created.ID+"/bot-acl", `{"bot_id":"`+bot2+`"}`, authHdr("admin-token"), jsonHdr()); w.Code != 201 {
		t.Fatalf("POST bot-acl = %d (%s)", w.Code, w.Body.String())
	}
	if w := doReq(engine, "PUT", "/v1/connectors/"+created.ID+"/bot-acl/"+bot2, "", authHdr("admin-token")); w.Code != 200 {
		t.Fatalf("PUT bot-acl = %d (%s)", w.Code, w.Body.String())
	}
	if w := doReq(engine, "GET", "/v1/connectors/"+created.ID+"/bot-acl", "", authHdr("admin-token")); w.Code != 200 || !strings.Contains(w.Body.String(), bot2) {
		t.Fatalf("GET bot-acl = %d (%s)", w.Code, w.Body.String())
	}
	if w := doReq(engine, "DELETE", "/v1/connectors/"+created.ID+"/bot-acl/"+bot2, "", authHdr("admin-token")); w.Code != 204 {
		t.Fatalf("DELETE bot-acl = %d (%s)", w.Code, w.Body.String())
	}

	// 8. Delete Feishu connector (204).
	if w := doReq(engine, "DELETE", "/v1/connectors/"+created.ID, "", authHdr("admin-token")); w.Code != 204 {
		t.Fatalf("DELETE connector = %d (%s)", w.Code, w.Body.String())
	}

	// 9. GitHub connector status + independent HMAC Webhook (no Bearer token!).
	const whSecret = "whsec_handler_999"
	wGH := doReq(engine, "POST", "/v1/connectors", `{"kind":"github","name":"GH Main","encrypt_key":"`+whSecret+`"}`, authHdr("admin-token"), jsonHdr())
	if wGH.Code != 201 {
		t.Fatalf("POST github connector = %d (%s)", wGH.Code, wGH.Body.String())
	}
	var ghConn core.View
	_ = json.Unmarshal(wGH.Body.Bytes(), &ghConn)

	if w := doReq(engine, "GET", "/v1/connectors/"+ghConn.ID+"/github/status", "", authHdr("admin-token")); w.Code != 200 {
		t.Fatalf("GET github/status = %d (%s)", w.Code, w.Body.String())
	}

	whBody := `{"action":"closed","repository":{"full_name":"LunaY77/ello","html_url":"https://github.com/LunaY77/ello"},"sender":{"id":42,"login":"LunaY77"},"pull_request":{"number":221,"title":"T","state":"closed","merged":true,"head":{"sha":"s1"},"base":{"ref":"dev"}}}`
	// Invalid HMAC rejected with 401.
	if w := doReq(engine, "POST", "/v1/connectors/"+ghConn.ID+"/webhooks/github", whBody,
		jsonHdr(),
		ut.Header{Key: "X-GitHub-Event", Value: "pull_request"},
		ut.Header{Key: "X-GitHub-Delivery", Value: "d-100"},
		ut.Header{Key: "X-Hub-Signature-256", Value: "sha256=0000"},
	); w.Code != 401 {
		t.Fatalf("invalid webhook HMAC = %d, want 401", w.Code)
	}
	// Valid HMAC succeeds without Bearer token, replay is deduplicated.
	sig := github.ComputeGitHubSignature256(whSecret, []byte(whBody))
	wWH1 := doReq(engine, "POST", "/v1/connectors/"+ghConn.ID+"/webhooks/github", whBody,
		jsonHdr(),
		ut.Header{Key: "X-GitHub-Event", Value: "pull_request"},
		ut.Header{Key: "X-GitHub-Delivery", Value: "d-100"},
		ut.Header{Key: "X-Hub-Signature-256", Value: sig},
	)
	if wWH1.Code != 200 || !strings.Contains(wWH1.Body.String(), `"duplicate":false`) {
		t.Fatalf("valid webhook 1 = %d (%s)", wWH1.Code, wWH1.Body.String())
	}
	wWH2 := doReq(engine, "POST", "/v1/connectors/"+ghConn.ID+"/webhooks/github", whBody,
		jsonHdr(),
		ut.Header{Key: "X-GitHub-Event", Value: "pull_request"},
		ut.Header{Key: "X-GitHub-Delivery", Value: "d-100"},
		ut.Header{Key: "X-Hub-Signature-256", Value: sig},
	)
	if wWH2.Code != 200 || !strings.Contains(wWH2.Body.String(), `"duplicate":true`) {
		t.Fatalf("duplicate webhook 2 = %d (%s)", wWH2.Code, wWH2.Body.String())
	}

	// Verify single-point SetOnCommittedChange broadcasts had strictly monotonic sequences.
	outboxMu.Lock()
	defer outboxMu.Unlock()
	if len(*events) == 0 {
		t.Fatalf("expected committed outbox broadcasts")
	}
	for i := 1; i < len(*events); i++ {
		if (*events)[i].Seq <= (*events)[i-1].Seq {
			t.Fatalf("non-monotonic outbox seq: %d <= %d", (*events)[i].Seq, (*events)[i-1].Seq)
		}
	}
}

func TestAll4InternalGitHubRoutesScopeAndOwnership(t *testing.T) {
	engine, db, _, _, _ := setupTestEngine(t)
	botA := seedBot(t, db, "internal-bot-a")
	botB := seedBot(t, db, "internal-bot-b")
	sessA := seedSession(t, db, botA)

	// Missing scope or blank scope.BotID -> 401.
	if w := doReq(engine, "GET", "/internal/v1/github/status", ""); w.Code != 401 {
		t.Fatalf("missing scope status = %d, want 401", w.Code)
	}
	if w := doReq(engine, "GET", "/internal/v1/github/status", "", ut.Header{Key: "X-Test-Empty-Bot", Value: "1"}); w.Code != 401 {
		t.Fatalf("blank bot_id scope status = %d, want 401 (%s)", w.Code, w.Body.String())
	}
	// Forged X-Ello-Bot-Id -> 403 SWARM_SCOPE_FORBIDDEN.
	if w := doReq(engine, "GET", "/internal/v1/github/status", "",
		ut.Header{Key: "X-Test-Bot", Value: botA},
		ut.Header{Key: "X-Ello-Bot-Id", Value: botB},
	); w.Code != 403 || !strings.Contains(w.Body.String(), `"error_code":"SWARM_SCOPE_FORBIDDEN"`) {
		t.Fatalf("forged X-Ello-Bot-Id = %d (%s), want 403 SWARM_SCOPE_FORBIDDEN", w.Code, w.Body.String())
	}
	// Handler.Redactor scrubs registered secrets echoed in error messages.
	if w := doReq(engine, "GET", "/internal/v1/github/pr?ref=handler-leaked-secret-999", "",
		ut.Header{Key: "X-Test-Bot", Value: botA},
	); w.Code != 400 || strings.Contains(w.Body.String(), "handler-leaked-secret-999") {
		t.Fatalf("internal error response leaked secret: %d (%s)", w.Code, w.Body.String())
	}
	if w := doReq(engine, "GET", "/v1/connectors/handler-leaked-secret-999", "", authHdr("admin-token")); w.Code != 404 || strings.Contains(w.Body.String(), "handler-leaked-secret-999") {
		t.Fatalf("public error response leaked secret: %d (%s)", w.Code, w.Body.String())
	}

	// 1. GET /internal/v1/github/status -> 200.
	if w := doReq(engine, "GET", "/internal/v1/github/status", "",
		ut.Header{Key: "X-Test-Bot", Value: botA},
		ut.Header{Key: "X-Ello-Bot-Id", Value: botA},
	); w.Code != 200 {
		t.Fatalf("internal github status = %d (%s)", w.Code, w.Body.String())
	}

	// 2. GET /internal/v1/github/pr -> 200 (1st) + 304 cached (2nd) + invalid ref 400.
	if w := doReq(engine, "GET", "/internal/v1/github/pr?ref=bad", "", ut.Header{Key: "X-Test-Bot", Value: botA}); w.Code != 400 {
		t.Fatalf("invalid PR ref = %d, want 400", w.Code)
	}
	wPR1 := doReq(engine, "GET", "/internal/v1/github/pr?ref=LunaY77/ello%23221", "", ut.Header{Key: "X-Test-Bot", Value: botA})
	if wPR1.Code != 200 || !strings.Contains(wPR1.Body.String(), `"spend":3`) {
		t.Fatalf("internal pr 1 = %d (%s)", wPR1.Code, wPR1.Body.String())
	}
	wPR2 := doReq(engine, "GET", "/internal/v1/github/pr?ref=LunaY77/ello%23221", "", ut.Header{Key: "X-Test-Bot", Value: botA})
	if wPR2.Code != 200 || !strings.Contains(wPR2.Body.String(), `"not_modified":true`) || !strings.Contains(wPR2.Body.String(), `"spend":0`) {
		t.Fatalf("internal pr 2 = %d (%s)", wPR2.Code, wPR2.Body.String())
	}

	// 3. POST /internal/v1/github/watch-pr -> 201 (and cross-bot body rejected 403).
	if w := doReq(engine, "POST", "/internal/v1/github/watch-pr", `{"subject":"LunaY77/ello#221","bot":"`+botB+`"}`,
		jsonHdr(), ut.Header{Key: "X-Test-Bot", Value: botA},
	); w.Code != 403 {
		t.Fatalf("cross-bot watch-pr = %d, want 403 (%s)", w.Code, w.Body.String())
	}
	wWatch := doReq(engine, "POST", "/internal/v1/github/watch-pr", `{"subject":"LunaY77/ello#221","timeout_seconds":300}`,
		jsonHdr(), ut.Header{Key: "X-Test-Bot", Value: botA}, ut.Header{Key: "X-Test-Session", Value: sessA},
	)
	if wWatch.Code != 201 {
		t.Fatalf("POST watch-pr = %d (%s)", wWatch.Code, wWatch.Body.String())
	}
	var watchView github.WatchPRView
	_ = json.Unmarshal(wWatch.Body.Bytes(), &watchView)
	if watchView.OwnerSessionID == nil || *watchView.OwnerSessionID != sessA {
		t.Fatalf("expected owner_session_id %q, got %v", sessA, watchView.OwnerSessionID)
	}

	// 4. DELETE /internal/v1/github/watch-pr/:wait_id -> cross-bot 403, owner 200.
	if w := doReq(engine, "DELETE", "/internal/v1/github/watch-pr/"+watchView.WaitID, "", ut.Header{Key: "X-Test-Bot", Value: botB}); w.Code != 403 {
		t.Fatalf("cross-bot DELETE watch-pr = %d, want 403 (%s)", w.Code, w.Body.String())
	}
	if w := doReq(engine, "DELETE", "/internal/v1/github/watch-pr/"+watchView.WaitID, "", ut.Header{Key: "X-Test-Bot", Value: botA}); w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"cancelled"`) {
		t.Fatalf("owner DELETE watch-pr = %d (%s)", w.Code, w.Body.String())
	}

	// 5. Nonexistent --bot on watch-pr returns 404 RESOURCE_NOT_FOUND (not 403).
	if w := doReq(engine, "POST", "/internal/v1/github/watch-pr", `{"subject":"LunaY77/ello#221","bot":"nonexistent-ghost-bot"}`,
		jsonHdr(), ut.Header{Key: "X-Test-Bot", Value: botA},
	); w.Code != 404 || !strings.Contains(w.Body.String(), `"error_code":"RESOURCE_NOT_FOUND"`) {
		t.Fatalf("nonexistent --bot watch-pr = %d (%s), want 404 RESOURCE_NOT_FOUND", w.Code, w.Body.String())
	}
}

func TestGitHubPerBotPolicyAndAuditLogs(t *testing.T) {
	engine, db, _, _, _ := setupTestEngine(t)
	botA := seedBot(t, db, "gh-allowed-bot")
	botB := seedBot(t, db, "gh-denied-bot")
	sessA := seedSession(t, db, botA)
	sessB := seedSession(t, db, botB)

	// 1. Default policy is mode="all" even before any GitHub connector row exists.
	wGetDef := doReq(engine, "GET", "/v1/connectors/github/policy", "", authHdr("admin-token"))
	if wGetDef.Code != 200 || !strings.Contains(wGetDef.Body.String(), `"mode":"all"`) {
		t.Fatalf("default GET github policy = %d (%s)", wGetDef.Code, wGetDef.Body.String())
	}

	// 2. Under mode="all", both botA and botB succeed and generate allowed audit entries.
	if w := doReq(engine, "GET", "/internal/v1/github/pr?ref=LunaY77/ello%23221", "",
		ut.Header{Key: "X-Test-Bot", Value: botB}, ut.Header{Key: "X-Test-Session", Value: sessB},
	); w.Code != 200 {
		t.Fatalf("botB under mode=all = %d (%s)", w.Code, w.Body.String())
	}

	// 3. Switch policy to allowlist authorizing only botA (referenced by Bot name).
	wPut := doReq(engine, "PUT", "/v1/connectors/github/policy", `{"mode":"allowlist","allowed_bot_ids":["gh-allowed-bot"]}`, authHdr("admin-token"), jsonHdr())
	if wPut.Code != 200 || !strings.Contains(wPut.Body.String(), `"mode":"allowlist"`) || !strings.Contains(wPut.Body.String(), botA) {
		t.Fatalf("PUT github policy = %d (%s)", wPut.Code, wPut.Body.String())
	}

	// Invalid mode rejected with 422.
	if w := doReq(engine, "PUT", "/v1/connectors/github/policy", `{"mode":"invalid","allowed_bot_ids":[]}`, authHdr("admin-token"), jsonHdr()); w.Code != 422 {
		t.Fatalf("invalid mode PUT github policy = %d, want 422", w.Code)
	}

	// 4. Allowed botA succeeds; denied botB is blocked with 403 GITHUB_BOT_FORBIDDEN across status/pr/watch-pr.
	if w := doReq(engine, "GET", "/internal/v1/github/status", "",
		ut.Header{Key: "X-Test-Bot", Value: botA}, ut.Header{Key: "X-Test-Session", Value: sessA},
	); w.Code != 200 {
		t.Fatalf("allowed botA status = %d (%s)", w.Code, w.Body.String())
	}
	for _, ep := range [][3]string{
		{"GET", "/internal/v1/github/status", ""},
		{"GET", "/internal/v1/github/pr?ref=LunaY77/ello%23221", ""},
		{"POST", "/internal/v1/github/watch-pr", `{"subject":"LunaY77/ello#221"}`},
	} {
		hdrs := []ut.Header{
			{Key: "X-Test-Bot", Value: botB},
			{Key: "X-Test-Session", Value: sessB},
		}
		if ep[2] != "" {
			hdrs = append(hdrs, jsonHdr())
		}
		w := doReq(engine, ep[0], ep[1], ep[2], hdrs...)
		if w.Code != 403 || !strings.Contains(w.Body.String(), `"error_code":"GITHUB_BOT_FORBIDDEN"`) {
			t.Fatalf("denied botB %s %s = %d (%s), want 403 GITHUB_BOT_FORBIDDEN", ep[0], ep[1], w.Code, w.Body.String())
		}
	}

	// 5. Public GET /v1/connectors/audit-logs filters by outcome & paginates cleanly.
	wDenied := doReq(engine, "GET", "/v1/connectors/audit-logs?kind=github&outcome=denied&limit=2", "", authHdr("admin-token"))
	if wDenied.Code != 200 {
		t.Fatalf("GET public audit logs = %d (%s)", wDenied.Code, wDenied.Body.String())
	}
	var page1 struct {
		Items      []core.AuditLogView `json:"items"`
		NextCursor *string             `json:"next_cursor"`
		HasMore    bool                `json:"has_more"`
	}
	if err := json.Unmarshal(wDenied.Body.Bytes(), &page1); err != nil {
		t.Fatalf("decode public audit page1: %v", err)
	}
	if len(page1.Items) != 2 || !page1.HasMore || page1.NextCursor == nil {
		t.Fatalf("expected 2 denied items with has_more=true, got %+v", page1)
	}
	wPage2 := doReq(engine, "GET", "/v1/connectors/audit-logs?kind=github&outcome=denied&limit=2&cursor="+*page1.NextCursor, "", authHdr("admin-token"))
	if wPage2.Code != 200 {
		t.Fatalf("GET public audit logs page2 = %d (%s)", wPage2.Code, wPage2.Body.String())
	}
	var page2 struct {
		Items   []core.AuditLogView `json:"items"`
		HasMore bool                `json:"has_more"`
	}
	if err := json.Unmarshal(wPage2.Body.Bytes(), &page2); err != nil {
		t.Fatalf("decode public audit page2: %v", err)
	}
	if len(page2.Items) != 1 || page2.HasMore {
		t.Fatalf("expected 1 remaining denied item with has_more=false, got %+v", page2)
	}

	// 6. Internal GET /internal/v1/github/audit strictly scopes to caller scope.BotID.
	wIntA := doReq(engine, "GET", "/internal/v1/github/audit", "", ut.Header{Key: "X-Test-Bot", Value: botA})
	if wIntA.Code != 200 {
		t.Fatalf("internal audit botA = %d (%s)", wIntA.Code, wIntA.Body.String())
	}
	var intAuditA struct {
		OK    bool                `json:"ok"`
		Items []core.AuditLogView `json:"items"`
	}
	if err := json.Unmarshal(wIntA.Body.Bytes(), &intAuditA); err != nil {
		t.Fatalf("decode internal audit botA: %v", err)
	}
	if !intAuditA.OK || len(intAuditA.Items) != 1 || intAuditA.Items[0].BotID != botA {
		t.Fatalf("botA internal audit leaked or missed entries: %+v", intAuditA)
	}

	wIntB := doReq(engine, "GET", "/internal/v1/github/audit?outcome=denied", "", ut.Header{Key: "X-Test-Bot", Value: botB})
	if wIntB.Code != 200 {
		t.Fatalf("internal audit botB = %d (%s)", wIntB.Code, wIntB.Body.String())
	}
	var intAuditB struct {
		OK    bool                `json:"ok"`
		Items []core.AuditLogView `json:"items"`
	}
	if err := json.Unmarshal(wIntB.Body.Bytes(), &intAuditB); err != nil {
		t.Fatalf("decode internal audit botB: %v", err)
	}
	if !intAuditB.OK || len(intAuditB.Items) != 3 {
		t.Fatalf("botB internal audit expected 3 denied entries, got %+v", intAuditB)
	}
	for _, it := range intAuditB.Items {
		if it.BotID != botB || it.Outcome != "denied" {
			t.Fatalf("botB internal audit returned unexpected entry: %+v", it)
		}
	}
}

func itoa(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
