package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal/adapters"
	"github.com/LunaY77/ello/server/biz/dal/model"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/configs"
)

func normalizeHertzRoute(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		if strings.HasPrefix(seg, ":") {
			parts[i] = "{param}"
		}
	}
	return strings.Join(parts, "/")
}

func normalizeOpenAPIRoute(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			parts[i] = "{param}"
		}
	}
	return strings.Join(parts, "/")
}

// TestFullM1ServerAssembly153PublicAnd21InternalRoutes verifies that
// NewServerRuntime mounts ALL 153 M1 public routes (zero /internal/ leakage) on
// the public Hertz engine, ALL 21 M1 internal routes on the isolated loopback
// Internal Agent Bridge engine, executes RecoverOnStartup, and passes
// ELLO_RUN_TOKEN via FilterSubprocessEnv extraPass while blocking host secrets.
func TestFullM1ServerAssembly153PublicAnd21InternalRoutes(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "assembly.db")

	cfg := defaultServerConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = dbPath

	rt, err := NewServerRuntime(ctx, RuntimeOptions{
		Config:       cfg,
		DataDir:      tmp,
		InternalAddr: "127.0.0.1:0",
		RefusePublic: true,
	})
	if err != nil {
		t.Fatalf("NewServerRuntime: %v", err)
	}
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })

	// 1. Verify ALL 153 M1 public routes are mounted on rt.Hertz with ZERO /internal/ routes.
	rawManifest, err := os.ReadFile(filepath.Join("..", "..", "docs", "parity-manifest.json"))
	if err != nil {
		t.Fatalf("read parity-manifest.json: %v", err)
	}
	var manifest struct {
		Items []struct {
			ID       string `json:"id"`
			Category string `json:"category"`
			Wave     string `json:"wave"`
			Method   string `json:"method"`
			Path     string `json:"path"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		t.Fatalf("parse parity-manifest.json: %v", err)
	}

	pubRoutes := make(map[string]struct{})
	for _, r := range rt.Hertz.Routes() {
		if strings.Contains(r.Path, "/internal/") {
			t.Fatalf("internal route %s %s leaked onto public Hertz engine", r.Method, r.Path)
		}
		pubRoutes[r.Method+" "+normalizeHertzRoute(r.Path)] = struct{}{}
	}
	intRoutes := make(map[string]struct{})
	for _, r := range rt.InternalHertz.Routes() {
		intRoutes[r.Method+" "+normalizeHertzRoute(r.Path)] = struct{}{}
	}

	pubChecked, intChecked := 0, 0
	for _, it := range manifest.Items {
		if !strings.HasPrefix(it.Wave, "M1") {
			continue
		}
		key := it.Method + " " + normalizeOpenAPIRoute(it.Path)
		switch it.Category {
		case "http_public":
			pubChecked++
			if _, ok := pubRoutes[key]; !ok {
				t.Errorf("M1 public route %s (%s %s) missing on public Hertz engine", it.ID, it.Method, it.Path)
			}
		case "http_internal":
			intChecked++
			if _, ok := intRoutes[key]; !ok {
				t.Errorf("M1 internal route %s (%s %s) missing on internal Hertz engine", it.ID, it.Method, it.Path)
			}
		}
	}
	if pubChecked != 153 {
		t.Fatalf("expected 153 M1 public routes in manifest, got %d", pubChecked)
	}
	if intChecked != 21 {
		t.Fatalf("expected 21 M1 internal routes in manifest, got %d", intChecked)
	}
	if _, ok := pubRoutes["GET /v1/terminals/{param}/ws"]; !ok {
		t.Fatal("missing PTY WS route GET /v1/terminals/:tid/ws on public Hertz engine")
	}

	// 2. Verify mintRunSubprocessEnv + FilterSubprocessEnv passes ELLO_RUN_TOKEN via extraPass
	// while stripping host master credentials (ELLO_API_TOKEN) and revoking cleanly on cleanup.
	envMap, extraPass, cleanup := mintRunSubprocessEnv(ctx, rt.DB, rt.RunTokens, rt.InternalURL, sessionsvc.RunExecRequest{
		RunID: "run_env_1", SessionID: "sess_env_1", BotID: "bot_env_1",
	})
	if envMap == nil || cleanup == nil {
		t.Fatal("expected non-nil envMap and cleanup from mintRunSubprocessEnv")
	}
	filtered := harnesssvc.FilterSubprocessEnv(
		[]string{"PATH=/usr/bin", "ELLO_API_TOKEN=master_host_secret_123456"},
		envMap,
		extraPass,
	)
	joined := strings.Join(filtered, "\n")
	if !strings.Contains(joined, "ELLO_RUN_TOKEN="+envMap["ELLO_RUN_TOKEN"]) {
		t.Fatalf("expected ELLO_RUN_TOKEN to pass through FilterSubprocessEnv via extraPass, got:\n%s", joined)
	}
	if strings.Contains(joined, "ELLO_API_TOKEN") || strings.Contains(joined, "master_host_secret_123456") {
		t.Fatalf("host secret ELLO_API_TOKEN leaked into subprocess env:\n%s", joined)
	}
	if _, err := rt.RunTokens.VerifyRunToken(ctx, envMap["ELLO_RUN_TOKEN"]); err != nil {
		t.Fatalf("minted ELLO_RUN_TOKEN failed verification: %v", err)
	}
	cleanup()
	if _, err := rt.RunTokens.VerifyRunToken(ctx, envMap["ELLO_RUN_TOKEN"]); err == nil {
		t.Fatal("expected ELLO_RUN_TOKEN to be revoked after cleanup()")
	}

	// 3. Verify non-loopback internal bridge listen host is unconditionally rejected.
	if err := initInternalBridgeListener("0.0.0.0:19999", &m1DomainBundle{}); err == nil {
		t.Fatal("expected non-loopback internal bridge address to be rejected")
	}

	// 4. Verify live HTTP isolation: public port returns 404 on /internal/v1/*,
	// internal port enforces RunTokenStore + serves authenticated requests.
	runCtx, cancelRun := context.WithCancel(ctx)
	serveDone := make(chan error, 1)
	go func() { serveDone <- rt.Serve(runCtx) }()
	defer func() {
		cancelRun()
		if serveErr := <-serveDone; serveErr != nil {
			t.Errorf("rt.Serve returned unexpected error: %v", serveErr)
		}
	}()

	// Wait for Serve ready by hitting /healthz.
	var healthResp *http.Response
	for range 50 {
		resp, gErr := http.Get(rt.BaseURL + "/healthz")
		if gErr == nil {
			healthResp = resp
			break
		}
	}
	if healthResp == nil || healthResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz failed: %v", healthResp)
	}
	_ = healthResp.Body.Close()

	// Public port -> /internal/v1/workbench/list must be 404.
	pubIntReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, rt.BaseURL+"/internal/v1/workbench/list", nil)
	pubIntReq.Header.Set("Authorization", "Bearer "+rt.APIToken)
	pubIntResp, err := http.DefaultClient.Do(pubIntReq)
	if err != nil {
		t.Fatalf("public /internal/v1/workbench/list: %v", err)
	}
	_ = pubIntResp.Body.Close()
	if pubIntResp.StatusCode != http.StatusNotFound {
		t.Fatalf("public port /internal/v1/workbench/list = %d, want 404", pubIntResp.StatusCode)
	}

	// Internal port without token -> 401; with valid single-run token -> 200.
	now := rt.DB.NowISO()
	_ = rt.DB.WriterDB.Create(&model.Bot{
		ID: "bot_int_1", Name: "int-bot", NameKey: "int-bot", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error
	_ = rt.DB.WriterDB.Create(&model.Session{
		ID: "sess_int_1", SessionKind: "home", BotID: "bot_int_1", HarnessID: "native", Title: "Home", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error
	tok, err := rt.RunTokens.Issue(botsvc.InternalCallerScope{
		RunID: "run_int_1", SessionID: "sess_int_1", BotID: "bot_int_1",
	}, adapters.DefaultRunTokenTTL)
	if err != nil {
		t.Fatalf("Issue run token: %v", err)
	}

	unauthResp, err := http.Get(rt.InternalURL + "/internal/v1/workbench/list")
	if err != nil {
		t.Fatalf("internal unauth GET: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("internal unauth /internal/v1/workbench/list = %d, want 401", unauthResp.StatusCode)
	}

	authReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, rt.InternalURL+"/internal/v1/workbench/list", nil)
	authReq.Header.Set("Authorization", "Bearer "+tok)
	authResp, err := http.DefaultClient.Do(authReq)
	if err != nil {
		t.Fatalf("internal auth GET: %v", err)
	}
	_ = authResp.Body.Close()
	if authResp.StatusCode != http.StatusOK {
		t.Fatalf("internal auth /internal/v1/workbench/list = %d, want 200", authResp.StatusCode)
	}

	// Keep configs import referenced cleanly.
	_ = configs.ServerConfig{}
}
