package harness

// Codex dynamic model discovery combines two read-only layers with a 60s
// in-memory TTL cache:
//  1. Protocol layer: spawns a short-lived `codex app-server` subprocess over
//     JSON-RPC 2.0 (`initialize` -> `initialized` -> paginated `model/list`)
//     under a bounded timeout and TreeGuard process-tree cleanup.
//  2. Local config layer: reads non-secret model keys from `$CODEX_HOME/config.toml`
//     (or `~/.codex/config.toml`) via `github.com/pelletier/go-toml/v2` and model
//     catalog JSON files (`magpie-models.json` and `model_catalog_json`).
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

// codexDiscoveryCache stores the last discovered model list for a given
// installation state so repeated Probe calls reuse results within discoveryTTL.
type codexDiscoveryCache struct {
	valid     bool
	installed bool
	fetchedAt time.Time
	models    []ModelCapabilitySchema
}

// codexLocalConfig holds only sanitized, non-secret model preferences extracted
// from Codex's local config.toml.
type codexLocalConfig struct {
	primaryModel     string
	reasoningEffort  string
	modelCatalogJSON string
	profileModels    []string
}

// codexConfigTOMLFile is a strict allowlist schema decoded by go-toml/v2.
// Provider credentials, API keys, and unrelated tables (such as [mcp_servers.*])
// are intentionally omitted and ignored during unmarshaling.
type codexConfigTOMLFile struct {
	Model                string                            `toml:"model"`
	ModelReasoningEffort string                            `toml:"model_reasoning_effort"`
	ModelCatalogJSON     string                            `toml:"model_catalog_json"`
	Profiles             map[string]codexProfileTOMLConfig `toml:"profiles"`
}

// codexProfileTOMLConfig decodes only the model identifier from a [profiles.<name>] table.
type codexProfileTOMLConfig struct {
	Model string `toml:"model"`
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

// discoverModels returns merged Codex model schemas, serving cached results
// within discoveryTTL. Concurrency invariant: discoveryMu is acquired only
// around cache reads and writes, never held across subprocess RPC or disk I/O.
func (a *CodexAdapter) discoverModels(ctx context.Context, installed bool) []ModelCapabilitySchema {
	now := a.now()
	a.discoveryMu.Lock()
	if a.discoveryCache.valid &&
		a.discoveryCache.installed == installed &&
		now.Sub(a.discoveryCache.fetchedAt) < a.discoveryTTL {
		cached := cloneModelSchemas(a.discoveryCache.models)
		a.discoveryMu.Unlock()
		return cached
	}
	a.discoveryMu.Unlock()

	var rpcRecords []codexModelRecord
	if installed && a.liveDiscovery {
		rpcRecords = a.discoverModelsViaRPC(ctx)
	}
	cfg, catalogRecords := a.discoverModelsFromLocalConfig()
	merged := mergeCodexModels(rpcRecords, catalogRecords, cfg, a.defaultContextWindow)

	a.discoveryMu.Lock()
	a.discoveryCache = codexDiscoveryCache{
		valid:     true,
		installed: installed,
		fetchedAt: a.now(),
		models:    cloneModelSchemas(merged),
	}
	a.discoveryMu.Unlock()
	return merged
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
// config.toml and model catalog JSON files under the resolved Codex home dir.
func (a *CodexAdapter) discoverModelsFromLocalConfig() (codexLocalConfig, []codexModelRecord) {
	dir := a.resolveConfigDir()
	if dir == "" {
		return codexLocalConfig{}, nil
	}
	var cfg codexLocalConfig
	if rawTOML, ok := readRegularFileLimited(filepath.Join(dir, "config.toml"), maxLocalConfigFileBytes); ok {
		cfg = parseCodexConfigTOML(rawTOML)
	}

	var catalog []codexModelRecord
	magpiePath := filepath.Join(dir, "magpie-models.json")
	catalog = append(catalog, loadCodexCatalogFile(magpiePath)...)

	if extraPath := resolveCodexCatalogPath(dir, cfg.modelCatalogJSON); extraPath != "" &&
		!strings.EqualFold(filepath.Clean(extraPath), filepath.Clean(magpiePath)) {
		catalog = append(catalog, loadCodexCatalogFile(extraPath)...)
	}
	return cfg, catalog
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
// model_reasoning_effort, model_catalog_json, and [profiles.<name>] model).
// Credentials and provider keys are never extracted or retained, malformed TOML
// degrades cleanly to an empty config, and profile names are sorted so model
// ordering is deterministic across runs.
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
	if effort, ok := isCanonicalEffort(doc.ModelReasoningEffort); ok {
		cfg.reasoningEffort = effort
	}
	cfg.modelCatalogJSON = strings.TrimSpace(doc.ModelCatalogJSON)

	if len(doc.Profiles) > 0 {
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

func backfillCodexRecord(dst *codexModelRecord, src codexModelRecord) {
	if dst.displayName == "" && src.displayName != "" {
		dst.displayName = src.displayName
	}
	if dst.contextWindow == 0 && src.contextWindow > 0 {
		dst.contextWindow = src.contextWindow
	}
	if !dst.hasEffortLevels && src.hasEffortLevels {
		dst.hasEffortLevels = true
		dst.effortLevels = append([]string{}, src.effortLevels...)
	}
	if !dst.hasVision && src.hasVision {
		dst.hasVision = true
		dst.supportsVision = src.supportsVision
	}
	if !dst.isDefault && src.isDefault {
		dst.isDefault = true
	}
}

// prioritizeCodexKeys excludes hidden models (unless explicitly configured as
// the user's primary model), caps the result at maxDiscoveredModels, and ranks
// primary model first, followed by isDefault entries, then remaining models in
// discovery order.
func prioritizeCodexKeys(order []string, byKey map[string]*codexModelRecord, primaryKey string) []string {
	visible := make([]string, 0, len(order))
	for _, key := range order {
		rec := byKey[key]
		if rec == nil || (rec.hidden && key != primaryKey) {
			continue
		}
		visible = append(visible, key)
	}
	if len(visible) == 0 {
		return nil
	}

	out := make([]string, 0, len(visible))
	added := make(map[string]struct{}, len(visible))
	appendKey := func(key string) {
		if len(out) >= maxDiscoveredModels {
			return
		}
		if _, ok := added[key]; ok {
			return
		}
		added[key] = struct{}{}
		out = append(out, key)
	}

	if primaryKey != "" {
		if rec, ok := byKey[primaryKey]; ok && rec != nil {
			appendKey(primaryKey)
		}
	}
	for _, key := range visible {
		if byKey[key].isDefault {
			appendKey(key)
		}
	}
	for _, key := range visible {
		appendKey(key)
	}
	return out
}

func buildCodexModelSchema(
	rec *codexModelRecord,
	known *ModelCapabilitySchema,
	defaultCtxWin int64,
	extraEffort string,
) ModelCapabilitySchema {
	var schema ModelCapabilitySchema
	if known != nil {
		schema = cloneModelSchema(*known)
	} else {
		if defaultCtxWin <= 0 {
			defaultCtxWin = 400_000
		}
		schema = ModelCapabilitySchema{
			RoutingGroup:     strPtr("Codex"),
			ContextWindow:    defaultCtxWin,
			Available:        true,
			EffortLevels:     []string{"low", "medium", "high"},
			SupportsVision:   true,
			PricingPerMTok:   nil,
			ProviderCommands: DefaultCodexCommands,
		}
	}
	schema.ModelID = rec.id
	schema.Available = true
	if rec.displayName != "" {
		schema.DisplayName = rec.displayName
	} else if schema.DisplayName == "" {
		schema.DisplayName = rec.id
	}
	if rec.contextWindow > 0 {
		schema.ContextWindow = rec.contextWindow
	}
	if rec.hasEffortLevels {
		schema.EffortLevels = append([]string{}, rec.effortLevels...)
	}
	if rec.hasVision {
		schema.SupportsVision = rec.supportsVision
	}
	if extraEffort != "" {
		schema.EffortLevels = append(schema.EffortLevels, extraEffort)
	}
	schema.EffortLevels = canonicalizeEffortLevels(schema.EffortLevels)
	return schema
}
