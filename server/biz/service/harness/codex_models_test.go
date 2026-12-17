package harness_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/service/harness"
)

func boolPtr(v bool) *bool { return &v }

func codexModelHelperFactory(mode string, calls *atomic.Int32) harness.CommandFactory {
	return func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		if calls != nil {
			calls.Add(1)
		}
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCodexModelListHelperProcess$")
		cmd.Env = append(os.Environ(),
			"ELLO_CODEX_MODELS_HELPER_MODE="+mode,
			"ELLO_CODEX_MODELS_HELPER_ARGS="+strings.Join(args, " "),
		)
		return cmd
	}
}

// TestCodexModelListHelperProcess is a subprocess entrypoint used by Codex
// dynamic model discovery unit tests.
func TestCodexModelListHelperProcess(t *testing.T) {
	mode := os.Getenv("ELLO_CODEX_MODELS_HELPER_MODE")
	if mode == "" {
		return
	}
	if strings.Contains(os.Getenv("ELLO_CODEX_MODELS_HELPER_ARGS"), "--version") {
		fmt.Println("codex-cli 0.42.0")
		os.Exit(0)
	}
	switch mode {
	case "paginated":
		runCodexModelListPaginatedHelper()
	case "hang":
		runCodexModelListHangHelper()
	}
	os.Exit(0)
}

func runCodexModelListPaginatedHelper() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Cursor string `json:"cursor"`
			} `json:"params"`
		}
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			continue
		}
		switch req.Method {
		case "initialize":
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"server":"codex-mock"}}`+"\n", string(req.ID))
		case "model/list":
			switch req.Params.Cursor {
			case "":
				fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"data":[{"id":"gpt-5.4-pro","displayName":"GPT-5.4 Pro","supportedReasoningEfforts":["ultra","xhigh","low","medium"],"contextWindow":400000,"inputModalities":["text","image"],"isDefault":true},{"id":"internal-hidden-model","displayName":"Hidden","hidden":true},{"id":"--injected-flag","displayName":"Bad"}],"nextCursor":"page-2"}}`+"\n", string(req.ID))
			case "page-2":
				fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"models":[{"slug":"o4-mini-codex","display_name":"o4 Mini Codex","supported_reasoning_levels":[{"effort":"max"},{"value":"minimal"},{"reasoningEffort":"high"}],"context_window":200000,"supportsVision":false}],"next_cursor":""}}`+"\n", string(req.ID))
			}
		}
	}
}

func runCodexModelListHangHelper() {
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			continue
		}
		if req.Method == "initialize" {
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"ok":true}}`+"\n", string(req.ID))
		}
		if req.Method == "model/list" {
			// Block until parent closes stdin / TreeGuard terminates us.
			select {}
		}
	}
}

func TestCodexDynamicModelDiscoveryDualLayerMergeCacheAndSecurity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cfgDir := t.TempDir()
	// Seed config.toml with primary model, reasoning effort, custom catalog path,
	// profile models, comments, and secret fields that MUST NOT leak.
	configTOML := `
# User Codex config
model = "custom-primary-codex" # inline comment
model_provider = "magpie"
model_reasoning_effort = "xhigh"
model_catalog_json = "extra-catalog.json"
openai_api_key = "sk-codex-secret-must-never-leak"

[profiles.fast]
model = "profile-fast-model"
api_key = "sk-profile-secret-must-never-leak"

[profiles."deep-work"]
model = 'profile-deep-model'

[mcp_servers.demo]
model = "ignored-non-profile-model"
`
	writeTestFile(t, filepath.Join(cfgDir, "config.toml"), configTOML)

	// Seed magpie-models.json (object with "models" key) supplying metadata for custom-primary-codex and a catalog-only model.
	magpieJSON := `{
		"models": [
			{
				"slug": "custom-primary-codex",
				"display_name": "Custom Primary Codex",
				"context_window": 512000,
				"supported_reasoning_levels": ["medium", "low"],
				"input_modalities": ["text", "image"]
			},
			{
				"id": "magpie-only-model",
				"name": "Magpie Only Model",
				"context": "300k",
				"efforts": ["high", "none"],
				"images": false
			}
		]
	}`
	writeTestFile(t, filepath.Join(cfgDir, "magpie-models.json"), magpieJSON)

	// Seed extra-catalog.json as top-level JSON array.
	extraCatalogJSON := `[
		{
			"slug": "array-catalog-model",
			"display_name": "Array Catalog Model",
			"context_window": 128000,
			"efforts": ["low", "high"]
		}
	]`
	writeTestFile(t, filepath.Join(cfgDir, "extra-catalog.json"), extraCatalogJSON)

	var mu sync.Mutex
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	var rpcCalls atomic.Int32

	adapter := harness.NewCodexAdapter(harness.CodexOptions{
		Binary:              "codex",
		CmdFactory:          codexModelHelperFactory("paginated", &rpcCalls),
		VersionProber:       mockInstalledProber("0.42.0"),
		ConfigDir:           cfgDir,
		LookupEnv:           emptyLookupEnv,
		EnableLiveDiscovery: boolPtr(true),
		DiscoveryTimeout:    5 * time.Second,
		DiscoveryCacheTTL:   60 * time.Second,
		Clock:               clock,
	})

	res, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("CodexAdapter.Probe: %v", err)
	}
	if !res.Installed || !res.Healthy {
		t.Fatalf("expected installed & healthy Codex probe, got %+v", res)
	}
	if rpcCalls.Load() != 1 {
		t.Fatalf("expected 1 RPC discovery spawn, got %d", rpcCalls.Load())
	}

	// Verify ordering: config.toml primary model first, isDefault next.
	if len(res.Models) < 6 {
		t.Fatalf("expected >= 6 merged models, got %d: %+v", len(res.Models), res.Models)
	}
	if res.Models[0].ModelID != "custom-primary-codex" {
		t.Fatalf("expected config.toml primary model first, got %q", res.Models[0].ModelID)
	}
	if res.Models[1].ModelID != "gpt-5.4-pro" {
		t.Fatalf("expected isDefault model second, got %q", res.Models[1].ModelID)
	}

	// Primary model carries catalog metadata + config.toml model_reasoning_effort ("xhigh") sorted canonically.
	primary := res.Models[0]
	if primary.DisplayName != "Custom Primary Codex" || primary.ContextWindow != 512_000 ||
		!primary.SupportsVision || !reflect.DeepEqual(primary.EffortLevels, []string{"low", "medium", "xhigh"}) {
		t.Fatalf("unexpected primary model schema: %+v", primary)
	}

	// Page 2 RPC model with object-style efforts sorted canonically and supportsVision=false.
	// Also verify page-1 RPC model preserves canonical "ultra" effort tier.
	gpt54, ok := findModelByID(res.Models, "gpt-5.4-pro")
	if !ok || !reflect.DeepEqual(gpt54.EffortLevels, []string{"low", "medium", "xhigh", "ultra"}) {
		t.Fatalf("unexpected page-1 model gpt-5.4-pro efforts: ok=%v model=%+v", ok, gpt54)
	}
	o4, ok := findModelByID(res.Models, "o4-mini-codex")
	if !ok || o4.DisplayName != "o4 Mini Codex" || o4.ContextWindow != 200_000 ||
		o4.SupportsVision || !reflect.DeepEqual(o4.EffortLevels, []string{"minimal", "high", "max"}) {
		t.Fatalf("unexpected page-2 model o4-mini-codex: ok=%v model=%+v", ok, o4)
	}

	// Catalog-only, array-catalog, and profile models all present.
	for _, wantID := range []string{"magpie-only-model", "array-catalog-model", "profile-fast-model", "profile-deep-model"} {
		if _, found := findModelByID(res.Models, wantID); !found {
			t.Fatalf("missing expected discovered model %q", wantID)
		}
	}

	// Hidden non-primary model, injected CLI flag model, and non-profile TOML key excluded.
	for _, forbiddenID := range []string{"internal-hidden-model", "--injected-flag", "ignored-non-profile-model"} {
		if _, found := findModelByID(res.Models, forbiddenID); found {
			t.Fatalf("forbidden/hidden model %q should not be returned", forbiddenID)
		}
	}

	// Security red line: NO secrets from config.toml leak into ProbeResult.
	rawJSON, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal ProbeResult: %v", err)
	}
	for _, secret := range []string{"sk-codex-secret", "sk-profile-secret"} {
		if strings.Contains(string(rawJSON), secret) {
			t.Fatalf("secret %q leaked into Codex ProbeResult", secret)
		}
	}

	// 60s RPC cache: Probe within 59s reuses RPC cache without spawning codex app-server again.
	if adapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == false right after healthy Probe")
	}
	mu.Lock()
	now = now.Add(59 * time.Second)
	mu.Unlock()
	resCached, err := adapter.Probe(ctx)
	if err != nil || len(resCached.Models) != len(res.Models) {
		t.Fatalf("cached Probe mismatch: len=%d err=%v", len(resCached.Models), err)
	}
	if rpcCalls.Load() != 1 {
		t.Fatalf("expected cache hit (1 total RPC call), got %d", rpcCalls.Load())
	}

	// ProbeFresh explicitly bypasses the 60s RPC cache even before TTL expiry.
	if _, err := adapter.ProbeFresh(ctx); err != nil {
		t.Fatalf("ProbeFresh: %v", err)
	}
	if rpcCalls.Load() != 2 {
		t.Fatalf("expected ProbeFresh to trigger a new RPC call (2 total), got %d", rpcCalls.Load())
	}

	// After 61s total from last refresh, cache expires -> IsProbeCacheStale() is true and Probe refreshes RPC.
	mu.Lock()
	now = now.Add(61 * time.Second)
	mu.Unlock()
	if !adapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == true after 60s RPC TTL expiry")
	}
	if _, err := adapter.Probe(ctx); err != nil {
		t.Fatalf("post-TTL Probe: %v", err)
	}
	if rpcCalls.Load() != 3 {
		t.Fatalf("expected cache refresh after 60s TTL (3 total RPC calls), got %d", rpcCalls.Load())
	}
}

func TestCodexDynamicModelDiscoveryFallbacksAndTestSafety(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. Unit test safety: injecting VersionProber without EnableLiveDiscovery MUST NOT spawn subprocess.
	var unexpectedCalls atomic.Int32
	stubOnly := harness.NewCodexAdapter(harness.CodexOptions{
		Binary:        "codex",
		CmdFactory:    codexModelHelperFactory("paginated", &unexpectedCalls),
		VersionProber: mockInstalledProber("0.42.0"),
		ConfigDir:     t.TempDir(),
		LookupEnv:     emptyLookupEnv,
	})
	resFallback, err := stubOnly.Probe(ctx)
	if err != nil {
		t.Fatalf("stubOnly Probe: %v", err)
	}
	if unexpectedCalls.Load() != 0 {
		t.Fatalf("expected 0 subprocess spawns when VersionProber is stubbed without EnableLiveDiscovery, got %d", unexpectedCalls.Load())
	}
	if len(resFallback.Models) != len(harness.DefaultCodexModels) {
		t.Fatalf("expected fallback to DefaultCodexModels (%d), got %d", len(harness.DefaultCodexModels), len(resFallback.Models))
	}

	// 2. Hanging codex app-server is terminated cleanly on short DiscoveryTimeout,
	// falls back to explicit local catalog, and NEVER caches the failed RPC result.
	cfgDir := t.TempDir()
	writeTestFile(t, filepath.Join(cfgDir, "config.toml"), `model_catalog_json = "magpie-models.json"`)
	writeTestFile(t, filepath.Join(cfgDir, "magpie-models.json"), `{"data":[{"id":"local-fallback-model","displayName":"Local Fallback","contextWindow":256000}]}`)
	var hangCalls atomic.Int32
	hangAdapter := harness.NewCodexAdapter(harness.CodexOptions{
		Binary:              "codex",
		CmdFactory:          codexModelHelperFactory("hang", &hangCalls),
		VersionProber:       mockInstalledProber("0.42.0"),
		ConfigDir:           cfgDir,
		LookupEnv:           emptyLookupEnv,
		EnableLiveDiscovery: boolPtr(true),
		DiscoveryTimeout:    250 * time.Millisecond,
	})
	start := time.Now()
	resHang, err := hangAdapter.Probe(ctx)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("hangAdapter Probe: %v", err)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("hanging codex app-server probe took too long to abort: %v", elapsed)
	}
	if len(resHang.Models) != 1 || resHang.Models[0].ModelID != "local-fallback-model" {
		t.Fatalf("expected fallback to local catalog after RPC timeout, got %+v", resHang.Models)
	}
	if !hangAdapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == true after failed/degraded RPC (must never cache failures)")
	}
	if _, err := hangAdapter.Probe(ctx); err != nil {
		t.Fatalf("second hangAdapter Probe: %v", err)
	}
	if hangCalls.Load() != 2 {
		t.Fatalf("expected failed RPC not to be cached (want 2 RPC attempts, got %d)", hangCalls.Load())
	}

	// 3. CODEX_HOME env resolution works when ConfigDir is empty.
	envDir := t.TempDir()
	writeTestFile(t, filepath.Join(envDir, "config.toml"), `model = "codex-home-model"`)
	envAdapter := harness.NewCodexAdapter(harness.CodexOptions{
		VersionProber: mockInstalledProber("0.42.0"),
		LookupEnv:     mapLookupEnv(map[string]string{"CODEX_HOME": envDir}),
	})
	resEnv, err := envAdapter.Probe(ctx)
	if err != nil || len(resEnv.Models) != 1 || resEnv.Models[0].ModelID != "codex-home-model" {
		t.Fatalf("CODEX_HOME discovery failed: models=%+v err=%v", resEnv.Models, err)
	}
}

// TestCodexConfigTOMLMalformedOversizedAndBOM verifies go-toml/v2 graceful
// degradation on syntax errors, size-limit enforcement (> 2 MiB), UTF-8 BOM +
// CRLF handling, nested subtable exclusion, and deterministic profile sorting.
func TestCodexConfigTOMLMalformedOversizedAndBOM(t *testing.T) {
	ctx := context.Background()

	// 1. Malformed config.toml degrades cleanly without failing Probe and does not load unconfigured magpie-models.json.
	malformedDir := t.TempDir()
	writeTestFile(t, filepath.Join(malformedDir, "config.toml"), "model = \"unterminated\n[profiles.broken\n")
	writeTestFile(t, filepath.Join(malformedDir, "magpie-models.json"), `{"models":[{"id":"unused-magpie-model"}]}`)
	badAdapter := harness.NewCodexAdapter(harness.CodexOptions{
		VersionProber: mockInstalledProber("0.42.0"),
		ConfigDir:     malformedDir,
		LookupEnv:     emptyLookupEnv,
	})
	resBad, err := badAdapter.Probe(ctx)
	if err != nil {
		t.Fatalf("malformed config.toml Probe error: %v", err)
	}
	if len(resBad.Models) != len(harness.DefaultCodexModels) {
		t.Fatalf("expected DefaultCodexModels fallback on malformed config.toml, got %+v", resBad.Models)
	}

	// 2. Oversized config.toml (> 2 MiB) is rejected before parsing and falls back to DefaultCodexModels.
	oversizedDir := t.TempDir()
	oversized := "model = \"should-not-be-read\"\n# " + strings.Repeat("A", 2*1024*1024+128) + "\n"
	writeTestFile(t, filepath.Join(oversizedDir, "config.toml"), oversized)
	oversizedAdapter := harness.NewCodexAdapter(harness.CodexOptions{
		VersionProber: mockInstalledProber("0.42.0"),
		ConfigDir:     oversizedDir,
		LookupEnv:     emptyLookupEnv,
	})
	resOversized, err := oversizedAdapter.Probe(ctx)
	if err != nil {
		t.Fatalf("oversized config.toml Probe error: %v", err)
	}
	if len(resOversized.Models) != len(harness.DefaultCodexModels) {
		t.Fatalf("expected DefaultCodexModels fallback for oversized config.toml, got %+v", resOversized.Models)
	}

	// 3. UTF-8 BOM + CRLF + nested [profiles.*.nested] ignored + deterministic alphabetical profile order.
	bomDir := t.TempDir()
	bomTOML := "\xEF\xBB\xBFmodel = \"primary-bom-model\"\r\n" +
		"[profiles.zeta]\r\nmodel = \"z-model\"\r\n" +
		"[profiles.alpha]\r\nmodel = \"a-model\"\r\n" +
		"[profiles.alpha.nested]\r\nmodel = \"ignored-nested-profile-model\"\r\n"
	writeTestFile(t, filepath.Join(bomDir, "config.toml"), bomTOML)
	bomAdapter := harness.NewCodexAdapter(harness.CodexOptions{
		VersionProber: mockInstalledProber("0.42.0"),
		ConfigDir:     bomDir,
		LookupEnv:     emptyLookupEnv,
	})
	resBOM, err := bomAdapter.Probe(ctx)
	if err != nil {
		t.Fatalf("BOM config.toml Probe error: %v", err)
	}
	gotIDs := make([]string, 0, len(resBOM.Models))
	for _, m := range resBOM.Models {
		gotIDs = append(gotIDs, m.ModelID)
	}
	wantIDs := []string{"primary-bom-model", "a-model", "z-model"}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("BOM + sorted profiles = %v, want %v", gotIDs, wantIDs)
	}
}

// TestCodexHotReloadCacheInvalidationAndMagpieGating verifies:
//  1. Unconfigured/stray magpie-models.json is NEVER merged unless config.toml
//     activates model_provider = "magpie" (root or active profile) or names it
//     via model_catalog_json.
//  2. Modifying config.toml or catalog JSON immediately flips IsProbeCacheStale()
//     and is reflected on the very next Probe call without waiting for the 60s TTL.
func TestCodexHotReloadCacheInvalidationAndMagpieGating(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.toml")
	magpiePath := filepath.Join(cfgDir, "magpie-models.json")
	catalogPath := filepath.Join(cfgDir, "custom-catalog.json")

	// Seed stray magpie-models.json alongside native (non-magpie) config.toml.
	writeTestFile(t, magpiePath, `{"models":[{"id":"magpie/should-stay-hidden"}]}`)
	writeTestFile(t, cfgPath, `
model = "audit-codex-v1"
[profiles.magpie]
model_provider = "magpie"
`)

	var rpcCalls atomic.Int32
	adapter := harness.NewCodexAdapter(harness.CodexOptions{
		Binary:              "codex",
		CmdFactory:          codexModelHelperFactory("paginated", &rpcCalls),
		VersionProber:       mockInstalledProber("0.172.0"),
		ConfigDir:           cfgDir,
		LookupEnv:           emptyLookupEnv,
		EnableLiveDiscovery: boolPtr(true),
		DiscoveryTimeout:    5 * time.Second,
		DiscoveryCacheTTL:   60 * time.Second,
	})

	// 1. Initial probe sees audit-codex-v1 + RPC models, and MUST exclude stray magpie-models.json.
	res1, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe v1: %v", err)
	}
	if _, found := findModelByID(res1.Models, "audit-codex-v1"); !found {
		t.Fatalf("expected audit-codex-v1 in %+v", res1.Models)
	}
	if _, leaked := findModelByID(res1.Models, "magpie/should-stay-hidden"); leaked {
		t.Fatalf("unused magpie-models.json leaked when model_provider != magpie: %+v", res1.Models)
	}
	if rpcCalls.Load() != 1 {
		t.Fatalf("expected 1 RPC call, got %d", rpcCalls.Load())
	}
	if adapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == false after initial Probe")
	}

	// 2. Edit config.toml to v2 AND activate profile = "magpie" + custom-catalog.json within 60s TTL.
	writeTestFile(t, catalogPath, `{"models":[{"id":"catalog-v1"}]}`)
	writeTestFile(t, cfgPath, `
model = "audit-codex-v2-hotreload"
profile = "magpie"
model_catalog_json = "custom-catalog.json"

[profiles.magpie]
model_provider = "magpie"
`)
	if !adapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == true immediately after editing config.toml")
	}
	res2, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe v2: %v", err)
	}
	if len(res2.Models) == 0 || res2.Models[0].ModelID != "audit-codex-v2-hotreload" {
		t.Fatalf("expected hot-reloaded primary model audit-codex-v2-hotreload first, got %+v", res2.Models)
	}
	if _, found := findModelByID(res2.Models, "magpie/should-stay-hidden"); !found {
		t.Fatalf("expected magpie-models.json to load once active profile selects model_provider=magpie")
	}
	if _, found := findModelByID(res2.Models, "catalog-v1"); !found {
		t.Fatalf("expected catalog-v1 from model_catalog_json")
	}
	if rpcCalls.Load() != 2 {
		t.Fatalf("expected config.toml edit to invalidate RPC cache (2 total calls), got %d", rpcCalls.Load())
	}

	// 3. Edit ONLY custom-catalog.json (without changing config.toml): IsProbeCacheStale flips true
	// and Probe immediately surfaces catalog-v2 while reusing the healthy RPC cache.
	writeTestFile(t, catalogPath, `{"models":[{"id":"catalog-v2-hotreload"}]}`)
	if !adapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == true after modifying custom-catalog.json")
	}
	res3, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe v3: %v", err)
	}
	if _, found := findModelByID(res3.Models, "catalog-v2-hotreload"); !found {
		t.Fatalf("expected catalog-v2-hotreload immediately on Probe, got %+v", res3.Models)
	}
	if rpcCalls.Load() != 2 {
		t.Fatalf("expected catalog-only edit to reuse healthy RPC cache (still 2 calls), got %d", rpcCalls.Load())
	}
}
