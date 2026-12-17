package harness

// Claude Code dynamic model discovery reads only non-secret model selection and
// capability keys from `$CLAUDE_CONFIG_DIR` (or `~/.claude`) settings files
// (`settings.json` and `settings.local.json`) plus allowlisted model env vars.
//
// Security invariant: secret keys (ANTHROPIC_AUTH_TOKEN, ANTHROPIC_API_KEY,
// ANTHROPIC_BASE_URL, apiKeyHelper) are excluded from the decode structs, file
// reads are bounded to regular files <= maxLocalConfigFileBytes, and model IDs
// reject leading '-' to prevent CLI flag injection.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxLocalConfigFileBytes          = 2 * 1024 * 1024
	defaultCustomClaudeContextWindow = 200_000
)

var claudeBareAliases = map[string]struct{}{
	"default":  {},
	"auto":     {},
	"best":     {},
	"opus":     {},
	"sonnet":   {},
	"haiku":    {},
	"opusplan": {},
}

// claudeSettingsEnvWhitelist extracts ONLY non-secret model configuration keys
// from settings.json / settings.local.json. Secret keys (ANTHROPIC_AUTH_TOKEN,
// ANTHROPIC_API_KEY, ANTHROPIC_BASE_URL, etc.) are intentionally excluded and
// never decoded.
type claudeSettingsEnvWhitelist struct {
	AnthropicModel     json.RawMessage `json:"ANTHROPIC_MODEL"`
	DefaultOpusModel   json.RawMessage `json:"ANTHROPIC_DEFAULT_OPUS_MODEL"`
	DefaultSonnetModel json.RawMessage `json:"ANTHROPIC_DEFAULT_SONNET_MODEL"`
	DefaultHaikuModel  json.RawMessage `json:"ANTHROPIC_DEFAULT_HAIKU_MODEL"`
	DefaultFableModel  json.RawMessage `json:"ANTHROPIC_DEFAULT_FABLE_MODEL"`
	SmallFastModel     json.RawMessage `json:"ANTHROPIC_SMALL_FAST_MODEL"`
	SubagentModel      json.RawMessage `json:"CLAUDE_CODE_SUBAGENT_MODEL"`
	ModelCapabilities  json.RawMessage `json:"CLAUDE_CODE_MODEL_CAPABILITIES"`
}

type claudeModelPickerFile struct {
	Options []json.RawMessage `json:"options"`
}

type claudeModelPickerOption struct {
	Model            json.RawMessage `json:"model"`
	ID               json.RawMessage `json:"id"`
	Label            json.RawMessage `json:"label"`
	DisplayName      json.RawMessage `json:"displayName"`
	DisplayNameSnake json.RawMessage `json:"display_name"`
}

type claudeSettingsFile struct {
	Model             json.RawMessage            `json:"model"`
	AvailableModels   []json.RawMessage          `json:"availableModels"`
	ModelPicker       *claudeModelPickerFile     `json:"modelPicker"`
	Env               claudeSettingsEnvWhitelist `json:"env"`
	ModelSettings     map[string]json.RawMessage `json:"modelSettings"`
	ModelCapabilities map[string]json.RawMessage `json:"modelCapabilities"`
}

type parsedClaudeSpec struct {
	modelID       string
	baseID        string
	baseKey       string
	contextWindow int64
	effort        string
}

type claudeDiscoveredEntry struct {
	spec  parsedClaudeSpec
	label string
}

type claudeModelCollector struct {
	order   []string
	entries map[string]*claudeDiscoveredEntry
}

// claudeLocalSnapshot records the stat fingerprints and allowlisted env values
// observed during the last Probe so IsProbeCacheStale can detect hot edits.
type claudeLocalSnapshot struct {
	valid          bool
	configDir      string
	baseSettings   fileStatFingerprint
	localSettings  fileStatFingerprint
	envFingerprint string
}

func (a *ClaudeAdapter) captureLocalSnapshot() claudeLocalSnapshot {
	dir := a.resolveConfigDir()
	envParts := []string{
		a.getenv("CLAUDE_CONFIG_DIR"),
		a.getenv("ANTHROPIC_MODEL"),
		a.getenv("ANTHROPIC_DEFAULT_OPUS_MODEL"),
		a.getenv("ANTHROPIC_DEFAULT_SONNET_MODEL"),
		a.getenv("ANTHROPIC_DEFAULT_HAIKU_MODEL"),
		a.getenv("ANTHROPIC_DEFAULT_FABLE_MODEL"),
		a.getenv("ANTHROPIC_SMALL_FAST_MODEL"),
		a.getenv("CLAUDE_CODE_SUBAGENT_MODEL"),
		a.getenv("CLAUDE_CODE_MODEL_CAPABILITIES"),
	}
	return claudeLocalSnapshot{
		valid:          true,
		configDir:      dir,
		baseSettings:   statFileFingerprint(filepath.Join(dir, "settings.json")),
		localSettings:  statFileFingerprint(filepath.Join(dir, "settings.local.json")),
		envFingerprint: strings.Join(envParts, "\x00"),
	}
}

// IsProbeCacheStale reports whether local Claude settings files or allowlisted
// model environment variables changed since the last Probe call.
func (a *ClaudeAdapter) IsProbeCacheStale() bool {
	a.probeMu.Lock()
	prev := a.lastProbeSnap
	a.probeMu.Unlock()
	if !prev.valid {
		return true
	}
	return a.captureLocalSnapshot() != prev
}

func newClaudeModelCollector() *claudeModelCollector {
	return &claudeModelCollector{
		entries: make(map[string]*claudeDiscoveredEntry),
	}
}

func (c *claudeModelCollector) add(rawSpec, label string) {
	spec, ok := parseClaudeModelSpec(rawSpec)
	if !ok {
		return
	}
	cleanLabel := strings.TrimSpace(label)
	if existing, exists := c.entries[spec.baseKey]; exists {
		if existing.label == "" && cleanLabel != "" {
			existing.label = cleanLabel
		}
		if existing.spec.contextWindow == 0 && spec.contextWindow > 0 {
			existing.spec.contextWindow = spec.contextWindow
		}
		if existing.spec.effort == "" && spec.effort != "" {
			existing.spec.effort = spec.effort
		}
		return
	}
	if len(c.order) >= maxDiscoveredModels {
		return
	}
	c.order = append(c.order, spec.baseKey)
	c.entries[spec.baseKey] = &claudeDiscoveredEntry{
		spec:  spec,
		label: cleanLabel,
	}
}

// discoverModels merges discovered Claude models in precedence order (primary
// env/settings -> availableModels -> modelPicker.options -> tier defaults ->
// capability-override entries), falling back to DefaultClaudeModels only when
// no local models are configured.
func (a *ClaudeAdapter) discoverModels() []ModelCapabilitySchema {
	snap := a.captureLocalSnapshot()
	configDir := snap.configDir
	baseSettings := loadClaudeSettingsFile(filepath.Join(configDir, "settings.json"))
	localSettings := loadClaudeSettingsFile(filepath.Join(configDir, "settings.local.json"))

	a.probeMu.Lock()
	a.lastProbeSnap = snap
	a.probeMu.Unlock()

	collector := newClaudeModelCollector()
	a.collectPrimaryClaudeModels(collector, baseSettings, localSettings)
	collectClaudeAvailableModels(collector, localSettings, baseSettings)
	collectClaudePickerModels(collector, localSettings, baseSettings)
	a.collectClaudeTierDefaults(collector, baseSettings, localSettings)

	capStore := a.buildClaudeCapStore(baseSettings, localSettings)
	for _, baseKey := range capStore.order {
		if entry := capStore.entries[baseKey]; entry != nil {
			collector.add(entry.spec.modelID, "")
		}
	}

	if len(collector.order) == 0 {
		return cloneModelSchemas(DefaultClaudeModels)
	}

	known := indexDefaultModels(DefaultClaudeModels)
	out := make([]ModelCapabilitySchema, 0, len(collector.order))
	for _, baseKey := range collector.order {
		item := collector.entries[baseKey]
		var ov *claudeCapOverride
		if capEntry := capStore.entries[baseKey]; capEntry != nil {
			ov = &capEntry.override
		}
		out = append(out, buildClaudeModelSchema(item, known[baseKey], ov))
	}
	return out
}

func (a *ClaudeAdapter) getenv(key string) string {
	if a.lookupEnv != nil {
		return a.lookupEnv(key)
	}
	return os.Getenv(key)
}

func (a *ClaudeAdapter) resolveConfigDir() string {
	if dir := strings.TrimSpace(a.configDir); dir != "" {
		return dir
	}
	if envDir := strings.TrimSpace(a.getenv("CLAUDE_CONFIG_DIR")); envDir != "" {
		return envDir
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".claude")
}

func (a *ClaudeAdapter) collectPrimaryClaudeModels(
	c *claudeModelCollector,
	base claudeSettingsFile,
	local claudeSettingsFile,
) {
	c.add(a.getenv("ANTHROPIC_MODEL"), "")
	c.add(firstStrictJSONString(local.Model), "")
	c.add(firstStrictJSONString(base.Model), "")
	c.add(firstStrictJSONString(local.Env.AnthropicModel), "")
	c.add(firstStrictJSONString(base.Env.AnthropicModel), "")
}

func collectClaudeAvailableModels(
	c *claudeModelCollector,
	local claudeSettingsFile,
	base claudeSettingsFile,
) {
	for _, raw := range local.AvailableModels {
		if s, ok := extractStrictJSONString(raw); ok {
			c.add(s, "")
		}
	}
	for _, raw := range base.AvailableModels {
		if s, ok := extractStrictJSONString(raw); ok {
			c.add(s, "")
		}
	}
}

func collectClaudePickerModels(
	c *claudeModelCollector,
	local claudeSettingsFile,
	base claudeSettingsFile,
) {
	collectPickerOptions(c, local.ModelPicker)
	collectPickerOptions(c, base.ModelPicker)
}

func collectPickerOptions(c *claudeModelCollector, picker *claudeModelPickerFile) {
	if picker == nil {
		return
	}
	for _, raw := range picker.Options {
		if s, ok := extractStrictJSONString(raw); ok {
			c.add(s, "")
			continue
		}
		if !isJSONObject(raw) {
			continue
		}
		var opt claudeModelPickerOption
		if err := json.Unmarshal(raw, &opt); err != nil {
			continue
		}
		modelSpec := firstStrictJSONString(opt.Model, opt.ID)
		label := firstStrictJSONString(opt.Label, opt.DisplayName, opt.DisplayNameSnake)
		c.add(modelSpec, label)
	}
}

func (a *ClaudeAdapter) collectClaudeTierDefaults(
	c *claudeModelCollector,
	base claudeSettingsFile,
	local claudeSettingsFile,
) {
	tiers := []struct {
		envKey   string
		localRaw json.RawMessage
		baseRaw  json.RawMessage
	}{
		{"ANTHROPIC_DEFAULT_OPUS_MODEL", local.Env.DefaultOpusModel, base.Env.DefaultOpusModel},
		{"ANTHROPIC_DEFAULT_SONNET_MODEL", local.Env.DefaultSonnetModel, base.Env.DefaultSonnetModel},
		{"ANTHROPIC_DEFAULT_HAIKU_MODEL", local.Env.DefaultHaikuModel, base.Env.DefaultHaikuModel},
		{"ANTHROPIC_DEFAULT_FABLE_MODEL", local.Env.DefaultFableModel, base.Env.DefaultFableModel},
		{"ANTHROPIC_SMALL_FAST_MODEL", local.Env.SmallFastModel, base.Env.SmallFastModel},
		{"CLAUDE_CODE_SUBAGENT_MODEL", local.Env.SubagentModel, base.Env.SubagentModel},
	}
	for _, t := range tiers {
		c.add(a.getenv(t.envKey), "")
		c.add(firstStrictJSONString(t.localRaw), "")
		c.add(firstStrictJSONString(t.baseRaw), "")
	}
}

func (a *ClaudeAdapter) buildClaudeCapStore(base, local claudeSettingsFile) *claudeCapStore {
	store := newClaudeCapStore()
	parseClaudeCapMap(base.ModelSettings, store)
	parseClaudeCapMap(base.ModelCapabilities, store)
	if s := firstStrictJSONString(base.Env.ModelCapabilities); s != "" {
		parseClaudeCapEnvValue(s, store)
	}
	parseClaudeCapMap(local.ModelSettings, store)
	parseClaudeCapMap(local.ModelCapabilities, store)
	if s := firstStrictJSONString(local.Env.ModelCapabilities); s != "" {
		parseClaudeCapEnvValue(s, store)
	}
	if envCaps := a.getenv("CLAUDE_CODE_MODEL_CAPABILITIES"); strings.TrimSpace(envCaps) != "" {
		parseClaudeCapEnvValue(envCaps, store)
	}
	return store
}

func buildClaudeModelSchema(
	entry *claudeDiscoveredEntry,
	known *ModelCapabilitySchema,
	ov *claudeCapOverride,
) ModelCapabilitySchema {
	var schema ModelCapabilitySchema
	if known != nil {
		schema = cloneModelSchema(*known)
	} else {
		schema = ModelCapabilitySchema{
			ContextWindow:    defaultCustomClaudeContextWindow,
			Available:        true,
			EffortLevels:     []string{"low", "medium", "high"},
			SupportsVision:   true,
			PricingPerMTok:   nil,
			ProviderCommands: DefaultClaudeCommands,
		}
	}
	schema.ModelID = entry.spec.modelID
	schema.Available = true
	if entry.spec.contextWindow > 0 {
		schema.ContextWindow = entry.spec.contextWindow
	}
	if entry.label != "" {
		schema.DisplayName = entry.label
	} else if schema.DisplayName == "" {
		schema.DisplayName = entry.spec.modelID
	}

	explicitlyClearedEfforts := false
	if ov != nil {
		applyClaudeOverrideToSchema(&schema, ov)
		explicitlyClearedEfforts = ov.hasEffortLevels && len(ov.effortLevels) == 0 && len(ov.addedEfforts) == 0
	}
	if entry.spec.effort != "" && !explicitlyClearedEfforts && (ov == nil || !ov.isEffortRemoved(entry.spec.effort)) {
		schema.EffortLevels = append(schema.EffortLevels, entry.spec.effort)
	}
	schema.EffortLevels = canonicalizeEffortLevels(schema.EffortLevels)
	return schema
}

func applyClaudeOverrideToSchema(schema *ModelCapabilitySchema, ov *claudeCapOverride) {
	if ov.displayName != nil {
		schema.DisplayName = *ov.displayName
	}
	if ov.routingGroup != nil {
		g := *ov.routingGroup
		schema.RoutingGroup = &g
	}
	if ov.contextWindow != nil && *ov.contextWindow > 0 {
		schema.ContextWindow = *ov.contextWindow
	}
	if ov.hasEffortLevels {
		schema.EffortLevels = append([]string{}, ov.effortLevels...)
	}
	for level := range ov.addedEfforts {
		schema.EffortLevels = append(schema.EffortLevels, level)
	}
	if len(ov.removedEfforts) > 0 {
		filtered := make([]string, 0, len(schema.EffortLevels))
		for _, level := range schema.EffortLevels {
			if !ov.isEffortRemoved(level) {
				filtered = append(filtered, level)
			}
		}
		schema.EffortLevels = filtered
	}
	if ov.fast != nil {
		schema.Fast = *ov.fast
	}
	if ov.ultracode != nil {
		schema.Ultracode = *ov.ultracode
	}
	if ov.supportsVision != nil {
		schema.SupportsVision = *ov.supportsVision
	}
}

// parseClaudeModelSpec parses a Claude model specification supporting both
// `model[ctx]:effort` and `model:effort[ctx]` (for example
// `zero-cat/claude-opus-5-5:medium[1m]` -> ModelID `zero-cat/claude-opus-5-5[1m]`,
// baseID `zero-cat/claude-opus-5-5`, effort `medium`, contextWindow `1_000_000`).
// It rejects bare aliases (such as "sonnet" or "auto") and leading '-' flag injections.
func parseClaudeModelSpec(raw string) (parsedClaudeSpec, bool) {
	sanitized, ok := sanitizeModelID(raw)
	if !ok {
		return parsedClaudeSpec{}, false
	}

	rest := sanitized
	effort := ""
	ctxSuffix := ""
	var ctxWin int64

	if prefix, canon, matched := splitTrailingEffort(rest); matched {
		effort = canon
		rest = prefix
	}
	if prefix, suffix, parsedWin, matched := splitTrailingContextSuffix(rest); matched {
		ctxSuffix = suffix
		ctxWin = parsedWin
		rest = prefix
	}
	if effort == "" && ctxSuffix != "" {
		if prefix, canon, matched := splitTrailingEffort(rest); matched {
			effort = canon
			rest = prefix
		}
	}

	baseID := rest
	if baseID == "" || strings.HasPrefix(baseID, "-") {
		return parsedClaudeSpec{}, false
	}
	baseKey := strings.ToLower(baseID)
	if _, isAlias := claudeBareAliases[baseKey]; isAlias {
		return parsedClaudeSpec{}, false
	}
	return parsedClaudeSpec{
		modelID:       baseID + ctxSuffix,
		baseID:        baseID,
		baseKey:       baseKey,
		contextWindow: ctxWin,
		effort:        effort,
	}, true
}

func loadClaudeSettingsFile(path string) claudeSettingsFile {
	raw, ok := readRegularFileLimited(path, maxLocalConfigFileBytes)
	if !ok {
		return claudeSettingsFile{}
	}
	var parsed claudeSettingsFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return claudeSettingsFile{}
	}
	return parsed
}
