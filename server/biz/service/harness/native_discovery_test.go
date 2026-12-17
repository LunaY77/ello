package harness_test

import (
	"context"
	"encoding/json"
	"fmt"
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
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/agent/provider"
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

	adapter := harnesssvc.NewNativeAdapter(harnesssvc.NativeOptions{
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

	adapter := harnesssvc.NewNativeAdapter(harnesssvc.NativeOptions{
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
	handle, err := adapter.Start(ctx, harnesssvc.RunRequest{
		RunID:          "run_gw_1",
		SessionID:      "sess_gw_1",
		BotID:          "bot_gw_1",
		HarnessID:      session.HarnessNative,
		Model:          "magpie/gateway-only",
		PermissionMode: permission.ModeAsk,
		Inputs:         []session.RunInputItem{{InputID: "in_1", Text: "Say hi"}},
		Boundary:       harnesssvc.ExecutionBoundary{CWD: tmp},
	})
	if err != nil {
		t.Fatalf("Start with gateway-discovered model failed: %v", err)
	}
	outcome, err := handle.Wait(ctx)
	if err != nil || outcome.Status != session.RunStatusCompleted {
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

	adapter := harnesssvc.NewNativeAdapter(harnesssvc.NativeOptions{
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

	offlineAdapter := harnesssvc.NewNativeAdapter(harnesssvc.NativeOptions{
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

	cat := harnesssvc.NativeModelCatalog{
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
	adapter := harnesssvc.NewNativeAdapter(harnesssvc.NativeOptions{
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
