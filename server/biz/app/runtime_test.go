package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/pkg/configs"
)

func TestEnsureAPITokenSecurityAndPersistence(t *testing.T) {
	dir := t.TempDir()
	tokPath := filepath.Join(dir, "api.token")

	tok1, err := EnsureAPIToken(tokPath, "")
	if err != nil || len(tok1) < 32 {
		t.Fatalf("EnsureAPIToken generate = (%q, %v)", tok1, err)
	}
	tok2, err := EnsureAPIToken(tokPath, "")
	if err != nil || tok2 != tok1 {
		t.Fatalf("EnsureAPIToken reload = (%q, %v), want %q", tok2, err, tok1)
	}

	badPaths := []string{
		`\\?\C:\temp\api.token`,
		`C:api.token`,
		filepath.Join(dir, "api.token:stream"),
		filepath.Join(dir, "api.token."),
		filepath.Join(dir, "CON.token"),
		filepath.Join(dir, "NUL"),
	}
	for _, p := range badPaths {
		if _, err := EnsureAPIToken(p, ""); err == nil {
			t.Fatalf("expected EnsureAPIToken(%q) to fail path validation", p)
		}
	}
	if _, err := EnsureAPIToken(tokPath, "bad token with space"); err == nil {
		t.Fatal("expected whitespace token override to fail validation")
	}
}

func TestEnsureAPITokenConcurrentColdStartConverges(t *testing.T) {
	const (
		rounds  = 5
		workers = 12
	)
	for round := range rounds {
		tokPath := filepath.Join(t.TempDir(), "api.token")
		start := make(chan struct{})
		tokens := make([]string, workers)
		errs := make([]error, workers)
		var wg sync.WaitGroup
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				tokens[idx], errs[idx] = EnsureAPIToken(tokPath, "")
			}(i)
		}
		close(start)
		wg.Wait()

		diskRaw, err := os.ReadFile(tokPath)
		if err != nil {
			t.Fatalf("round %d: read persisted api.token: %v", round, err)
		}
		diskToken := strings.TrimSpace(string(diskRaw))
		if len(diskToken) < 32 {
			t.Fatalf("round %d: unexpected persisted token %q", round, diskToken)
		}
		for i := range workers {
			if errs[i] != nil {
				t.Fatalf("round %d worker %d error: %v", round, i, errs[i])
			}
			if tokens[i] != diskToken {
				t.Fatalf("round %d worker %d token = %q, want disk token %q", round, i, tokens[i], diskToken)
			}
		}
	}
}

func TestValidateListenAddressRefusesPublicByDefault(t *testing.T) {
	if err := ValidateListenAddress("127.0.0.1:0", false, true); err != nil {
		t.Fatalf("loopback rejected: %v", err)
	}
	if err := ValidateListenAddress("0.0.0.0:18421", false, true); err != nil {
		t.Fatalf("wildcard rejected: %v", err)
	}
	if err := ValidateListenAddress("192.168.1.10:18421", false, true); err != nil {
		t.Fatalf("LAN rejected: %v", err)
	}
	if err := ValidateListenAddress("100.64.1.10:18421", false, true); err != nil {
		t.Fatalf("Tailscale rejected: %v", err)
	}
	if err := ValidateListenAddress("203.0.113.10:18421", false, true); err == nil {
		t.Fatal("expected public bind host to be rejected when refusePublic=true")
	}
	if err := ValidateListenAddress("203.0.113.10:18421", false, false); err == nil {
		t.Fatal("expected public bind host to be rejected when allowPublic=false even if refusePublic=false")
	}
	if err := ValidateListenAddress("203.0.113.10:18421", true, true); err == nil {
		t.Fatal("expected refusePublic=true to override allowPublic=true")
	}
	if err := ValidateListenAddress("203.0.113.10:18421", true, false); err != nil {
		t.Fatalf("expected explicit allowPublic=true && refusePublic=false to pass: %v", err)
	}
}

func TestElloServerCLIMigrateAndOfflineDevicesSubcommands(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "ello.db")

	execCLI := func(args ...string) (string, error) {
		var stdout, stderr bytes.Buffer
		cmd := NewCLI("0.1.0-test", &stdout, &stderr)
		cmd.SetArgs(args)
		err := cmd.Execute()
		return stdout.String(), err
	}

	out, err := execCLI("--db", dbPath, "--data-dir", dir, "--json", "db", "migrate")
	if err != nil {
		t.Fatalf("db migrate failed: %v (out=%s)", err, out)
	}
	var migResp map[string]any
	if err := json.Unmarshal([]byte(out), &migResp); err != nil || migResp["ok"] != true || migResp["foreign_key_check"] != "ok" {
		t.Fatalf("unexpected db migrate JSON: %s (err=%v)", out, err)
	}

	out, err = execCLI("--db", dbPath, "--data-dir", dir, "--json", "devices", "list", "--offline")
	if err != nil {
		t.Fatalf("devices list empty failed: %v", err)
	}
	if !strings.Contains(out, `"items"`) {
		t.Fatalf("unexpected empty devices list JSON: %s", out)
	}

	cfg := DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Server.SSEHeartbeatIntervalMS = 50
	cfg.Database.Path = dbPath

	ctx := context.Background()
	rt, err := New(ctx, Options{
		Config:        cfg,
		DataDir:       dir,
		TokenOverride: "cli-test-admin-token",
		RefusePublic:  true,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	ttl := int32(300)
	hint := "direct"
	codeResp, err := rt.Devices.CreatePairingCode(ctx, &authmodel.CreatePairingCodeRequest{
		Role:          "ui_client",
		TtlSeconds:    &ttl,
		TransportHint: &hint,
	})
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	parsed, err := authsvc.ParsePairingURI(codeResp.GetUri())
	if err != nil {
		t.Fatalf("ParsePairingURI: %v", err)
	}
	exResp, err := rt.Devices.ExchangePairingCode(ctx, &authmodel.PairingExchangeRequest{
		Code:       parsed.Code,
		Challenge:  authsvc.B64URLEncodeNoPad([]byte("0123456789abcdef")),
		DeviceName: "Offline CLI Phone",
		Platform:   "android",
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("ExchangePairingCode: %v", err)
	}
	if err := rt.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	out, err = execCLI("--db", dbPath, "--data-dir", dir, "--json", "devices", "list", "--offline")
	if err != nil {
		t.Fatalf("devices list failed: %v", err)
	}
	if !strings.Contains(out, exResp.GetDeviceId()) || strings.Contains(out, "token_hash") {
		t.Fatalf("unexpected devices list output: %s", out)
	}

	out, err = execCLI("--db", dbPath, "--data-dir", dir, "--json", "devices", "revoke", "--offline", exResp.GetDeviceId())
	if err != nil {
		t.Fatalf("devices revoke failed: %v (out=%s)", err, out)
	}
	if !strings.Contains(out, `"mode": "offline_db"`) || !strings.Contains(out, `"revoked_at"`) {
		t.Fatalf("unexpected devices revoke JSON: %s", out)
	}

	outActive, err := execCLI("--db", dbPath, "--data-dir", dir, "--json", "devices", "list", "--offline")
	if err != nil || strings.Contains(outActive, exResp.GetDeviceId()) {
		t.Fatalf("expected active list to exclude revoked device, got: %s (err=%v)", outActive, err)
	}
	outAll, err := execCLI("--db", dbPath, "--data-dir", dir, "--json", "devices", "list", "--offline", "--all")
	if err != nil || !strings.Contains(outAll, exResp.GetDeviceId()) {
		t.Fatalf("expected --all list to include revoked device, got: %s (err=%v)", outAll, err)
	}

	if _, err := execCLI("--db", dbPath, "--data-dir", dir, "devices", "list", "--offline=false"); err == nil {
		t.Fatal("expected devices list --offline=false to return an explicit error")
	}
	if _, err := execCLI("--db", dbPath, "--data-dir", dir, "devices", "revoke", "--offline=false", exResp.GetDeviceId()); err == nil {
		t.Fatal("expected devices revoke --offline=false to return an explicit error")
	}
}

func TestServerRuntimeGracefulShutdownCancelsActiveSSEAndDrains(t *testing.T) {
	dir := t.TempDir()
	cfg := &configs.Config{
		Server: configs.ServerConfig{
			Addr:                   "127.0.0.1:0",
			Mode:                   "test",
			SSEHeartbeatIntervalMS: 50,
			ReadTimeoutMS:          5000,
			MaxBodyBytes:           1024 * 1024,
		},
		Database: configs.DatabaseConfig{
			Path:               filepath.Join(dir, "shutdown.db"),
			WriterMaxOpenConns: 1,
			ReaderMaxOpenConns: 4,
			BusyTimeoutMS:      5000,
			SlowTxWarnMS:       100,
		},
		Telemetry: configs.TelemetryConfig{
			ServiceName: "ello-server-test",
		},
	}

	readyFile := filepath.Join(dir, "ready.json")
	readyReader, readyWriter := io.Pipe()
	defer func() {
		_ = readyReader.Close()
		_ = readyWriter.Close()
	}()

	rt, err := New(context.Background(), Options{
		Config:        cfg,
		DataDir:       dir,
		TokenOverride: "shutdown-admin-token",
		RefusePublic:  true,
		ReadyFile:     readyFile,
		ReadyWriter:   readyWriter,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	codeResp, err := rt.Devices.CreatePairingCode(context.Background(), &authmodel.CreatePairingCodeRequest{
		Role: "ui_client",
	})
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	parsedPair, err := authsvc.ParsePairingURI(codeResp.GetUri())
	if err != nil {
		t.Fatalf("ParsePairingURI: %v", err)
	}
	exResp, err := rt.Devices.ExchangePairingCode(context.Background(), &authmodel.PairingExchangeRequest{
		Code:       parsedPair.Code,
		Challenge:  authsvc.B64URLEncodeNoPad([]byte("shutdown-chal-12")),
		DeviceName: "Shutdown WS Client",
		Platform:   "macos",
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("ExchangePairingCode: %v", err)
	}

	readyCh := make(chan ReadyEvent, 1)
	go func() {
		sc := bufio.NewScanner(readyReader)
		for sc.Scan() {
			var ev ReadyEvent
			if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Event == "server_listening" {
				readyCh <- ev
				return
			}
		}
	}()

	serveCtx, cancelServe := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- rt.Serve(serveCtx)
	}()

	select {
	case <-readyCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server_listening on ReadyWriter")
	}
	if _, statErr := os.Stat(readyFile); statErr != nil {
		t.Fatalf("ready file not written before server_listening: %v", statErr)
	}

	wsHdr := http.Header{}
	wsHdr.Set("Authorization", "Bearer "+exResp.GetDeviceToken())
	wsConn, wsResp, err := websocket.DefaultDialer.Dial("ws://"+rt.Addr+"/v1/ws", wsHdr)
	if wsResp != nil && wsResp.Body != nil {
		_ = wsResp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial /v1/ws: %v", err)
	}
	defer func() { _ = wsConn.Close() }()
	if err := wsConn.WriteMessage(websocket.TextMessage, []byte("ping-before-shutdown")); err != nil {
		t.Fatalf("ws write: %v", err)
	}
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, got, err := wsConn.ReadMessage(); err != nil || string(got) != "ping-before-shutdown" {
		t.Fatalf("ws echo = (%q, %v)", string(got), err)
	}
	if !rt.Hub.HasDeviceConnections(exResp.GetDeviceId()) {
		t.Fatal("expected Hub.HasDeviceConnections=true while WS is open")
	}

	sseReq, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, rt.BaseURL+"/v1/events/stream", nil)
	sseReq.Header.Set("Authorization", "Bearer shutdown-admin-token")
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil || sseResp.StatusCode != http.StatusOK {
		t.Fatalf("open SSE failed: resp=%v err=%v", sseResp, err)
	}
	defer func() { _ = sseResp.Body.Close() }()

	br := bufio.NewReader(sseResp.Body)
	line, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, ":") {
		t.Fatalf("expected heartbeat comment line, got (%q, %v)", line, err)
	}

	cancelServe()

	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, wsCloseErr := wsConn.ReadMessage()
	var closeErr *websocket.CloseError
	if !errors.As(wsCloseErr, &closeErr) || closeErr.Code != websocket.CloseGoingAway {
		t.Fatalf("expected WS close code 1001 Going Away on shutdown, got: %v", wsCloseErr)
	}

	sseClosed := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, br)
		close(sseClosed)
	}()
	select {
	case <-sseClosed:
	case <-time.After(3 * time.Second):
		t.Fatal("active Global SSE stream did not close on graceful server shutdown")
	}

	select {
	case serveErr := <-serveDone:
		if serveErr != nil {
			t.Fatalf("Serve returned error on graceful shutdown: %v", serveErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not exit after cancel")
	}

	if rt.Hub.HasDeviceConnections(exResp.GetDeviceId()) {
		t.Fatal("expected Hub.HasDeviceConnections=false after graceful shutdown")
	}
}
