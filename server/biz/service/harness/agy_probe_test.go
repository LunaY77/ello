package harness_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/service/harness"
	hagy "github.com/LunaY77/ello/server/biz/service/harness/agy"
	"github.com/LunaY77/ello/server/biz/service/harness/claude"
	"github.com/LunaY77/ello/server/biz/service/harness/codex"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/proc"
)

const agyProbeHelperEnvKey = "ELLO_AGY_PROBE_TEST_HELPER_MODE"

func agyProbeHelperCmdFactory(mode string, extraEnv ...string) core.CommandFactory {
	return func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		cmdArgs := append([]string{"-test.run=^TestAgyProbeHelperProcess$", "--"}, args...)
		cmd := exec.CommandContext(ctx, os.Args[0], cmdArgs...)
		cmd.Env = append([]string{agyProbeHelperEnvKey + "=" + mode}, extraEnv...)
		return cmd
	}
}

// TestAgyProbeHelperProcess simulates isolated `agy acp` discovery and runtime
// config-option/model switching without network access or real CLI binaries.
func TestAgyProbeHelperProcess(t *testing.T) {
	mode := os.Getenv(agyProbeHelperEnvKey)
	if mode == "" {
		return
	}
	switch mode {
	case "probe-ok":
		runAgyProbeMock("ok")
	case "probe-auth-required":
		runAgyProbeMock("auth")
	case "probe-tos":
		runAgyProbeMock("tos")
	case "probe-empty":
		runAgyProbeMock("empty")
	case "runtime-config-options":
		runAgyRuntimeConfigMock(true)
	case "runtime-set-model-fallback":
		runAgyRuntimeConfigMock(false)
	default:
		os.Exit(2)
	}
	os.Exit(0)
}

func runAgyProbeMock(variant string) {
	if err := verifyIsolatedProbeEnvironment(); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(21)
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for sc.Scan() {
		var req map[string]any
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			continue
		}
		method, _ := req["method"].(string)
		id := req["id"]
		switch method {
		case "initialize":
			params, _ := req["params"].(map[string]any)
			ci, _ := params["clientInfo"].(map[string]any)
			if ci["name"] != hagy.ClientName || ci["title"] != hagy.ClientTitle {
				fmt.Fprintf(os.Stderr, "unexpected clientInfo: %+v\n", ci)
				os.Exit(22)
			}
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result":  map[string]any{"protocolVersion": 1, "agentInfo": map[string]any{"name": "agy-probe-mock"}},
			})
		case "session/new":
			switch variant {
			case "auth":
				emitJSONLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      id,
					"error":   map[string]any{"code": -32000, "message": "Authentication required: not logged in"},
				})
				return
			case "tos":
				emitJSONLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      id,
					"error":   map[string]any{"code": 403, "message": "Account has been disabled due to Terms of Service violation https://support.google.com/accounts/contact/disabled2"},
				})
				return
			case "empty":
				emitJSONLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      id,
					"result":  map[string]any{"sessionId": "probe_sess_empty", "models": map[string]any{"availableModels": []any{}}},
				})
			default:
				emitJSONLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      id,
					"result": map[string]any{
						"sessionId": "probe_sess_1",
						"models": map[string]any{
							"currentModelId": "gemini-4-neon-high",
							"availableModels": []any{
								map[string]any{"modelId": "gemini-4-neon-high", "name": "Gemini 4 Neon (High)"},
								map[string]any{"modelId": "gemini-4-neon-xhigh", "name": "Gemini 4 Neon (XHigh)"},
								map[string]any{"modelId": "gemini-4-neon-low", "name": "Gemini 4 Neon (Low)"},
								map[string]any{"modelId": "gemini-4-neon-medium", "name": "Gemini 4 Neon (Medium)"},
								map[string]any{"modelId": "gemini-pro-orchestrator-neon", "name": "Orchestrator (Neon)"},
								map[string]any{"modelId": "claude-opus-5-5-high", "name": "Claude Opus 5.5 (High)"},
								map[string]any{"modelId": "claude-opus-5-5-low", "name": "Claude Opus 5.5 (Low)"},
							},
						},
						"configOptions": []any{
							map[string]any{
								"id": "model", "name": "Model", "category": "model", "type": "select", "currentValue": "gemini-4-neon",
								"options": []any{
									map[string]any{"value": "gemini-4-neon", "name": "Gemini 4 Neon"},
									map[string]any{"value": "gemini-pro-orchestrator-neon", "name": "Orchestrator (Neon)"},
									map[string]any{"value": "claude-opus-5-5", "name": "Claude Opus 5.5"},
								},
							},
						},
					},
				})
			}
		case "session/close":
			if marker := os.Getenv("ELLO_PROBE_CLOSE_MARKER"); marker != "" {
				_ = os.WriteFile(marker, []byte("closed"), 0o600)
			}
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"ok": true}})
		}
	}
}

func verifyIsolatedProbeEnvironment() error {
	args := extractHelperArgs()
	if len(args) == 0 || args[0] != "acp" {
		return fmt.Errorf("expected first arg 'acp', got %v", args)
	}
	if err := hagy.AssertNotToollessProxyArgv(args); err != nil {
		return err
	}
	if os.Getenv("AGY_CLI_DISABLE_AUTO_UPDATE") != "true" {
		return fmt.Errorf("expected AGY_CLI_DISABLE_AUTO_UPDATE=true")
	}
	if os.Getenv("OPENAI_API_KEY") != "" || os.Getenv("AGY_API_BASE_URL") != "" {
		return fmt.Errorf("denied env var leaked into isolated probe")
	}
	var appDataDir, geminiDir string
	for i := 0; i < len(args)-1; i++ {
		switch args[i] {
		case "--app-data-dir":
			appDataDir = args[i+1]
		case "--gemini-dir":
			geminiDir = args[i+1]
		}
	}
	if !strings.HasPrefix(appDataDir, "ello-probe-") {
		return fmt.Errorf("expected unique --app-data-dir ello-probe-*, got %q", appDataDir)
	}
	if geminiDir == "" {
		return fmt.Errorf("missing --gemini-dir")
	}
	if infoPath := os.Getenv("ELLO_PROBE_META_OUT"); infoPath != "" {
		meta := fmt.Sprintf("gemini_dir=%s\npid=%d\n", geminiDir, os.Getpid())
		_ = os.WriteFile(infoPath, []byte(meta), 0o600)
	}
	if os.Getenv("ELLO_PROBE_EXPECT_SEED") == "1" {
		if _, err := os.Stat(filepath.Join(geminiDir, "settings.json")); err != nil {
			return fmt.Errorf("expected settings.json copied into %s: %w", geminiDir, err)
		}
		if _, err := os.Stat(filepath.Join(geminiDir, "cache", "antigravity-keyring-unavailable")); err != nil {
			return fmt.Errorf("expected keyring marker copied into %s: %w", geminiDir, err)
		}
		if _, err := os.Stat(filepath.Join(geminiDir, "conversations.db")); !os.IsNotExist(err) {
			return fmt.Errorf("conversations.db must NEVER be copied into isolated discovery dir")
		}
	}
	return nil
}

func runAgyRuntimeConfigMock(withConfigOptions bool) {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	appliedModel := "default"
	appliedEffort := "default"
	usedSetModel := false

	for sc.Scan() {
		var req map[string]any
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			continue
		}
		method, _ := req["method"].(string)
		id := req["id"]
		params, _ := req["params"].(map[string]any)
		switch method {
		case "initialize":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1}})
		case "session/new":
			res := map[string]any{"sessionId": "rt_sess_1"}
			if withConfigOptions {
				res["configOptions"] = []any{
					map[string]any{
						"id": "model", "category": "model", "currentValue": "gemini-4-neon",
						"options": []any{
							map[string]any{"value": "gemini-4-neon", "name": "Gemini 4 Neon"},
							map[string]any{"value": "gemini-4-carbon", "name": "Gemini 4 Carbon"},
						},
					},
					map[string]any{
						"id": "thought_level", "category": "thought_level", "currentValue": "high",
						"options": []any{
							map[string]any{"value": "low", "name": "Low"},
							map[string]any{"value": "medium", "name": "Medium"},
							map[string]any{"value": "high", "name": "High"},
							map[string]any{"value": "xhigh", "name": "Extra"},
						},
					},
				}
			}
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": res})
		case "session/set_config_option":
			cfgID, _ := params["configId"].(string)
			val, _ := params["value"].(string)
			switch cfgID {
			case "model":
				appliedModel = val
			case "thought_level":
				appliedEffort = val
			}
			// Simulate real agy narrowing thought_level options when switching to gemini-4-carbon.
			thoughtOpts := []any{
				map[string]any{"value": "low", "name": "Low"},
				map[string]any{"value": "medium", "name": "Medium"},
				map[string]any{"value": "high", "name": "High"},
			}
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"configOptions": []any{
						map[string]any{
							"id": "model", "category": "model", "currentValue": appliedModel,
							"options": []any{
								map[string]any{"value": "gemini-4-neon", "name": "Gemini 4 Neon"},
								map[string]any{"value": "gemini-4-carbon", "name": "Gemini 4 Carbon"},
							},
						},
						map[string]any{
							"id": "thought_level", "category": "thought_level", "currentValue": appliedEffort,
							"options": thoughtOpts,
						},
					},
				},
			})
		case "session/set_model":
			usedSetModel = true
			appliedModel, _ = params["modelId"].(string)
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"ok": true}})
		case "session/prompt":
			sid, _ := params["sessionId"].(string)
			summary := fmt.Sprintf("model=%s|effort=%s|set_model=%v", appliedModel, appliedEffort, usedSetModel)
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": sid,
					"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": summary}},
				},
			})
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})
		}
	}
}

func extractHelperArgs() []string {
	for i, a := range os.Args {
		if a == "--" {
			return os.Args[i+1:]
		}
	}
	return nil
}

func TestFoldAgyACPDiscovery(t *testing.T) {
	available := []hagy.ACPAvailableModel{
		{ModelID: "gemini-4-neon-high", Name: "Gemini 4 Neon (High)"},
		{ModelID: "gemini-4-neon-xhigh", Name: "Gemini 4 Neon (XHigh)"},
		{ModelID: "gemini-4-neon-low", Name: "Gemini 4 Neon (Low)"},
		{ModelID: "gemini-4-neon-medium", Name: "Gemini 4 Neon (Medium)"},
		{ModelID: "gemini-4-flash:high", Name: "Gemini 4 Flash (High)"},
		{ModelID: "gemini-4-flash:low", Name: "Gemini 4 Flash (Low)"},
		{ModelID: "gemini-pro-orchestrator-neon", Name: "Orchestrator (Neon)"},
		{ModelID: "claude-opus-5-5-high", Name: "Claude Opus 5.5 (High)"},
		{ModelID: "claude-opus-5-5-low", Name: "Claude Opus 5.5 (Low)"},
		{ModelID: "claude-opus-5-5-medium", Name: "Claude Opus 5.5 (Medium)"},
		{ModelID: "gemini-unlisted-max", Name: "Gemini Unlisted (Max)"},
	}
	cfgOpts := []hagy.ACPConfigOption{
		{
			ID:       "model",
			Category: "model",
			Options: []hagy.ACPConfigOptionChoice{
				{
					Group: "Gemini",
					Options: []hagy.ACPConfigOptionChoice{
						{Value: "gemini-4-neon", Name: "Gemini 4 Neon"},
						{Value: "gemini-4-flash", Name: "Gemini 4 Flash"},
						{Value: "gemini-pro-orchestrator-neon", Name: "Orchestrator (Neon)"},
					},
				},
				{Value: "claude-opus-5-5", Name: "Claude Opus 5.5"},
			},
		},
	}

	folded := hagy.FoldACPDiscovery(available, cfgOpts)
	if len(folded) != 5 {
		t.Fatalf("expected 5 folded families, got %d: %+v", len(folded), folded)
	}

	wantOrder := []string{"gemini-4-neon", "gemini-4-flash", "gemini-pro-orchestrator-neon", "claude-opus-5-5", "gemini-unlisted"}
	for i, wantID := range wantOrder {
		if folded[i].ModelID != wantID {
			t.Fatalf("folded[%d].ModelID = %q, want %q", i, folded[i].ModelID, wantID)
		}
		if folded[i].ContextWindow != 1_000_000 || !folded[i].SupportsVision || len(folded[i].ProviderCommands) == 0 {
			t.Fatalf("folded[%d] missing standard AGY capabilities: %+v", i, folded[i])
		}
	}

	if !slices.Equal(folded[0].EffortLevels, []string{"low", "medium", "high", "xhigh"}) {
		t.Fatalf("gemini-4-neon efforts = %v", folded[0].EffortLevels)
	}
	if folded[0].DisplayName != "Gemini 4 Neon" || folded[0].RoutingGroup == nil || *folded[0].RoutingGroup != "Gemini Pro" {
		t.Fatalf("unexpected gemini-4-neon metadata: %+v", folded[0])
	}

	if !folded[1].Fast || folded[1].RoutingGroup == nil || *folded[1].RoutingGroup != "Gemini Flash" || !slices.Equal(folded[1].EffortLevels, []string{"low", "high"}) {
		t.Fatalf("unexpected gemini-4-flash metadata: %+v", folded[1])
	}

	if folded[2].DisplayName != "Orchestrator (Neon)" || !folded[2].Ultracode || folded[2].RoutingGroup == nil || *folded[2].RoutingGroup != "Orchestrator" || len(folded[2].EffortLevels) != 0 {
		t.Fatalf("unexpected orchestrator metadata: %+v", folded[2])
	}

	if !folded[3].Ultracode || folded[3].RoutingGroup == nil || *folded[3].RoutingGroup != "Claude" || !slices.Equal(folded[3].EffortLevels, []string{"low", "medium", "high"}) {
		t.Fatalf("unexpected claude-opus-5-5 metadata: %+v", folded[3])
	}

	if folded[4].DisplayName != "Gemini Unlisted" || !slices.Equal(folded[4].EffortLevels, []string{"max"}) {
		t.Fatalf("unexpected unlisted model metadata: %+v", folded[4])
	}
}

func TestAgyIsolatedACPProbeComplianceAndCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv("OPENAI_API_KEY", "sk-must-not-leak-into-probe")
	t.Setenv("AGY_API_BASE_URL", "https://evil.proxy.invalid")

	srcGemini := filepath.Join(fakeHome, ".gemini")
	if err := os.MkdirAll(filepath.Join(srcGemini, "cache"), 0o700); err != nil {
		t.Fatalf("mkdir src .gemini: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcGemini, "settings.json"), []byte(`{"theme":"dark"}`), 0o600); err != nil {
		t.Fatalf("write settings.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcGemini, "cache", "antigravity-keyring-unavailable"), []byte("1"), 0o600); err != nil {
		t.Fatalf("write keyring marker: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcGemini, "conversations.db"), []byte("PRIVATE_CONVERSATION_DB"), 0o600); err != nil {
		t.Fatalf("write conversations.db: %v", err)
	}

	metaPath := filepath.Join(t.TempDir(), "probe_meta.txt")
	closeMarker := filepath.Join(t.TempDir(), "session_closed.txt")
	adapter := hagy.NewAdapter(hagy.Options{
		Binary:  "agy",
		HomeDir: fakeHome,
		VersionProber: func(_ context.Context, _ string) (bool, string) {
			return true, "1.5.31"
		},
		CmdFactory: agyProbeHelperCmdFactory(
			"probe-ok",
			"ELLO_PROBE_EXPECT_SEED=1",
			"ELLO_PROBE_META_OUT="+metaPath,
			"ELLO_PROBE_CLOSE_MARKER="+closeMarker,
		),
	})
	defer func() { _ = adapter.Close() }()

	res, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe error = %v", err)
	}
	if !res.Installed || !res.Healthy || res.Authenticated == nil || !*res.Authenticated {
		t.Fatalf("expected healthy authenticated probe result, got %+v", res)
	}
	if len(res.Models) != 3 || res.Models[0].ModelID != "gemini-4-neon" || !slices.Equal(res.Models[0].EffortLevels, []string{"low", "medium", "high", "xhigh"}) {
		t.Fatalf("unexpected folded probe models: %+v", res.Models)
	}
	if _, err := os.Stat(closeMarker); err != nil {
		t.Fatalf("expected session/close to be called before teardown: %v", err)
	}

	metaBytes, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatalf("read probe meta: %v", err)
	}
	var geminiDir string
	var probePID int
	for _, line := range strings.Split(string(metaBytes), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			switch k {
			case "gemini_dir":
				geminiDir = v
			case "pid":
				_, _ = fmt.Sscanf(v, "%d", &probePID)
			}
		}
	}
	if geminiDir == "" || probePID == 0 {
		t.Fatalf("incomplete probe metadata: %s", string(metaBytes))
	}
	// Temp dir and child process must both be completely cleaned up.
	if _, err := os.Stat(filepath.Dir(geminiDir)); !os.IsNotExist(err) {
		t.Fatalf("expected isolated temp dir %s to be deleted, stat err=%v", filepath.Dir(geminiDir), err)
	}
	if proc.IsProcessAlive(probePID) {
		t.Fatalf("expected probe child PID %d to be terminated", probePID)
	}
}

func TestAgyIsolatedACPProbeCacheAndForceRefresh(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	clockFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	var spawns atomic.Int32
	baseFactory := agyProbeHelperCmdFactory("probe-ok")
	countingFactory := func(c context.Context, name string, args ...string) *exec.Cmd {
		spawns.Add(1)
		return baseFactory(c, name, args...)
	}

	adapter := hagy.NewAdapter(hagy.Options{
		Binary:     "agy",
		HomeDir:    t.TempDir(),
		Clock:      clockFn,
		CmdFactory: countingFactory,
		VersionProber: func(_ context.Context, _ string) (bool, string) {
			return true, "1.5.31"
		},
	})
	defer func() { _ = adapter.Close() }()

	if _, err := adapter.Probe(ctx); err != nil {
		t.Fatalf("Probe #1: %v", err)
	}
	if got := spawns.Load(); got != 1 {
		t.Fatalf("expected 1 probe spawn, got %d", got)
	}

	// Within 60s TTL, Probe reuses cache without spawning another ACP process.
	advance(30 * time.Second)
	if _, err := adapter.Probe(ctx); err != nil {
		t.Fatalf("Probe #2: %v", err)
	}
	if got := spawns.Load(); got != 1 {
		t.Fatalf("expected cached Probe within 60s to keep spawns=1, got %d", got)
	}

	// ProbeFresh bypasses the 60s cache immediately.
	if _, err := adapter.ProbeFresh(ctx); err != nil {
		t.Fatalf("ProbeFresh: %v", err)
	}
	if got := spawns.Load(); got != 2 {
		t.Fatalf("expected ProbeFresh to spawn probe #2, got %d", got)
	}

	// Advancing past 60s TTL expires cache.
	advance(61 * time.Second)
	if _, err := adapter.Probe(ctx); err != nil {
		t.Fatalf("Probe #3: %v", err)
	}
	if got := spawns.Load(); got != 3 {
		t.Fatalf("expected expired cache to spawn probe #3, got %d", got)
	}
}

func TestAgyIsolatedACPProbeAuthRequiredToSAndFallback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. Unauthenticated (-32000) -> Authenticated=false, Healthy=false, fallback models unavailable.
	authAdapter := hagy.NewAdapter(hagy.Options{
		Binary:        "agy",
		HomeDir:       t.TempDir(),
		VersionProber: func(_ context.Context, _ string) (bool, string) { return true, "1.5.31" },
		CmdFactory:    agyProbeHelperCmdFactory("probe-auth-required"),
	})
	defer func() { _ = authAdapter.Close() }()
	authRes, err := authAdapter.Probe(ctx)
	if err != nil {
		t.Fatalf("auth Probe error = %v", err)
	}
	if authRes.Authenticated == nil || *authRes.Authenticated || authRes.Healthy {
		t.Fatalf("expected Authenticated=false & Healthy=false, got %+v", authRes)
	}
	if len(authRes.Models) != len(hagy.DefaultAgyModels) || authRes.Models[0].Available {
		t.Fatalf("expected unavailable DefaultAgyModels fallback, got %+v", authRes.Models)
	}

	// 2. ToS violation during probe trips Breaker immediately and blocks next probe spawn.
	var tosSpawns atomic.Int32
	baseToS := agyProbeHelperCmdFactory("probe-tos")
	tosAdapter := hagy.NewAdapter(hagy.Options{
		Binary:        "agy",
		HomeDir:       t.TempDir(),
		VersionProber: func(_ context.Context, _ string) (bool, string) { return true, "1.5.31" },
		CmdFactory: func(c context.Context, name string, args ...string) *exec.Cmd {
			tosSpawns.Add(1)
			return baseToS(c, name, args...)
		},
	})
	defer func() { _ = tosAdapter.Close() }()
	tosRes, err := tosAdapter.Probe(ctx)
	if err != nil {
		t.Fatalf("tos Probe error = %v", err)
	}
	if !tosAdapter.Breaker.IsOpen() || tosRes.Healthy || tosRes.CircuitBreaker.State != "open" {
		t.Fatalf("expected tripped circuit breaker on ToS probe error, got %+v", tosRes)
	}
	_, _ = tosAdapter.ProbeFresh(ctx)
	if got := tosSpawns.Load(); got != 1 {
		t.Fatalf("open circuit breaker must block subsequent probe launches, spawns=%d", got)
	}

	// 3. Empty discovery falls back to DefaultAgyModels.
	emptyAdapter := hagy.NewAdapter(hagy.Options{
		Binary:        "agy",
		HomeDir:       t.TempDir(),
		VersionProber: func(_ context.Context, _ string) (bool, string) { return true, "1.5.31" },
		CmdFactory:    agyProbeHelperCmdFactory("probe-empty"),
	})
	defer func() { _ = emptyAdapter.Close() }()
	emptyRes, err := emptyAdapter.Probe(ctx)
	if err != nil {
		t.Fatalf("empty Probe error = %v", err)
	}
	if !emptyRes.Healthy || len(emptyRes.Models) != len(hagy.DefaultAgyModels) {
		t.Fatalf("expected DefaultAgyModels fallback on empty discovery, got %+v", emptyRes)
	}
}

func TestAgyHandleAppliesModelAndEffortConfigOptions(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. configOptions present -> calls session/set_config_option for both model and thought_level.
	adapter := hagy.NewAdapter(hagy.Options{
		Binary:     "agy",
		CmdFactory: agyProbeHelperCmdFactory("runtime-config-options"),
		RPCTimeout: 5 * time.Second,
	})
	defer func() { _ = adapter.Close() }()

	h, err := adapter.Start(ctx, core.RunRequest{
		RunID:     "run_cfg_1",
		SessionID: "sess_cfg_1",
		Model:     "gemini-4-carbon",
		Effort:    "medium",
		Inputs:    []scheduler.RunInputItem{{Text: "hello"}},
		Boundary:  core.ExecutionBoundary{CWD: t.TempDir()},
	})
	if err != nil {
		t.Fatalf("Start (configOptions): %v", err)
	}
	out, err := h.Wait(ctx)
	if err != nil || out.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait (configOptions): out=%+v err=%v", out, err)
	}
	if out.AssistantText != "model=gemini-4-carbon|effort=medium|set_model=false" {
		t.Fatalf("expected set_config_option for model & effort, got %q", out.AssistantText)
	}

	// 2. No model configOption -> falls back to session/set_model.
	fallbackAdapter := hagy.NewAdapter(hagy.Options{
		Binary:     "agy",
		CmdFactory: agyProbeHelperCmdFactory("runtime-set-model-fallback"),
		RPCTimeout: 5 * time.Second,
	})
	defer func() { _ = fallbackAdapter.Close() }()

	h2, err := fallbackAdapter.Start(ctx, core.RunRequest{
		RunID:     "run_cfg_2",
		SessionID: "sess_cfg_2",
		Model:     "gemini-4-neon",
		Inputs:    []scheduler.RunInputItem{{Text: "hello"}},
		Boundary:  core.ExecutionBoundary{CWD: t.TempDir()},
	})
	if err != nil {
		t.Fatalf("Start (set_model fallback): %v", err)
	}
	out2, err := h2.Wait(ctx)
	if err != nil || out2.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait (set_model fallback): out=%+v err=%v", out2, err)
	}
	if out2.AssistantText != "model=gemini-4-neon|effort=default|set_model=true" {
		t.Fatalf("expected session/set_model fallback, got %q", out2.AssistantText)
	}
}

func TestRegistryListHarnessesHonorsAgyTTLAndSignInInvalidation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 17, 13, 0, 0, 0, time.UTC)
	clockFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	var probeMode atomic.Value
	probeMode.Store("probe-auth-required")
	var probeSpawns atomic.Int32

	loginFactory := helperCmdFactory("agy-login-ok")
	routerFactory := func(c context.Context, name string, args ...string) *exec.Cmd {
		if len(args) >= 2 && args[0] == "acp" && args[1] == "--login" {
			return loginFactory(c, name, args...)
		}
		probeSpawns.Add(1)
		mode, _ := probeMode.Load().(string)
		return agyProbeHelperCmdFactory(mode)(c, name, args...)
	}

	mockOff := func(_ context.Context, _ string) (bool, string) { return false, "" }
	agy := hagy.NewAdapter(hagy.Options{
		Binary:        "agy",
		HomeDir:       t.TempDir(),
		Clock:         clockFn,
		CmdFactory:    routerFactory,
		VersionProber: func(_ context.Context, _ string) (bool, string) { return true, "1.5.32" },
	})
	reg := harness.NewRegistry(harness.RegistryOptions{
		Claude: claude.NewAdapter(claude.Options{VersionProber: mockOff}),
		Codex:  codex.NewAdapter(codex.Options{VersionProber: mockOff}),
		AGY:    agy,
	})
	defer func() { _ = reg.Close() }()

	findAgy := func(resp core.ListResponse) core.ProbeResult {
		for _, item := range resp.Items {
			if item.HarnessID == sse.HarnessAgy {
				return item
			}
		}
		t.Fatalf("AGY harness missing from ListHarnesses: %+v", resp.Items)
		return core.ProbeResult{}
	}

	// 1. Initial ListHarnesses spawns 1 ACP probe -> unauthenticated.
	list1, err := reg.ListHarnesses(ctx)
	if err != nil {
		t.Fatalf("ListHarnesses #1: %v", err)
	}
	agy1 := findAgy(list1)
	if agy1.Healthy || agy1.Authenticated == nil || *agy1.Authenticated {
		t.Fatalf("expected initial AGY unauthenticated/unhealthy, got %+v", agy1)
	}
	if got := probeSpawns.Load(); got != 1 {
		t.Fatalf("expected 1 AGY probe spawn, got %d", got)
	}

	// 2. Within 60s TTL, ListHarnesses serves Registry cache without spawning another ACP probe.
	advance(30 * time.Second)
	if _, err := reg.ListHarnesses(ctx); err != nil {
		t.Fatalf("ListHarnesses #2: %v", err)
	}
	if got := probeSpawns.Load(); got != 1 {
		t.Fatalf("expected Registry cache hit within 60s TTL (spawns=1), got %d", got)
	}

	// 3. Past 60s TTL, ListHarnesses MUST re-probe AGY (TTL honored through GET /v1/harnesses).
	advance(31 * time.Second)
	if _, err := reg.ListHarnesses(ctx); err != nil {
		t.Fatalf("ListHarnesses #3: %v", err)
	}
	if got := probeSpawns.Load(); got != 2 {
		t.Fatalf("expected ListHarnesses to re-probe AGY past 60s TTL (spawns=2), got %d", got)
	}

	// 4. Completing Google OAuth sign-in triggers OnSignedIn, which MUST evict
	// both AgyAdapter.probeCache and Registry.cached[HarnessAgy] immediately.
	probeMode.Store("probe-ok")
	startFlow, err := reg.StartAgyAuthLogin(ctx)
	if err != nil || startFlow.Phase != hagy.SignInWaiting {
		t.Fatalf("StartAgyAuthLogin failed: flow=%+v err=%v", startFlow, err)
	}
	doneFlow, err := reg.CompleteAgyAuthLogin(ctx, hagy.AuthCompleteRequest{
		FlowID:    startFlow.FlowID,
		CodeOrURL: "https://antigravity.google/oauth-callback?code=ok_code_1&state=test_csrf_state_123",
	})
	if err != nil || doneFlow.Phase != hagy.SignInSignedIn {
		t.Fatalf("CompleteAgyAuthLogin failed: flow=%+v err=%v", doneFlow, err)
	}

	// Immediately call ListHarnesses WITHOUT advancing clock -> MUST reflect signed-in discovered models!
	list4, err := reg.ListHarnesses(ctx)
	if err != nil {
		t.Fatalf("ListHarnesses #4 after sign-in: %v", err)
	}
	agy4 := findAgy(list4)
	if !agy4.Healthy || agy4.Authenticated == nil || !*agy4.Authenticated {
		t.Fatalf("expected AGY healthy & authenticated immediately after OnSignedIn, got %+v", agy4)
	}
	if len(agy4.Models) != 3 || agy4.Models[0].ModelID != "gemini-4-neon" {
		t.Fatalf("expected discovered AGY models after sign-in, got %+v", agy4.Models)
	}
	if got := probeSpawns.Load(); got != 3 {
		t.Fatalf("expected 3rd AGY probe spawn after sign-in invalidation, got %d", got)
	}
}
