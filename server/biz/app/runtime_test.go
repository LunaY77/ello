package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	hertzapp "github.com/cloudwego/hertz/pkg/app"
	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/middleware"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/pkg/configs"
	"github.com/LunaY77/ello/server/pkg/errno"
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

type stubListenAddr struct {
	network string
	value   string
}

func (a stubListenAddr) Network() string { return a.network }
func (a stubListenAddr) String() string  { return a.value }

func TestIsLoopbackOrUnixListenAddr(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		addr net.Addr
		want bool
	}{
		{name: "ipv4_loopback", addr: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 18421}, want: true},
		{name: "ipv6_loopback", addr: &net.TCPAddr{IP: net.ParseIP("::1"), Port: 18421}, want: true},
		{name: "ipv4_mapped_loopback", addr: &net.TCPAddr{IP: net.ParseIP("::ffff:127.0.0.1"), Port: 18421}, want: true},
		{name: "unix_socket", addr: &net.UnixAddr{Name: "/tmp/ello.sock", Net: "unix"}, want: true},
		{name: "custom_unix", addr: stubListenAddr{network: "unix", value: "/tmp/ello.sock"}, want: true},
		{name: "wildcard_ipv4", addr: &net.TCPAddr{IP: net.IPv4zero, Port: 18421}, want: false},
		{name: "wildcard_ipv6", addr: &net.TCPAddr{IP: net.IPv6zero, Port: 18421}, want: false},
		{name: "lan_ipv4", addr: &net.TCPAddr{IP: net.ParseIP("192.168.1.10"), Port: 18421}, want: false},
		{name: "tailscale_ipv4", addr: &net.TCPAddr{IP: net.ParseIP("100.64.1.10"), Port: 18421}, want: false},
		{name: "public_ipv4", addr: &net.TCPAddr{IP: net.ParseIP("203.0.113.10"), Port: 18421}, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isLoopbackOrUnixListenAddr(tc.addr); got != tc.want {
				t.Fatalf("isLoopbackOrUnixListenAddr(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

func TestNonLoopbackStartupWarningAndAuthenticatedRequests(t *testing.T) {
	ctx := context.Background()

	// 1. Listening on 127.0.0.1 emits zero non-loopback warnings.
	loopDir := t.TempDir()
	loopCfg := DefaultConfig()
	loopCfg.Server.Addr = "127.0.0.1:0"
	loopCfg.Database.Path = filepath.Join(loopDir, "loop.db")
	var loopErrBuf bytes.Buffer
	loopApp, err := New(ctx, Options{
		Config:        loopCfg,
		DataDir:       loopDir,
		TokenOverride: "loopback-secret-token-value",
		RefusePublic:  true,
		ErrorWriter:   &loopErrBuf,
	})
	if err != nil {
		t.Fatalf("app.New (loopback): %v", err)
	}
	t.Cleanup(func() { _ = loopApp.Shutdown(context.Background()) })
	if strings.Contains(loopErrBuf.String(), "non_loopback_listen_warning") {
		t.Fatalf("expected zero non-loopback warnings on 127.0.0.1, got: %s", loopErrBuf.String())
	}

	// 2. Listening on 0.0.0.0 emits one structured warning without leaking the API token,
	//    while allowing authenticated Bearer requests (including from non-loopback peers)
	//    and continuing to restrict RoleAgentRun ert_ tokens to loopback/UDS.
	wildDir := t.TempDir()
	wildCfg := DefaultConfig()
	wildCfg.Server.Addr = "0.0.0.0:0"
	wildCfg.Database.Path = filepath.Join(wildDir, "wild.db")
	const secretToken = "nonloop-secret-admin-token-987654"
	var wildErrBuf bytes.Buffer
	wildApp, err := New(ctx, Options{
		Config:        wildCfg,
		DataDir:       wildDir,
		TokenOverride: secretToken,
		RefusePublic:  true,
		ErrorWriter:   &wildErrBuf,
	})
	if err != nil {
		t.Fatalf("app.New (0.0.0.0): %v", err)
	}
	t.Cleanup(func() { _ = wildApp.Shutdown(context.Background()) })

	warnOut := wildErrBuf.String()
	if !strings.Contains(warnOut, "level=WARN") || !strings.Contains(warnOut, "event=non_loopback_listen_warning") || !strings.Contains(warnOut, "listen_addr=") {
		t.Fatalf("expected structured non-loopback startup warning, got: %q", warnOut)
	}
	if strings.Contains(warnOut, secretToken) {
		t.Fatalf("startup warning leaked API token: %s", warnOut)
	}

	// Non-loopback peer carrying a valid admin Bearer token succeeds (supports reverse proxies).
	rcOK := hertzapp.NewContext(0)
	rcOK.Request.SetMethod(http.MethodGet)
	rcOK.Request.SetRequestURI("/v1/health")
	rcOK.Request.Header.Set("Authorization", "Bearer "+secretToken)
	rcOK.SetConn(fakeVerifierPeerConn{remote: &net.TCPAddr{IP: net.ParseIP("203.0.113.10"), Port: 54321}})
	wildApp.Hertz.ServeHTTP(ctx, rcOK)
	if rcOK.Response.StatusCode() != http.StatusOK {
		t.Fatalf("authenticated non-loopback GET /v1/health = %d, want 200 (body=%s)", rcOK.Response.StatusCode(), string(rcOK.Response.Body()))
	}

	// Missing Bearer token is still rejected with 401 MISSING_AUTH.
	rcUnauth := hertzapp.NewContext(0)
	rcUnauth.Request.SetMethod(http.MethodGet)
	rcUnauth.Request.SetRequestURI("/v1/health")
	rcUnauth.SetConn(fakeVerifierPeerConn{remote: &net.TCPAddr{IP: net.ParseIP("203.0.113.10"), Port: 54321}})
	wildApp.Hertz.ServeHTTP(ctx, rcUnauth)
	if rcUnauth.Response.StatusCode() != http.StatusUnauthorized {
		t.Fatalf("unauthenticated non-loopback GET /v1/health = %d, want 401 (body=%s)", rcUnauth.Response.StatusCode(), string(rcUnauth.Response.Body()))
	}

	// RoleAgentRun ert_ token from non-loopback peer remains strictly locked to loopback/UDS (403).
	runTok, err := wildApp.RunTokens.Issue(workitem.InternalCallerScope{
		RunID:     "run_nonloop_1",
		SessionID: "sess_nonloop_1",
		BotID:     "bot_nonloop_1",
	}, 5*time.Minute)
	if err != nil {
		t.Fatalf("Issue run token: %v", err)
	}
	defer wildApp.RunTokens.Revoke(runTok)

	rcAgent := hertzapp.NewContext(0)
	rcAgent.Request.SetMethod(http.MethodGet)
	rcAgent.Request.SetRequestURI("/v1/whoami")
	rcAgent.Request.Header.Set("Authorization", "Bearer "+runTok)
	rcAgent.Request.Header.Set("X-Forwarded-For", "127.0.0.1")
	rcAgent.SetConn(fakeVerifierPeerConn{remote: &net.TCPAddr{IP: net.ParseIP("192.168.1.50"), Port: 54321}})
	wildApp.Hertz.ServeHTTP(ctx, rcAgent)
	if rcAgent.Response.StatusCode() != http.StatusForbidden {
		t.Fatalf("non-loopback ert_ GET /v1/whoami = %d, want 403 (body=%s)", rcAgent.Response.StatusCode(), string(rcAgent.Response.Body()))
	}
	var env errno.Envelope
	if err := json.Unmarshal(rcAgent.Response.Body(), &env); err != nil || env.Error.Details["reason"] != "agent_run_loopback_required" {
		t.Fatalf("expected agent_run_loopback_required 403 envelope, got: %s", string(rcAgent.Response.Body()))
	}
	if !strings.HasPrefix(runTok, middleware.AgentRunTokenPrefix) {
		t.Fatalf("expected run token prefix %q, got %q", middleware.AgentRunTokenPrefix, runTok)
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
	discPath := filepath.Join(dir, "run", "server.json")
	discRaw, discErr := os.ReadFile(discPath)
	if discErr != nil {
		t.Fatalf("server discovery file not written before server_listening: %v", discErr)
	}
	var discInfo serverDiscoveryFile
	if uErr := json.Unmarshal(discRaw, &discInfo); uErr != nil {
		t.Fatalf("unmarshal server discovery file: %v", uErr)
	}
	if discInfo.URL != rt.BaseURL || discInfo.PID != os.Getpid() || discInfo.StartedAt == "" {
		t.Fatalf("unexpected server discovery file content: %+v (want url=%q pid=%d)", discInfo, rt.BaseURL, os.Getpid())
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
	if _, statErr := os.Stat(discPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected server discovery file %q to be removed on clean shutdown, statErr=%v", discPath, statErr)
	}
}

func TestNormalizeLoopbackPublicURLAndDiscoveryPIDGuard(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"http://127.0.0.1:8765", "http://127.0.0.1:8765"},
		{"http://0.0.0.0:8765", "http://127.0.0.1:8765"},
		{"http://[::]:8765", "http://[::1]:8765"},
		{"http://localhost:18421/", "http://localhost:18421"},
		{"http://203.0.113.10:8765", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := normalizeLoopbackPublicURL(tc.in); got != tc.want {
			t.Fatalf("normalizeLoopbackPublicURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	dir := t.TempDir()
	discPath := filepath.Join(dir, "run", "server.json")
	if err := os.MkdirAll(filepath.Dir(discPath), 0o700); err != nil {
		t.Fatalf("mkdir run dir: %v", err)
	}
	otherPayload := `{"url":"http://127.0.0.1:9999","pid":99999999,"started_at":"2026-12-19T00:00:00Z"}`
	if err := os.WriteFile(discPath, []byte(otherPayload), 0o600); err != nil {
		t.Fatalf("write other pid discovery file: %v", err)
	}
	a := &App{domains: &domainBundle{dataDir: dir}}
	a.cleanupServerDiscoveryFile()
	if _, err := os.Stat(discPath); err != nil {
		t.Fatalf("cleanupServerDiscoveryFile must not delete discovery file owned by another PID: %v", err)
	}
}

func TestServerDiscoveryRejectsSymlinkedRunDirAndFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink test; Windows reparse-point coverage lives in pkg/safefs")
	}

	// Case 1: symlinked run/ directory must be rejected on both write and cleanup,
	// leaving any target file outside dataDir untouched.
	dataDir1 := t.TempDir()
	outsideDir := t.TempDir()
	outsidePayload := []byte(`{"url":"http://127.0.0.1:18765","pid":` + strconv.Itoa(os.Getpid()) + `,"started_at":"2026-12-19T00:00:00Z"}`)
	outsideFile := filepath.Join(outsideDir, "server.json")
	if err := os.WriteFile(outsideFile, outsidePayload, 0o600); err != nil {
		t.Fatalf("write outside target: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(dataDir1, "run")); err != nil {
		t.Fatalf("symlink run dir: %v", err)
	}

	app1 := &App{BaseURL: "http://127.0.0.1:18765", domains: &domainBundle{dataDir: dataDir1}}
	if err := app1.writeServerDiscoveryFile(); err == nil {
		t.Fatal("writeServerDiscoveryFile must reject symlinked run/ directory")
	}
	app1.cleanupServerDiscoveryFile()
	gotOutside, err := os.ReadFile(outsideFile)
	if err != nil || string(gotOutside) != string(outsidePayload) {
		t.Fatalf("symlinked run/ cleanup must not touch outside target file: got=%q err=%v", string(gotOutside), err)
	}

	// Case 2: real run/ directory with symlinked run/server.json must be rejected
	// on both write and cleanup, leaving both symlink target and symlink untouched.
	dataDir2 := t.TempDir()
	runDir2 := filepath.Join(dataDir2, "run")
	if err := os.MkdirAll(runDir2, 0o700); err != nil {
		t.Fatalf("mkdir runDir2: %v", err)
	}
	victimFile := filepath.Join(outsideDir, "victim.json")
	if err := os.WriteFile(victimFile, outsidePayload, 0o600); err != nil {
		t.Fatalf("write victim file: %v", err)
	}
	symlinkDisc := filepath.Join(runDir2, "server.json")
	if err := os.Symlink(victimFile, symlinkDisc); err != nil {
		t.Fatalf("symlink server.json: %v", err)
	}

	app2 := &App{BaseURL: "http://127.0.0.1:18765", domains: &domainBundle{dataDir: dataDir2}}
	if err := app2.writeServerDiscoveryFile(); err == nil {
		t.Fatal("writeServerDiscoveryFile must reject symlinked run/server.json")
	}
	app2.cleanupServerDiscoveryFile()
	if _, lErr := os.Lstat(symlinkDisc); lErr != nil {
		t.Fatalf("cleanupServerDiscoveryFile must refuse symlinked server.json instead of unlinking it: %v", lErr)
	}
	gotVictim, err := os.ReadFile(victimFile)
	if err != nil || string(gotVictim) != string(outsidePayload) {
		t.Fatalf("symlinked server.json must not mutate or remove victim target: got=%q err=%v", string(gotVictim), err)
	}
}

// TestRealCLIBinaryBridgeFlowL1 executes a compiled `ello` binary (supplied via
// ELLO_L1_CLI_BIN) against a live ello-server App listening on a non-default
// port with real MintRunSubprocessEnv tokens, verifying all internal bridge
// commands, cross-Bot sharing, orphan needs_you 422 guard, and zero ELLO_API_TOKEN leak.
func TestRealCLIBinaryBridgeFlowL1(t *testing.T) {
	cliBin := strings.TrimSpace(os.Getenv("ELLO_L1_CLI_BIN"))
	if cliBin == "" {
		t.Skip("set ELLO_L1_CLI_BIN to a compiled ello binary to run dual-binary L1 live verification")
	}

	ctx := context.Background()
	dir := t.TempDir()
	cfg := DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(dir, "ello.db")

	readyReader, readyWriter := io.Pipe()
	defer func() {
		_ = readyReader.Close()
		_ = readyWriter.Close()
	}()

	rt, err := New(ctx, Options{
		Config:        cfg,
		DataDir:       dir,
		TokenOverride: "l1_master_secret_token_do_not_leak",
		RefusePublic:  true,
		ReadyWriter:   readyWriter,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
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

	serveCtx, cancelServe := context.WithCancel(ctx)
	serveDone := make(chan error, 1)
	go func() { serveDone <- rt.Serve(serveCtx) }()
	defer func() {
		cancelServe()
		if sErr := <-serveDone; sErr != nil {
			t.Errorf("Serve error on shutdown: %v", sErr)
		}
	}()

	select {
	case <-readyCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server_listening")
	}

	botA, err := rt.domains.botSvc.Create(ctx, botsvc.CreateBotInput{Name: "L1Alpha", Role: "Lead"})
	if err != nil {
		t.Fatalf("create L1Alpha: %v", err)
	}
	botB, err := rt.domains.botSvc.Create(ctx, botsvc.CreateBotInput{Name: "L1Beta", Role: "Reviewer"})
	if err != nil {
		t.Fatalf("create L1Beta: %v", err)
	}
	now := rt.DB.NowISO()
	for _, r := range []*model.Run{
		{ID: "run_l1_a", SessionID: *botA.HomeSessionID, BotID: botA.ID, HarnessID: "native", Status: "running", TriggerKind: "user", Priority: 0, CreatedAt: now},
		{ID: "run_l1_b", SessionID: *botB.HomeSessionID, BotID: botB.ID, HarnessID: "native", Status: "running", TriggerKind: "user", Priority: 0, CreatedAt: now},
	} {
		if err := rt.DB.WriterQuery.Run.WithContext(ctx).Create(r); err != nil {
			t.Fatalf("seed run %s: %v", r.ID, err)
		}
	}

	envA, _, cleanA := MintRunSubprocessEnv(ctx, rt.DB, rt.RunTokens, rt.InternalURL, scheduler.RunExecRequest{
		RunID: "run_l1_a", SessionID: *botA.HomeSessionID, BotID: botA.ID,
	}, rt.BaseURL)
	defer cleanA()
	envB, _, cleanB := MintRunSubprocessEnv(ctx, rt.DB, rt.RunTokens, rt.InternalURL, scheduler.RunExecRequest{
		RunID: "run_l1_b", SessionID: *botB.HomeSessionID, BotID: botB.ID,
	}, rt.BaseURL)
	defer cleanB()

	if _, leaked := envA["ELLO_API_TOKEN"]; leaked {
		t.Fatal("ELLO_API_TOKEN leaked into MintRunSubprocessEnv")
	}
	if envA["ELLO_URL"] != rt.BaseURL {
		t.Fatalf("ELLO_URL = %q, want %q", envA["ELLO_URL"], rt.BaseURL)
	}

	runCLI := func(envMap map[string]string, args ...string) (string, string, error) {
		c := exec.CommandContext(ctx, cliBin, args...)
		env := []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + dir,
			"USERPROFILE=" + dir,
			"ELLO_DATA_DIR=" + dir,
			"ELLO_HOME=" + dir,
		}
		for k, v := range envMap {
			env = append(env, k+"="+v)
		}
		c.Env = env
		var outBuf, errBuf strings.Builder
		c.Stdout = &outBuf
		c.Stderr = &errBuf
		err := c.Run()
		return outBuf.String(), errBuf.String(), err
	}

	// 1. ello doctor in scoped bridge env reports ok=true and bridge_run_token (scoped agent run).
	if out, errOut, err := runCLI(envA, "doctor", "--json"); err != nil || !strings.Contains(out, `"ok": true`) || !strings.Contains(out, "bridge_run_token (scoped agent run)") {
		t.Fatalf("ello doctor failed: err=%v stdout=%s stderr=%s", err, out, errOut)
	}
	// 2. ello bot list routes via /internal/v1/bots.
	if out, errOut, err := runCLI(envA, "bot", "list", "--json"); err != nil || !strings.Contains(out, "L1Alpha") || !strings.Contains(out, "L1Beta") {
		t.Fatalf("ello bot list failed: err=%v stdout=%s stderr=%s", err, out, errOut)
	}
	// 3. Zero ELLO_API_TOKEN leak: ello devices list (public admin route) MUST fail 401 MISSING_AUTH without auto-loading disk api.token!
	if out, errOut, err := runCLI(envA, "devices", "list", "--json"); err == nil || !strings.Contains(errOut, "MISSING_AUTH") {
		t.Fatalf("SECURITY VIOLATION: expected 401 MISSING_AUTH on public admin route in bridge run, got err=%v stdout=%s stderr=%s", err, out, errOut)
	}
	// 4. ello whoami + ello session show + ello ask + ello ask list.
	if out, errOut, err := runCLI(envA, "whoami", "--json"); err != nil || !strings.Contains(out, `"name": "L1Alpha"`) || !strings.Contains(out, rt.BaseURL) {
		t.Fatalf("ello whoami failed: err=%v stdout=%s stderr=%s", err, out, errOut)
	}
	if out, errOut, err := runCLI(envA, "ask", "--question", "Approve L1?", "--option", "Yes", "--option", "No", "--recommended", "Yes", "--json"); err != nil || !strings.Contains(out, `"status": "pending"`) {
		t.Fatalf("ello ask failed: err=%v stdout=%s stderr=%s", err, out, errOut)
	}
	if out, errOut, err := runCLI(envA, "ask", "list", "--state", "pending", "--json"); err != nil || !strings.Contains(out, "Approve L1?") {
		t.Fatalf("ello ask list failed: err=%v stdout=%s stderr=%s", err, out, errOut)
	}
	if out, errOut, err := runCLI(envA, "session", "show", "--json"); err != nil || !strings.Contains(out, `"pending_ask_count": 1`) {
		t.Fatalf("ello session show failed: err=%v stdout=%s stderr=%s", err, out, errOut)
	}
	// 5. ello bot create --offer + ello bot offer status (pending -> resolved created; Beta 404).
	offOut, offErr, err := runCLI(envA, "bot", "create", "--offer", "--name", "L1Helper", "--role", "QA", "--json")
	if err != nil {
		t.Fatalf("ello bot create --offer failed: err=%v stdout=%s stderr=%s", err, offOut, offErr)
	}
	var offObj struct {
		OfferID string `json:"offer_id"`
	}
	if err := json.Unmarshal([]byte(offOut), &offObj); err != nil || offObj.OfferID == "" {
		t.Fatalf("unmarshal offer_id: %v (%s)", err, offOut)
	}
	if out, errOut, err := runCLI(envA, "bot", "offer", "status", offObj.OfferID, "--json"); err != nil || !strings.Contains(out, `"status": "pending"`) {
		t.Fatalf("ello bot offer status pending failed: err=%v stdout=%s stderr=%s", err, out, errOut)
	}
	if _, errOut, err := runCLI(envB, "bot", "offer", "status", offObj.OfferID, "--json"); err == nil || !strings.Contains(errOut, "RESOURCE_NOT_FOUND") {
		t.Fatalf("expected Beta offer status to fail 404, got err=%v stderr=%s", err, errOut)
	}
	createdID := botB.ID
	if _, err := rt.Sessions.ResolveBotOffer(ctx, *botA.HomeSessionID, offObj.OfferID, sessionsvc.ResolveBotOfferRequest{
		Status:       sessionsvc.BotOfferCreated,
		CreatedBotID: &createdID,
	}); err != nil {
		t.Fatalf("ResolveBotOffer: %v", err)
	}
	if out, errOut, err := runCLI(envA, "bot", "offer", "status", offObj.OfferID, "--json"); err != nil || !strings.Contains(out, `"status": "created"`) || !strings.Contains(out, createdID) {
		t.Fatalf("ello bot offer status created failed: err=%v stdout=%s stderr=%s", err, out, errOut)
	}
	// 6. ello items create + share read -> Beta show OK, Beta update 403 -> orphan needs_you CLI & HTTP 422.
	itemOut, itemErr, err := runCLI(envA, "items", "create", "--title", "L1 Shared Item", "--json")
	if err != nil {
		t.Fatalf("ello items create failed: err=%v stdout=%s stderr=%s", err, itemOut, itemErr)
	}
	var itemObj struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(itemOut), &itemObj); err != nil || itemObj.ID == "" {
		t.Fatalf("unmarshal item id: %v (%s)", err, itemOut)
	}
	if out, errOut, err := runCLI(envA, "items", "share", itemObj.ID, "--with", "L1Beta", "--access", "read", "--json"); err != nil || !strings.Contains(out, `"access_level": "read"`) {
		t.Fatalf("ello items share failed: err=%v stdout=%s stderr=%s", err, out, errOut)
	}
	if out, errOut, err := runCLI(envB, "items", "show", itemObj.ID, "--json"); err != nil || !strings.Contains(out, "L1 Shared Item") {
		t.Fatalf("Beta items show after read share failed: err=%v stdout=%s stderr=%s", err, out, errOut)
	}
	if _, errOut, err := runCLI(envB, "items", "update", itemObj.ID, "--title", "Hijack", "--json"); err == nil || !strings.Contains(errOut, "WORK_ITEM_SCOPE_FORBIDDEN") {
		t.Fatalf("expected Beta write on read share to fail 403, got err=%v stderr=%s", err, errOut)
	}
	if _, errOut, err := runCLI(envA, "items", "update", itemObj.ID, "--status", "needs_you", "--json"); err == nil || !strings.Contains(errOut, "INVALID_ARGS") {
		t.Fatalf("expected CLI items update --status needs_you guard, got err=%v stderr=%s", err, errOut)
	}
	// Also verify server-side HTTP 422 directly on PATCH /internal/v1/items/:id.
	patchReq, _ := http.NewRequestWithContext(ctx, http.MethodPatch, rt.InternalURL+"/internal/v1/items/"+itemObj.ID, strings.NewReader(`{"expected_revision":2,"status":"needs_you"}`))
	patchReq.Header.Set("Authorization", "Bearer "+envA["ELLO_RUN_TOKEN"])
	patchReq.Header.Set("Content-Type", "application/json")
	patchResp, err := http.DefaultClient.Do(patchReq)
	if err != nil {
		t.Fatalf("direct PATCH /internal/v1/items: %v", err)
	}
	_ = patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("direct PATCH needs_you status = %d, want 422", patchResp.StatusCode)
	}
}
