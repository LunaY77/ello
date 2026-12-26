package auth_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network/standard"
	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	authhandler "github.com/LunaY77/ello/server/biz/handler/auth"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	"github.com/LunaY77/ello/server/biz/middleware"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/biz/pack"
	authrouter "github.com/LunaY77/ello/server/biz/router/auth"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func startFullAuthTestServer(t *testing.T) (string, *realtime.Hub, func()) {
	t.Helper()
	return startFullAuthTestServerWithHeartbeat(t, 50*time.Millisecond)
}

func startFullAuthTestServerWithHeartbeat(t *testing.T, heartbeat time.Duration) (string, *realtime.Hub, func()) {
	t.Helper()
	middleware.RegisterGoPoolPanicHandler(nil)

	pair, err := dal.Open(context.Background(), dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	hub := realtime.NewHub(heartbeat)
	idStore := authsvc.NewServerIdentityStore(filepath.Join(t.TempDir(), "server_identity.json"), "ElloTestBrain", nil)

	pair.SetOnCommittedChange(func(row *model.ChangeEvent) {
		payload := map[string]any{"db_seq": row.Seq}
		hub.Bus().PublishNamed("entity.changed", row.Entity, row.EntityID, row.Action, row.Revision, payload, nil, row.Seq)
	})

	deviceSvc := authsvc.NewDeviceAuthService(authsvc.DeviceAuthConfig{
		APIToken:           "test-local-admin-token",
		DB:                 pair,
		IdentityStore:      idStore,
		RevocationNotifier: hub,
		EndpointProvider:   func() string { return "http://100.84.12.9:8765" },
	})
	settingsSvc := authsvc.NewSettingsService(pair, nil)
	eventsSvc := authsvc.NewEventsService(pair)
	bootstrapSvc := authsvc.NewBootstrapService("0.1.0-test", pair, settingsSvc, nil, nil, nil)

	handler := authhandler.NewHandler(deviceSvc, settingsSvc, eventsSvc, bootstrapSvc, hub)
	var _ authrouter.ServiceHandler = handler

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = pair.Close()
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}
	addr := ln.Addr().String()

	h := server.New(
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithCustomBinder(pack.NewStrictBinder()),
		server.WithStreamBody(true),
		server.WithExitWaitTime(500*time.Millisecond),
	)
	h.Use(
		middleware.Recovery(),
		middleware.RequestID(),
		middleware.NetworkBoundary(middleware.DefaultPeerClassifier{AllowPublic: false, RefusePublic: true}),
		middleware.BodyLimit(middleware.BodyLimitConfig{DefaultMaxBytes: middleware.DefaultMaxBodyBytes}),
	)
	authrouter.RegisterProtected(h, handler, middleware.RouteMiddlewareConfig{
		Verifier:    deviceSvc,
		Idempotency: middleware.NewMemoryIdempotencyStore(),
	})
	// Mount a live WebSocket channel authenticated by device Bearer token for 4401 E2E testing.
	h.GET("/v1/ws", hub.DeviceWSHandler(func(r *http.Request) (string, int, string) {
		rawAuth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		p, vErr := deviceSvc.VerifyBearerToken(r.Context(), rawAuth, "127.0.0.1")
		if vErr != nil || p == nil {
			return "", constants.WSCloseDeviceRevoked, "Unauthorized"
		}
		return p.DeviceID, constants.WSCloseNormal, ""
	}))
	h.OnShutdown = append(h.OnShutdown, func(_ context.Context) {
		hub.CancelAllStreams()
	})

	go func() {
		_ = h.Run()
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			break
		}
		runtime.Gosched()
	}

	return addr, hub, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = h.Shutdown(ctx)
		_ = pair.Close()
	}
}

func doJSONRequest(t *testing.T, method, url, token string, body any) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, url, reader)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	rawResp, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return resp, rawResp
}

// TestAll13AuthRoutesEndToEndAndDeviceRevocation4401 exercises all 13 public
// core auth and control-plane routes end-to-end over a real Hertz standard.NewTransporter server,
// including pairing, Ed25519 verification, role isolation, blank rename
// rejection, settings optimistic locking, Global SSE via one-time stream
// ticket, and DELETE /v1/devices/{id} triggering a live WS 4401 kick.
func TestAll13AuthRoutesEndToEndAndDeviceRevocation4401(t *testing.T) {
	addr, _, cleanup := startFullAuthTestServer(t)
	defer cleanup()

	base := "http://" + addr
	adminTok := "test-local-admin-token"

	// 1. GET /v1/health & GET /v1/bootstrap.
	resp, raw := doJSONRequest(t, http.MethodGet, base+"/v1/health", adminTok, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/health = %d %s", resp.StatusCode, string(raw))
	}
	var health authmodel.HealthResponse
	if err := json.Unmarshal(raw, &health); err != nil || health.GetStatus() != "ok" || health.GetApiSchemaVersion() != 2 {
		t.Fatalf("unexpected health response: %s (err=%v)", string(raw), err)
	}

	resp, raw = doJSONRequest(t, http.MethodGet, base+"/v1/bootstrap", adminTok, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/bootstrap = %d %s", resp.StatusCode, string(raw))
	}

	// 2. POST /v1/pairing/codes + DELETE /v1/pairing/codes/{pair_id}.
	resp, raw = doJSONRequest(t, http.MethodPost, base+"/v1/pairing/codes", adminTok, map[string]any{
		"role":        "ui_client",
		"ttl_seconds": 300,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/pairing/codes status = %d, want 201 (%s)", resp.StatusCode, string(raw))
	}
	var revokedPair authmodel.PairingCodeResponse
	_ = json.Unmarshal(raw, &revokedPair)
	resp, _ = doJSONRequest(t, http.MethodDelete, base+"/v1/pairing/codes/"+revokedPair.GetPairId(), adminTok, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /v1/pairing/codes/%s status = %d, want 204", revokedPair.GetPairId(), resp.StatusCode)
	}

	// 3. Pair a ui_client device + an execution_node device via POST /v1/pairing/exchange.
	pairDevice := func(role, name, platform string) *authmodel.PairingExchangeResponse {
		t.Helper()
		r1, b1 := doJSONRequest(t, http.MethodPost, base+"/v1/pairing/codes", adminTok, map[string]any{
			"role": role,
		})
		if r1.StatusCode != http.StatusCreated {
			t.Fatalf("create pairing code (%s): %d %s", role, r1.StatusCode, string(b1))
		}
		var codeResp authmodel.PairingCodeResponse
		_ = json.Unmarshal(b1, &codeResp)
		parsed, pErr := authsvc.ParsePairingURI(codeResp.GetUri())
		if pErr != nil {
			t.Fatalf("ParsePairingURI: %v", pErr)
		}
		chal := authsvc.B64URLEncodeNoPad([]byte("0123456789abcdef"))
		r2, b2 := doJSONRequest(t, http.MethodPost, base+"/v1/pairing/exchange", "", map[string]any{
			"code":        parsed.Code,
			"challenge":   chal,
			"device_name": name,
			"platform":    platform,
		})
		if r2.StatusCode != http.StatusOK {
			t.Fatalf("exchange (%s): %d %s", role, r2.StatusCode, string(b2))
		}
		exResp := new(authmodel.PairingExchangeResponse)
		_ = json.Unmarshal(b2, exResp)
		if !authsvc.VerifyPairingExchangeSignature(
			exResp.GetServerPublicKey(),
			parsed.Fingerprint,
			chal,
			exResp.GetServerId(),
			exResp.GetDeviceId(),
			authsvc.ComputeCodeHash(parsed.Code),
			exResp.GetChallengeSignature(),
		) {
			t.Fatal("Ed25519 signature verification failed on live HTTP exchange")
		}
		return exResp
	}

	uiDev := pairDevice("ui_client", "Pixel 9", "android")
	nodeDev := pairDevice("execution_node", "GPU Worker", "linux")

	// 4. Role isolation: execution_node MUST receive 403 on control-plane routes,
	// and may only request stream tickets for host_bridge.
	resp, _ = doJSONRequest(t, http.MethodGet, base+"/v1/devices", nodeDev.GetDeviceToken(), nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("execution_node GET /v1/devices status = %d, want 403", resp.StatusCode)
	}
	resp, _ = doJSONRequest(t, http.MethodPost, base+"/v1/auth/stream-ticket?channel=events", nodeDev.GetDeviceToken(), nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("execution_node stream-ticket(events) status = %d, want 403", resp.StatusCode)
	}
	resp, raw = doJSONRequest(t, http.MethodPost, base+"/v1/auth/stream-ticket?channel=host_bridge", nodeDev.GetDeviceToken(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("execution_node stream-ticket(host_bridge) status = %d, want 200 (%s)", resp.StatusCode, string(raw))
	}

	// 5. GET /v1/devices & PATCH /v1/devices/{device_id}.
	resp, raw = doJSONRequest(t, http.MethodGet, base+"/v1/devices", uiDev.GetDeviceToken(), nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(raw), "token_hash") {
		t.Fatalf("GET /v1/devices unexpected response: %d %s", resp.StatusCode, string(raw))
	}
	// Blank device name must return 422 VALIDATION_ERROR (never 500).
	resp, raw = doJSONRequest(t, http.MethodPatch, base+"/v1/devices/"+uiDev.GetDeviceId(), adminTok, map[string]any{"name": "   \t  "})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("blank rename status = %d, want 422 (%s)", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONRequest(t, http.MethodPatch, base+"/v1/devices/"+uiDev.GetDeviceId(), adminTok, map[string]any{"name": "Pixel 9 Pro"})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"Pixel 9 Pro"`) {
		t.Fatalf("valid rename status = %d %s", resp.StatusCode, string(raw))
	}

	// 6. GET /v1/settings & PATCH /v1/settings.
	resp, raw = doJSONRequest(t, http.MethodGet, base+"/v1/settings", uiDev.GetDeviceToken(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/settings = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONRequest(t, http.MethodPatch, base+"/v1/settings", uiDev.GetDeviceToken(), map[string]any{
		"expected_revision": 1,
		"keep_awake":        true,
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"revision":2`) {
		t.Fatalf("PATCH /v1/settings = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONRequest(t, http.MethodPatch, base+"/v1/settings", uiDev.GetDeviceToken(), map[string]any{
		"expected_revision": 1,
		"keep_awake":        false,
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("stale PATCH /v1/settings = %d, want 409 (%s)", resp.StatusCode, string(raw))
	}
	var conflictEnv errno.Envelope
	_ = json.Unmarshal(raw, &conflictEnv)
	if conflictEnv.Error.Key != errno.RevisionConflict.Key {
		t.Fatalf("expected REVISION_CONFLICT, got %+v", conflictEnv)
	}

	// 7. GET /v1/events/changes & GET /v1/events/stream via one-time stream ticket.
	resp, raw = doJSONRequest(t, http.MethodGet, base+"/v1/events/changes?after=0&limit=50", uiDev.GetDeviceToken(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/events/changes = %d %s", resp.StatusCode, string(raw))
	}
	var changesResp authmodel.ChangeEventsResponse
	_ = json.Unmarshal(raw, &changesResp)
	if len(changesResp.GetItems()) < 3 {
		t.Fatalf("expected >=3 change events (devices + settings), got %d", len(changesResp.GetItems()))
	}

	resp, raw = doJSONRequest(t, http.MethodPost, base+"/v1/auth/stream-ticket?channel=events", uiDev.GetDeviceToken(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/auth/stream-ticket = %d %s", resp.StatusCode, string(raw))
	}
	var ticket authmodel.StreamTicketResponse
	_ = json.Unmarshal(raw, &ticket)

	sseReq, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
		fmt.Sprintf("%s/v1/events/stream?ticket=%s&after=0", base, ticket.GetTicket()), nil)
	sseStart := time.Now()
	sseResp, err := http.DefaultClient.Do(sseReq)
	sseElapsed := time.Since(sseStart)
	if err != nil || sseResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/events/stream with ticket failed: resp=%v err=%v", sseResp, err)
	}
	if sseElapsed >= time.Second {
		t.Fatalf("GET /v1/events/stream initial header latency = %v, want < 1s", sseElapsed)
	}
	defer func() { _ = sseResp.Body.Close() }()
	sseBR := bufio.NewReader(sseResp.Body)
	firstLine, err := sseBR.ReadString('\n')
	if err != nil {
		t.Fatalf("read initial SSE connected line: %v", err)
	}
	if trimmed := strings.TrimRight(firstLine, "\r\n"); !strings.HasPrefix(trimmed, ":") || strings.TrimSpace(strings.TrimPrefix(trimmed, ":")) != "connected" {
		t.Fatalf("unexpected first SSE line: %q, want ':connected' or ': connected'", firstLine)
	}
	// Advance past the blank frame terminator after the initial ":connected" comment
	// and verify the first replayed change event frame follows immediately.
	var replayedLine string
	for range 4 {
		nextLine, readErr := sseBR.ReadString('\n')
		if readErr != nil {
			t.Fatalf("read first replayed SSE line: %v", readErr)
		}
		trimmed := strings.TrimRight(nextLine, "\r\n")
		if trimmed == "" || strings.HasPrefix(trimmed, ":") {
			continue
		}
		replayedLine = trimmed
		break
	}
	if !strings.HasPrefix(replayedLine, "id:") && !strings.HasPrefix(replayedLine, "event:") {
		t.Fatalf("unexpected first replayed SSE line: %q", replayedLine)
	}

	// Reusing the same one-time stream ticket must fail with 401.
	resp, _ = doJSONRequest(t, http.MethodGet, fmt.Sprintf("%s/v1/events/stream?ticket=%s", base, ticket.GetTicket()), "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("reused stream ticket status = %d, want 401", resp.StatusCode)
	}

	// 8. Connect live WS using uiDev token, then DELETE /v1/devices/{device_id}
	// -> WS receives 4401 within milliseconds, SSE stream terminates, and Bearer token stops working!
	wsHeader := http.Header{"Authorization": {"Bearer " + uiDev.GetDeviceToken()}}
	wsConn, wsHTTPResp, err := websocket.DefaultDialer.Dial("ws://"+addr+"/v1/ws?conn_id=ui-live", wsHeader)
	if wsHTTPResp != nil && wsHTTPResp.Body != nil {
		_ = wsHTTPResp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial authenticated WS: %v", err)
	}
	defer func() { _ = wsConn.Close() }()

	resp, _ = doJSONRequest(t, http.MethodDelete, base+"/v1/devices/"+uiDev.GetDeviceId(), adminTok, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /v1/devices/%s status = %d, want 204", uiDev.GetDeviceId(), resp.StatusCode)
	}

	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, wsReadErr := wsConn.ReadMessage()
	var closeErr *websocket.CloseError
	if !errors.As(wsReadErr, &closeErr) || closeErr.Code != constants.WSCloseDeviceRevoked {
		t.Fatalf("expected live WS close code 4401 after DELETE /v1/devices, got: %v", wsReadErr)
	}

	sseClosed := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, sseBR)
		close(sseClosed)
	}()
	select {
	case <-sseClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("active Global SSE stream did not disconnect after DELETE /v1/devices")
	}

	// Revoked device token must now immediately fail with 401 UNAUTHORIZED.
	resp, _ = doJSONRequest(t, http.MethodGet, base+"/v1/health", uiDev.GetDeviceToken(), nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked device token GET /v1/health status = %d, want 401", resp.StatusCode)
	}
}

// TestValidationAndRenameDeviceContract verifies strict query validation and
// device rename validation rules.
//   - GET /v1/events/changes rejects explicit limit=0, negative, >500, empty
//     with 422 VALIDATION_ERROR while omitted limit defaults to 200.
//   - POST /v1/pairing/codes rejects explicit ttl_seconds=0/null/out-of-range
//     and explicit transport_hint=""/null/invalid with 422 VALIDATION_ERROR
//     while omitted fields default to 300/"direct".
//   - RenameDevice contract in docs/openapi.json excludes path param device_id
//     from the JSON request body schema and live Hertz handler accepts {"name":...}
//     with 200 while rejecting {"device_id":...,"name":...} with 422.
func TestValidationAndRenameDeviceContract(t *testing.T) {
	addr, _, cleanup := startFullAuthTestServer(t)
	defer cleanup()

	base := "http://" + addr
	adminTok := "test-local-admin-token"

	// 1. GET /v1/events/changes query parameter validation.
	invalidChangesQueries := []string{
		"/v1/events/changes?limit=0",
		"/v1/events/changes?limit=-1",
		"/v1/events/changes?limit=501",
		"/v1/events/changes?limit=",
		"/v1/events/changes?limit=abc",
		"/v1/events/changes?after=-1",
		"/v1/events/changes?after=",
	}
	for _, q := range invalidChangesQueries {
		resp, raw := doJSONRequest(t, http.MethodGet, base+q, adminTok, nil)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("GET %s status = %d, want 422 (%s)", q, resp.StatusCode, string(raw))
		}
		var env errno.Envelope
		if err := json.Unmarshal(raw, &env); err != nil || env.Error.Key != errno.ValidationError.Key {
			t.Fatalf("GET %s expected VALIDATION_ERROR, got %s", q, string(raw))
		}
	}
	// Omitted limit defaults cleanly to 200 and returns HTTP 200.
	resp, raw := doJSONRequest(t, http.MethodGet, base+"/v1/events/changes", adminTok, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/events/changes (default limit) status = %d, want 200 (%s)", resp.StatusCode, string(raw))
	}

	// 2. POST /v1/pairing/codes explicit invalid zero/empty/null values -> 422.
	invalidPairingBodies := []struct {
		name string
		body map[string]any
	}{
		{name: "ttl_seconds=0", body: map[string]any{"role": "ui_client", "ttl_seconds": 0}},
		{name: "ttl_seconds=-10", body: map[string]any{"role": "ui_client", "ttl_seconds": -10}},
		{name: "ttl_seconds=59", body: map[string]any{"role": "ui_client", "ttl_seconds": 59}},
		{name: "ttl_seconds=901", body: map[string]any{"role": "ui_client", "ttl_seconds": 901}},
		{name: "ttl_seconds=null", body: map[string]any{"role": "ui_client", "ttl_seconds": nil}},
		{name: "transport_hint empty", body: map[string]any{"role": "ui_client", "transport_hint": ""}},
		{name: "transport_hint null", body: map[string]any{"role": "ui_client", "transport_hint": nil}},
		{name: "both zero and empty", body: map[string]any{"role": "ui_client", "ttl_seconds": 0, "transport_hint": ""}},
	}
	for _, tc := range invalidPairingBodies {
		t.Run(tc.name, func(t *testing.T) {
			r, b := doJSONRequest(t, http.MethodPost, base+"/v1/pairing/codes", adminTok, tc.body)
			if r.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("POST /v1/pairing/codes (%s) status = %d, want 422 (%s)", tc.name, r.StatusCode, string(b))
			}
			var env errno.Envelope
			if err := json.Unmarshal(b, &env); err != nil || env.Error.Key != errno.ValidationError.Key {
				t.Fatalf("POST /v1/pairing/codes (%s) expected VALIDATION_ERROR, got %s", tc.name, string(b))
			}
		})
	}
	// Omitted ttl_seconds & transport_hint apply defaults (300 / "direct") -> 201.
	resp, raw = doJSONRequest(t, http.MethodPost, base+"/v1/pairing/codes", adminTok, map[string]any{"role": "ui_client"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/pairing/codes defaults status = %d, want 201 (%s)", resp.StatusCode, string(raw))
	}
	var codeResp authmodel.PairingCodeResponse
	if err := json.Unmarshal(raw, &codeResp); err != nil || codeResp.GetTransportHint() != "direct" {
		t.Fatalf("unexpected default pairing code response: %s (err=%v)", string(raw), err)
	}

	// 3. Pair a device and verify RenameDevice strict body contract against live Hertz handler.
	parsed, err := authsvc.ParsePairingURI(codeResp.GetUri())
	if err != nil {
		t.Fatalf("ParsePairingURI: %v", err)
	}
	resp, raw = doJSONRequest(t, http.MethodPost, base+"/v1/pairing/exchange", "", map[string]any{
		"code":        parsed.Code,
		"challenge":   authsvc.B64URLEncodeNoPad([]byte("0123456789abcdef")),
		"device_name": "Phone",
		"platform":    "android",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pairing exchange status = %d (%s)", resp.StatusCode, string(raw))
	}
	var exResp authmodel.PairingExchangeResponse
	_ = json.Unmarshal(raw, &exResp)

	// Body containing leaked path param device_id must be rejected with 422.
	resp, raw = doJSONRequest(t, http.MethodPatch, base+"/v1/devices/"+exResp.GetDeviceId(), adminTok, map[string]any{
		"device_id": exResp.GetDeviceId(),
		"name":      "Should Reject",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("PATCH with device_id in body status = %d, want 422 (%s)", resp.StatusCode, string(raw))
	}
	// Clean body {"name": ...} (as emitted by cli/internal/api Client.RenameDevice) succeeds with 200.
	resp, raw = doJSONRequest(t, http.MethodPatch, base+"/v1/devices/"+exResp.GetDeviceId(), adminTok, map[string]any{
		"name": "Phone Renamed",
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"Phone Renamed"`) {
		t.Fatalf("PATCH with clean body status = %d (%s)", resp.StatusCode, string(raw))
	}

	// 4. Verify docs/openapi.json RenameDeviceRequest body schema excludes device_id.
	openapiPath := filepath.Join("..", "..", "..", "..", "docs", "openapi.json")
	openapiRaw, err := os.ReadFile(openapiPath)
	if err != nil {
		t.Fatalf("read docs/openapi.json: %v", err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]any `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(openapiRaw, &doc); err != nil {
		t.Fatalf("unmarshal docs/openapi.json: %v", err)
	}
	renameSchema, ok := doc.Components.Schemas["RenameDeviceRequest"]
	if !ok {
		t.Fatal("docs/openapi.json missing RenameDeviceRequest schema")
	}
	if _, leaked := renameSchema.Properties["device_id"]; leaked {
		t.Fatalf("docs/openapi.json RenameDeviceRequest leaked path param device_id: %+v", renameSchema.Properties)
	}
	if _, hasName := renameSchema.Properties["name"]; !hasName {
		t.Fatalf("docs/openapi.json RenameDeviceRequest missing body field name: %+v", renameSchema.Properties)
	}
}

// TestGlobalSSEEmptyStreamImmediateConnectedViaAuthRoute verifies that the
// authenticated GET /v1/events/stream route on an empty DB with the production
// 15s heartbeat flushes HTTP 200 OK and the initial ":connected" comment frame
// immediately (< 1s) without blocking until the first keepalive tick.
func TestGlobalSSEEmptyStreamImmediateConnectedViaAuthRoute(t *testing.T) {
	addr, hub, cleanup := startFullAuthTestServerWithHeartbeat(t, 0) // production 15s heartbeat
	defer cleanup()

	base := "http://" + addr
	adminTok := "test-local-admin-token"

	resp, raw := doJSONRequest(t, http.MethodPost, base+"/v1/auth/stream-ticket?channel=events", adminTok, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/auth/stream-ticket = %d %s", resp.StatusCode, string(raw))
	}
	var ticket authmodel.StreamTicketResponse
	if err := json.Unmarshal(raw, &ticket); err != nil {
		t.Fatalf("unmarshal stream ticket: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("%s/v1/events/stream?ticket=%s", base, ticket.GetTicket()), nil)
	if err != nil {
		t.Fatalf("build SSE request: %v", err)
	}

	start := time.Now()
	sseResp, err := http.DefaultClient.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("GET /v1/events/stream: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()

	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/events/stream status = %d, want 200", sseResp.StatusCode)
	}
	if elapsed >= time.Second {
		t.Fatalf("empty Global SSE initial header latency = %v, want < 1s (must not wait 15s heartbeat)", elapsed)
	}

	br := bufio.NewReader(sseResp.Body)
	firstLine, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("read initial connected comment: %v", err)
	}
	if trimmed := strings.TrimRight(firstLine, "\r\n"); !strings.HasPrefix(trimmed, ":") || strings.TrimSpace(strings.TrimPrefix(trimmed, ":")) != "connected" {
		t.Fatalf("first SSE line = %q, want ':connected' or ': connected'", firstLine)
	}

	// Cancel all streams so the 15s idle stream exits cleanly before cleanup.
	hub.CancelAllStreams()
	_, _ = io.Copy(io.Discard, br)
}

func TestWhoAmIEmptyScopesSerializesAsJSONArray(t *testing.T) {
	handler := authhandler.NewHandler(nil, nil, nil, nil, nil)
	c := app.NewContext(0)
	c.Request.SetMethod(http.MethodGet)
	c.Request.SetRequestURI("/v1/auth/whoami")
	ctx := middleware.WithPrincipal(context.Background(), &middleware.Principal{
		Kind:   "device",
		Role:   middleware.RoleUIClient,
		Scopes: nil,
	})
	handler.GetWhoAmI(ctx, c)
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("GetWhoAmI status = %d, want 200 (%s)", c.Response.StatusCode(), string(c.Response.Body()))
	}
	body := string(c.Response.Body())
	if !strings.Contains(body, `"scopes":[]`) {
		t.Fatalf("expected empty scopes to serialize as JSON array [], got %s", body)
	}
}
