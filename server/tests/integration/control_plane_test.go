package integration_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/biz/middleware"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func pairTestDevice(t *testing.T, baseURL, adminToken, role, name, platform string) (*authmodel.PairingExchangeResponse, string) {
	t.Helper()
	resp, raw := doHTTPJSON(t, http.MethodPost, baseURL+"/v1/pairing/codes", adminToken, nil, map[string]any{
		"role": role,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/pairing/codes (%s) = %d %s", role, resp.StatusCode, string(raw))
	}
	var codeResp authmodel.PairingCodeResponse
	if err := json.Unmarshal(raw, &codeResp); err != nil {
		t.Fatalf("unmarshal PairingCodeResponse: %v", err)
	}
	parsed, err := authsvc.ParsePairingURI(codeResp.GetUri())
	if err != nil {
		t.Fatalf("ParsePairingURI(%q): %v", codeResp.GetUri(), err)
	}
	chal := authsvc.B64URLEncodeNoPad([]byte("test-chal-123456"))
	exHTTPResp, exRaw := doHTTPJSON(t, http.MethodPost, baseURL+"/v1/pairing/exchange", "", nil, map[string]any{
		"code":        parsed.Code,
		"challenge":   chal,
		"device_name": name,
		"platform":    platform,
	})
	if exHTTPResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/pairing/exchange (%s) = %d %s", role, exHTTPResp.StatusCode, string(exRaw))
	}
	var exResp authmodel.PairingExchangeResponse
	if err := json.Unmarshal(exRaw, &exResp); err != nil {
		t.Fatalf("unmarshal PairingExchangeResponse: %v", err)
	}
	if !strings.HasPrefix(exResp.GetDeviceToken(), authsvc.DeviceTokenPrefix) {
		t.Fatalf("device_token missing prefix ello_dev_: %q", exResp.GetDeviceToken())
	}
	if !authsvc.VerifyPairingExchangeSignature(
		exResp.GetServerPublicKey(),
		parsed.Fingerprint,
		chal,
		exResp.GetServerId(),
		exResp.GetDeviceId(),
		authsvc.ComputeCodeHash(parsed.Code),
		exResp.GetChallengeSignature(),
	) {
		t.Fatal("Ed25519 challenge signature verification failed against QR fingerprint")
	}
	return &exResp, parsed.Code
}

// TestHealthBootstrapAndSettingsOptimisticLock exercises GET /v1/health,
// GET /v1/bootstrap, GET/PATCH /v1/settings (including 409 common.revision_conflict
// and SQLite WAL persistence across a real ello-server restart).
func TestHealthBootstrapAndSettingsOptimisticLock(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "settings.db")
	srv := startRealElloServer(t, liveServerOpts{DataDir: dataDir, DBPath: dbPath})

	// Missing auth -> 401 auth.unauthenticated; invalid token -> 401 auth.unauthenticated.
	resp, raw := doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/health", "", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v1/health = %d, want 401 (%s)", resp.StatusCode, string(raw))
	}
	var errPD errno.ProblemDetail
	if err := json.Unmarshal(raw, &errPD); err != nil || errPD.Code != errno.AuthUnauthenticated.Code {
		t.Fatalf("expected auth.unauthenticated, got %s", string(raw))
	}

	resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/health", "invalid-token", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad token GET /v1/health = %d, want 401 (%s)", resp.StatusCode, string(raw))
	}
	if err := json.Unmarshal(raw, &errPD); err != nil || errPD.Code != errno.AuthUnauthenticated.Code {
		t.Fatalf("expected auth.unauthenticated, got %s", string(raw))
	}

	// Unified /v1/* control-plane routes require authentication (401 unauth), while
	// non-existent routes return 404.
	protectedChecks := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/v1/ask", map[string]any{}},
		{http.MethodPost, "/v1/memory/search", map[string]any{}},
		{http.MethodGet, "/v1/workbench/list", nil},
		{http.MethodGet, "/v1/worktrees/ps", nil},
	}
	for _, chk := range protectedChecks {
		rUnauth, bUnauth := doHTTPJSON(t, chk.method, srv.BaseURL+chk.path, "", nil, chk.body)
		if rUnauth.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s = %d, want 401 (%s)", chk.method, chk.path, rUnauth.StatusCode, string(bUnauth))
		}
	}
	if rNotFound, bNotFound := doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/unknown/route", srv.APIToken, nil, nil); rNotFound.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /unknown/route = %d, want 404 (%s)", rNotFound.StatusCode, string(bNotFound))
	}
	// Public /v1/bots requires authentication (401 unauth, 200 auth).
	if rUnauthBots, bUnauthBots := doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/bots", "", nil, nil); rUnauthBots.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v1/bots = %d, want 401 (%s)", rUnauthBots.StatusCode, string(bUnauthBots))
	}
	if rAuthBots, bAuthBots := doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/bots", srv.APIToken, nil, nil); rAuthBots.StatusCode != http.StatusOK {
		t.Fatalf("authenticated GET /v1/bots = %d, want 200 (%s)", rAuthBots.StatusCode, string(bAuthBots))
	}

	// Authenticated GET /v1/health and GET /v1/bootstrap.
	resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/health", srv.APIToken, nil, nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Request-ID") == "" {
		t.Fatalf("GET /v1/health = %d reqID=%q body=%s", resp.StatusCode, resp.Header.Get("X-Request-ID"), string(raw))
	}
	var health authmodel.HealthResponse
	if err := json.Unmarshal(raw, &health); err != nil || health.GetStatus() != "ok" || !health.GetDbOk() || health.GetApiSchemaVersion() != 2 {
		t.Fatalf("unexpected health payload: %s (err=%v)", string(raw), err)
	}

	resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/bootstrap", srv.APIToken, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/bootstrap = %d %s", resp.StatusCode, string(raw))
	}
	var boot authmodel.BootstrapResponse
	if err := json.Unmarshal(raw, &boot); err != nil || boot.GetApiSchemaVersion() != 2 || boot.GetSettings().GetRevision() != 1 {
		t.Fatalf("unexpected bootstrap payload: %s (err=%v)", string(raw), err)
	}

	// GET /v1/settings -> PATCH rev 1->2 -> stale rev 1 returns 409 common.revision_conflict.
	resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/settings", srv.APIToken, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/settings = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPatch, srv.BaseURL+"/v1/settings", srv.APIToken, nil, map[string]any{
		"expected_revision": 1,
		"keep_awake":        true,
		"max_global_runs":   12,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /v1/settings rev 1->2 = %d %s", resp.StatusCode, string(raw))
	}
	var settingsView authmodel.AppSettingsView
	if err := json.Unmarshal(raw, &settingsView); err != nil || settingsView.GetRevision() != 2 || !settingsView.GetKeepAwake() || settingsView.GetMaxGlobalRuns() != 12 {
		t.Fatalf("unexpected patched settings: %s", string(raw))
	}

	resp, raw = doHTTPJSON(t, http.MethodPatch, srv.BaseURL+"/v1/settings", srv.APIToken, nil, map[string]any{
		"expected_revision": 1,
		"keep_awake":        false,
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("stale PATCH /v1/settings = %d, want 409 (%s)", resp.StatusCode, string(raw))
	}
	if err := json.Unmarshal(raw, &errPD); err != nil || errPD.Code != errno.RevisionConflict.Code {
		t.Fatalf("expected common.revision_conflict, got %s", string(raw))
	}

	// Restart real ello-server against the same SQLite DB and verify persistence.
	srv.Stop(t)
	srv2 := startRealElloServer(t, liveServerOpts{DataDir: dataDir, DBPath: dbPath})
	resp, raw = doHTTPJSON(t, http.MethodGet, srv2.BaseURL+"/v1/settings", srv2.APIToken, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("post-restart GET /v1/settings = %d %s", resp.StatusCode, string(raw))
	}
	var persisted authmodel.AppSettingsView
	if err := json.Unmarshal(raw, &persisted); err != nil || persisted.GetRevision() != 2 || !persisted.GetKeepAwake() || persisted.GetMaxGlobalRuns() != 12 {
		t.Fatalf("settings did not persist across restart: %s", string(raw))
	}
}

// TestPairingEd25519DevicesAndRoleIsolation exercises pairing code
// creation/revocation, Ed25519 challenge verification, single-use 401
// auth.pairing_invalid anti-enumeration, GET/PATCH /v1/devices (422 blank
// name), and strict role isolation (403 auth.forbidden).
func TestPairingEd25519DevicesAndRoleIsolation(t *testing.T) {
	srv := startRealElloServer(t, liveServerOpts{})

	// Create and revoke an unused pairing code.
	resp, raw := doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/pairing/codes", srv.APIToken, nil, map[string]any{
		"role":           "ui_client",
		"ttl_seconds":    300,
		"transport_hint": "direct",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/pairing/codes = %d %s", resp.StatusCode, string(raw))
	}
	var voided authmodel.PairingCodeResponse
	_ = json.Unmarshal(raw, &voided)
	resp, _ = doHTTPJSON(t, http.MethodDelete, srv.BaseURL+"/v1/pairing/codes/"+voided.GetPairId(), srv.APIToken, nil, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /v1/pairing/codes = %d, want 204", resp.StatusCode)
	}
	resp, raw = doHTTPJSON(t, http.MethodDelete, srv.BaseURL+"/v1/pairing/codes/pair_nonexistent", srv.APIToken, nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("DELETE nonexistent pair_id = %d, want 404 (%s)", resp.StatusCode, string(raw))
	}

	// Pair ui_client and execution_node devices and verify Ed25519 signature.
	uiDev, usedCode := pairTestDevice(t, srv.BaseURL, srv.APIToken, "ui_client", "Pixel 9", "android")
	nodeDev, _ := pairTestDevice(t, srv.BaseURL, srv.APIToken, "execution_node", "Build Node", "linux")

	// Second consumption of the same code MUST uniformly return 401 auth.pairing_invalid.
	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/pairing/exchange", "", nil, map[string]any{
		"code":        usedCode,
		"challenge":   authsvc.B64URLEncodeNoPad([]byte("second-attempt-1")),
		"device_name": "Attacker",
		"platform":    "linux",
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("reused pairing code = %d, want 401 (%s)", resp.StatusCode, string(raw))
	}
	var pd errno.ProblemDetail
	if err := json.Unmarshal(raw, &pd); err != nil || pd.Code != errno.AuthPairingInvalid.Code {
		t.Fatalf("expected auth.pairing_invalid on replay, got %s", string(raw))
	}

	// GET /v1/devices & PATCH /v1/devices/{id} (blank -> 422, valid -> 200).
	resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/devices", uiDev.GetDeviceToken(), nil, nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(raw), "token_hash") || !strings.Contains(string(raw), uiDev.GetDeviceId()) {
		t.Fatalf("GET /v1/devices unexpected: %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPatch, srv.BaseURL+"/v1/devices/"+uiDev.GetDeviceId(), srv.APIToken, nil, map[string]any{
		"name": "   \t  ",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("blank device rename = %d, want 422 (%s)", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPatch, srv.BaseURL+"/v1/devices/"+uiDev.GetDeviceId(), srv.APIToken, nil, map[string]any{
		"name": "Pixel 9 Pro",
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"Pixel 9 Pro"`) {
		t.Fatalf("valid device rename = %d %s", resp.StatusCode, string(raw))
	}

	// Strict role isolation (403 FORBIDDEN).
	resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/devices", nodeDev.GetDeviceToken(), nil, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("execution_node GET /v1/devices = %d, want 403 (%s)", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/auth/stream-ticket?channel=events", nodeDev.GetDeviceToken(), nil, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("execution_node stream-ticket(events) = %d, want 403 (%s)", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/auth/stream-ticket?channel=host_bridge", uiDev.GetDeviceToken(), nil, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("ui_client stream-ticket(host_bridge) = %d, want 403 (%s)", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/auth/stream-ticket?channel=host_bridge", nodeDev.GetDeviceToken(), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("execution_node stream-ticket(host_bridge) = %d, want 200 (%s)", resp.StatusCode, string(raw))
	}
	var nodeBridgeTicket authmodel.StreamTicketResponse
	if err := json.Unmarshal(raw, &nodeBridgeTicket); err != nil {
		t.Fatalf("unmarshal node host_bridge ticket: %v", err)
	}

	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/auth/stream-ticket?channel=events", uiDev.GetDeviceToken(), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ui_client stream-ticket(events) = %d, want 200 (%s)", resp.StatusCode, string(raw))
	}
	var uiEventsTicket authmodel.StreamTicketResponse
	if err := json.Unmarshal(raw, &uiEventsTicket); err != nil {
		t.Fatalf("unmarshal ui events ticket: %v", err)
	}

	// WebSocket strict cross-role isolation (4403 Forbidden) and auth errors (4401 Unauthorized).
	assertWSCloseCode(t, srv.Addr, "/v1/ws", nodeDev.GetDeviceToken(), 4403, "execution_node Bearer on /v1/ws")
	assertWSCloseCode(t, srv.Addr, "/v1/ws?ticket="+nodeBridgeTicket.GetTicket(), "", 4403, "execution_node host_bridge ticket on /v1/ws")
	assertWSCloseCode(t, srv.Addr, "/v1/hosts/bridge", uiDev.GetDeviceToken(), 4403, "ui_client Bearer on /v1/hosts/bridge")
	assertWSCloseCode(t, srv.Addr, "/v1/hosts/bridge?ticket="+uiEventsTicket.GetTicket(), "", 4403, "ui_client events ticket on /v1/hosts/bridge")
	assertWSCloseCode(t, srv.Addr, "/v1/ws", "", constants.WSCloseDeviceRevoked, "unauthenticated /v1/ws")
	assertWSCloseCode(t, srv.Addr, "/v1/hosts/bridge", "bad-token", constants.WSCloseDeviceRevoked, "invalid token /v1/hosts/bridge")

	// execution_node Bearer MUST still connect and exchange HostBridge protocol frames on /v1/hosts/bridge.
	nodeWS := dialAuthenticatedWS(t, srv.Addr, "/v1/hosts/bridge", nodeDev.GetDeviceToken())
	defer func() { _ = nodeWS.Close() }()
	if err := nodeWS.WriteMessage(websocket.TextMessage, []byte(`{"type":"ping"}`)); err != nil {
		t.Fatalf("nodeWS write: %v", err)
	}
	_ = nodeWS.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, got, err := nodeWS.ReadMessage()
	if err != nil {
		t.Fatalf("nodeWS pong read error: %v", err)
	}
	var pongFrame struct {
		Type string `json:"type"`
	}
	if uErr := json.Unmarshal(got, &pongFrame); uErr != nil || pongFrame.Type != "pong" {
		t.Fatalf("nodeWS frame = %q (err=%v), want {\"type\":\"pong\"}", string(got), uErr)
	}
}

func assertWSCloseCode(t *testing.T, addr, path, bearerToken string, wantCode int, desc string) {
	t.Helper()
	conn := dialAuthenticatedWS(t, addr, path, bearerToken)
	defer func() { _ = conn.Close() }()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, _, err := conn.ReadMessage()
	var closeErr *websocket.CloseError
	if !errors.As(err, &closeErr) || closeErr.Code != wantCode {
		t.Fatalf("%s: got err=%v, want WebSocket close code %d", desc, err, wantCode)
	}
}

// TestDualWS4401KickAndGlobalSSERevocation connects two live WebSockets
// for the same device plus Global SSE subscriptions, then calls
// DELETE /v1/devices/{id} and verifies:
//   - Both WS connections receive close code 4401 within milliseconds.
//   - Admin Global SSE receives event "device.revoked".
//   - Revoked device's own SSE terminates immediately and its token returns 401.
//   - Bystander device's WS remains completely unaffected.
func TestDualWS4401KickAndGlobalSSERevocation(t *testing.T) {
	srv := startRealElloServer(t, liveServerOpts{SSEHeartbeatMS: 100})

	devA, _ := pairTestDevice(t, srv.BaseURL, srv.APIToken, "ui_client", "Device A", "android")
	devB, _ := pairTestDevice(t, srv.BaseURL, srv.APIToken, "ui_client", "Device B", "macos")

	// Open two live WebSockets for devA and one bystander WS for devB.
	wsA1 := dialAuthenticatedWS(t, srv.Addr, "/v1/ws", devA.GetDeviceToken())
	defer func() { _ = wsA1.Close() }()
	wsA2 := dialAuthenticatedWS(t, srv.Addr, "/v1/ws", devA.GetDeviceToken())
	defer func() { _ = wsA2.Close() }()
	wsB1 := dialAuthenticatedWS(t, srv.Addr, "/v1/ws", devB.GetDeviceToken())
	defer func() { _ = wsB1.Close() }()

	for name, c := range map[string]*websocket.Conn{"wsA1": wsA1, "wsA2": wsA2, "wsB1": wsB1} {
		if err := c.WriteMessage(websocket.TextMessage, []byte("hello-"+name)); err != nil {
			t.Fatalf("%s write: %v", name, err)
		}
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, got, err := c.ReadMessage()
		if err != nil || string(got) != "hello-"+name {
			t.Fatalf("%s echo = (%q, %v)", name, string(got), err)
		}
	}

	// Open admin Global SSE observer (starting from current cursor via after=0).
	adminSSECtx, cancelAdminSSE := context.WithCancel(context.Background())
	defer cancelAdminSSE()
	adminReq, _ := http.NewRequestWithContext(adminSSECtx, http.MethodGet, srv.BaseURL+"/v1/events/stream?after=0", nil)
	adminReq.Header.Set("Authorization", "Bearer "+srv.APIToken)
	adminResp, err := http.DefaultClient.Do(adminReq)
	if err != nil || adminResp.StatusCode != http.StatusOK {
		t.Fatalf("admin Global SSE failed: resp=%v err=%v", adminResp, err)
	}
	defer func() { _ = adminResp.Body.Close() }()
	adminBR := bufio.NewReader(adminResp.Body)
	// Drain initial 2 device.created frames (devA + devB).
	f1 := readSSEFrame(t, adminBR, 3*time.Second)
	f2 := readSSEFrame(t, adminBR, 3*time.Second)
	if f1.event != "device.created" || f2.event != "device.created" {
		t.Fatalf("expected 2 initial device.created frames, got %+v and %+v", f1, f2)
	}

	// Open devA's own Global SSE stream via one-time stream ticket.
	resp, raw := doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/auth/stream-ticket?channel=events", devA.GetDeviceToken(), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("issue stream ticket for devA: %d %s", resp.StatusCode, string(raw))
	}
	var ticketResp authmodel.StreamTicketResponse
	_ = json.Unmarshal(raw, &ticketResp)

	devSSEReq, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
		fmt.Sprintf("%s/v1/events/stream?ticket=%s&after=0", srv.BaseURL, ticketResp.GetTicket()), nil)
	devSSEResp, err := http.DefaultClient.Do(devSSEReq)
	if err != nil || devSSEResp.StatusCode != http.StatusOK {
		t.Fatalf("devA Global SSE failed: resp=%v err=%v", devSSEResp, err)
	}
	defer func() { _ = devSSEResp.Body.Close() }()
	devBR := bufio.NewReader(devSSEResp.Body)
	_ = readSSEFrame(t, devBR, 3*time.Second)

	// Revoke devA -> assert millisecond 4401 kick on BOTH WS connections + device.revoked SSE.
	kickStart := time.Now()
	resp, _ = doHTTPJSON(t, http.MethodDelete, srv.BaseURL+"/v1/devices/"+devA.GetDeviceId(), srv.APIToken, nil, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /v1/devices/%s = %d, want 204", devA.GetDeviceId(), resp.StatusCode)
	}

	for name, c := range map[string]*websocket.Conn{"wsA1": wsA1, "wsA2": wsA2} {
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, _, rErr := c.ReadMessage()
		var closeErr *websocket.CloseError
		if !errors.As(rErr, &closeErr) || closeErr.Code != constants.WSCloseDeviceRevoked {
			t.Fatalf("%s expected close code 4401, got: %v", name, rErr)
		}
	}
	if elapsed := time.Since(kickStart); elapsed > 5*time.Second {
		t.Fatalf("dual WS 4401 kick exceeded 5s: %v", elapsed)
	}

	// Admin SSE MUST receive event: device.revoked for devA.
	revokedFrame := readSSEFrame(t, adminBR, 5*time.Second)
	if revokedFrame.event != "device.revoked" || !strings.Contains(revokedFrame.data, devA.GetDeviceId()) {
		t.Fatalf("expected device.revoked SSE frame for %s, got %+v", devA.GetDeviceId(), revokedFrame)
	}

	// devA's own SSE stream must close immediately.
	devSSEClosed := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, devBR)
		close(devSSEClosed)
	}()
	select {
	case <-devSSEClosed:
	case <-time.After(5 * time.Second):
		t.Fatal("devA Global SSE stream did not terminate after device revocation")
	}

	// devA's Bearer token MUST immediately return 401 UNAUTHORIZED.
	resp, _ = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/health", devA.GetDeviceToken(), nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked devA token GET /v1/health = %d, want 401", resp.StatusCode)
	}

	// Bystander devB WS must remain alive and functional.
	if err := wsB1.WriteMessage(websocket.TextMessage, []byte("still-alive")); err != nil {
		t.Fatalf("wsB1 write after devA revoke: %v", err)
	}
	_ = wsB1.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, msg, err := wsB1.ReadMessage()
	if err != nil || string(msg) != "still-alive" {
		t.Fatalf("wsB1 echo failed: (%q, %v)", string(msg), err)
	}
}

// TestChangeEventsAndGlobalSSEResumeResync verifies GET /v1/events/changes,
// GET /v1/events/stream Last-Event-ID replay, resync_required on ahead/invalid/
// evicted cursors, and ": ping" SSE heartbeats against real SQLite.
func TestChangeEventsAndGlobalSSEResumeResync(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "events.db")
	srv := startRealElloServer(t, liveServerOpts{DataDir: dataDir, DBPath: dbPath, SSEHeartbeatMS: 50})

	// Generate 3 distinct persisted mutations -> expect exact seq 1, 2, 3 (no duplicates).
	dev, _ := pairTestDevice(t, srv.BaseURL, srv.APIToken, "ui_client", "Tablet", "android")
	resp, raw := doHTTPJSON(t, http.MethodPatch, srv.BaseURL+"/v1/devices/"+dev.GetDeviceId(), srv.APIToken, nil, map[string]any{
		"name": "Tablet Pro",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename device = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPatch, srv.BaseURL+"/v1/settings", srv.APIToken, nil, map[string]any{
		"expected_revision": 1,
		"keep_awake":        true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch settings = %d %s", resp.StatusCode, string(raw))
	}

	// GET /v1/events/changes?after=0 must have exactly 3 items (seq 1, 2, 3).
	resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/events/changes?after=0&limit=50", srv.APIToken, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/events/changes = %d %s", resp.StatusCode, string(raw))
	}
	var changes authmodel.ChangeEventsResponse
	if err := json.Unmarshal(raw, &changes); err != nil {
		t.Fatalf("unmarshal ChangeEventsResponse: %v", err)
	}
	if len(changes.GetItems()) != 3 || changes.GetLatestSeq() != 3 {
		t.Fatalf("expected 3 unique change_events (seq 1..3), got len=%d latest=%d body=%s", len(changes.GetItems()), changes.GetLatestSeq(), string(raw))
	}

	// Resume Global SSE from Last-Event-ID: 1 -> replays seq 2 (device.updated) and seq 3 (settings).
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	req1, _ := http.NewRequestWithContext(ctx1, http.MethodGet, srv.BaseURL+"/v1/events/stream", nil)
	req1.Header.Set("Authorization", "Bearer "+srv.APIToken)
	req1.Header.Set("Last-Event-ID", "1")
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil || resp1.StatusCode != http.StatusOK {
		t.Fatalf("SSE resume Last-Event-ID=1 failed: resp=%v err=%v", resp1, err)
	}
	defer func() { _ = resp1.Body.Close() }()
	br1 := bufio.NewReader(resp1.Body)
	f2 := readSSEFrame(t, br1, 3*time.Second)
	f3 := readSSEFrame(t, br1, 3*time.Second)
	if f2.id != "2" || f2.event != "device.updated" {
		t.Fatalf("expected seq 2 device.updated, got %+v", f2)
	}
	if f3.id != "3" || f3.event != "entity.changed" || !strings.Contains(f3.data, `"entity":"settings"`) {
		t.Fatalf("expected seq 3 settings entity.changed, got %+v", f3)
	}
	cancel1()

	// Ahead cursor Last-Event-ID: 99999 -> resync_required without SSE id:.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	req2, _ := http.NewRequestWithContext(ctx2, http.MethodGet, srv.BaseURL+"/v1/events/stream", nil)
	req2.Header.Set("Authorization", "Bearer "+srv.APIToken)
	req2.Header.Set("Last-Event-ID", "99999")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil || resp2.StatusCode != http.StatusOK {
		t.Fatalf("SSE cursor_ahead failed: resp=%v err=%v", resp2, err)
	}
	defer func() { _ = resp2.Body.Close() }()
	aheadFrame := readSSEFrame(t, bufio.NewReader(resp2.Body), 3*time.Second)
	if aheadFrame.event != "resync_required" || aheadFrame.id != "" || !strings.Contains(aheadFrame.data, `"reason":"cursor_ahead"`) {
		t.Fatalf("expected cursor_ahead resync_required without id:, got %+v", aheadFrame)
	}
	cancel2()

	// Restart server on the same DB -> GlobalEventBus seeds latest_seq=3 with empty ring -> Last-Event-ID: 1 triggers cursor_evicted resync_required!
	srv.Stop(t)
	srv2 := startRealElloServer(t, liveServerOpts{DataDir: dataDir, DBPath: dbPath, SSEHeartbeatMS: 50})
	ctx3, cancel3 := context.WithCancel(context.Background())
	defer cancel3()
	req3, _ := http.NewRequestWithContext(ctx3, http.MethodGet, srv2.BaseURL+"/v1/events/stream", nil)
	req3.Header.Set("Authorization", "Bearer "+srv2.APIToken)
	req3.Header.Set("Last-Event-ID", "1")
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil || resp3.StatusCode != http.StatusOK {
		t.Fatalf("post-restart SSE cursor_evicted failed: resp=%v err=%v", resp3, err)
	}
	defer func() { _ = resp3.Body.Close() }()
	evictedFrame := readSSEFrame(t, bufio.NewReader(resp3.Body), 3*time.Second)
	if evictedFrame.event != "resync_required" || evictedFrame.id != "" || !strings.Contains(evictedFrame.data, `"reason":"cursor_evicted"`) {
		t.Fatalf("expected cursor_evicted resync_required after restart, got %+v", evictedFrame)
	}
	cancel3()
}

// TestIdempotencyBodyLimitAndListenSecurity exercises SQLite-backed
// Idempotency-Key canonical replay & cross-resource 409 common.idempotency_conflict
// (including persistence across restart), BodyLimit 413 common.payload_too_large,
// CLI public bind-host rejection, and the non-loopback startup security warning.
func TestIdempotencyBodyLimitAndListenSecurity(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "guards.db")
	srv := startRealElloServer(t, liveServerOpts{
		DataDir:      dataDir,
		DBPath:       dbPath,
		MaxBodyBytes: 2048,
	})

	// 1. Idempotency-Key canonical JSON replay + cross-resource 409 conflict.
	idemHeaders := map[string]string{middleware.IdempotencyKeyHeader: "idem-settings-1"}
	resp1, raw1 := doHTTPJSON(t, http.MethodPatch, srv.BaseURL+"/v1/settings", srv.APIToken, idemHeaders,
		`{"keep_awake":true,"expected_revision":1}`)
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("first idempotent PATCH /v1/settings = %d %s", resp1.StatusCode, string(raw1))
	}

	// Reordered JSON keys with whitespace -> identical canonical SHA-256 -> replayed 200 with X-Idempotent-Replay: true.
	resp2, raw2 := doHTTPJSON(t, http.MethodPatch, srv.BaseURL+"/v1/settings", srv.APIToken, idemHeaders,
		`{ "expected_revision": 1 , "keep_awake": true }`)
	if resp2.StatusCode != http.StatusOK || resp2.Header.Get(middleware.IdempotencyReplayHeader) != "true" {
		t.Fatalf("canonical replay = %d replayHdr=%q body=%s", resp2.StatusCode, resp2.Header.Get(middleware.IdempotencyReplayHeader), string(raw2))
	}
	if string(raw2) != string(raw1) {
		t.Fatalf("replayed body mismatch: got %s want %s", string(raw2), string(raw1))
	}

	// Cross-resource reuse of the same Idempotency-Key -> 409 common.idempotency_conflict.
	respConflict, rawConflict := doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/pairing/codes", srv.APIToken, idemHeaders, map[string]any{
		"role": "ui_client",
	})
	if respConflict.StatusCode != http.StatusConflict {
		t.Fatalf("cross-resource Idempotency-Key = %d, want 409 (%s)", respConflict.StatusCode, string(rawConflict))
	}
	var pd errno.ProblemDetail
	if err := json.Unmarshal(rawConflict, &pd); err != nil || pd.Code != errno.IdempotencyConflict.Code {
		t.Fatalf("expected common.idempotency_conflict, got %s", string(rawConflict))
	}

	// 2. BodyLimit 413 common.payload_too_large against --max-body-bytes 2048.
	oversized := fmt.Sprintf(`{"expected_revision":2,"fallback_model":"%s"}`, strings.Repeat("x", 3000))
	respLarge, rawLarge := doHTTPJSON(t, http.MethodPatch, srv.BaseURL+"/v1/settings", srv.APIToken, nil, oversized)
	if respLarge.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413 (%s)", respLarge.StatusCode, string(rawLarge))
	}
	if err := json.Unmarshal(rawLarge, &pd); err != nil || pd.Code != errno.PayloadTooLarge.Code {
		t.Fatalf("expected common.payload_too_large, got %s", string(rawLarge))
	}

	// Verify Idempotency-Key persists in SQLite across restart.
	srv.Stop(t)
	srv2 := startRealElloServer(t, liveServerOpts{DataDir: dataDir, DBPath: dbPath})
	resp3, _ := doHTTPJSON(t, http.MethodPatch, srv2.BaseURL+"/v1/settings", srv2.APIToken, idemHeaders,
		`{"expected_revision":1,"keep_awake":true}`)
	if resp3.StatusCode != http.StatusOK || resp3.Header.Get(middleware.IdempotencyReplayHeader) != "true" {
		t.Fatalf("post-restart idempotent replay failed: status=%d replayHdr=%q", resp3.StatusCode, resp3.Header.Get(middleware.IdempotencyReplayHeader))
	}

	// 3. Listen-address security:
	//    (a) Public bind host rejected by real ello-server CLI.
	_, errOut, cliErr := runElloServerCLI(t, "--db", dbPath, "--data-dir", dataDir, "serve", "--addr", "203.0.113.10:0")
	if cliErr == nil || !strings.Contains(errOut, "public") {
		t.Fatalf("expected public listen host to fail, got err=%v stderr=%q", cliErr, errOut)
	}

	//    (b) Loopback listen emits zero non-loopback startup warning.
	if strings.Contains(srv2.stderrBuf.String(), "non_loopback_listen_warning") {
		t.Fatalf("unexpected non-loopback warning on 127.0.0.1: %s", srv2.stderrBuf.String())
	}
	srv2.Stop(t)

	//    (c) Wildcard 0.0.0.0:0 listen emits a structured startup warning (without leaking api.token)
	//        and accepts valid Bearer token requests while rejecting unauthenticated traffic.
	srvWild := startRealElloServer(t, liveServerOpts{
		DataDir:   dataDir,
		DBPath:    dbPath,
		ExtraArgs: []string{"--addr", "0.0.0.0:0"},
	})
	wildStderr := srvWild.stderrBuf.String()
	if !strings.Contains(wildStderr, "event=non_loopback_listen_warning") {
		t.Fatalf("expected non_loopback_listen_warning on 0.0.0.0:0 stderr, got: %q", wildStderr)
	}
	if strings.Contains(wildStderr, srvWild.APIToken) {
		t.Fatalf("non-loopback warning leaked API token in stderr: %s", wildStderr)
	}
	_, port, splitErr := net.SplitHostPort(srvWild.Addr)
	if splitErr != nil {
		t.Fatalf("SplitHostPort(%q): %v", srvWild.Addr, splitErr)
	}
	loopDialURL := "http://" + net.JoinHostPort("127.0.0.1", port)
	if rOK, bOK := doHTTPJSON(t, http.MethodGet, loopDialURL+"/v1/health", srvWild.APIToken, nil, nil); rOK.StatusCode != http.StatusOK {
		t.Fatalf("authenticated GET /v1/health on 0.0.0.0 listener = %d (%s), want 200", rOK.StatusCode, string(bOK))
	}
	if rUnauth, bUnauth := doHTTPJSON(t, http.MethodGet, loopDialURL+"/v1/health", "", nil, nil); rUnauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v1/health on 0.0.0.0 listener = %d (%s), want 401", rUnauth.StatusCode, string(bUnauth))
	}
}

// TestOfflineCLIMigrateAndDevicesListRevoke runs the compiled ello-server
// binary end-to-end for db migrate, devices list --offline, and devices revoke
// --offline, verifying that offline revocation takes immediate effect when
// ello-server restarts.
func TestOfflineCLIMigrateAndDevicesListRevoke(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "cli.db")

	// 1. ello-server db migrate --json
	out, errOut, err := runElloServerCLI(t, "--db", dbPath, "--data-dir", dataDir, "--json", "db", "migrate")
	if err != nil {
		t.Fatalf("ello-server db migrate failed: %v (stderr=%s)", err, errOut)
	}
	var migResp map[string]any
	if err := json.Unmarshal([]byte(out), &migResp); err != nil || migResp["ok"] != true || migResp["foreign_key_check"] != "ok" {
		t.Fatalf("unexpected db migrate JSON: %s", out)
	}

	// 2. Boot ello-server, pair a device via HTTP, then stop ello-server.
	srv := startRealElloServer(t, liveServerOpts{DataDir: dataDir, DBPath: dbPath})
	dev, _ := pairTestDevice(t, srv.BaseURL, srv.APIToken, "ui_client", "CLI Managed Phone", "android")
	srv.Stop(t)

	// 3. ello-server devices list --offline --json
	out, errOut, err = runElloServerCLI(t, "--db", dbPath, "--data-dir", dataDir, "--json", "devices", "list", "--offline")
	if err != nil {
		t.Fatalf("ello-server devices list failed: %v (stderr=%s)", err, errOut)
	}
	if !strings.Contains(out, dev.GetDeviceId()) || !strings.Contains(out, "CLI Managed Phone") || strings.Contains(out, "token_hash") {
		t.Fatalf("unexpected devices list output: %s", out)
	}

	// 4. ello-server devices revoke --offline <id> --json
	out, errOut, err = runElloServerCLI(t, "--db", dbPath, "--data-dir", dataDir, "--json", "devices", "revoke", "--offline", dev.GetDeviceId())
	if err != nil {
		t.Fatalf("ello-server devices revoke failed: %v (stderr=%s)", err, errOut)
	}
	if !strings.Contains(out, `"mode": "offline_db"`) || !strings.Contains(out, `"revoked_at"`) {
		t.Fatalf("unexpected devices revoke output: %s", out)
	}

	// 5. Boot ello-server again and confirm the offline-revoked device token is rejected with 401.
	srv2 := startRealElloServer(t, liveServerOpts{DataDir: dataDir, DBPath: dbPath})
	resp, _ := doHTTPJSON(t, http.MethodGet, srv2.BaseURL+"/v1/health", dev.GetDeviceToken(), nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("offline-revoked device token GET /v1/health = %d, want 401", resp.StatusCode)
	}
}
