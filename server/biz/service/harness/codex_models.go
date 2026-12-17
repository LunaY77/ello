package harness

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
// from the TOML decode structs so they are never extracted or retained.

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
)

const (
	defaultCodexDiscoveryTimeout  = 8 * time.Second
	defaultCodexDiscoveryCacheTTL = 60 * time.Second
)

// codexLocalSnapshot captures stat fingerprints of the local Codex files
// consulted during the last Probe so IsProbeCacheStale can detect edits cheaply.
type codexLocalSnapshot struct {
	configDir   string
	configStat  fileStatFingerprint
	trackMagpie bool
	magpieStat  fileStatFingerprint
	catalogPath string
	catalogStat fileStatFingerprint
}

// codexDiscoveryCache caches ONLY successful non-empty RPC model records along
// with local file stat fingerprints for cache-staleness detection. Failed,
// empty, or cancelled RPC attempts are never cached.
type codexDiscoveryCache struct {
	hasProbed     bool
	lastInstalled bool
	localSnap     codexLocalSnapshot

	rpcValid      bool
	rpcInstalled  bool
	rpcConfigDir  string
	rpcConfigStat fileStatFingerprint
	rpcFetchedAt  time.Time
	rpcRecords    []codexModelRecord
}

// codexLocalConfig holds only sanitized, non-secret model preferences extracted
// from Codex's local config.toml.
type codexLocalConfig struct {
	primaryModel     string
	modelProvider    string
	activeProfile    string
	magpieEnabled    bool
	reasoningEffort  string
	modelCatalogJSON string
	profileModels    []string
}

// codexConfigTOMLFile is a strict allowlist schema decoded by go-toml/v2.
// Provider credentials, API keys, and unrelated tables (such as [mcp_servers.*])
// are intentionally omitted and ignored during unmarshaling.
type codexConfigTOMLFile struct {
	Model                string                            `toml:"model"`
	ModelProvider        string                            `toml:"model_provider"`
	Profile              string                            `toml:"profile"`
	ModelReasoningEffort string                            `toml:"model_reasoning_effort"`
	ModelCatalogJSON     string                            `toml:"model_catalog_json"`
	Profiles             map[string]codexProfileTOMLConfig `toml:"profiles"`
}

// codexProfileTOMLConfig decodes only non-secret model and provider keys from
// a [profiles.<name>] table.
type codexProfileTOMLConfig struct {
	Model         string `toml:"model"`
	ModelProvider string `toml:"model_provider"`
}

// InvalidateDiscoveryCache clears any cached Codex RPC model list and probe
// snapshot so the next Probe performs a fresh live discovery.
func (a *CodexAdapter) InvalidateDiscoveryCache() {
	a.discoveryMu.Lock()
	a.discoveryCache = codexDiscoveryCache{}
	a.discoveryMu.Unlock()
}

// IsProbeCacheStale reports whether Codex's local config/catalog files changed
// on disk or whether the cached live RPC model list is missing or past TTL.
func (a *CodexAdapter) IsProbeCacheStale() bool {
	a.discoveryMu.Lock()
	cache := a.discoveryCache
	a.discoveryMu.Unlock()

	if !cache.hasProbed {
		return true
	}
	dir := a.resolveConfigDir()
	if dir != cache.localSnap.configDir {
		return true
	}
	if dir != "" {
		if statFileFingerprint(filepath.Join(dir, "config.toml")) != cache.localSnap.configStat {
			return true
		}
		if cache.localSnap.trackMagpie &&
			statFileFingerprint(filepath.Join(dir, "magpie-models.json")) != cache.localSnap.magpieStat {
			return true
		}
	}
	if cache.localSnap.catalogPath != "" &&
		statFileFingerprint(cache.localSnap.catalogPath) != cache.localSnap.catalogStat {
		return true
	}
	if a.liveDiscovery && cache.lastInstalled {
		if !cache.rpcValid || a.now().Sub(cache.rpcFetchedAt) >= a.discoveryTTL {
			return true
		}
	}
	return false
}

func (a *CodexAdapter) now() time.Time {
	if a.clock != nil {
		return a.clock()
	}
	return time.Now()
}

func (a *CodexAdapter) getenv(key string) string {
	if a.lookupEnv != nil {
		return a.lookupEnv(key)
	}
	return os.Getenv(key)
}

func (a *CodexAdapter) resolveConfigDir() string {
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
func (a *CodexAdapter) discoverModels(ctx context.Context, installed bool, forceRPC bool) []ModelCapabilitySchema {
	cfg, catalogRecords, localSnap := a.discoverModelsFromLocalConfig()
	rpcRecords, rpcHit := a.resolveRPCModelRecords(ctx, installed, forceRPC, localSnap)
	merged := mergeCodexModels(rpcRecords, catalogRecords, cfg, a.defaultContextWindow)

	a.recordDiscoveryState(ctx, installed, localSnap, rpcRecords, rpcHit)
	return merged
}

func (a *CodexAdapter) resolveRPCModelRecords(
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

func (a *CodexAdapter) recordDiscoveryState(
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
	// Cache ONLY successful, non-empty RPC discovery when ctx is still healthy;
	// never lock in timeout/cancellation/fallback results for DiscoveryCacheTTL.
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

// discoverModelsViaRPC spawns a short-lived `codex app-server` subprocess with
// a filtered environment and bounded discoveryTimeout, queries paginated
// `model/list`, and guarantees process-tree termination before returning.
func (a *CodexAdapter) discoverModelsViaRPC(ctx context.Context) []codexModelRecord {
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
	env := FilterSubprocessEnv(baseHostEnv(), envOverrides, nil)
	mp, err := startManagedProcess(probeCtx, a.cmdFactory, a.binary, []string{"app-server"}, "", env)
	if err != nil {
		return nil
	}
	rpc := NewJSONRPCClient(probeCtx, mp, nil, nil)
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

// shutdownCodexProbeProcess closes stdin first for a clean exit, then escalates
// through TreeGuard graceful terminate -> forceKill -> wait so no probe child
// or grandchild process leaks on timeout or cancellation.
func shutdownCodexProbeProcess(ctx context.Context, mp *managedProcess, rpc *JSONRPCClient) {
	rpc.Close()
	graceTimer := time.NewTimer(500 * time.Millisecond)
	select {
	case <-rpc.Done():
		graceTimer.Stop()
	case <-graceTimer.C:
		_ = mp.terminate(context.WithoutCancel(ctx), 500*time.Millisecond)
		killTimer := time.NewTimer(500 * time.Millisecond)
		select {
		case <-rpc.Done():
			killTimer.Stop()
		case <-killTimer.C:
			_ = mp.forceKill()
			<-rpc.Done()
		}
	}
	_, _ = mp.wait()
}

// discoverModelsFromLocalConfig performs bounded, read-only parsing of local
// config.toml and configured model catalog JSON files. `magpie-models.json` is
// loaded ONLY when `model_provider == "magpie"` (root or active profile) or
// when `model_catalog_json` explicitly points to it.
func (a *CodexAdapter) discoverModelsFromLocalConfig() (codexLocalConfig, []codexModelRecord, codexLocalSnapshot) {
	dir := a.resolveConfigDir()
	if dir == "" {
		return codexLocalConfig{}, nil, codexLocalSnapshot{}
	}
	configPath := filepath.Join(dir, "config.toml")
	snap := codexLocalSnapshot{
		configDir:  dir,
		configStat: statFileFingerprint(configPath),
	}

	var cfg codexLocalConfig
	if rawTOML, ok := readRegularFileLimited(configPath, maxLocalConfigFileBytes); ok {
		cfg = parseCodexConfigTOML(rawTOML)
	}

	var catalog []codexModelRecord
	magpiePath := filepath.Join(dir, "magpie-models.json")
	loadedMagpie := false
	if cfg.magpieEnabled {
		snap.trackMagpie = true
		snap.magpieStat = statFileFingerprint(magpiePath)
		catalog = append(catalog, loadCodexCatalogFile(magpiePath)...)
		loadedMagpie = true
	}

	if extraPath := resolveCodexCatalogPath(dir, cfg.modelCatalogJSON); extraPath != "" {
		snap.catalogPath = extraPath
		snap.catalogStat = statFileFingerprint(extraPath)
		if !loadedMagpie || !strings.EqualFold(filepath.Clean(extraPath), filepath.Clean(magpiePath)) {
			catalog = append(catalog, loadCodexCatalogFile(extraPath)...)
		}
	}
	return cfg, catalog, snap
}

// resolveCodexCatalogPath resolves a config-specified catalog path relative to
// configDir (or user home for "~/" / "~\" prefixes) while rejecting NUL bytes.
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

// parseCodexConfigTOML decodes ONLY allowlisted non-secret model configuration
// keys from config.toml via github.com/pelletier/go-toml/v2 (root model,
// model_provider, profile, model_reasoning_effort, model_catalog_json, and
// [profiles.<name>] model/model_provider). Credentials and provider keys are
// never extracted or retained, malformed TOML degrades cleanly to an empty
// config, and profile names are sorted so model ordering is deterministic.
func parseCodexConfigTOML(raw []byte) codexLocalConfig {
	// Strip an optional UTF-8 BOM that some editors write on Windows.
	cleanRaw := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})

	var doc codexConfigTOMLFile
	if err := toml.Unmarshal(cleanRaw, &doc); err != nil {
		return codexLocalConfig{}
	}

	var cfg codexLocalConfig
	if id, ok := sanitizeModelID(doc.Model); ok {
		cfg.primaryModel = id
	}
	cfg.modelProvider = strings.TrimSpace(doc.ModelProvider)
	cfg.activeProfile = strings.TrimSpace(doc.Profile)
	cfg.magpieEnabled = strings.EqualFold(cfg.modelProvider, "magpie")
	if effort, ok := isCanonicalEffort(doc.ModelReasoningEffort); ok {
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
			if id, ok := sanitizeModelID(doc.Profiles[name].Model); ok {
				cfg.profileModels = append(cfg.profileModels, id)
			}
		}
	}
	return cfg
}

func cloneCodexRecords(in []codexModelRecord) []codexModelRecord {
	if len(in) == 0 {
		return nil
	}
	out := make([]codexModelRecord, len(in))
	for i, rec := range in {
		cp := rec
		if rec.effortLevels != nil {
			cp.effortLevels = append([]string{}, rec.effortLevels...)
		}
		out[i] = cp
	}
	return out
}

// mergeCodexModels combines RPC records, local catalog records, and config.toml
// preferences into deduplicated ModelCapabilitySchema entries. Metadata from
// higher-precedence sources (RPC > catalog > config.toml) wins while lower
// layers backfill missing fields; DefaultCodexModels is used only when every
// discovery layer yields zero visible models.
func mergeCodexModels(
	rpcRecords []codexModelRecord,
	catalogRecords []codexModelRecord,
	cfg codexLocalConfig,
	defaultCtxWin int64,
) []ModelCapabilitySchema {
	byKey := make(map[string]*codexModelRecord)
	order := make([]string, 0, len(rpcRecords)+len(catalogRecords)+len(cfg.profileModels)+1)

	upsert := func(rec codexModelRecord) {
		if existing, exists := byKey[rec.key]; exists {
			backfillCodexRecord(existing, rec)
			return
		}
		cp := rec
		order = append(order, rec.key)
		byKey[rec.key] = &cp
	}

	for _, rec := range rpcRecords {
		upsert(rec)
	}
	for _, rec := range catalogRecords {
		upsert(rec)
	}
	if cfg.primaryModel != "" {
		upsert(codexModelRecord{id: cfg.primaryModel, key: strings.ToLower(cfg.primaryModel)})
	}
	for _, pm := range cfg.profileModels {
		upsert(codexModelRecord{id: pm, key: strings.ToLower(pm)})
	}

	primaryKey := strings.ToLower(cfg.primaryModel)
	orderedKeys := prioritizeCodexKeys(order, byKey, primaryKey)
	if len(orderedKeys) == 0 {
		return cloneModelSchemas(DefaultCodexModels)
	}

	known := indexDefaultModels(DefaultCodexModels)
	out := make([]ModelCapabilitySchema, 0, len(orderedKeys))
	for _, key := range orderedKeys {
		rec := byKey[key]
		extraEffort := ""
		if key == primaryKey {
			extraEffort = cfg.reasoningEffort
		}
		out = append(out, buildCodexModelSchema(rec, known[key], defaultCtxWin, extraEffort))
	}
	return out
}
