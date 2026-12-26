package app_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/biz/app"
	"github.com/LunaY77/ello/server/biz/service/harness"
	"github.com/LunaY77/ello/server/biz/service/harness/claude"
	"github.com/LunaY77/ello/server/biz/service/harness/codex"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestHarnessAuthModeProbingAndRealRegistryIntegration(t *testing.T) {
	ctx := context.Background()
	installedProber := func(_ context.Context, _ string) (bool, string) { return true, "2.1.0" }
	uninstalledProber := func(_ context.Context, _ string) (bool, string) { return false, "" }
	disableLive := false

	// 1. Claude with ANTHROPIC_API_KEY env -> api_key; with CLAUDE_CODE_USE_VERTEX=1 -> enterprise_adc;
	//    with neither -> personal_subscription; when uninstalled -> unknown.
	claudeAPIKey := claude.NewAdapter(claude.Options{
		VersionProber: installedProber,
		ConfigDir:     t.TempDir(),
		LookupEnv: func(k string) string {
			if k == "ANTHROPIC_API_KEY" {
				return "sk-ant-test-value"
			}
			return ""
		},
	})
	claudeVertex := claude.NewAdapter(claude.Options{
		VersionProber: installedProber,
		ConfigDir:     t.TempDir(),
		LookupEnv: func(k string) string {
			if k == "CLAUDE_CODE_USE_VERTEX" {
				return "1"
			}
			return ""
		},
	})
	claudeSub := claude.NewAdapter(claude.Options{
		VersionProber: installedProber,
		ConfigDir:     t.TempDir(),
		LookupEnv:     func(string) string { return "" },
	})
	claudeMissing := claude.NewAdapter(claude.Options{
		VersionProber: uninstalledProber,
		ConfigDir:     t.TempDir(),
		LookupEnv:     func(string) string { return "" },
	})

	// 2. Codex with auth.json auth_mode=apikey -> api_key; auth_mode=chatgpt -> personal_subscription.
	codexAPIKeyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(codexAPIKeyDir, "auth.json"), []byte(`{"auth_mode":"apikey","OPENAI_API_KEY":"sk-openai-test"}`), 0o600); err != nil {
		t.Fatalf("write codex apikey auth.json: %v", err)
	}
	codexAPIKey := codex.NewAdapter(codex.Options{
		VersionProber:       installedProber,
		ConfigDir:           codexAPIKeyDir,
		EnableLiveDiscovery: &disableLive,
		LookupEnv:           func(string) string { return "" },
	})

	codexSubDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(codexSubDir, "auth.json"), []byte(`{"auth_mode":"chatgpt","OPENAI_API_KEY":null,"tokens":{"access_token":"tok"}}`), 0o600); err != nil {
		t.Fatalf("write codex chatgpt auth.json: %v", err)
	}
	codexSub := codex.NewAdapter(codex.Options{
		VersionProber:       installedProber,
		ConfigDir:           codexSubDir,
		EnableLiveDiscovery: &disableLive,
		LookupEnv:           func(string) string { return "" },
	})

	reg1 := harness.NewRegistry(harness.RegistryOptions{Claude: claudeAPIKey, Codex: codexAPIKey})
	if mode, err := reg1.ResolveAuthMode(ctx, "claude"); err != nil || mode != core.AuthModeAPIKey {
		t.Fatalf("ResolveAuthMode(claude api_key) = (%q, %v), want api_key", mode, err)
	}
	if mode, err := reg1.ResolveAuthMode(ctx, "codex"); err != nil || mode != core.AuthModeAPIKey {
		t.Fatalf("ResolveAuthMode(codex api_key) = (%q, %v), want api_key", mode, err)
	}
	if mode, err := reg1.ResolveAuthMode(ctx, "native"); err != nil || mode != core.AuthModeAPIKey {
		t.Fatalf("ResolveAuthMode(native) = (%q, %v), want api_key", mode, err)
	}

	reg2 := harness.NewRegistry(harness.RegistryOptions{Claude: claudeVertex, Codex: codexSub})
	if mode, err := reg2.ResolveAuthMode(ctx, "claude"); err != nil || mode != core.AuthModeEnterpriseADC {
		t.Fatalf("ResolveAuthMode(claude vertex) = (%q, %v), want enterprise_adc", mode, err)
	}
	if mode, err := reg2.ResolveAuthMode(ctx, "codex"); err != nil || mode != core.AuthModePersonalSubscription {
		t.Fatalf("ResolveAuthMode(codex chatgpt) = (%q, %v), want personal_subscription", mode, err)
	}

	reg3 := harness.NewRegistry(harness.RegistryOptions{Claude: claudeSub})
	if mode, err := reg3.ResolveAuthMode(ctx, "claude"); err != nil || mode != core.AuthModePersonalSubscription {
		t.Fatalf("ResolveAuthMode(claude sub) = (%q, %v), want personal_subscription", mode, err)
	}

	reg4 := harness.NewRegistry(harness.RegistryOptions{Claude: claudeMissing})
	if mode, err := reg4.ResolveAuthMode(ctx, "claude"); err != nil || mode != core.AuthModeUnknown {
		t.Fatalf("ResolveAuthMode(claude missing) = (%q, %v), want unknown", mode, err)
	}
}

func TestCodexAuthModeFailClosedAndCacheHotInvalidation(t *testing.T) {
	ctx := context.Background()
	installedProber := func(_ context.Context, _ string) (bool, string) { return true, "0.42.0" }
	disableLive := false

	// 1. P1-1: auth_mode="apikey" / "api_key" MUST fail closed to personal_subscription
	//    whenever OPENAI_API_KEY is empty, whitespace, null, or omitted.
	failClosedPayloads := []struct {
		name string
		body string
	}{
		{"empty_key", `{"auth_mode":"apikey","OPENAI_API_KEY":""}`},
		{"whitespace_key", `{"auth_mode":"apikey","OPENAI_API_KEY":"   "}`},
		{"null_key", `{"auth_mode":"api_key","OPENAI_API_KEY":null}`},
		{"missing_key", `{"auth_mode":"apikey"}`},
	}
	for _, tc := range failClosedPayloads {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(tc.body), 0o600); err != nil {
				t.Fatalf("write auth.json: %v", err)
			}
			adapter := codex.NewAdapter(codex.Options{
				VersionProber:       installedProber,
				ConfigDir:           dir,
				EnableLiveDiscovery: &disableLive,
				LookupEnv:           func(string) string { return "" },
			})
			reg := harness.NewRegistry(harness.RegistryOptions{Codex: adapter})
			mode, err := reg.ResolveAuthMode(ctx, "codex")
			if err != nil || mode != core.AuthModePersonalSubscription {
				t.Fatalf("%s: ResolveAuthMode(codex) = (%q, %v), want personal_subscription", tc.name, mode, err)
			}
		})
	}

	// 2. P1-2: hot-switching auth.json (apikey -> chatgpt), deleting auth.json,
	//    and toggling OPENAI_API_KEY env var MUST immediately mark IsProbeCacheStale() == true
	//    and update ResolveAuthMode without restarting the server.
	dir := t.TempDir()
	authPath := filepath.Join(dir, "auth.json")
	if err := os.WriteFile(authPath, []byte(`{"auth_mode":"apikey","OPENAI_API_KEY":"sk-live-codex-key"}`), 0o600); err != nil {
		t.Fatalf("write initial auth.json: %v", err)
	}
	var envMu sync.Mutex
	envMap := map[string]string{}
	adapter := codex.NewAdapter(codex.Options{
		VersionProber:       installedProber,
		ConfigDir:           dir,
		EnableLiveDiscovery: &disableLive,
		LookupEnv: func(k string) string {
			envMu.Lock()
			defer envMu.Unlock()
			return envMap[k]
		},
	})
	reg := harness.NewRegistry(harness.RegistryOptions{Codex: adapter})

	if mode, err := reg.ResolveAuthMode(ctx, "codex"); err != nil || mode != core.AuthModeAPIKey {
		t.Fatalf("initial ResolveAuthMode(codex) = (%q, %v), want api_key", mode, err)
	}
	if adapter.IsProbeCacheStale() {
		t.Fatal("expected codex probe cache fresh immediately after Probe")
	}

	// Switch auth.json from apikey to chatgpt subscription.
	if err := os.WriteFile(authPath, []byte(`{"auth_mode":"chatgpt","OPENAI_API_KEY":null}`), 0o600); err != nil {
		t.Fatalf("overwrite auth.json chatgpt: %v", err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(authPath, future, future)
	if !adapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == true after switching auth.json from apikey to chatgpt")
	}
	if mode, err := reg.ResolveAuthMode(ctx, "codex"); err != nil || mode != core.AuthModePersonalSubscription {
		t.Fatalf("after chatgpt switch ResolveAuthMode(codex) = (%q, %v), want personal_subscription", mode, err)
	}

	// Switch back to apikey, then delete auth.json.
	if err := os.WriteFile(authPath, []byte(`{"auth_mode":"apikey","OPENAI_API_KEY":"sk-live-codex-key-2"}`), 0o600); err != nil {
		t.Fatalf("restore apikey auth.json: %v", err)
	}
	future2 := future.Add(2 * time.Second)
	_ = os.Chtimes(authPath, future2, future2)
	if mode, err := reg.ResolveAuthMode(ctx, "codex"); err != nil || mode != core.AuthModeAPIKey {
		t.Fatalf("restored apikey ResolveAuthMode(codex) = (%q, %v), want api_key", mode, err)
	}
	if err := os.Remove(authPath); err != nil {
		t.Fatalf("remove auth.json: %v", err)
	}
	if !adapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == true after deleting auth.json")
	}
	if mode, err := reg.ResolveAuthMode(ctx, "codex"); err != nil || mode != core.AuthModePersonalSubscription {
		t.Fatalf("after deleting auth.json ResolveAuthMode(codex) = (%q, %v), want personal_subscription", mode, err)
	}

	// Toggle OPENAI_API_KEY env var on and off.
	envMu.Lock()
	envMap["OPENAI_API_KEY"] = "sk-env-codex-key"
	envMu.Unlock()
	if !adapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == true after setting OPENAI_API_KEY env")
	}
	if mode, err := reg.ResolveAuthMode(ctx, "codex"); err != nil || mode != core.AuthModeAPIKey {
		t.Fatalf("after setting OPENAI_API_KEY ResolveAuthMode(codex) = (%q, %v), want api_key", mode, err)
	}
	envMu.Lock()
	delete(envMap, "OPENAI_API_KEY")
	envMu.Unlock()
	if !adapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == true after clearing OPENAI_API_KEY env")
	}
	if mode, err := reg.ResolveAuthMode(ctx, "codex"); err != nil || mode != core.AuthModePersonalSubscription {
		t.Fatalf("after clearing OPENAI_API_KEY ResolveAuthMode(codex) = (%q, %v), want personal_subscription", mode, err)
	}
}

func TestClaudeAuthEnvHotInvalidation(t *testing.T) {
	ctx := context.Background()
	installedProber := func(_ context.Context, _ string) (bool, string) { return true, "2.1.0" }
	var envMu sync.Mutex
	envMap := map[string]string{"ANTHROPIC_API_KEY": "sk-ant-initial"}
	adapter := claude.NewAdapter(claude.Options{
		VersionProber: installedProber,
		ConfigDir:     t.TempDir(),
		LookupEnv: func(k string) string {
			envMu.Lock()
			defer envMu.Unlock()
			return envMap[k]
		},
	})
	reg := harness.NewRegistry(harness.RegistryOptions{Claude: adapter})

	if mode, err := reg.ResolveAuthMode(ctx, "claude"); err != nil || mode != core.AuthModeAPIKey {
		t.Fatalf("initial ResolveAuthMode(claude) = (%q, %v), want api_key", mode, err)
	}
	if adapter.IsProbeCacheStale() {
		t.Fatal("expected claude probe cache fresh immediately after Probe")
	}

	envMu.Lock()
	delete(envMap, "ANTHROPIC_API_KEY")
	envMu.Unlock()
	if !adapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == true after clearing ANTHROPIC_API_KEY")
	}
	if mode, err := reg.ResolveAuthMode(ctx, "claude"); err != nil || mode != core.AuthModePersonalSubscription {
		t.Fatalf("after clearing ANTHROPIC_API_KEY ResolveAuthMode(claude) = (%q, %v), want personal_subscription", mode, err)
	}

	envMu.Lock()
	envMap["CLAUDE_CODE_USE_VERTEX"] = "1"
	envMu.Unlock()
	if !adapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == true after setting CLAUDE_CODE_USE_VERTEX=1")
	}
	if mode, err := reg.ResolveAuthMode(ctx, "claude"); err != nil || mode != core.AuthModeEnterpriseADC {
		t.Fatalf("after enabling Vertex ResolveAuthMode(claude) = (%q, %v), want enterprise_adc", mode, err)
	}
}

func TestDualHertzJSON404And405ErrorEnvelopes(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	cfg := app.DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(tmp, "json-errors.db")

	rt, err := app.New(ctx, app.Options{
		Config:       cfg,
		DataDir:      tmp,
		InternalAddr: "127.0.0.1:0",
		RefusePublic: true,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	serveCtx, cancelServe := context.WithCancel(ctx)
	serveDone := make(chan error, 1)
	go func() { serveDone <- rt.Serve(serveCtx) }()
	defer func() {
		cancelServe()
		if serveErr := <-serveDone; serveErr != nil {
			t.Logf("serve shutdown: %v", serveErr)
		}
		_ = rt.Shutdown(context.Background())
	}()

	// Wait for public healthz.
	for range 100 {
		resp, gErr := http.Get(rt.BaseURL + "/healthz")
		if gErr == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
	}

	checkJSONErr := func(t *testing.T, method, url, token string, wantStatus int, wantCode string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, url, nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, url, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != wantStatus {
			t.Fatalf("%s %s status = %d, want %d (body=%s)", method, url, resp.StatusCode, wantStatus, string(raw))
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Fatalf("%s %s Content-Type = %q, want application/json (body=%s)", method, url, ct, string(raw))
		}
		var env errno.Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("%s %s invalid JSON error envelope: %v (%s)", method, url, err, string(raw))
		}
		if env.Error.Key != wantCode || env.Error.Message == "" {
			t.Fatalf("%s %s envelope = %+v, want code=%q", method, url, env, wantCode)
		}
	}

	// Public Hertz: 404 NoRoute (unmatched path and leaked internal path) and 405 NoMethod.
	checkJSONErr(t, http.MethodGet, rt.BaseURL+"/v1/nonexistent", rt.APIToken, http.StatusNotFound, errno.ResourceNotFound.Key)
	checkJSONErr(t, http.MethodPost, rt.BaseURL+"/internal/v1/ask", rt.APIToken, http.StatusNotFound, errno.ResourceNotFound.Key)
	checkJSONErr(t, http.MethodDelete, rt.BaseURL+"/v1/automations", rt.APIToken, http.StatusMethodNotAllowed, errno.MethodNotAllowed.Key)
	checkJSONErr(t, http.MethodPost, rt.BaseURL+"/healthz", "", http.StatusMethodNotAllowed, errno.MethodNotAllowed.Key)

	// Public CORS OPTIONS preflight must still return 204 No Content (not 405).
	optReq, _ := http.NewRequestWithContext(ctx, http.MethodOptions, rt.BaseURL+"/v1/automations/constraints", nil)
	optReq.Header.Set("Origin", "http://127.0.0.1:5173")
	optResp, err := http.DefaultClient.Do(optReq)
	if err != nil {
		t.Fatalf("OPTIONS preflight: %v", err)
	}
	_ = optResp.Body.Close()
	if optResp.StatusCode != http.StatusNoContent {
		t.Fatalf("OPTIONS preflight status = %d, want 204", optResp.StatusCode)
	}

	// Internal Agent Bridge Hertz: 404 NoRoute and 405 NoMethod return JSON envelopes.
	checkJSONErr(t, http.MethodGet, rt.InternalURL+"/internal/v1/nonexistent", "", http.StatusNotFound, errno.ResourceNotFound.Key)
	checkJSONErr(t, http.MethodDelete, rt.InternalURL+"/internal/v1/whoami", "", http.StatusMethodNotAllowed, errno.MethodNotAllowed.Key)

	// Multi-byte UTF-8 path exceeding 256 bytes must truncate on rune boundary (valid UTF-8).
	longUTF8Path := "/v1/" + strings.Repeat("汉", 120)
	utf8Req, _ := http.NewRequestWithContext(ctx, http.MethodGet, rt.BaseURL+longUTF8Path, nil)
	utf8Req.Header.Set("Authorization", "Bearer "+rt.APIToken)
	utf8Resp, err := http.DefaultClient.Do(utf8Req)
	if err != nil {
		t.Fatalf("GET long UTF-8 404 path: %v", err)
	}
	utf8Raw, _ := io.ReadAll(utf8Resp.Body)
	_ = utf8Resp.Body.Close()
	if utf8Resp.StatusCode != http.StatusNotFound {
		t.Fatalf("long UTF-8 path status = %d, want 404 (%s)", utf8Resp.StatusCode, string(utf8Raw))
	}
	var utf8Env errno.Envelope
	if err := json.Unmarshal(utf8Raw, &utf8Env); err != nil {
		t.Fatalf("decode long UTF-8 404 JSON: %v (%s)", err, string(utf8Raw))
	}
	if !utf8.ValidString(utf8Env.Error.Message) {
		t.Fatalf("invalid UTF-8 in 404 message: %q", utf8Env.Error.Message)
	}
	if pathVal, ok := utf8Env.Error.Details["path"]; !ok || !utf8.ValidString(pathVal) || len(pathVal) > 256 {
		t.Fatalf("expected valid UTF-8 path detail <= 256 bytes, got %q (len=%d)", pathVal, len(pathVal))
	}
}
