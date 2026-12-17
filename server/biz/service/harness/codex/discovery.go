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
// from the TOML decode structs so they are never extracted or retained.

import (
	"bytes"
	"context"
	"encoding/json"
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

type codexModelRecord struct {
	id              string
	key             string
	displayName     string
	contextWindow   int64
	effortLevels    []string
	hasEffortLevels bool
	supportsVision  bool
	hasVision       bool
	hidden          bool
	isDefault       bool
}

type codexRawModelEntry struct {
	ID                        json.RawMessage `json:"id"`
	Model                     json.RawMessage `json:"model"`
	Slug                      json.RawMessage `json:"slug"`
	DisplayName               json.RawMessage `json:"displayName"`
	DisplayNameSnake          json.RawMessage `json:"display_name"`
	Name                      json.RawMessage `json:"name"`
	SupportedReasoningEfforts json.RawMessage `json:"supportedReasoningEfforts"`
	SupportedReasoningLevels  json.RawMessage `json:"supported_reasoning_levels"`
	ReasoningEfforts          json.RawMessage `json:"reasoningEfforts"`
	EffortLevels              json.RawMessage `json:"effortLevels"`
	EffortLevelsSnake         json.RawMessage `json:"effort_levels"`
	Efforts                   json.RawMessage `json:"efforts"`
	ContextWindow             json.RawMessage `json:"contextWindow"`
	ContextWindowSnake        json.RawMessage `json:"context_window"`
	Context                   json.RawMessage `json:"context"`
	InputModalities           json.RawMessage `json:"inputModalities"`
	InputModalitiesSnake      json.RawMessage `json:"input_modalities"`
	SupportsVision            json.RawMessage `json:"supportsVision"`
	SupportsVisionSnake       json.RawMessage `json:"supports_vision"`
	Images                    json.RawMessage `json:"images"`
	Hidden                    json.RawMessage `json:"hidden"`
	IsDefault                 json.RawMessage `json:"isDefault"`
	IsDefaultSnake            json.RawMessage `json:"is_default"`
}

type codexCatalogEnvelope struct {
	Models []json.RawMessage `json:"models"`
	Data   []json.RawMessage `json:"data"`
}

// InvalidateDiscoveryCache clears any cached Codex RPC model list and probe
// snapshot so the next Probe performs a fresh live discovery.
func (a *Adapter) InvalidateDiscoveryCache() {
	a.discoveryMu.Lock()
	a.discoveryCache = codexDiscoveryCache{}
	a.discoveryMu.Unlock()
}

// IsProbeCacheStale reports whether Codex's local config/catalog files changed
// on disk or whether the cached live RPC model list is missing or past TTL.
func (a *Adapter) IsProbeCacheStale() bool {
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
		if core.StatFileFingerprint(filepath.Join(dir, "config.toml")) != cache.localSnap.configStat {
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
	if dir == "" {
		return codexLocalConfig{}, nil, codexLocalSnapshot{}
	}
	configPath := filepath.Join(dir, "config.toml")
	snap := codexLocalSnapshot{
		configDir:  dir,
		configStat: core.StatFileFingerprint(configPath),
	}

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

func fetchCodexModelListPages(ctx context.Context, rpc *core.JSONRPCClient) []codexModelRecord {
	var records []codexModelRecord
	cursor := ""
	for range maxCodexModelListPages {
		rawRes, err := rpc.Call(ctx, "model/list", codexModelListParams{Cursor: cursor})
		if err != nil || !core.IsJSONObject(rawRes) {
			break
		}
		var pageRes codexModelListResult
		if err := json.Unmarshal(rawRes, &pageRes); err != nil {
			break
		}
		items := pageRes.Data
		if len(items) == 0 {
			items = pageRes.Models
		}
		for _, item := range items {
			if rec, ok := parseCodexModelRecord(item); ok {
				records = append(records, rec)
				if len(records) >= core.MaxDiscoveredModels {
					return records
				}
			}
		}
		nextCursor := core.FirstStrictJSONString(pageRes.NextCursor, pageRes.NextCursorSnk)
		if nextCursor == "" || nextCursor == cursor {
			break
		}
		cursor = nextCursor
	}
	return records
}

func loadCodexCatalogFile(path string) []codexModelRecord {
	raw, ok := core.ReadRegularFileLimited(path, core.MaxLocalConfigFileBytes)
	if !ok {
		return nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var items []json.RawMessage
	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil
		}
	case '{':
		var env codexCatalogEnvelope
		if err := json.Unmarshal(trimmed, &env); err != nil {
			return nil
		}
		items = env.Models
		if len(items) == 0 {
			items = env.Data
		}
	default:
		return nil
	}
	out := make([]codexModelRecord, 0, len(items))
	for _, item := range items {
		if rec, valid := parseCodexModelRecord(item); valid {
			out = append(out, rec)
			if len(out) >= core.MaxDiscoveredModels {
				break
			}
		}
	}
	return out
}

func parseCodexModelRecord(raw json.RawMessage) (codexModelRecord, bool) {
	if !core.IsJSONObject(raw) {
		return codexModelRecord{}, false
	}
	var entry codexRawModelEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return codexModelRecord{}, false
	}
	rawID := core.FirstStrictJSONString(entry.ID, entry.Model, entry.Slug)
	id, ok := core.SanitizeModelID(rawID)
	if !ok {
		return codexModelRecord{}, false
	}
	rec := codexModelRecord{
		id:            id,
		key:           strings.ToLower(id),
		displayName:   core.FirstStrictJSONString(entry.DisplayName, entry.DisplayNameSnake, entry.Name),
		contextWindow: core.ParseContextWindowRaw(entry.ContextWindow, entry.ContextWindowSnake, entry.Context),
	}
	if levels, has := core.ParseEffortFieldRaw(
		entry.SupportedReasoningEfforts,
		entry.SupportedReasoningLevels,
		entry.ReasoningEfforts,
		entry.EffortLevels,
		entry.EffortLevelsSnake,
		entry.Efforts,
	); has {
		rec.hasEffortLevels = true
		rec.effortLevels = levels
	}
	if v, has := parseCodexVision(entry); has {
		rec.hasVision = true
		rec.supportsVision = v
	}
	if h, ok := core.FirstStrictJSONBool(entry.Hidden); ok {
		rec.hidden = h
	}
	if d, ok := core.FirstStrictJSONBool(entry.IsDefault, entry.IsDefaultSnake); ok {
		rec.isDefault = d
	}
	return rec, true
}

func parseCodexVision(entry codexRawModelEntry) (bool, bool) {
	if v, ok := core.FirstStrictJSONBool(entry.SupportsVision, entry.SupportsVisionSnake, entry.Images); ok {
		return v, true
	}
	for _, raw := range []json.RawMessage{entry.InputModalities, entry.InputModalitiesSnake} {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '[' {
			continue
		}
		var mods []json.RawMessage
		if err := json.Unmarshal(trimmed, &mods); err != nil {
			continue
		}
		for _, m := range mods {
			if s, ok := core.ExtractStrictJSONString(m); ok {
				lower := strings.ToLower(strings.TrimSpace(s))
				if lower == "image" || lower == "images" || lower == "vision" {
					return true, true
				}
			}
		}
		return false, true
	}
	return false, false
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
		if len(out) >= core.MaxDiscoveredModels {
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
	known *core.ModelCapabilitySchema,
	defaultCtxWin int64,
	extraEffort string,
) core.ModelCapabilitySchema {
	var schema core.ModelCapabilitySchema
	if known != nil {
		schema = core.CloneModelSchema(*known)
	} else {
		if defaultCtxWin <= 0 {
			defaultCtxWin = 400_000
		}
		schema = core.ModelCapabilitySchema{
			RoutingGroup:     core.StrPtr("Codex"),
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
	schema.EffortLevels = core.CanonicalizeEffortLevels(schema.EffortLevels)
	return schema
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

func mergeCodexModels(
	rpcRecords []codexModelRecord,
	catalogRecords []codexModelRecord,
	cfg codexLocalConfig,
	defaultCtxWin int64,
) []core.ModelCapabilitySchema {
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
		return core.CloneModelSchemas(DefaultCodexModels)
	}

	known := core.IndexDefaultModels(DefaultCodexModels)
	out := make([]core.ModelCapabilitySchema, 0, len(orderedKeys))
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
