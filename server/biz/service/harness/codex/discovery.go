package codex

// Codex dynamic model discovery combines two read-only layers:
//  1. Local config layer (always read fresh on Probe, <1ms): reads allowlisted
//     non-secret keys from `$CODEX_HOME/config.toml` (or `~/.codex/config.toml`)
//     via `github.com/pelletier/go-toml/v2`, plus `model_catalog_json` when
//     configured and `magpie-models.json` ONLY when Magpie provider is active.
//  2. Protocol layer (60s TTL cache for successful non-empty RPC results only):
//     spawns a short-lived `codex app-server` subprocess over JSON-RPC 2.0
//     (`initialize` -> `initialized` -> paginated `model/list`) under a bounded
//     timeout and TreeGuard process-tree cleanup.
//
// Security invariant: credentials and provider keys are intentionally absent
// from the TOML decode structs and snapshot fingerprints so they are never
// extracted or retained.

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	toml "github.com/pelletier/go-toml/v2"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
)

const (
	defaultCodexDiscoveryTimeout  = 8 * time.Second
	defaultCodexDiscoveryCacheTTL = 60 * time.Second
	maxCodexModelListPages        = 5
)

type codexLocalSnapshot struct {
	configDir   string
	configStat  core.FileStatFingerprint
	authStat    core.FileStatFingerprint
	authEnv     codexAuthEnvFingerprint
	trackMagpie bool
	magpieStat  core.FileStatFingerprint
	catalogPath string
	catalogStat core.FileStatFingerprint
}

type codexDiscoveryCache struct {
	hasProbed     bool
	lastInstalled bool
	localSnap     codexLocalSnapshot

	rpcValid      bool
	rpcInstalled  bool
	rpcConfigDir  string
	rpcConfigStat core.FileStatFingerprint
	rpcFetchedAt  time.Time
	rpcRecords    []codexModelRecord
}

type codexLocalConfig struct {
	primaryModel     string
	modelProvider    string
	activeProfile    string
	magpieEnabled    bool
	reasoningEffort  string
	modelCatalogJSON string
	profileModels    []string
}

type codexConfigTOMLFile struct {
	Model                string                            `toml:"model"`
	ModelProvider        string                            `toml:"model_provider"`
	Profile              string                            `toml:"profile"`
	ModelReasoningEffort string                            `toml:"model_reasoning_effort"`
	ModelCatalogJSON     string                            `toml:"model_catalog_json"`
	Profiles             map[string]codexProfileTOMLConfig `toml:"profiles"`
}

type codexProfileTOMLConfig struct {
	Model         string `toml:"model"`
	ModelProvider string `toml:"model_provider"`
}

// InvalidateDiscoveryCache clears any cached Codex RPC model list and probe
// snapshot so the next Probe performs a fresh live discovery.
func (a *Adapter) InvalidateDiscoveryCache() {
	a.discoveryMu.Lock()
	a.discoveryCache = codexDiscoveryCache{}
	a.discoveryMu.Unlock()
}

// IsProbeCacheStale reports whether Codex's local config/auth/catalog files or
// non-secret auth env presence changed since the last Probe, or whether the
// cached live RPC model list is missing or past TTL.
func (a *Adapter) IsProbeCacheStale() bool {
	a.discoveryMu.Lock()
	cache := a.discoveryCache
	a.discoveryMu.Unlock()

	if !cache.hasProbed {
		return true
	}
	if a.captureAuthEnvFingerprint() != cache.localSnap.authEnv {
		return true
	}
	dir := a.resolveConfigDir()
	if dir != cache.localSnap.configDir {
		return true
	}
	if dir != "" {
		if core.StatFileFingerprint(filepath.Join(dir, "config.toml")) != cache.localSnap.configStat {
			return true
		}
		if core.StatFileFingerprint(filepath.Join(dir, "auth.json")) != cache.localSnap.authStat {
			return true
		}
		if cache.localSnap.trackMagpie &&
			core.StatFileFingerprint(filepath.Join(dir, "magpie-models.json")) != cache.localSnap.magpieStat {
			return true
		}
	}
	if cache.localSnap.catalogPath != "" &&
		core.StatFileFingerprint(cache.localSnap.catalogPath) != cache.localSnap.catalogStat {
		return true
	}
	if a.liveDiscovery && cache.lastInstalled {
		if !cache.rpcValid || a.now().Sub(cache.rpcFetchedAt) >= a.discoveryTTL {
			return true
		}
	}
	return false
}

func (a *Adapter) now() time.Time {
	if a.clock != nil {
		return a.clock()
	}
	return time.Now()
}

func (a *Adapter) getenv(key string) string {
	if a.lookupEnv != nil {
		return a.lookupEnv(key)
	}
	return os.Getenv(key)
}

func (a *Adapter) resolveConfigDir() string {
	if dir := strings.TrimSpace(a.configDir); dir != "" {
		return dir
	}
	if envDir := strings.TrimSpace(a.getenv("CODEX_HOME")); envDir != "" {
		return envDir
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".codex")
}

// discoverModels merges freshly read local Codex configuration with cached or
// live `codex app-server` RPC model records.
// Concurrency invariant: discoveryMu is acquired only around cache reads and
// writes, never held across subprocess RPC or disk I/O.
func (a *Adapter) discoverModels(ctx context.Context, installed bool, forceRPC bool) []core.ModelCapabilitySchema {
	cfg, catalogRecords, localSnap := a.discoverModelsFromLocalConfig()
	rpcRecords, rpcHit := a.resolveRPCModelRecords(ctx, installed, forceRPC, localSnap)
	merged := mergeCodexModels(rpcRecords, catalogRecords, cfg, a.defaultContextWindow)

	a.recordDiscoveryState(ctx, installed, localSnap, rpcRecords, rpcHit)
	return merged
}

func (a *Adapter) resolveRPCModelRecords(
	ctx context.Context,
	installed bool,
	forceRPC bool,
	localSnap codexLocalSnapshot,
) ([]codexModelRecord, bool) {
	if !installed || !a.liveDiscovery {
		return nil, false
	}
	if !forceRPC {
		now := a.now()
		a.discoveryMu.Lock()
		c := a.discoveryCache
		if c.rpcValid &&
			c.rpcInstalled == installed &&
			c.rpcConfigDir == localSnap.configDir &&
			c.rpcConfigStat == localSnap.configStat &&
			now.Sub(c.rpcFetchedAt) < a.discoveryTTL {
			cached := cloneCodexRecords(c.rpcRecords)
			a.discoveryMu.Unlock()
			return cached, true
		}
		a.discoveryMu.Unlock()
	}
	return a.discoverModelsViaRPC(ctx), false
}

func (a *Adapter) recordDiscoveryState(
	ctx context.Context,
	installed bool,
	localSnap codexLocalSnapshot,
	rpcRecords []codexModelRecord,
	rpcHit bool,
) {
	a.discoveryMu.Lock()
	defer a.discoveryMu.Unlock()

	a.discoveryCache.hasProbed = true
	a.discoveryCache.lastInstalled = installed
	a.discoveryCache.localSnap = localSnap

	if rpcHit {
		return
	}
	if installed && a.liveDiscovery && ctx.Err() == nil && len(rpcRecords) > 0 {
		a.discoveryCache.rpcValid = true
		a.discoveryCache.rpcInstalled = installed
		a.discoveryCache.rpcConfigDir = localSnap.configDir
		a.discoveryCache.rpcConfigStat = localSnap.configStat
		a.discoveryCache.rpcFetchedAt = a.now()
		a.discoveryCache.rpcRecords = cloneCodexRecords(rpcRecords)
		return
	}
	a.discoveryCache.rpcValid = false
	a.discoveryCache.rpcRecords = nil
}

func (a *Adapter) discoverModelsViaRPC(ctx context.Context) []codexModelRecord {
	if a.cmdFactory == nil {
		if _, err := exec.LookPath(a.binary); err != nil {
			return nil
		}
	}
	probeCtx, cancel := context.WithTimeout(ctx, a.discoveryTimeout)
	defer cancel()

	var envOverrides map[string]string
	if dir := strings.TrimSpace(a.configDir); dir != "" {
		envOverrides = map[string]string{"CODEX_HOME": dir}
	}
	env := core.FilterSubprocessEnv(core.BaseHostEnv(), envOverrides, nil)
	mp, err := core.StartManagedProcess(probeCtx, a.cmdFactory, a.binary, []string{"app-server"}, "", env)
	if err != nil {
		return nil
	}
	rpc := core.NewJSONRPCClient(probeCtx, mp, nil, nil)
	defer shutdownCodexProbeProcess(ctx, mp, rpc)

	if _, err := rpc.Call(probeCtx, "initialize", codexInitializeParams{
		ClientInfo: codexClientInfo{Name: "ello", Version: "1.0.0"},
	}); err != nil {
		return nil
	}
	if err := rpc.Notify("initialized", codexEmptyParams{}); err != nil {
		return nil
	}
	return fetchCodexModelListPages(probeCtx, rpc)
}

func shutdownCodexProbeProcess(ctx context.Context, mp *core.ManagedProcess, rpc *core.JSONRPCClient) {
	rpc.Close()
	graceTimer := time.NewTimer(500 * time.Millisecond)
	select {
	case <-rpc.Done():
		graceTimer.Stop()
	case <-graceTimer.C:
		_ = mp.Terminate(context.WithoutCancel(ctx), 500*time.Millisecond)
		killTimer := time.NewTimer(500 * time.Millisecond)
		select {
		case <-rpc.Done():
			killTimer.Stop()
		case <-killTimer.C:
			_ = mp.ForceKill()
			<-rpc.Done()
		}
	}
	_, _ = mp.Wait()
}

func (a *Adapter) discoverModelsFromLocalConfig() (codexLocalConfig, []codexModelRecord, codexLocalSnapshot) {
	dir := a.resolveConfigDir()
	snap := codexLocalSnapshot{
		configDir: dir,
		authEnv:   a.captureAuthEnvFingerprint(),
	}
	if dir == "" {
		return codexLocalConfig{}, nil, snap
	}
	configPath := filepath.Join(dir, "config.toml")
	snap.configStat = core.StatFileFingerprint(configPath)
	snap.authStat = core.StatFileFingerprint(filepath.Join(dir, "auth.json"))

	var cfg codexLocalConfig
	if rawTOML, ok := core.ReadRegularFileLimited(configPath, core.MaxLocalConfigFileBytes); ok {
		cfg = parseCodexConfigTOML(rawTOML)
	}

	var catalog []codexModelRecord
	magpiePath := filepath.Join(dir, "magpie-models.json")
	loadedMagpie := false
	if cfg.magpieEnabled {
		snap.trackMagpie = true
		snap.magpieStat = core.StatFileFingerprint(magpiePath)
		catalog = append(catalog, loadCodexCatalogFile(magpiePath)...)
		loadedMagpie = true
	}

	if extraPath := resolveCodexCatalogPath(dir, cfg.modelCatalogJSON); extraPath != "" {
		snap.catalogPath = extraPath
		snap.catalogStat = core.StatFileFingerprint(extraPath)
		if !loadedMagpie || !strings.EqualFold(filepath.Clean(extraPath), filepath.Clean(magpiePath)) {
			catalog = append(catalog, loadCodexCatalogFile(extraPath)...)
		}
	}
	return cfg, catalog, snap
}

func resolveCodexCatalogPath(configDir, rawPath string) string {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || strings.ContainsRune(trimmed, '\x00') {
		return ""
	}
	if strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
			return filepath.Join(home, trimmed[2:])
		}
		return ""
	}
	if filepath.IsAbs(trimmed) {
		return filepath.Clean(trimmed)
	}
	return filepath.Join(configDir, trimmed)
}

func parseCodexConfigTOML(raw []byte) codexLocalConfig {
	cleanRaw := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})

	var doc codexConfigTOMLFile
	if err := toml.Unmarshal(cleanRaw, &doc); err != nil {
		return codexLocalConfig{}
	}

	var cfg codexLocalConfig
	if id, ok := core.SanitizeModelID(doc.Model); ok {
		cfg.primaryModel = id
	}
	cfg.modelProvider = strings.TrimSpace(doc.ModelProvider)
	cfg.activeProfile = strings.TrimSpace(doc.Profile)
	cfg.magpieEnabled = strings.EqualFold(cfg.modelProvider, "magpie")
	if effort, ok := core.IsCanonicalEffort(doc.ModelReasoningEffort); ok {
		cfg.reasoningEffort = effort
	}
	cfg.modelCatalogJSON = strings.TrimSpace(doc.ModelCatalogJSON)

	if len(doc.Profiles) > 0 {
		if cfg.activeProfile != "" {
			if active, ok := doc.Profiles[cfg.activeProfile]; ok &&
				strings.EqualFold(strings.TrimSpace(active.ModelProvider), "magpie") {
				cfg.magpieEnabled = true
			}
		}
		names := make([]string, 0, len(doc.Profiles))
		for name := range doc.Profiles {
			names = append(names, name)
		}
		sort.Strings(names)
		cfg.profileModels = make([]string, 0, len(names))
		for _, name := range names {
			if id, ok := core.SanitizeModelID(doc.Profiles[name].Model); ok {
				cfg.profileModels = append(cfg.profileModels, id)
			}
		}
	}
	return cfg
}
