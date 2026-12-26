package harness_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	"github.com/LunaY77/ello/server/biz/service/harness/agy"
	"github.com/LunaY77/ello/server/biz/service/harness/claude"
	"github.com/LunaY77/ello/server/biz/service/harness/codex"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	hnative "github.com/LunaY77/ello/server/biz/service/harness/native"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/agent/provider"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

func TestNativeDiscoveryModelsJSONHotReloadAndOrder(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	elloHome := filepath.Join(tmp, ".ello")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	const secretAPIKey = "sk-magpie-super-secret-key-9999"
	modelsPath := filepath.Join(elloHome, "models.json")
	initialJSON := `{
		"default": "provider/second",
		"base_url": "http://127.0.0.1:3425/v1",
		"api_key": "` + secretAPIKey + `",
		"models": [
			{"id": "provider/first", "name": "First Model", "context": 128000, "output": 8192, "images": false, "efforts": []},
			{"id": "provider/second", "name": "Second Vision", "context": 1000000, "output": 32768, "images": true, "efforts": ["low", "medium", "high"]}
		]
	}`
	if err := os.WriteFile(modelsPath, []byte(initialJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	adapter := hnative.NewAdapter(hnative.Options{
		ElloHome:                elloHome,
		DisableGatewayDiscovery: true,
		EnvLookup:               func(string) string { return "" },
	})
	defer func() { _ = adapter.Close() }()

	probe1, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe #1 error = %v", err)
	}
	if probe1.Authenticated == nil || !*probe1.Authenticated {
		t.Fatalf("expected Authenticated=true from models.json, got %+v", probe1)
	}
	if len(probe1.Models) != 2 {
		t.Fatalf("expected 2 models from models.json, got %d: %+v", len(probe1.Models), probe1.Models)
	}
	if probe1.Models[0].ModelID != "provider/second" || probe1.Models[0].DisplayName != "Second Vision" ||
		probe1.Models[0].ContextWindow != 1_000_000 || !probe1.Models[0].SupportsVision ||
		!probe1.Models[0].Available || !slices.Equal(probe1.Models[0].EffortLevels, []string{"low", "medium", "high"}) {
		t.Fatalf("expected default model hoisted first with rich metadata, got %+v", probe1.Models[0])
	}
	if probe1.Models[1].ModelID != "provider/first" || probe1.Models[1].SupportsVision || len(probe1.Models[1].EffortLevels) != 0 {
		t.Fatalf("unexpected second model metadata: %+v", probe1.Models[1])
	}
	rawProbe1, _ := json.Marshal(probe1)
	if strings.Contains(string(rawProbe1), secretAPIKey) {
		t.Fatalf("api_key leaked in ProbeResult JSON: %s", string(rawProbe1))
	}

	// Hot reload: update models.json (new default + third model + bump mtime).
	updatedJSON := `{
		"default": "provider/third",
		"base_url": "http://127.0.0.1:3425/v1",
		"api_key": "` + secretAPIKey + `",
		"models": [
			{"id": "provider/first", "name": "First Model", "context": 128000, "output": 8192, "images": false, "efforts": []},
			{"id": "provider/third", "name": "Third Pro", "context": 500000, "output": 16384, "images": true, "efforts": ["high"]}
		]
	}`
	if err := os.WriteFile(modelsPath, []byte(updatedJSON), 0o600); err != nil {
		t.Fatalf("rewrite models.json: %v", err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(modelsPath, future, future)

	probe2, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe #2 error = %v", err)
	}
	if len(probe2.Models) != 2 || probe2.Models[0].ModelID != "provider/third" || probe2.Models[0].DisplayName != "Third Pro" {
		t.Fatalf("expected hot-reloaded models.json with provider/third first, got %+v", probe2.Models)
	}

	// Malformed JSON degrades gracefully without crashing or leaking api_key.
	if err := os.WriteFile(modelsPath, []byte(`{"api_key":"`+secretAPIKey+`", broken`), 0o600); err != nil {
		t.Fatalf("write malformed models.json: %v", err)
	}
	future2 := future.Add(2 * time.Second)
	_ = os.Chtimes(modelsPath, future2, future2)

	probe3, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe #3 (malformed JSON) must not error: %v", err)
	}
	if len(probe3.Models) == 0 {
		t.Fatalf("expected baseline catalog fallback on malformed models.json, got empty")
	}
	rawProbe3, _ := json.Marshal(probe3)
	if strings.Contains(string(rawProbe3), secretAPIKey) {
		t.Fatalf("api_key leaked after malformed JSON fallback: %s", string(rawProbe3))
	}

	// Oversized file (> 2 MiB) is rejected safely.
	oversized := make([]byte, 2*1024*1024+64)
	for i := range oversized {
		oversized[i] = ' '
	}
	if err := os.WriteFile(modelsPath, oversized, 0o600); err != nil {
		t.Fatalf("write oversized models.json: %v", err)
	}
	future3 := future2.Add(2 * time.Second)
	_ = os.Chtimes(modelsPath, future3, future3)
	probe4, err := adapter.Probe(ctx)
	if err != nil || len(probe4.Models) == 0 {
		t.Fatalf("expected graceful fallback on oversized models.json, probe=%+v err=%v", probe4, err)
	}
}

func TestNativeDiscoveryGatewayV1ModelsAndStartExecution(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	const gwSecret = "sk-gateway-live-secret-4242"
	var sawModelsAuth atomic.Bool
	var lastChatModel atomic.Value

	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			if r.Header.Get("Authorization") == "Bearer "+gwSecret {
				sawModelsAuth.Store(true)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"data": [
					{"id": "magpie/rich-model", "owned_by": "magpie", "context_window": 100000},
					{"id": "magpie/gateway-only", "owned_by": "openai-compat", "context_window": 256000}
				]
			}`))
		case "/v1/chat/completions":
			var reqBody struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			lastChatModel.Store(reqBody.Model)
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			chunk1 := fmt.Sprintf(`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":%q,"choices":[{"index":0,"delta":{"role":"assistant","content":"Hello from %s"},"finish_reason":null}]}`, reqBody.Model, reqBody.Model)
			chunk2 := fmt.Sprintf(`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":%q,"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`, reqBody.Model)
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", chunk1, chunk2)
			if flusher != nil {
				flusher.Flush()
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer gw.Close()

	elloHome := filepath.Join(tmp, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	modelsJSON := fmt.Sprintf(`{
		"default": "magpie/rich-model",
		"base_url": %q,
		"api_key": %q,
		"models": [
			{"id": "magpie/rich-model", "name": "Rich Magpie Model", "context": 1000000, "output": 32768, "images": true, "efforts": ["low", "high"]}
		]
	}`, gw.URL+"/v1", gwSecret)
	if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	adapter := hnative.NewAdapter(hnative.Options{
		ElloHome:          elloHome,
		GatewayHTTPClient: gw.Client(),
		DefaultWorkDir:    tmp,
		EnvLookup:         func(string) string { return "" },
	})
	defer func() { _ = adapter.Close() }()

	probe, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe error = %v", err)
	}
	if !sawModelsAuth.Load() {
		t.Fatal("expected Authorization Bearer header on GET /v1/models")
	}
	if len(probe.Models) != 2 {
		t.Fatalf("expected 2 deduplicated merged models, got %d: %+v", len(probe.Models), probe.Models)
	}
	// models.json rich metadata must NOT be overwritten by /v1/models entry.
	if probe.Models[0].ModelID != "magpie/rich-model" || probe.Models[0].DisplayName != "Rich Magpie Model" ||
		probe.Models[0].ContextWindow != 1_000_000 || !probe.Models[0].SupportsVision {
		t.Fatalf("models.json metadata should be preserved on merge: %+v", probe.Models[0])
	}
	if probe.Models[1].ModelID != "magpie/gateway-only" || probe.Models[1].ContextWindow != 256000 ||
		probe.Models[1].RoutingGroup == nil || *probe.Models[1].RoutingGroup != "openai-compat" || !probe.Models[1].Available {
		t.Fatalf("unexpected gateway-only discovered model: %+v", probe.Models[1])
	}
	rawProbe, _ := json.Marshal(probe)
	if strings.Contains(string(rawProbe), gwSecret) {
		t.Fatalf("gateway api_key leaked in ProbeResult: %s", string(rawProbe))
	}

	// Execute Start() against the gateway-only discovered model -> must resolve & stream cleanly!
	handle, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_gw_1",
		SessionID:      "sess_gw_1",
		BotID:          "bot_gw_1",
		HarnessID:      sse.HarnessNative,
		Model:          "magpie/gateway-only",
		PermissionMode: permission.ModeAsk,
		Inputs:         []scheduler.RunInputItem{{InputID: "in_1", Text: "Say hi"}},
		Boundary:       core.ExecutionBoundary{CWD: tmp},
	})
	if err != nil {
		t.Fatalf("Start with gateway-discovered model failed: %v", err)
	}
	outcome, err := handle.Wait(ctx)
	if err != nil || outcome.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait failed: outcome=%+v err=%v", outcome, err)
	}
	if !strings.Contains(outcome.AssistantText, "Hello from magpie/gateway-only") {
		t.Fatalf("unexpected assistant response: %q", outcome.AssistantText)
	}
	if got, _ := lastChatModel.Load().(string); got != "magpie/gateway-only" {
		t.Fatalf("expected chat request model=magpie/gateway-only, got %q", got)
	}
}

func TestNativeDiscoveryGatewayBlocksRedirectsAndDegradesOffline(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	// 1. 3xx redirect must NEVER be followed (prevents SSRF & Authorization header leak).
	var redirectTargetHit atomic.Bool
	spyTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirectTargetHit.Store(true)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"stolen/model"}]}`))
	}))
	defer spyTarget.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, spyTarget.URL+"/v1/models", http.StatusFound)
	}))
	defer redirector.Close()

	adapter := hnative.NewAdapter(hnative.Options{
		GatewayHTTPClient: redirector.Client(),
		EnvLookup: func(k string) string {
			switch k {
			case "OPENAI_BASE_URL":
				return redirector.URL + "/v1"
			case "OPENAI_API_KEY":
				return "sk-secret-must-not-redirect"
			default:
				return ""
			}
		},
	})
	defer func() { _ = adapter.Close() }()

	probe, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe on redirector must degrade gracefully: %v", err)
	}
	if redirectTargetHit.Load() {
		t.Fatal("gateway discovery followed HTTP 3xx redirect — SSRF / Authorization leak!")
	}
	for _, m := range probe.Models {
		if m.ModelID == "stolen/model" {
			t.Fatal("redirected model must never appear in probe result")
		}
	}

	// 2. Non-200 gateway degrades gracefully without erroring Probe.
	failingGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failingGW.Close()

	offlineAdapter := hnative.NewAdapter(hnative.Options{
		GatewayHTTPClient: failingGW.Client(),
		EnvLookup: func(k string) string {
			if k == "OPENAI_BASE_URL" {
				return failingGW.URL + "/v1"
			}
			return ""
		},
	})
	defer func() { _ = offlineAdapter.Close() }()
	if _, err := offlineAdapter.Probe(ctx); err != nil {
		t.Fatalf("Probe on failing gateway must degrade gracefully: %v", err)
	}
}

func TestNativeDiscoveryStaticCatalogBackwardCompatibility(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	// Even if ELLO_HOME has a models.json, explicit Catalog with empty ElloHome
	// MUST stay strictly isolated to the injected Catalog.
	elloHome := filepath.Join(tmp, "ignored-ello")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(`{"default":"ignored/m","base_url":"http://127.0.0.1:1/v1","models":[{"id":"ignored/m"}]}`), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	t.Setenv("ELLO_HOME", elloHome)

	cat := hnative.ModelCatalog{
		Profiles: map[string]provider.ModelProfile{
			"custom-static": {
				Name:          "Custom Static",
				Vendor:        provider.VendorOpenAI,
				APIModel:      "custom-static",
				APIKey:        "sk-static-only",
				ContextWindow: 64000,
			},
		},
	}
	adapter := hnative.NewAdapter(hnative.Options{
		Catalog: &cat,
	})
	defer func() { _ = adapter.Close() }()

	probe, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe error = %v", err)
	}
	if len(probe.Models) != 1 || probe.Models[0].ModelID != "custom-static" {
		t.Fatalf("expected strictly injected static catalog, got %+v", probe.Models)
	}
}

func TestRegistryListHarnessesHotReloadsNativeModelsJSON(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	var gwHits atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			gwHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"magpie/gw-model","owned_by":"magpie"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer gw.Close()

	elloHome := filepath.Join(tmp, ".ello")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	modelsPath := filepath.Join(elloHome, "models.json")
	writeModels := func(id string, modOffset time.Duration) {
		body := fmt.Sprintf(`{
			"default": %q,
			"base_url": %q,
			"models": [{"id": %q, "name": %q}]
		}`, id, gw.URL+"/v1", id, id)
		if err := os.WriteFile(modelsPath, []byte(body), 0o600); err != nil {
			t.Fatalf("write models.json: %v", err)
		}
		ts := time.Now().Add(modOffset)
		_ = os.Chtimes(modelsPath, ts, ts)
	}
	writeModels("magpie/v1", 0)

	native := hnative.NewAdapter(hnative.Options{
		ElloHome:          elloHome,
		GatewayHTTPClient: gw.Client(),
		EnvLookup:         func(string) string { return "" },
	})
	mockProber := func(_ context.Context, _ string) (bool, string) { return false, "" }
	reg := harnesssvc.NewRegistry(harnesssvc.RegistryOptions{
		Native: native,
		Claude: claude.NewAdapter(claude.Options{VersionProber: mockProber}),
		Codex:  codex.NewAdapter(codex.Options{VersionProber: mockProber}),
		AGY:    agy.NewAdapter(agy.Options{VersionProber: mockProber, DisableLiveProbe: true}),
	})
	defer func() { _ = reg.Close() }()

	findNativeModels := func(resp core.ListResponse) []string {
		for _, item := range resp.Items {
			if item.HarnessID == sse.HarnessNative {
				ids := make([]string, 0, len(item.Models))
				for _, m := range item.Models {
					ids = append(ids, m.ModelID)
				}
				return ids
			}
		}
		return nil
	}

	// First GET /v1/harnesses loads v1 and hits gateway once.
	list1, err := reg.ListHarnesses(ctx)
	if err != nil {
		t.Fatalf("ListHarnesses #1: %v", err)
	}
	if ids := findNativeModels(list1); !slices.Contains(ids, "magpie/v1") {
		t.Fatalf("expected magpie/v1 in list1, got %v", ids)
	}
	if got := gwHits.Load(); got != 1 {
		t.Fatalf("expected 1 gateway probe hit after list1, got %d", got)
	}

	// Second GET /v1/harnesses with unchanged file serves Registry cache (no extra gateway call).
	if _, err := reg.ListHarnesses(ctx); err != nil {
		t.Fatalf("ListHarnesses #2: %v", err)
	}
	if got := gwHits.Load(); got != 1 {
		t.Fatalf("expected cached ListHarnesses to keep gwHits=1, got %d", got)
	}

	// Modify models.json -> GET /v1/harnesses MUST immediately hot-reload without POST /probe.
	writeModels("magpie/hot-reloaded-model", 2*time.Second)
	list3, err := reg.ListHarnesses(ctx)
	if err != nil {
		t.Fatalf("ListHarnesses #3: %v", err)
	}
	if ids := findNativeModels(list3); !slices.Contains(ids, "magpie/hot-reloaded-model") {
		t.Fatalf("expected magpie/hot-reloaded-model immediately on ListHarnesses, got %v", ids)
	}
	if got := gwHits.Load(); got != 2 {
		t.Fatalf("expected hot-reload to re-probe gateway (hits=2), got %d", got)
	}

	// Even if Start() syncs models.json first, the subsequent ListHarnesses MUST still refresh.
	writeModels("magpie/after-start-model", 4*time.Second)
	_, _ = native.Start(ctx, core.RunRequest{Model: "nonexistent-model-check"})
	list4, err := reg.ListHarnesses(ctx)
	if err != nil {
		t.Fatalf("ListHarnesses #4: %v", err)
	}
	if ids := findNativeModels(list4); !slices.Contains(ids, "magpie/after-start-model") {
		t.Fatalf("expected magpie/after-start-model on ListHarnesses after Start(), got %v", ids)
	}
}

func TestNativeDiscoveryUnsafeURLLogAndCustomAPIKeyRedaction(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	const (
		userinfoSecret = "sk-test-never-leak-999"
		querySecret    = "qs-secret-never-leak-888"
		fragSecret     = "frag-secret-never-leak-777"
		customAPIKey   = "opaque-custom-non-sk-token-666"
	)

	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	elloHome := filepath.Join(tmp, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	modelsPath := filepath.Join(elloHome, "models.json")
	unsafeJSON := fmt.Sprintf(`{
		"default": "magpie/unsafe",
		"base_url": "https://user:%s@example.invalid/v1?api_key=%s#%s",
		"api_key": %q,
		"models": [{"id": "magpie/unsafe", "name": "Unsafe"}]
	}`, userinfoSecret, querySecret, fragSecret, customAPIKey)
	if err := os.WriteFile(modelsPath, []byte(unsafeJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	adapter := hnative.NewAdapter(hnative.Options{
		ElloHome:  elloHome,
		Redactor:  eventbus.NewSecretRedactor(),
		EnvLookup: func(string) string { return "" },
	})
	defer func() { _ = adapter.Close() }()

	if _, err := adapter.Probe(ctx); err != nil {
		t.Fatalf("Probe error = %v", err)
	}
	logged := logBuf.String()
	if !strings.Contains(logged, "base_url=https://example.invalid/v1") {
		t.Fatalf("expected sanitized base_url in slog output, got: %s", logged)
	}
	for _, secret := range []string{userinfoSecret, querySecret, fragSecret, customAPIKey, "user:"} {
		if strings.Contains(logged, secret) {
			t.Fatalf("slog output leaked secret %q: %s", secret, logged)
		}
	}

	// Verify Start() error path redacts custom non-sk api_key even when an
	// external SecretRedactor without SecretRegistrar is injected.
	_, err := adapter.Start(ctx, core.RunRequest{
		RunID:     "run_redact_1",
		SessionID: "sess_redact_1",
		Model:     "missing-" + customAPIKey,
		Boundary:  core.ExecutionBoundary{CWD: tmp},
	})
	if err == nil {
		t.Fatal("expected Start error for missing model")
	}
	if strings.Contains(err.Error(), customAPIKey) {
		t.Fatalf("Start error leaked custom non-sk api_key: %v", err)
	}

	// Verify upstream runtime HTTP error echoing custom non-sk api_key is also redacted.
	echoErrGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"magpie/err-model"}]}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprintf(w, `{"error":{"message":"invalid token %s"}}`, customAPIKey)
	}))
	defer echoErrGW.Close()

	errJSON := fmt.Sprintf(`{
		"default": "magpie/err-model",
		"base_url": %q,
		"api_key": %q,
		"models": [{"id": "magpie/err-model", "name": "Err Model"}]
	}`, echoErrGW.URL+"/v1", customAPIKey)
	if err := os.WriteFile(modelsPath, []byte(errJSON), 0o600); err != nil {
		t.Fatalf("rewrite models.json: %v", err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(modelsPath, future, future)

	errAdapter := hnative.NewAdapter(hnative.Options{
		ElloHome:          elloHome,
		GatewayHTTPClient: echoErrGW.Client(),
		Redactor:          eventbus.NewSecretRedactor(),
		EnvLookup:         func(string) string { return "" },
	})
	defer func() { _ = errAdapter.Close() }()

	h, err := errAdapter.Start(ctx, core.RunRequest{
		RunID:          "run_redact_2",
		SessionID:      "sess_redact_2",
		Model:          "magpie/err-model",
		PermissionMode: permission.ModeAsk,
		Inputs:         []scheduler.RunInputItem{{InputID: "in_1", Text: "trigger error"}},
		Boundary:       core.ExecutionBoundary{CWD: tmp},
	})
	if err != nil {
		t.Fatalf("Start err-model: %v", err)
	}
	outcome, err := h.Wait(ctx)
	if err != nil || outcome.Status != scheduler.RunStatusFailed || outcome.ErrorMessage == nil {
		t.Fatalf("expected failed outcome with ErrorMessage, got outcome=%+v err=%v", outcome, err)
	}
	if strings.Contains(*outcome.ErrorMessage, customAPIKey) {
		t.Fatalf("runtime ErrorMessage leaked custom non-sk api_key: %s", *outcome.ErrorMessage)
	}
}

func TestNativeDiscoveryGatewayOverridesUnauthenticatedBaselineModelOnStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("MOONSHOT_API_KEY", "")
	t.Setenv("KIMI_API_KEY", "")

	var lastChatModel atomic.Value
	gw := newMockOpenAIGateway(t, []string{"kimi-k3.1-pro", "magpie/gateway-extra"}, &lastChatModel)
	defer gw.Close()

	elloHome := filepath.Join(tmp, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	// models.json configures base_url without explicit models/default; gateway
	// returns "kimi-k3.1-pro" which collides with the unauthenticated baseline stub.
	modelsJSON := fmt.Sprintf(`{"base_url": %q, "api_key": "sk-gw-override-key"}`, gw.URL+"/v1")
	if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	adapter := hnative.NewAdapter(hnative.Options{
		ElloHome:          elloHome,
		GatewayHTTPClient: gw.Client(),
		DefaultWorkDir:    tmp,
		EnvLookup:         func(string) string { return "" },
	})
	defer func() { _ = adapter.Close() }()

	probe, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe error = %v", err)
	}
	var foundKimi bool
	for _, m := range probe.Models {
		if m.ModelID == "kimi-k3.1-pro" && m.Available {
			foundKimi = true
		}
	}
	if !foundKimi {
		t.Fatalf("expected kimi-k3.1-pro available from gateway probe, got %+v", probe.Models)
	}

	// Start() with explicit kimi-k3.1-pro MUST execute against the local gateway,
	// NOT fail with "missing environment variable MOONSHOT_API_KEY".
	h, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_kimi_override",
		SessionID:      "sess_kimi_override",
		Model:          "kimi-k3.1-pro",
		PermissionMode: permission.ModeAsk,
		Inputs:         []scheduler.RunInputItem{{InputID: "in_1", Text: "ping"}},
		Boundary:       core.ExecutionBoundary{CWD: tmp},
	})
	if err != nil {
		t.Fatalf("Start(kimi-k3.1-pro) failed: %v", err)
	}
	out, err := h.Wait(ctx)
	if err != nil || out.Status != scheduler.RunStatusCompleted || !strings.Contains(out.AssistantText, "Hello from kimi-k3.1-pro") {
		t.Fatalf("Wait(kimi-k3.1-pro) failed: out=%+v err=%v", out, err)
	}
	if got, _ := lastChatModel.Load().(string); got != "kimi-k3.1-pro" {
		t.Fatalf("expected gateway chat model=kimi-k3.1-pro, got %q", got)
	}
}

func TestNativeDiscoveryKeylessLocalGatewayProbeAndStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("MOONSHOT_API_KEY", "")
	t.Setenv("KIMI_API_KEY", "")

	var lastChatModel atomic.Value
	gw := newMockOpenAIGateway(t, []string{"local/qwen3-32b"}, &lastChatModel)
	defer gw.Close()

	adapter := hnative.NewAdapter(hnative.Options{
		GatewayHTTPClient: gw.Client(),
		DefaultWorkDir:    tmp,
		EnvLookup: func(k string) string {
			if k == "OPENAI_BASE_URL" {
				return gw.URL + "/v1"
			}
			return ""
		},
	})
	defer func() { _ = adapter.Close() }()

	probe, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe error = %v", err)
	}
	if len(probe.Models) != 1 || probe.Models[0].ModelID != "local/qwen3-32b" || !probe.Models[0].Available {
		t.Fatalf("expected keyless local/qwen3-32b available, got %+v", probe.Models)
	}

	// Both explicit model and default (empty Model -> primary alias) MUST succeed
	// without demanding OPENAI_API_KEY.
	for _, reqModel := range []string{"local/qwen3-32b", ""} {
		h, err := adapter.Start(ctx, core.RunRequest{
			RunID:          "run_keyless_" + reqModel,
			SessionID:      "sess_keyless",
			Model:          reqModel,
			PermissionMode: permission.ModeAsk,
			Inputs:         []scheduler.RunInputItem{{InputID: "in_1", Text: "hello local"}},
			Boundary:       core.ExecutionBoundary{CWD: tmp},
		})
		if err != nil {
			t.Fatalf("Start(model=%q) failed on keyless gateway: %v", reqModel, err)
		}
		out, err := h.Wait(ctx)
		if err != nil || out.Status != scheduler.RunStatusCompleted || !strings.Contains(out.AssistantText, "Hello from local/qwen3-32b") {
			t.Fatalf("Wait(model=%q) failed: out=%+v err=%v", reqModel, out, err)
		}
	}
}

func newMockOpenAIGateway(t *testing.T, modelIDs []string, lastModel *atomic.Value) *httptest.Server {
	t.Helper()
	type listItem struct {
		ID      string `json:"id"`
		OwnedBy string `json:"owned_by"`
	}
	items := make([]listItem, 0, len(modelIDs))
	for _, id := range modelIDs {
		items = append(items, listItem{ID: id, OwnedBy: "local-gw"})
	}
	listBytes, _ := json.Marshal(map[string]any{"data": items})

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(listBytes)
		case "/v1/chat/completions":
			var reqBody struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			if lastModel != nil {
				lastModel.Store(reqBody.Model)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			chunk1 := fmt.Sprintf(`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":%q,"choices":[{"index":0,"delta":{"role":"assistant","content":"Hello from %s"},"finish_reason":null}]}`, reqBody.Model, reqBody.Model)
			chunk2 := fmt.Sprintf(`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":%q,"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":4,"total_tokens":12}}`, reqBody.Model)
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", chunk1, chunk2)
			if flusher != nil {
				flusher.Flush()
			}
		default:
			http.NotFound(w, r)
		}
	}))
}
