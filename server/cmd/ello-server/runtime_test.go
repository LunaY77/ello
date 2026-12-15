package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/pkg/configs"
)

func TestEnsureAPITokenSecurityAndPersistence(t *testing.T) {
	dir := t.TempDir()
	tokPath := filepath.Join(dir, "api.token")

	tok1, err := ensureAPIToken(tokPath, "")
	if err != nil || len(tok1) < 32 {
		t.Fatalf("ensureAPIToken generate = (%q, %v)", tok1, err)
	}
	tok2, err := ensureAPIToken(tokPath, "")
	if err != nil || tok2 != tok1 {
		t.Fatalf("ensureAPIToken reload = (%q, %v), want %q", tok2, err, tok1)
	}

	// Reject dangerous Windows/NTFS paths and invalid whitespace tokens.
	badPaths := []string{
		`\\?\C:\temp\api.token`,
		filepath.Join(dir, "api.token:stream"),
		filepath.Join(dir, "api.token."),
		filepath.Join(dir, "CON.token"),
		filepath.Join(dir, "NUL"),
	}
	for _, p := range badPaths {
		if _, err := ensureAPIToken(p, ""); err == nil {
			t.Fatalf("expected ensureAPIToken(%q) to fail path validation", p)
		}
	}
	if _, err := ensureAPIToken(tokPath, "bad token with space"); err == nil {
		t.Fatal("expected whitespace token override to fail validation")
	}
}

func TestValidateListenAddressRefusesPublicByDefault(t *testing.T) {
	if err := validateListenAddress("127.0.0.1:0", false, true); err != nil {
		t.Fatalf("loopback rejected: %v", err)
	}
	if err := validateListenAddress("192.168.1.10:18421", false, true); err != nil {
		t.Fatalf("LAN rejected: %v", err)
	}
	if err := validateListenAddress("203.0.113.10:18421", false, true); err == nil {
		t.Fatal("expected public bind host to be rejected when refusePublic=true")
	}
	if err := validateListenAddress("203.0.113.10:18421", true, true); err == nil {
		t.Fatal("expected refusePublic=true to override allowPublic=true")
	}
	if err := validateListenAddress("203.0.113.10:18421", true, false); err != nil {
		t.Fatalf("expected explicit allowPublic=true && refusePublic=false to pass: %v", err)
	}
}

func TestElloServerCLIMigrateAndOfflineDevicesSubcommands(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "ello.db")

	execCLI := func(args ...string) (string, error) {
		var stdout, stderr bytes.Buffer
		cmd := newRootCmd(&stdout, &stderr)
		cmd.SetArgs(args)
		err := cmd.Execute()
		return stdout.String(), err
	}

	// 1. CLI-002: ello-server db migrate --json
	out, err := execCLI("--db", dbPath, "--data-dir", dir, "--json", "db", "migrate")
	if err != nil {
		t.Fatalf("db migrate failed: %v (out=%s)", err, out)
	}
	var migResp map[string]any
	if err := json.Unmarshal([]byte(out), &migResp); err != nil || migResp["ok"] != true || migResp["foreign_key_check"] != "ok" {
		t.Fatalf("unexpected db migrate JSON: %s (err=%v)", out, err)
	}

	// 2. CLI-004: ello-server devices list --offline --json (initially empty)
	out, err = execCLI("--db", dbPath, "--data-dir", dir, "--json", "devices", "list", "--offline")
	if err != nil {
		t.Fatalf("devices list empty failed: %v", err)
	}
	if !strings.Contains(out, `"items"`) {
		t.Fatalf("unexpected empty devices list JSON: %s", out)
	}

	// 3. Seed one paired device through a live ServerRuntime, then shut it down.
	cfg := defaultServerConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Server.SSEHeartbeatIntervalMS = 50
	cfg.Database.Path = dbPath

	ctx := context.Background()
	rt, err := NewServerRuntime(ctx, RuntimeOptions{
		Config:        cfg,
		DataDir:       dir,
		TokenOverride: "cli-test-admin-token",
		RefusePublic:  true,
	})
	if err != nil {
		t.Fatalf("NewServerRuntime: %v", err)
	}
	codeResp, err := rt.Devices.CreatePairingCode(ctx, &authmodel.CreatePairingCodeRequest{
		Role:          "ui_client",
		TtlSeconds:    300,
		TransportHint: "direct",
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

	// 4. CLI-004: devices list --offline --json returns the persisted device without token_hash.
	out, err = execCLI("--db", dbPath, "--data-dir", dir, "--json", "devices", "list", "--offline")
	if err != nil {
		t.Fatalf("devices list failed: %v", err)
	}
	if !strings.Contains(out, exResp.GetDeviceId()) || strings.Contains(out, "token_hash") {
		t.Fatalf("unexpected devices list output: %s", out)
	}

	// 5. CLI-005: devices revoke <id> --offline --json marks device revoked directly in SQLite.
	out, err = execCLI("--db", dbPath, "--data-dir", dir, "--json", "devices", "revoke", "--offline", exResp.GetDeviceId())
	if err != nil {
		t.Fatalf("devices revoke failed: %v (out=%s)", err, out)
	}
	if !strings.Contains(out, `"mode": "offline_db"`) || !strings.Contains(out, `"revoked_at"`) {
		t.Fatalf("unexpected devices revoke JSON: %s", out)
	}

	// Active-only list now excludes revoked device; --all includes it.
	outActive, err := execCLI("--db", dbPath, "--data-dir", dir, "--json", "devices", "list", "--offline")
	if err != nil || strings.Contains(outActive, exResp.GetDeviceId()) {
		t.Fatalf("expected active list to exclude revoked device, got: %s (err=%v)", outActive, err)
	}
	outAll, err := execCLI("--db", dbPath, "--data-dir", dir, "--json", "devices", "list", "--offline", "--all")
	if err != nil || !strings.Contains(outAll, exResp.GetDeviceId()) {
		t.Fatalf("expected --all list to include revoked device, got: %s (err=%v)", outAll, err)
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
	var readyBuf bytes.Buffer
	rt, err := NewServerRuntime(context.Background(), RuntimeOptions{
		Config:        cfg,
		DataDir:       dir,
		TokenOverride: "shutdown-admin-token",
		RefusePublic:  true,
		ReadyFile:     readyFile,
		ReadyWriter:   &readyBuf,
	})
	if err != nil {
		t.Fatalf("NewServerRuntime: %v", err)
	}

	serveCtx, cancelServe := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- rt.Serve(serveCtx)
	}()

	// Wait for ready file creation without fixed sleep.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, statErr := os.Stat(readyFile); statErr == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, statErr := os.Stat(readyFile); statErr != nil {
		t.Fatalf("ready file not written: %v", statErr)
	}

	// Open a live Global SSE stream, then trigger graceful shutdown.
	sseReq, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, rt.BaseURL+"/v1/events/stream", nil)
	sseReq.Header.Set("Authorization", "Bearer shutdown-admin-token")
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil || sseResp.StatusCode != http.StatusOK {
		t.Fatalf("open SSE failed: resp=%v err=%v", sseResp, err)
	}
	defer func() { _ = sseResp.Body.Close() }()

	// Read one heartbeat comment so the stream is confirmed live.
	br := bufio.NewReader(sseResp.Body)
	line, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, ":") {
		t.Fatalf("expected heartbeat comment line, got (%q, %v)", line, err)
	}

	cancelServe()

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
}
