package harness

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultCodexDiscoveryTimeout  = 8 * time.Second
	defaultCodexDiscoveryCacheTTL = 60 * time.Second
)

type codexDiscoveryCache struct {
	valid     bool
	installed bool
	fetchedAt time.Time
	models    []ModelCapabilitySchema
}

type codexLocalConfig struct {
	primaryModel     string
	reasoningEffort  string
	modelCatalogJSON string
	profileModels    []string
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

// parseCodexConfigTOML reads ONLY allowlisted non-secret model configuration
// keys from config.toml (root model, model_reasoning_effort,
// model_catalog_json, and [profiles.*] model). Credentials and provider keys
// are never extracted or retained.
func parseCodexConfigTOML(raw []byte) codexLocalConfig {
	var cfg codexLocalConfig
	section := ""
	for _, line := range strings.Split(string(raw), "\n") {
		cleaned := strings.TrimSpace(stripTOMLComment(line))
		if cleaned == "" {
			continue
		}
		if strings.HasPrefix(cleaned, "[") && strings.HasSuffix(cleaned, "]") {
			if strings.HasPrefix(cleaned, "[[") {
				section = "__array__"
				continue
			}
			section = strings.TrimSpace(cleaned[1 : len(cleaned)-1])
			continue
		}
		kRaw, vRaw, ok := strings.Cut(cleaned, "=")
		if !ok {
			continue
		}
		key := strings.TrimSpace(kRaw)
		val, ok := parseTOMLStringValue(strings.TrimSpace(vRaw))
		if !ok {
			continue
		}
		applyCodexTOMLKey(&cfg, section, key, val)
	}
	return cfg
}

func applyCodexTOMLKey(cfg *codexLocalConfig, section, key, val string) {
	if section == "" {
		switch key {
		case "model":
			if id, ok := sanitizeModelID(val); ok {
				cfg.primaryModel = id
			}
		case "model_reasoning_effort":
			if effort, ok := isCanonicalEffort(val); ok {
				cfg.reasoningEffort = effort
			}
		case "model_catalog_json":
			cfg.modelCatalogJSON = strings.TrimSpace(val)
		}
		return
	}
	if key == "model" && isCodexProfileSection(section) {
		if id, ok := sanitizeModelID(val); ok {
			cfg.profileModels = append(cfg.profileModels, id)
		}
	}
}

func isCodexProfileSection(section string) bool {
	rest, ok := strings.CutPrefix(section, "profiles.")
	if !ok || strings.TrimSpace(rest) == "" {
		return false
	}
	rest = strings.TrimSpace(rest)
	if (strings.HasPrefix(rest, `"`) && strings.HasSuffix(rest, `"`)) ||
		(strings.HasPrefix(rest, `'`) && strings.HasSuffix(rest, `'`)) {
		return len(rest) >= 2
	}
	return !strings.Contains(rest, ".")
}

func stripTOMLComment(line string) string {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inDouble {
			if escaped {
				escaped = false
				continue
			}
			switch ch {
			case '\\':
				escaped = true
			case '"':
				inDouble = false
			}
			continue
		}
		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			continue
		}
		switch ch {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '#':
			return line[:i]
		}
	}
	return line
}

func parseTOMLStringValue(raw string) (string, bool) {
	if len(raw) < 2 {
		return "", false
	}
	if raw[0] == '"' && raw[len(raw)-1] == '"' {
		var s string
		if err := json.Unmarshal([]byte(raw), &s); err == nil {
			return s, true
		}
		return "", false
	}
	if raw[0] == '\'' && raw[len(raw)-1] == '\'' {
		return raw[1 : len(raw)-1], true
	}
	return "", false
}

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
