package harness_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/service/harness"
)

func emptyLookupEnv(string) string { return "" }

func mapLookupEnv(values map[string]string) func(string) string {
	return func(k string) string { return values[k] }
}

func mockInstalledProber(ver string) harness.VersionProber {
	return func(_ context.Context, _ string) (bool, string) {
		return true, ver
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func findModelByID(models []harness.ModelCapabilitySchema, id string) (harness.ModelCapabilitySchema, bool) {
	for _, m := range models {
		if m.ModelID == id {
			return m, true
		}
	}
	return harness.ModelCapabilitySchema{}, false
}

func TestClaudeDynamicModelDiscoveryPriorityLabelsAndOverrides(t *testing.T) {
	ctx := context.Background()
	cfgDir := t.TempDir()

	baseSettings := `{
		"model": "kimi-code-cn/k3.1-pro[1m]",
		"apiKeyHelper": "/usr/local/bin/secret-helper",
		"availableModels": [
			"claude-opus-4-6[1m]",
			"zai/glm-5.4[256k]:high"
		],
		"modelPicker": {
			"options": [
				{"model": "kimi-code-cn/k3.1-pro[1m]", "label": "Kimi K3.1 Pro 1M"},
				{"id": "auto/kimi-k3.1-pro[1m]", "displayName": "Auto Kimi K3.1 Pro"},
				{"model": "deepseek/r2[200k]", "display_name": "DeepSeek R2"},
				"qwen/qwen3-coder[128k]"
			]
		},
		"env": {
			"ANTHROPIC_AUTH_TOKEN": "sk-ant-secret-token-must-never-leak",
			"ANTHROPIC_API_KEY": "sk-ant-api-key-must-never-leak",
			"ANTHROPIC_BASE_URL": "https://private-gateway.internal.example/v1",
			"ANTHROPIC_MODEL": "env-base-model",
			"ANTHROPIC_DEFAULT_OPUS_MODEL": "tier/base-opus[1m]",
			"ANTHROPIC_DEFAULT_SONNET_MODEL": "tier/base-sonnet",
			"ANTHROPIC_DEFAULT_HAIKU_MODEL": "tier/base-haiku",
			"ANTHROPIC_DEFAULT_FABLE_MODEL": "tier/base-fable",
			"ANTHROPIC_SMALL_FAST_MODEL": "tier/base-small-fast",
			"CLAUDE_CODE_SUBAGENT_MODEL": "tier/base-subagent"
		},
		"modelSettings": {
			"deepseek/r2": {
				"effort_levels": ["high", "low"],
				"fast": true,
				"vision": false,
				"routing_group": "DeepSeek"
			}
		},
		"modelCapabilities": {
			"cap-only/model-a": {
				"display_name": "Cap Only Model A",
				"context_window": "500k",
				"efforts": ["medium", "max"],
				"ultracode": true,
				"supports_vision": true
			}
		}
	}`
	localSettings := `{
		"model": "local/primary-model[256k]",
		"env": {
			"ANTHROPIC_AUTH_TOKEN": "sk-ant-local-secret-must-never-leak"
		}
	}`
	writeTestFile(t, filepath.Join(cfgDir, "settings.json"), baseSettings)
	writeTestFile(t, filepath.Join(cfgDir, "settings.local.json"), localSettings)

	env := mapLookupEnv(map[string]string{
		"ANTHROPIC_MODEL":                "proc/top-model[1m]",
		"ANTHROPIC_DEFAULT_OPUS_MODEL":   "tier/proc-opus[1m]",
		"CLAUDE_CODE_MODEL_CAPABILITIES": "qwen/qwen3-coder=context:256k,efforts:low|xhigh,fast:true,vision:false,label:Qwen3 Coder,routing_group:Qwen;dsl-only/model-b=context:1m,thinking:false,ultracode",
	})

	adapter := harness.NewClaudeAdapter(harness.ClaudeOptions{
		VersionProber: mockInstalledProber("2.1.0"),
		ConfigDir:     cfgDir,
		LookupEnv:     env,
	})
	res, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("ClaudeAdapter.Probe: %v", err)
	}
	if !res.Installed || !res.Healthy {
		t.Fatalf("expected installed & healthy probe, got %+v", res)
	}

	// Verify strict primary precedence: process ANTHROPIC_MODEL > local.model > base.model > env.
	if len(res.Models) < 12 {
		t.Fatalf("expected >= 12 discovered models, got %d: %+v", len(res.Models), res.Models)
	}
	if res.Models[0].ModelID != "proc/top-model[1m]" ||
		res.Models[1].ModelID != "local/primary-model[256k]" ||
		res.Models[2].ModelID != "kimi-code-cn/k3.1-pro[1m]" {
		t.Fatalf("unexpected top-3 priority order: %q, %q, %q", res.Models[0].ModelID, res.Models[1].ModelID, res.Models[2].ModelID)
	}

	// Kimi custom model keeps original ID, backfilled picker label, parsed [1m], nil pricing, default commands.
	kimi, ok := findModelByID(res.Models, "kimi-code-cn/k3.1-pro[1m]")
	if !ok {
		t.Fatal("missing kimi-code-cn/k3.1-pro[1m]")
	}
	if kimi.DisplayName != "Kimi K3.1 Pro 1M" || kimi.ContextWindow != 1_000_000 || kimi.PricingPerMTok != nil || len(kimi.ProviderCommands) != len(harness.DefaultClaudeCommands) {
		t.Fatalf("unexpected kimi metadata: %+v", kimi)
	}

	// Built-in model ID inherits DefaultClaudeModels rich metadata while preserving [1m] ID.
	opus, ok := findModelByID(res.Models, "claude-opus-4-6[1m]")
	if !ok {
		t.Fatal("missing claude-opus-4-6[1m]")
	}
	if opus.DisplayName != "Claude Opus 4.6" || opus.PricingPerMTok == nil || !opus.Ultracode || opus.RoutingGroup == nil || *opus.RoutingGroup != "Opus" {
		t.Fatalf("expected claude-opus-4-6[1m] to inherit built-in metadata, got %+v", opus)
	}

	// Suffix :high stripped from model_id, [256k] parsed as 256_000.
	glm, ok := findModelByID(res.Models, "zai/glm-5.4[256k]")
	if !ok || glm.ContextWindow != 256_000 {
		t.Fatalf("expected zai/glm-5.4[256k] with 256k context, got ok=%v model=%+v", ok, glm)
	}

	// Auto-prefixed provider route is NOT a bare alias and preserves picker displayName.
	autoKimi, ok := findModelByID(res.Models, "auto/kimi-k3.1-pro[1m]")
	if !ok || autoKimi.DisplayName != "Auto Kimi K3.1 Pro" || autoKimi.ContextWindow != 1_000_000 {
		t.Fatalf("unexpected auto/kimi-k3.1-pro[1m]: ok=%v model=%+v", ok, autoKimi)
	}

	// modelSettings override applied by base_id match (deepseek/r2 matches deepseek/r2[200k]).
	ds, ok := findModelByID(res.Models, "deepseek/r2[200k]")
	if !ok || ds.DisplayName != "DeepSeek R2" || !ds.Fast || ds.SupportsVision ||
		ds.RoutingGroup == nil || *ds.RoutingGroup != "DeepSeek" ||
		!reflect.DeepEqual(ds.EffortLevels, []string{"low", "high"}) {
		t.Fatalf("unexpected deepseek/r2[200k] override: ok=%v model=%+v", ok, ds)
	}

	// DSL override updated qwen/qwen3-coder[128k] and introduced dsl-only/model-b.
	qwen, ok := findModelByID(res.Models, "qwen/qwen3-coder[128k]")
	if !ok || qwen.ContextWindow != 256_000 || qwen.DisplayName != "Qwen3 Coder" ||
		!qwen.Fast || qwen.SupportsVision || qwen.RoutingGroup == nil || *qwen.RoutingGroup != "Qwen" ||
		!reflect.DeepEqual(qwen.EffortLevels, []string{"low", "xhigh"}) {
		t.Fatalf("unexpected qwen DSL override: ok=%v model=%+v", ok, qwen)
	}
	dslOnly, ok := findModelByID(res.Models, "dsl-only/model-b")
	if !ok || dslOnly.ContextWindow != 1_000_000 || !dslOnly.Ultracode || len(dslOnly.EffortLevels) != 0 {
		t.Fatalf("unexpected dsl-only/model-b: ok=%v model=%+v", ok, dslOnly)
	}

	// Cap-only JSON model discovered too.
	capOnly, ok := findModelByID(res.Models, "cap-only/model-a")
	if !ok || capOnly.DisplayName != "Cap Only Model A" || capOnly.ContextWindow != 500_000 || !capOnly.Ultracode {
		t.Fatalf("unexpected cap-only/model-a: ok=%v model=%+v", ok, capOnly)
	}

	// Verify tier default models were discovered (proc opus ahead of base opus).
	if _, ok := findModelByID(res.Models, "tier/proc-opus[1m]"); !ok {
		t.Fatal("missing tier/proc-opus[1m]")
	}
	if _, ok := findModelByID(res.Models, "tier/base-subagent"); !ok {
		t.Fatal("missing tier/base-subagent")
	}

	// Security red line: NO secrets/tokens/base URLs/apiKeyHelper may leak into ProbeResult.
	rawJSON, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal ProbeResult: %v", err)
	}
	payload := string(rawJSON)
	for _, secret := range []string{
		"sk-ant-secret-token",
		"sk-ant-api-key",
		"sk-ant-local-secret",
		"private-gateway.internal.example",
		"secret-helper",
	} {
		if strings.Contains(payload, secret) {
			t.Fatalf("secret %q leaked into Claude ProbeResult: %s", secret, payload)
		}
	}
}

func TestClaudeDynamicModelDiscoveryScaleCapAndSecurityGuards(t *testing.T) {
	ctx := context.Background()

	// 1. 75 models in modelPicker.options -> ZERO truncation (all 75 returned).
	dir75 := t.TempDir()
	var opts75 []string
	for i := 1; i <= 75; i++ {
		opts75 = append(opts75, fmt.Sprintf(`{"model":"provider/model-%03d[1m]","label":"Model %03d"}`, i, i))
	}
	writeTestFile(t, filepath.Join(dir75, "settings.json"), fmt.Sprintf(`{"modelPicker":{"options":[%s]}}`, strings.Join(opts75, ",")))

	adapter75 := harness.NewClaudeAdapter(harness.ClaudeOptions{
		VersionProber: mockInstalledProber("2.0.0"),
		ConfigDir:     dir75,
		LookupEnv:     emptyLookupEnv,
	})
	res75, err := adapter75.Probe(ctx)
	if err != nil || len(res75.Models) != 75 {
		t.Fatalf("expected all 75 models without truncation, got len=%d err=%v", len(res75.Models), err)
	}

	// 2. 550 models -> safety capped at 512.
	dirCap := t.TempDir()
	var opts550 []string
	for i := 1; i <= 550; i++ {
		opts550 = append(opts550, fmt.Sprintf(`"bulk/model-%04d"`, i))
	}
	writeTestFile(t, filepath.Join(dirCap, "settings.json"), fmt.Sprintf(`{"availableModels":[%s]}`, strings.Join(opts550, ",")))
	adapterCap := harness.NewClaudeAdapter(harness.ClaudeOptions{
		VersionProber: mockInstalledProber("2.0.0"),
		ConfigDir:     dirCap,
		LookupEnv:     emptyLookupEnv,
	})
	resCap, err := adapterCap.Probe(ctx)
	if err != nil || len(resCap.Models) != 512 {
		t.Fatalf("expected safety cap of 512 models, got len=%d err=%v", len(resCap.Models), err)
	}

	// 3. Adversarial inputs & bare aliases -> all rejected, falls back cleanly to DefaultClaudeModels.
	dirBad := t.TempDir()
	longID := strings.Repeat("a", 257)
	writeTestFile(t, filepath.Join(dirBad, "settings.json"), fmt.Sprintf(`{
		"model": "--dangerously-skip-permissions",
		"availableModels": [
			"-x",
			"bad model with space",
			"bad\u0000nul",
			"bad\nctrl",
			%q,
			"default",
			"auto",
			"best",
			"opus",
			"sonnet",
			"haiku",
			"opusplan"
		]
	}`, longID))
	adapterBad := harness.NewClaudeAdapter(harness.ClaudeOptions{
		VersionProber: mockInstalledProber("2.0.0"),
		ConfigDir:     dirBad,
		LookupEnv:     emptyLookupEnv,
	})
	resBad, err := adapterBad.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe adversarial: %v", err)
	}
	if len(resBad.Models) != len(harness.DefaultClaudeModels) {
		t.Fatalf("expected fallback to DefaultClaudeModels (%d), got %d: %+v", len(harness.DefaultClaudeModels), len(resBad.Models), resBad.Models)
	}

	// 4. Malformed JSON, oversized (>2 MiB) file, and directory at settings.json degrade silently to DefaultClaudeModels.
	for _, tc := range []struct {
		name  string
		setup func(dir string)
	}{
		{"malformed json", func(dir string) {
			writeTestFile(t, filepath.Join(dir, "settings.json"), `{"model": [broken`)
		}},
		{"oversized file", func(dir string) {
			huge := `{"model":"valid/model","padding":"` + strings.Repeat("x", 2*1024*1024+128) + `"}`
			writeTestFile(t, filepath.Join(dir, "settings.json"), huge)
		}},
		{"directory instead of regular file", func(dir string) {
			if err := os.MkdirAll(filepath.Join(dir, "settings.json"), 0o755); err != nil {
				t.Fatalf("mkdir settings.json dir: %v", err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tc.setup(dir)
			ad := harness.NewClaudeAdapter(harness.ClaudeOptions{
				VersionProber: mockInstalledProber("2.0.0"),
				ConfigDir:     dir,
				LookupEnv:     emptyLookupEnv,
			})
			res, err := ad.Probe(ctx)
			if err != nil || len(res.Models) != len(harness.DefaultClaudeModels) {
				t.Fatalf("%s: expected fallback to DefaultClaudeModels, got len=%d err=%v", tc.name, len(res.Models), err)
			}
		})
	}

	// 5. CLAUDE_CONFIG_DIR env resolution works when ConfigDir is empty.
	dirEnv := t.TempDir()
	writeTestFile(t, filepath.Join(dirEnv, "settings.json"), `{"model":"env-dir/custom-model[1m]"}`)
	adapterEnv := harness.NewClaudeAdapter(harness.ClaudeOptions{
		VersionProber: mockInstalledProber("2.0.0"),
		LookupEnv:     mapLookupEnv(map[string]string{"CLAUDE_CONFIG_DIR": dirEnv}),
	})
	resEnv, err := adapterEnv.Probe(ctx)
	if err != nil || len(resEnv.Models) != 1 || resEnv.Models[0].ModelID != "env-dir/custom-model[1m]" {
		t.Fatalf("CLAUDE_CONFIG_DIR discovery failed: models=%+v err=%v", resEnv.Models, err)
	}

	// 6. JSON format in CLAUDE_CODE_MODEL_CAPABILITIES env var.
	dirJSONEnv := t.TempDir()
	adapterJSONEnv := harness.NewClaudeAdapter(harness.ClaudeOptions{
		VersionProber: mockInstalledProber("2.0.0"),
		ConfigDir:     dirJSONEnv,
		LookupEnv: mapLookupEnv(map[string]string{
			"CLAUDE_CODE_MODEL_CAPABILITIES": `{"json-env/model":{"displayName":"JSON Env Model","contextWindow":300000,"effortLevels":["xhigh","low"],"fast":true}}`,
		}),
	})
	resJSONEnv, err := adapterJSONEnv.Probe(ctx)
	if err != nil || len(resJSONEnv.Models) != 1 {
		t.Fatalf("JSON CLAUDE_CODE_MODEL_CAPABILITIES failed: models=%+v err=%v", resJSONEnv.Models, err)
	}
	m := resJSONEnv.Models[0]
	if m.ModelID != "json-env/model" || m.DisplayName != "JSON Env Model" || m.ContextWindow != 300_000 ||
		!m.Fast || !reflect.DeepEqual(m.EffortLevels, []string{"low", "xhigh"}) {
		t.Fatalf("unexpected JSON env model: %+v", m)
	}
}

// TestClaudeBareEffortFlagsColonSpecOrderAndCacheStaleness verifies real-world
// CLAUDE_CODE_MODEL_CAPABILITIES bare effort flags (effort, xhigh_effort,
// max_effort, and negations), `model:effort[ctx]` spec normalization +
// deduplication, and ClaudeAdapter.IsProbeCacheStale() hot-reload detection.
func TestClaudeBareEffortFlagsColonSpecOrderAndCacheStaleness(t *testing.T) {
	ctx := context.Background()
	cfgDir := t.TempDir()

	settings := `{
		"model": "zero-cat/claude-opus-5-5[1m]",
		"env": {
			"ANTHROPIC_DEFAULT_OPUS_MODEL": "zero-cat/claude-opus-5-5:medium[1m]",
			"ANTHROPIC_DEFAULT_SONNET_MODEL": "zero-cat/claude-sonnet-5-5:medium[1m]",
			"ANTHROPIC_SMALL_FAST_MODEL": "fastai-deepseek/deepseek-v4.1-flash:medium[1m]",
			"ANTHROPIC_DEFAULT_HAIKU_MODEL": "sonnet:medium[1m]",
			"CLAUDE_CODE_SUBAGENT_MODEL": "--injected:high[1m]",
			"CLAUDE_CODE_MODEL_CAPABILITIES": "zero-cat/claude-opus-5-5=effort,xhigh_effort,max_effort;zero-cat/claude-sonnet-5-5=xhigh_effort,effort;neg/no-max=effort,xhigh_effort,max_effort,!max_effort;neg/dash-xhigh=effort,xhigh_effort,max_effort,-xhigh_effort;neg/disabled=effort,xhigh_effort,no-effort"
		}
	}`
	settingsPath := filepath.Join(cfgDir, "settings.json")
	writeTestFile(t, settingsPath, settings)

	adapter := harness.NewClaudeAdapter(harness.ClaudeOptions{
		VersionProber: mockInstalledProber("2.1.0"),
		ConfigDir:     cfgDir,
		LookupEnv:     emptyLookupEnv,
	})

	if !adapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == true before first Probe")
	}

	res, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("ClaudeAdapter.Probe: %v", err)
	}
	if adapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == false immediately after Probe with unchanged settings")
	}

	// Ensure zero malformed `:medium` ModelIDs and zero duplicate entries for zero-cat/claude-opus-5-5.
	opusCount := 0
	for _, m := range res.Models {
		if strings.Contains(m.ModelID, ":medium") || strings.Contains(m.ModelID, ":high") {
			t.Fatalf("malformed effort suffix leaked into ModelID: %q", m.ModelID)
		}
		if strings.HasPrefix(m.ModelID, "zero-cat/claude-opus-5-5") {
			opusCount++
		}
	}
	if opusCount != 1 {
		t.Fatalf("expected exactly 1 deduplicated zero-cat/claude-opus-5-5 entry, got %d (%+v)", opusCount, res.Models)
	}

	// Verify bare effort flags and base_id matching on normalized `:medium[1m]` specs.
	wantEfforts := map[string]struct {
		ctxWin  int64
		efforts []string
	}{
		"zero-cat/claude-opus-5-5[1m]":            {1_000_000, []string{"low", "medium", "high", "xhigh", "max"}},
		"zero-cat/claude-sonnet-5-5[1m]":          {1_000_000, []string{"low", "medium", "high", "xhigh"}},
		"fastai-deepseek/deepseek-v4.1-flash[1m]": {1_000_000, []string{"low", "medium", "high"}},
		"neg/no-max":     {200_000, []string{"low", "medium", "high", "xhigh"}},
		"neg/dash-xhigh": {200_000, []string{"low", "medium", "high", "max"}},
		"neg/disabled":   {200_000, []string{}},
	}
	for id, want := range wantEfforts {
		m, ok := findModelByID(res.Models, id)
		if !ok {
			t.Fatalf("missing expected model %q in %+v", id, res.Models)
		}
		if m.ContextWindow != want.ctxWin || !reflect.DeepEqual(m.EffortLevels, want.efforts) {
			t.Fatalf("model %q got ctx=%d efforts=%v, want ctx=%d efforts=%v",
				id, m.ContextWindow, m.EffortLevels, want.ctxWin, want.efforts)
		}
	}

	// Updating settings.json flips IsProbeCacheStale() to true and next Probe returns v2.
	writeTestFile(t, settingsPath, `{"model":"audit-claude/v2-hotreload[1m]"}`)
	if !adapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == true after modifying settings.json")
	}
	resV2, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe v2: %v", err)
	}
	if _, ok := findModelByID(resV2.Models, "audit-claude/v2-hotreload[1m]"); !ok {
		t.Fatalf("expected hot-reloaded model audit-claude/v2-hotreload[1m], got %+v", resV2.Models)
	}
	if adapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == false after re-probing updated settings.json")
	}
}
