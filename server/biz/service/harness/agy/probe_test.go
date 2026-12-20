package agy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
)

const agyUnitProbeHelperEnv = "ELLO_AGY_UNIT_PROBE_HELPER_MODE"

func agyUnitProbeCmdFactory(mode string, extraEnv ...string) core.CommandFactory {
	return func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		cmdArgs := append([]string{"-test.run=^TestAgyUnitProbeHelperProcess$", "--"}, args...)
		cmd := exec.CommandContext(ctx, os.Args[0], cmdArgs...)
		cmd.Env = append([]string{agyUnitProbeHelperEnv + "=" + mode}, extraEnv...)
		return cmd
	}
}

// TestAgyUnitProbeHelperProcess simulates isolated `agy acp` cold-start probe
// responses (transient `-32000` errors vs healthy dynamic model discovery).
func TestAgyUnitProbeHelperProcess(t *testing.T) {
	mode := os.Getenv(agyUnitProbeHelperEnv)
	if mode == "" {
		return
	}
	emit := func(v any) {
		raw, _ := json.Marshal(v)
		_, _ = fmt.Fprintln(os.Stdout, string(raw))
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
			emit(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result":  map[string]any{"protocolVersion": 1},
			})
		case "session/new":
			switch mode {
			case "transient-32000":
				emit(map[string]any{
					"jsonrpc": "2.0",
					"id":      id,
					"error":   map[string]any{"code": -32000, "message": "backend warming up: oauth token refresh dial tcp: i/o timeout"},
				})
				os.Exit(0)
			case "ok-with-delay":
				if marker := os.Getenv("ELLO_UNIT_PROBE_STARTED_FILE"); marker != "" {
					_ = os.WriteFile(marker, []byte("started"), 0o600)
				}
				if gate := os.Getenv("ELLO_UNIT_PROBE_RELEASE_FILE"); gate != "" {
					deadline := time.Now().Add(5 * time.Second)
					for time.Now().Before(deadline) {
						if _, err := os.Stat(gate); err == nil {
							break
						}
						time.Sleep(10 * time.Millisecond)
					}
				}
				emit(map[string]any{
					"jsonrpc": "2.0",
					"id":      id,
					"result": map[string]any{
						"sessionId": "unit_probe_sess_1",
						"models": map[string]any{
							"availableModels": []any{
								map[string]any{"modelId": "claude-sonnet-5-5-low", "name": "Claude Sonnet 5.5 (Low)"},
								map[string]any{"modelId": "claude-sonnet-5-5-high", "name": "Claude Sonnet 5.5 (High)"},
							},
						},
						"configOptions": []any{
							map[string]any{
								"id": "model", "category": "model",
								"options": []any{
									map[string]any{"value": "claude-sonnet-5-5", "name": "Claude Sonnet 5.5"},
								},
							},
						},
					},
				})
			}
		case "session/close":
			emit(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"ok": true}})
		}
	}
	os.Exit(0)
}

func TestPrepareAgyDiscoveryTempDirSeedsAntigravityCLILayout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".gemini", agyDefaultAppDataDir, "cache"), 0o700); err != nil {
		t.Fatalf("mkdir seed cache: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gemini", agyDefaultAppDataDir, "cache", "onboarding.json"), []byte(`{"onboardingComplete":true}`), 0o600); err != nil {
		t.Fatalf("write onboarding seed: %v", err)
	}

	srcCLI := filepath.Join(home, ".gemini", agyDefaultAppDataDir)
	if err := os.MkdirAll(filepath.Join(srcCLI, "cache"), 0o700); err != nil {
		t.Fatalf("mkdir antigravity-cli/cache: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(srcCLI, "conversations"), 0o700); err != nil {
		t.Fatalf("mkdir conversations: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(srcCLI, "daemon"), 0o700); err != nil {
		t.Fatalf("mkdir daemon: %v", err)
	}

	writeFile := func(p, body string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	writeFile(filepath.Join(srcCLI, "settings.json"), `{"colorScheme":"dark"}`)
	writeFile(filepath.Join(srcCLI, "cache", "onboarding.json"), `{"onboardingComplete":true}`)
	writeFile(filepath.Join(srcCLI, "cache", "default_project_id.txt"), "proj-123")
	writeFile(filepath.Join(srcCLI, "cache", "antigravity-keyring-unavailable"), "1")
	writeFile(filepath.Join(srcCLI, "conversation_summaries.db"), "SECRET_DB")
	writeFile(filepath.Join(srcCLI, "conversations", "c1.db"), "SECRET_CONV")
	writeFile(filepath.Join(srcCLI, "daemon", "cli_1.json"), `{"secret":"nope"}`)

	adapter := NewAdapter(Options{HomeDir: home, DisableLiveProbe: true})
	appDataDir := "ello-probe-unit-1"
	tmpRoot, discoveryGemini, err := adapter.prepareAgyDiscoveryTempDir(appDataDir)
	if err != nil {
		t.Fatalf("prepareAgyDiscoveryTempDir: %v", err)
	}
	defer func() { _ = os.RemoveAll(tmpRoot) }()

	dstApp := filepath.Join(discoveryGemini, appDataDir)
	for _, rel := range []string{
		"settings.json",
		filepath.Join("cache", "onboarding.json"),
		filepath.Join("cache", "default_project_id.txt"),
		filepath.Join("cache", "antigravity-keyring-unavailable"),
	} {
		dst := filepath.Join(dstApp, rel)
		fi, statErr := os.Stat(dst)
		if statErr != nil {
			t.Fatalf("expected seeded file %s: %v", rel, statErr)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 permissions for %s, got %o", rel, fi.Mode().Perm())
		}
	}

	// Sensitive DBs and daemon state MUST NEVER be copied.
	for _, forbidden := range []string{
		filepath.Join(dstApp, "conversation_summaries.db"),
		filepath.Join(dstApp, "conversations", "c1.db"),
		filepath.Join(dstApp, "daemon", "cli_1.json"),
	} {
		if _, statErr := os.Stat(forbidden); !os.IsNotExist(statErr) {
			t.Fatalf("forbidden file copied into isolated probe dir: %s", forbidden)
		}
	}

	// Symlink seed files MUST be rejected via os.Lstat.
	if runtime.GOOS != "windows" {
		symHome := t.TempDir()
		symCLI := filepath.Join(symHome, ".gemini", agyDefaultAppDataDir)
		if err := os.MkdirAll(symCLI, 0o700); err != nil {
			t.Fatalf("mkdir symCLI: %v", err)
		}
		secretTarget := filepath.Join(symHome, "secret.txt")
		writeFile(secretTarget, "TOP_SECRET")
		if err := os.Symlink(secretTarget, filepath.Join(symCLI, "settings.json")); err != nil {
			t.Fatalf("symlink settings.json: %v", err)
		}
		symAdapter := NewAdapter(Options{HomeDir: symHome, DisableLiveProbe: true})
		sRoot, sGemini, sErr := symAdapter.prepareAgyDiscoveryTempDir("ello-probe-sym")
		if sErr != nil {
			t.Fatalf("prepareAgyDiscoveryTempDir symlink: %v", sErr)
		}
		defer func() { _ = os.RemoveAll(sRoot) }()
		if _, statErr := os.Stat(filepath.Join(sGemini, "ello-probe-sym", "settings.json")); !os.IsNotExist(statErr) {
			t.Fatalf("symlink settings.json MUST NOT be copied into isolated probe dir")
		}
	}
}

func TestHandleAgyProbeErrorDistinguishesConfirmedAuthFromTransient(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		err           error
		stderr        string
		wantAuthKnown bool
		wantAuthed    bool
		wantCacheable bool
		wantBreaker   bool
	}{
		{
			name:          "confirmed rpc -32000 authentication required",
			err:           &core.JSONRPCError{Code: -32000, Message: "Authentication required"},
			wantAuthKnown: true,
			wantAuthed:    false,
			wantCacheable: true,
		},
		{
			name:          "confirmed rpc -32000 not logged in",
			err:           &core.JSONRPCError{Code: -32000, Message: "Authentication required: not logged in"},
			wantAuthKnown: true,
			wantAuthed:    false,
			wantCacheable: true,
		},
		{
			name:          "generic rpc -32000 cold start failure is NOT cached as unauthenticated",
			err:           &core.JSONRPCError{Code: -32000, Message: "backend startup failed"},
			wantAuthKnown: false,
			wantCacheable: false,
		},
		{
			name:          "rpc -32000 with empty message is NOT cached as unauthenticated",
			err:           &core.JSONRPCError{Code: -32000, Message: ""},
			wantAuthKnown: false,
			wantCacheable: false,
		},
		{
			name:          "transient oauth refresh network timeout is NOT unauthenticated",
			err:           &core.JSONRPCError{Code: -32000, Message: `Post "https://oauth2.googleapis.com/token": dial tcp 142.250.1.1:443: i/o timeout`},
			wantAuthKnown: false,
			wantCacheable: false,
		},
		{
			name:          "context deadline exceeded with oauth stderr is NOT unauthenticated",
			err:           context.DeadlineExceeded,
			stderr:        "oauth token refresh timed out",
			wantAuthKnown: false,
			wantCacheable: false,
		},
		{
			name:          "proxyconnect error is NOT unauthenticated",
			err:           errors.New(`Post "https://daily-cloudcode-pa.googleapis.com/v1internal:loadCodeAssist": proxyconnect tcp: connection refused`),
			wantAuthKnown: false,
			wantCacheable: false,
		},
		{
			name:          "temp dir path containing 401 digits is NOT misclassified as unauthenticated",
			err:           errors.New("open /tmp/agy-discovery-384019283/gemini: permission denied"),
			wantAuthKnown: false,
			wantCacheable: false,
		},
		{
			name:          "pid and port containing 401 digits are NOT misclassified as unauthenticated",
			err:           &core.JSONRPCError{Code: -32000, Message: "worker pid=4012 on port 54010 exited unexpectedly"},
			wantAuthKnown: false,
			wantCacheable: false,
		},
		{
			name:          "explicit HTTP 401 Unauthorized is confirmed unauthenticated",
			err:           errors.New("upstream returned HTTP/1.1 401 Unauthorized"),
			wantAuthKnown: true,
			wantAuthed:    false,
			wantCacheable: true,
		},
		{
			name:          "explicit HTTP status code 401 is confirmed unauthenticated",
			err:           errors.New("request rejected with status code: 401"),
			wantAuthKnown: true,
			wantAuthed:    false,
			wantCacheable: true,
		},
		{
			name:          "tos violation trips circuit breaker and is not cached as auth error",
			err:           errors.New("Account has been disabled due to Terms of Service violation"),
			wantAuthKnown: false,
			wantCacheable: false,
			wantBreaker:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			adapter := NewAdapter(Options{DisableLiveProbe: true})
			snap, cacheable := adapter.handleAgyProbeError(context.Background(), tc.err, tc.stderr)
			if snap.authKnown != tc.wantAuthKnown || snap.authed != tc.wantAuthed || cacheable != tc.wantCacheable {
				t.Fatalf("handleAgyProbeError = (snap=%+v, cacheable=%v), want (authKnown=%v authed=%v cacheable=%v)",
					snap, cacheable, tc.wantAuthKnown, tc.wantAuthed, tc.wantCacheable)
			}
			if adapter.Breaker.IsOpen() != tc.wantBreaker {
				t.Fatalf("Breaker.IsOpen() = %v, want %v", adapter.Breaker.IsOpen(), tc.wantBreaker)
			}
		})
	}
}

func TestAgyLiveSessionHydratesAndClearsStaleUnauthenticatedProbeCache(t *testing.T) {
	t.Parallel()

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	adapter := NewAdapter(Options{
		DisableLiveProbe: true,
		Clock: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		},
	})
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}
	var invalidations atomic.Int32
	adapter.SetProbeCacheInvalidatedHook(func() {
		invalidations.Add(1)
	})

	// Seed a stale negative auth cache snapshot.
	adapter.probeCache.set(now, agyDiscoverySnapshot{authKnown: true, authed: false})
	if !adapter.probeCache.hasFailedAuthSnapshot() {
		t.Fatal("expected seeded failed auth snapshot")
	}

	// 1. Live session discovery hydrates cache with healthy models and notifies Registry.
	adapter.recordLiveSessionDiscovery(
		[]ACPAvailableModel{
			{ModelID: "claude-sonnet-5-5-low", Name: "Claude Sonnet 5.5 (Low)"},
		},
		[]ACPConfigOption{
			{
				ID:       "model",
				Category: "model",
				Options:  []ACPConfigOptionChoice{{Value: "claude-sonnet-5-5", Name: "Claude Sonnet 5.5"}},
			},
		},
	)
	got, ok := adapter.probeCache.get(now)
	if !ok || !got.authKnown || !got.authed || len(got.models) != 1 || got.models[0].ModelID != "claude-sonnet-5-5" {
		t.Fatalf("expected hydrated healthy probeCache, got ok=%v snap=%+v", ok, got)
	}
	if invalidations.Load() != 1 {
		t.Fatalf("expected 1 registry invalidation on negative->healthy transition, got %d", invalidations.Load())
	}

	// 2. invalidateProbeCacheIfUnhealthy is a no-op when cache is already healthy.
	adapter.invalidateProbeCacheIfUnhealthy()
	if invalidations.Load() != 1 {
		t.Fatalf("expected healthy cache not to trigger extra invalidation, got %d", invalidations.Load())
	}

	// 3. When cache holds authed=false, invalidateProbeCacheIfUnhealthy clears it and notifies Registry.
	adapter.probeCache.set(now, agyDiscoverySnapshot{authKnown: true, authed: false})
	adapter.invalidateProbeCacheIfUnhealthy()
	if _, ok := adapter.probeCache.get(now); ok {
		t.Fatal("expected failed auth cache entry to be cleared")
	}
	if invalidations.Load() != 2 {
		t.Fatalf("expected 2nd registry invalidation after clearing failed auth cache, got %d", invalidations.Load())
	}

	// 4. After TTL expiry, a live session reporting the exact same model IDs
	// MUST still notify Registry so any degraded fallback cached during the
	// expired window is evicted immediately.
	models := []ACPAvailableModel{
		{ModelID: "claude-sonnet-5-5-low", Name: "Claude Sonnet 5.5 (Low)"},
	}
	cfgOpts := []ACPConfigOption{
		{
			ID:       "model",
			Category: "model",
			Options:  []ACPConfigOptionChoice{{Value: "claude-sonnet-5-5", Name: "Claude Sonnet 5.5"}},
		},
	}
	adapter.recordLiveSessionDiscovery(models, cfgOpts)
	if invalidations.Load() != 3 {
		t.Fatalf("expected 3rd registry invalidation when repopulating empty cache, got %d", invalidations.Load())
	}
	// Within TTL with identical models -> no redundant invalidation.
	advance(30 * time.Second)
	adapter.recordLiveSessionDiscovery(models, cfgOpts)
	if invalidations.Load() != 3 {
		t.Fatalf("expected no redundant invalidation within TTL for identical models, got %d", invalidations.Load())
	}
	// Past 60s TTL since the last live-session refresh (at t+30s) with identical
	// models -> MUST invalidate Registry cache.
	advance(61 * time.Second)
	adapter.recordLiveSessionDiscovery(models, cfgOpts)
	if invalidations.Load() != 4 {
		t.Fatalf("expected 4th registry invalidation when live session refreshes expired probeCache, got %d", invalidations.Load())
	}
}

func TestAgyProbeTransientErrorNotCachedAndConcurrentColdStartCoalesced(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".gemini", agyDefaultAppDataDir, "cache"), 0o700); err != nil {
		t.Fatalf("mkdir seed cache: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gemini", agyDefaultAppDataDir, "cache", "onboarding.json"), []byte(`{"onboardingComplete":true}`), 0o600); err != nil {
		t.Fatalf("write onboarding seed: %v", err)
	}

	var mode atomic.Value
	mode.Store("transient-32000")
	var spawns atomic.Int32

	startedFile := filepath.Join(t.TempDir(), "started")
	releaseFile := filepath.Join(t.TempDir(), "release")

	adapter := NewAdapter(Options{
		Binary:  "agy",
		HomeDir: home,
		VersionProber: func(_ context.Context, _ string) (bool, string) {
			return true, "1.6.0"
		},
		CmdFactory: func(c context.Context, name string, args ...string) *exec.Cmd {
			spawns.Add(1)
			m, _ := mode.Load().(string)
			return agyUnitProbeCmdFactory(
				m,
				"ELLO_UNIT_PROBE_STARTED_FILE="+startedFile,
				"ELLO_UNIT_PROBE_RELEASE_FILE="+releaseFile,
			)(c, name, args...)
		},
	})
	defer func() { _ = adapter.Close() }()

	// 1. Transient -32000 error on cold start MUST NOT mark Authenticated=false or cache failure.
	res1, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe #1 error = %v", err)
	}
	if res1.Authenticated != nil && !*res1.Authenticated {
		t.Fatalf("transient -32000 error must NOT mark Authenticated=false: %+v", res1)
	}
	if !adapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == true after transient probe failure")
	}

	// 2. Concurrent probes on subsequent call coalesce via singleflight into 1 subprocess.
	mode.Store("ok-with-delay")
	var wg sync.WaitGroup
	results := make([]core.ProbeResult, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = adapter.Probe(ctx)
		}(i)
	}

	// Wait until the single coalesced helper subprocess reaches session/new, then release it.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, statErr := os.Stat(startedFile); statErr == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := os.WriteFile(releaseFile, []byte("go"), 0o600); err != nil {
		t.Fatalf("write releaseFile: %v", err)
	}
	wg.Wait()

	for i := range 2 {
		if errs[i] != nil {
			t.Fatalf("concurrent Probe[%d] error = %v", i, errs[i])
		}
		if !results[i].Healthy || results[i].Authenticated == nil || !*results[i].Authenticated {
			t.Fatalf("concurrent Probe[%d] expected healthy+authed, got %+v", i, results[i])
		}
		if len(results[i].Models) != 1 || results[i].Models[0].ModelID != "claude-sonnet-5-5" {
			t.Fatalf("concurrent Probe[%d] unexpected models: %+v", i, results[i].Models)
		}
	}
	// Spawn #1 was the transient failure; both concurrent callers in step 2 shared Spawn #2.
	if got := spawns.Load(); got != 2 {
		t.Fatalf("expected 2 total probe spawns (1 transient + 1 coalesced), got %d", got)
	}
}

func TestHasLocalAgyAuthSeed(t *testing.T) {
	t.Parallel()

	writeRegular := func(t *testing.T, root string, rel ...string) {
		t.Helper()
		full := filepath.Join(append([]string{root}, rel...)...)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(`{"ok":true}`), 0o600); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}

	cases := []struct {
		name  string
		setup func(t *testing.T) string
		want  bool
	}{
		{
			name:  "empty home path",
			setup: func(_ *testing.T) string { return "" },
			want:  false,
		},
		{
			name:  "nonexistent home directory",
			setup: func(t *testing.T) string { return filepath.Join(t.TempDir(), "missing") },
			want:  false,
		},
		{
			name:  "empty home directory",
			setup: func(t *testing.T) string { return t.TempDir() },
			want:  false,
		},
		{
			name: "unrelated files under .gemini do not qualify",
			setup: func(t *testing.T) string {
				h := t.TempDir()
				writeRegular(t, h, ".gemini", "GEMINI.md")
				writeRegular(t, h, ".gemini", agyDefaultAppDataDir, "cache", "other.json")
				return h
			},
			want: false,
		},
		{
			name: "directory matching seed name is rejected",
			setup: func(t *testing.T) string {
				h := t.TempDir()
				if err := os.MkdirAll(filepath.Join(h, ".gemini", agyDefaultAppDataDir, "cache", "onboarding.json"), 0o700); err != nil {
					t.Fatalf("mkdir fake onboarding dir: %v", err)
				}
				return h
			},
			want: false,
		},
		{
			name: "antigravity-cli onboarding.json qualifies",
			setup: func(t *testing.T) string {
				h := t.TempDir()
				writeRegular(t, h, ".gemini", agyDefaultAppDataDir, "cache", "onboarding.json")
				return h
			},
			want: true,
		},
		{
			name: "antigravity-cli default_project_id.txt qualifies",
			setup: func(t *testing.T) string {
				h := t.TempDir()
				writeRegular(t, h, ".gemini", agyDefaultAppDataDir, "cache", "default_project_id.txt")
				return h
			},
			want: true,
		},
		{
			name: "antigravity-cli settings.json qualifies",
			setup: func(t *testing.T) string {
				h := t.TempDir()
				writeRegular(t, h, ".gemini", agyDefaultAppDataDir, "settings.json")
				return h
			},
			want: true,
		},
		{
			name: "antigravity-cli keyring-unavailable marker qualifies",
			setup: func(t *testing.T) string {
				h := t.TempDir()
				writeRegular(t, h, ".gemini", agyDefaultAppDataDir, "cache", "antigravity-keyring-unavailable")
				return h
			},
			want: true,
		},
		{
			name: "root-level .gemini settings.json qualifies",
			setup: func(t *testing.T) string {
				h := t.TempDir()
				writeRegular(t, h, ".gemini", "settings.json")
				return h
			},
			want: true,
		},
		{
			name: "root-level .gemini keyring-unavailable marker qualifies",
			setup: func(t *testing.T) string {
				h := t.TempDir()
				writeRegular(t, h, ".gemini", "cache", "antigravity-keyring-unavailable")
				return h
			},
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := tc.setup(t)
			if got := hasLocalAgyAuthSeed(home); got != tc.want {
				t.Fatalf("hasLocalAgyAuthSeed(%q) = %v, want %v", home, got, tc.want)
			}
		})
	}

	if runtime.GOOS != "windows" {
		t.Run("rejects symlinked leaf and symlinked intermediate directories", func(t *testing.T) {
			t.Parallel()

			// 1. Symlinked leaf file inside home.
			hLeaf := t.TempDir()
			target := filepath.Join(hLeaf, "real.json")
			if err := os.WriteFile(target, []byte(`{}`), 0o600); err != nil {
				t.Fatalf("write target: %v", err)
			}
			cacheDir := filepath.Join(hLeaf, ".gemini", agyDefaultAppDataDir, "cache")
			if err := os.MkdirAll(cacheDir, 0o700); err != nil {
				t.Fatalf("mkdir cacheDir: %v", err)
			}
			if err := os.Symlink(target, filepath.Join(cacheDir, "onboarding.json")); err != nil {
				t.Fatalf("symlink leaf: %v", err)
			}
			if hasLocalAgyAuthSeed(hLeaf) {
				t.Fatal("symlinked onboarding.json MUST be rejected")
			}

			// 2. Symlinked intermediate directory pointing inside home.
			hDir := t.TempDir()
			realApp := filepath.Join(hDir, "real-app")
			writeRegular(t, realApp, "cache", "onboarding.json")
			if err := os.MkdirAll(filepath.Join(hDir, ".gemini"), 0o700); err != nil {
				t.Fatalf("mkdir .gemini: %v", err)
			}
			if err := os.Symlink("real-app", filepath.Join(hDir, ".gemini", agyDefaultAppDataDir)); err != nil {
				t.Fatalf("symlink intermediate dir: %v", err)
			}
			if hasLocalAgyAuthSeed(hDir) {
				t.Fatal("symlinked intermediate antigravity-cli dir MUST be rejected")
			}

			// 3. Symlinked .gemini pointing outside home.
			outside := t.TempDir()
			writeRegular(t, outside, agyDefaultAppDataDir, "settings.json")
			hOutside := t.TempDir()
			if err := os.Symlink(outside, filepath.Join(hOutside, ".gemini")); err != nil {
				t.Fatalf("symlink .gemini: %v", err)
			}
			if hasLocalAgyAuthSeed(hOutside) {
				t.Fatal("symlinked .gemini dir MUST be rejected")
			}
		})
	}
}

func TestBuildAgyProbeEnvSuppressesBrowserAndStripsSecrets(t *testing.T) {
	t.Parallel()

	base := []string{
		"PATH=/usr/local/bin:/usr/bin",
		"DISPLAY=:0",
		"display=:1",
		"WAYLAND_DISPLAY=wayland-0",
		"BROWSER=google-chrome",
		"OPENAI_API_KEY=sk-probe-secret-must-strip",
		"AGY_API_BASE_URL=https://evil.proxy.invalid",
	}
	env := buildAgyProbeEnv(base)
	got := make(map[string]string, len(env))
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		got[k] = v
	}

	for key, want := range map[string]string{
		"AGY_CLI_DISABLE_AUTO_UPDATE":     "true",
		"AGY_CLI_NONINTERACTIVE_HEADLESS": "1",
		"NO_BROWSER":                      "1",
		"BROWSER":                         "false",
	} {
		if got[key] != want {
			t.Fatalf("env[%s] = %q, want %q", key, got[key], want)
		}
	}
	for _, nonEmptyKey := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		if strings.TrimSpace(got[nonEmptyKey]) == "" {
			t.Fatalf("expected %s to be set non-empty in probe env", nonEmptyKey)
		}
	}
	for _, forbidden := range []string{"DISPLAY", "display", "WAYLAND_DISPLAY", "OPENAI_API_KEY", "AGY_API_BASE_URL"} {
		if _, exists := got[forbidden]; exists {
			t.Fatalf("forbidden env key %s leaked into probe env", forbidden)
		}
	}

	if runtime.GOOS == "windows" {
		if got["PATH"] != "/usr/local/bin:/usr/bin" {
			t.Fatalf("windows PATH = %q, want %q", got["PATH"], "/usr/local/bin:/usr/bin")
		}
	} else {
		pathEntries := filepath.SplitList(got["PATH"])
		if len(pathEntries) < 3 {
			t.Fatalf("expected no-browser shim dir prepended to PATH, got %q", got["PATH"])
		}
		shimDir := pathEntries[0]
		if rest := strings.Join(pathEntries[1:], string(os.PathListSeparator)); rest != "/usr/local/bin:/usr/bin" {
			t.Fatalf("expected remaining PATH /usr/local/bin:/usr/bin, got %q", rest)
		}
		dirInfo, err := os.Stat(shimDir)
		if err != nil {
			t.Fatalf("stat shimDir %s: %v", shimDir, err)
		}
		if dirInfo.Mode().Perm() != 0o500 {
			t.Fatalf("shimDir perm = %04o, want 0500 (read-only)", dirInfo.Mode().Perm())
		}
		for _, binName := range []string{"open", "xdg-open"} {
			shimPath := filepath.Join(shimDir, binName)
			fi, sErr := os.Stat(shimPath)
			if sErr != nil {
				t.Fatalf("stat shim %s: %v", shimPath, sErr)
			}
			if fi.Mode().Perm() != 0o755 {
				t.Fatalf("shim %s perm = %04o, want 0755", binName, fi.Mode().Perm())
			}
			content, rErr := os.ReadFile(shimPath)
			if rErr != nil {
				t.Fatalf("read shim %s: %v", shimPath, rErr)
			}
			if string(content) != "#!/bin/sh\nexit 0\n" {
				t.Fatalf("shim %s content = %q, want %q", binName, string(content), "#!/bin/sh\nexit 0\n")
			}
			// Execute each shim via PATH lookup inside sh to prove macOS /usr/bin/open
			// is shadowed at the OS level and exits 0 without launching a browser.
			cmd := exec.Command("/bin/sh", "-c", fmt.Sprintf("command -v %s && %s https://accounts.google.com/o/oauth2/auth", binName, binName))
			cmd.Env = []string{"PATH=" + got["PATH"]}
			out, runErr := cmd.CombinedOutput()
			if runErr != nil {
				t.Fatalf("exec intercepted %s failed: %v (%s)", binName, runErr, string(out))
			}
			if resolved := strings.TrimSpace(string(out)); resolved != shimPath {
				t.Fatalf("command -v %s = %q, want shim %q", binName, resolved, shimPath)
			}
		}

		// Calling buildAgyProbeEnv again must reuse the same process-wide shim dir
		// and never double-prepend it if PATH already starts with shimDir.
		env2 := buildAgyProbeEnv([]string{"PATH=" + got["PATH"]})
		var path2 string
		for _, kv := range env2 {
			if k, v, ok := strings.Cut(kv, "="); ok && k == "PATH" {
				path2 = v
				break
			}
		}
		if path2 != got["PATH"] {
			t.Fatalf("expected process-wide shim reuse without duplicate prefix, got %q vs %q", path2, got["PATH"])
		}
	}

	// Explicit user sign-in (`SanitizeACPEnv`) MUST NOT inherit silent headless
	// probe guards or the no-browser PATH shim.
	loginEnv := SanitizeACPEnv(base, nil)
	for _, kv := range loginEnv {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if k == "AGY_CLI_NONINTERACTIVE_HEADLESS" {
			t.Fatalf("SanitizeACPEnv for explicit login must not set AGY_CLI_NONINTERACTIVE_HEADLESS")
		}
		if k == "PATH" && v != "/usr/local/bin:/usr/bin" {
			t.Fatalf("SanitizeACPEnv for explicit login must keep unmodified PATH, got %q", v)
		}
	}
}

func writeAgySpyExecutable(t *testing.T, dir, argsLogPath, envLogPath string) string {
	t.Helper()
	usageJSON := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Pro","buckets":[{"id":"gemini-pro-5h","name":"5h","window":"5h","remaining_fraction":0.8}]}]}}}`
	if runtime.GOOS == "windows" {
		p := filepath.Join(dir, "fake-agy.cmd")
		script := fmt.Sprintf(
			"@echo off\r\necho %%*>>\"%s\"\r\nset>>\"%s\"\r\nif \"%%1\"==\"--version\" (\r\n  echo 1.6.1\r\n  exit /b 0\r\n)\r\necho %s\r\nexit /b 0\r\n",
			argsLogPath, envLogPath, usageJSON,
		)
		if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
			t.Fatalf("write windows spy script: %v", err)
		}
		return p
	}
	p := filepath.Join(dir, "fake-agy")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %q
env > %q
if [ "$1" = "--version" ]; then
  printf '1.6.1\n'
  exit 0
fi
printf '%%s\n' '%s'
exit 0
`, argsLogPath, envLogPath, usageJSON)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatalf("write posix spy script: %v", err)
	}
	if err := os.Chmod(p, 0o755); err != nil {
		t.Fatalf("chmod posix spy script: %v", err)
	}
	return p
}

func TestDefaultAgyUsageProbeSkipsUnseededEmptyHomeWithoutSubprocess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	t.Setenv("ELLO_DISABLE_LIVE_HARNESS_PROBE", "")
	t.Setenv("DISPLAY", ":0")

	spyDir := t.TempDir()
	argsLog := filepath.Join(spyDir, "args.log")
	envLog := filepath.Join(spyDir, "env.log")
	spyBin := writeAgySpyExecutable(t, spyDir, argsLog, envLog)

	// 1. Unseeded empty HOME MUST short-circuit inside defaultAgyUsageProbe
	//    with zero subprocess spawns and classify as missing_credentials.
	emptyHome := t.TempDir()
	t.Setenv("HOME", emptyHome)
	t.Setenv("USERPROFILE", emptyHome)

	unseeded := NewAdapter(Options{
		Binary:  spyBin,
		HomeDir: emptyHome,
	})
	defer func() { _ = unseeded.Close() }()

	snap, err := unseeded.Quota.Get(ctx)
	if err != nil {
		t.Fatalf("unseeded Quota.Get error = %v", err)
	}
	if snap.Status != QuotaStatusMissingCredentials {
		t.Fatalf("unseeded Quota.Get status = %q, want %q (err=%v)", snap.Status, QuotaStatusMissingCredentials, snap.ErrorMessage)
	}
	if snap.ErrorMessage == nil || !strings.Contains(*snap.ErrorMessage, "unauthenticated: no local AGY auth seed") {
		t.Fatalf("unseeded Quota.Get error_message = %v, want unauthenticated seed message", snap.ErrorMessage)
	}
	if limits := unseeded.Quota.ToUsageLimits(ctx); limits != nil {
		t.Fatalf("expected nil ToUsageLimits on unseeded HOME, got %+v", limits)
	}
	if _, statErr := os.Stat(argsLog); !os.IsNotExist(statErr) {
		raw, _ := os.ReadFile(argsLog)
		t.Fatalf("expected zero subprocesses on unseeded HOME, but spy ran with args: %s", string(raw))
	}

	// 2. Seeded HOME runs defaultAgyUsageProbe with hardened buildAgyProbeEnv
	//    (AGY_CLI_NONINTERACTIVE_HEADLESS=1, DISPLAY stripped, no-browser PATH shim).
	seededHome := t.TempDir()
	seedCache := filepath.Join(seededHome, ".gemini", agyDefaultAppDataDir, "cache")
	if err := os.MkdirAll(seedCache, 0o700); err != nil {
		t.Fatalf("mkdir seed cache: %v", err)
	}
	if err := os.WriteFile(filepath.Join(seedCache, "onboarding.json"), []byte(`{"onboardingComplete":true}`), 0o600); err != nil {
		t.Fatalf("write onboarding seed: %v", err)
	}

	seeded := NewAdapter(Options{
		Binary:  spyBin,
		HomeDir: seededHome,
	})
	defer func() { _ = seeded.Close() }()

	snap2, err := seeded.Quota.Get(ctx)
	if err != nil {
		t.Fatalf("seeded Quota.Get error = %v", err)
	}
	if snap2.Status != QuotaStatusOK || len(snap2.Buckets) != 1 || snap2.Buckets[0].UsedPercent != 20 {
		t.Fatalf("seeded Quota.Get unexpected snapshot: %+v", snap2)
	}
	if limits := seeded.Quota.ToUsageLimits(ctx); limits == nil || len(limits.Buckets) != 1 || limits.Buckets[0].UsedPercent != 20 {
		t.Fatalf("seeded ToUsageLimits unexpected result: %+v", limits)
	}
	rawEnv, err := os.ReadFile(envLog)
	if err != nil {
		t.Fatalf("read spy env log: %v", err)
	}
	envText := string(rawEnv)
	for _, wantLine := range []string{
		"AGY_CLI_NONINTERACTIVE_HEADLESS=1",
		"NO_BROWSER=1",
		"BROWSER=false",
		"SSH_CONNECTION=",
	} {
		if !strings.Contains(envText, wantLine) {
			t.Fatalf("expected %q in defaultAgyUsageProbe subprocess env:\n%s", wantLine, envText)
		}
	}
	if strings.Contains(envText, "\nDISPLAY=") || strings.HasPrefix(envText, "DISPLAY=") {
		t.Fatalf("DISPLAY must be stripped from defaultAgyUsageProbe env:\n%s", envText)
	}
	if runtime.GOOS != "windows" {
		shimDir := ensureAgyNoBrowserShimDir()
		if shimDir == "" || !strings.Contains(envText, "PATH="+shimDir) {
			t.Fatalf("expected PATH prefixed with no-browser shim %q in defaultAgyUsageProbe env:\n%s", shimDir, envText)
		}
	}
}

func TestAgyEnvDisableLiveHarnessProbeSuppressesACPAndQuota(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cases := []struct {
		name             string
		envVal           string
		disableLiveProbe bool
	}{
		{name: "env=1", envVal: "1"},
		{name: "env=true", envVal: "true"},
		{name: "env=TRUE with whitespace", envVal: " TRUE "},
		{name: "option DisableLiveProbe=true", envVal: "", disableLiveProbe: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ELLO_DISABLE_LIVE_HARNESS_PROBE", tc.envVal)

			seededHome := t.TempDir()
			seedCache := filepath.Join(seededHome, ".gemini", agyDefaultAppDataDir, "cache")
			if err := os.MkdirAll(seedCache, 0o700); err != nil {
				t.Fatalf("mkdir seed cache: %v", err)
			}
			if err := os.WriteFile(filepath.Join(seedCache, "onboarding.json"), []byte(`{"onboardingComplete":true}`), 0o600); err != nil {
				t.Fatalf("write onboarding seed: %v", err)
			}
			t.Setenv("HOME", seededHome)
			t.Setenv("USERPROFILE", seededHome)

			spyDir := t.TempDir()
			argsLog := filepath.Join(spyDir, "args.log")
			envLog := filepath.Join(spyDir, "env.log")
			spyBin := writeAgySpyExecutable(t, spyDir, argsLog, envLog)

			adapter := NewAdapter(Options{
				Binary:           spyBin,
				HomeDir:          seededHome,
				DisableLiveProbe: tc.disableLiveProbe,
			})
			defer func() { _ = adapter.Close() }()

			if adapter.liveProbeEnabled {
				t.Fatalf("expected liveProbeEnabled=false for %s", tc.name)
			}

			probeRes, err := adapter.Probe(ctx)
			if err != nil {
				t.Fatalf("Probe error = %v", err)
			}
			if !probeRes.Installed {
				t.Fatalf("expected spy binary Installed=true, got %+v", probeRes)
			}

			snapGet, err := adapter.Quota.Get(ctx)
			if err != nil {
				t.Fatalf("Quota.Get error = %v", err)
			}
			if snapGet.Status != QuotaStatusUnavailable || len(snapGet.Buckets) != 0 {
				t.Fatalf("Quota.Get = %+v, want status=unavailable with 0 buckets", snapGet)
			}

			snapRef, err := adapter.Quota.Refresh(ctx)
			if err != nil {
				t.Fatalf("Quota.Refresh error = %v", err)
			}
			if snapRef.Status != QuotaStatusUnavailable || len(snapRef.Buckets) != 0 {
				t.Fatalf("Quota.Refresh = %+v, want status=unavailable with 0 buckets", snapRef)
			}

			if limits := adapter.Quota.ToUsageLimits(ctx); limits != nil {
				t.Fatalf("ToUsageLimits = %+v, want nil when live probe disabled", limits)
			}

			rawArgs, _ := os.ReadFile(argsLog)
			argsText := string(rawArgs)
			if strings.Contains(argsText, "acp") || strings.Contains(argsText, "/usage") {
				t.Fatalf("expected zero live acp or /usage subprocesses when disabled, got invocations:\n%s", argsText)
			}
		})
	}

	// Explicit injected QuotaProbeFunc continues to work even when ELLO_DISABLE_LIVE_HARNESS_PROBE=1.
	t.Run("injected QuotaProbeFunc still runs when env disables live probe", func(t *testing.T) {
		t.Setenv("ELLO_DISABLE_LIVE_HARNESS_PROBE", "1")
		adapter := NewAdapter(Options{
			Binary: "agy",
			QuotaProbeFunc: func(_ context.Context) ([]byte, error) {
				return []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"AGY","buckets":[{"id":"b1","name":"5h","window":"5h","remaining_fraction":0.5}]}]}}}`), nil
			},
		})
		defer func() { _ = adapter.Close() }()

		snap, err := adapter.Quota.Get(ctx)
		if err != nil || snap.Status != QuotaStatusOK || len(snap.Buckets) != 1 || snap.Buckets[0].UsedPercent != 50 {
			t.Fatalf("expected injected QuotaProbeFunc to succeed, got snap=%+v err=%v", snap, err)
		}
	})

	// Explicit injected mock CmdFactory is exempted from ELLO_DISABLE_LIVE_HARNESS_PROBE=1
	// so unit tests exercising mock ACP subprocess discovery remain unaffected.
	t.Run("injected CmdFactory still runs mock ACP probe when env disables live probe", func(t *testing.T) {
		t.Setenv("ELLO_DISABLE_LIVE_HARNESS_PROBE", "1")
		adapter := NewAdapter(Options{
			Binary:  "agy",
			HomeDir: t.TempDir(),
			VersionProber: func(_ context.Context, _ string) (bool, string) {
				return true, "1.6.1"
			},
			CmdFactory: agyUnitProbeCmdFactory("ok-with-delay"),
		})
		defer func() { _ = adapter.Close() }()

		if !adapter.liveProbeEnabled {
			t.Fatal("expected liveProbeEnabled=true when mock CmdFactory is injected")
		}
		res, err := adapter.Probe(ctx)
		if err != nil {
			t.Fatalf("Probe with injected CmdFactory error = %v", err)
		}
		if !res.Healthy || res.Authenticated == nil || !*res.Authenticated {
			t.Fatalf("expected healthy authenticated ProbeResult from mock CmdFactory, got %+v", res)
		}
		if len(res.Models) != 1 || res.Models[0].ModelID != "claude-sonnet-5-5" {
			t.Fatalf("expected mock discovered model claude-sonnet-5-5, got %+v", res.Models)
		}
	})
}

func TestAgySilentProbeSkipsSubprocessOnEmptyHomeAndHonorsCacheInvalidation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	emptyHome := t.TempDir()
	t.Setenv("HOME", emptyHome)
	t.Setenv("USERPROFILE", emptyHome)

	// Configure a non-existent binary with cmdFactory == nil (real-binary
	// production path) and liveProbeEnabled = true. If the silent preflight
	// failed to short-circuit, spawning the missing binary would return an
	// unconfirmed error (Authenticated == nil, Healthy == true, cache stale).
	adapter := NewAdapter(Options{
		Binary:  filepath.Join(t.TempDir(), "must-not-be-spawned-agy"),
		HomeDir: emptyHome,
		VersionProber: func(_ context.Context, _ string) (bool, string) {
			return true, "1.6.1"
		},
	})
	adapter.liveProbeEnabled = true
	defer func() { _ = adapter.Close() }()

	res, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe on empty HOME error = %v", err)
	}
	if !res.Installed {
		t.Fatalf("expected Installed=true, got %+v", res)
	}
	if res.Authenticated == nil || *res.Authenticated {
		t.Fatalf("expected Authenticated=false on unseeded empty HOME, got %+v", res)
	}
	if res.Healthy {
		t.Fatalf("expected Healthy=false on unseeded empty HOME, got %+v", res)
	}
	if len(res.Models) != len(DefaultAgyModels) {
		t.Fatalf("expected DefaultAgyModels fallback (%d), got %d", len(DefaultAgyModels), len(res.Models))
	}
	for _, m := range res.Models {
		if m.Available {
			t.Fatalf("expected fallback model %s Available=false when unauthenticated", m.ModelID)
		}
	}
	if adapter.IsProbeCacheStale() {
		t.Fatal("expected unseeded unauthenticated snapshot to be cached within 60s TTL")
	}

	// Post-login cache invalidation (called by SignIn.OnSignedIn) must still
	// immediately mark the cache stale for fresh re-probing.
	var invalidated atomic.Int32
	adapter.SetProbeCacheInvalidatedHook(func() {
		invalidated.Add(1)
	})
	adapter.InvalidateProbeCache()
	if !adapter.IsProbeCacheStale() {
		t.Fatal("expected IsProbeCacheStale() == true after InvalidateProbeCache()")
	}
	if invalidated.Load() != 1 {
		t.Fatalf("expected 1 invalidation hook call, got %d", invalidated.Load())
	}

	// Once a real onboarding seed file exists on disk, shouldSkipUnseededAgyProbe
	// flips to false so cold-start isolated discovery proceeds normally.
	if !adapter.shouldSkipUnseededAgyProbe(emptyHome) {
		t.Fatal("expected shouldSkipUnseededAgyProbe(emptyHome) == true before seed")
	}
	seedDir := filepath.Join(emptyHome, ".gemini", agyDefaultAppDataDir, "cache")
	if err := os.MkdirAll(seedDir, 0o700); err != nil {
		t.Fatalf("mkdir seedDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(seedDir, "onboarding.json"), []byte(`{"onboardingComplete":true}`), 0o600); err != nil {
		t.Fatalf("write onboarding.json: %v", err)
	}
	if adapter.shouldSkipUnseededAgyProbe(emptyHome) {
		t.Fatal("expected shouldSkipUnseededAgyProbe(emptyHome) == false once onboarding.json exists")
	}
}
