package app_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	checkJSONErr(t, http.MethodDelete, rt.BaseURL+"/v1/workflows", rt.APIToken, http.StatusMethodNotAllowed, errno.MethodNotAllowed.Key)
	checkJSONErr(t, http.MethodPost, rt.BaseURL+"/healthz", "", http.StatusMethodNotAllowed, errno.MethodNotAllowed.Key)

	// Public CORS OPTIONS preflight must still return 204 No Content (not 405).
	optReq, _ := http.NewRequestWithContext(ctx, http.MethodOptions, rt.BaseURL+"/v1/workflows/constraints", nil)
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
}
