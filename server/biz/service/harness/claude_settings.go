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
	"io"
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
	configDir := a.resolveConfigDir()
	baseSettings := loadClaudeSettingsFile(filepath.Join(configDir, "settings.json"))
	localSettings := loadClaudeSettingsFile(filepath.Join(configDir, "settings.local.json"))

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
		explicitlyClearedEfforts = ov.hasEffortLevels && len(ov.effortLevels) == 0
	}
	if entry.spec.effort != "" && !explicitlyClearedEfforts {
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

// parseClaudeModelSpec parses a Claude model specification with optional
// context suffix (`[1m]` / `[200k]`) and effort suffix (`:high`), rejecting
// bare aliases (such as "sonnet" or "auto") and leading '-' flag injections.
func parseClaudeModelSpec(raw string) (parsedClaudeSpec, bool) {
	sanitized, ok := sanitizeModelID(raw)
	if !ok {
		return parsedClaudeSpec{}, false
	}

	modelID := sanitized
	effort := ""
	if colonIdx := strings.LastIndexByte(modelID, ':'); colonIdx > 0 {
		if canon, valid := isCanonicalEffort(modelID[colonIdx+1:]); valid {
			effort = canon
			modelID = modelID[:colonIdx]
		}
	}

	baseID := modelID
	var ctxWin int64
	if strings.HasSuffix(modelID, "]") {
		if openIdx := strings.LastIndexByte(modelID, '['); openIdx > 0 {
			inner := modelID[openIdx+1 : len(modelID)-1]
			if parsedWin, valid := parseContextWindowString(inner); valid && parsedWin > 0 {
				ctxWin = parsedWin
				baseID = modelID[:openIdx]
			}
		}
	}

	if baseID == "" || strings.HasPrefix(baseID, "-") {
		return parsedClaudeSpec{}, false
	}
	baseKey := strings.ToLower(baseID)
	if _, isAlias := claudeBareAliases[baseKey]; isAlias {
		return parsedClaudeSpec{}, false
	}
	return parsedClaudeSpec{
		modelID:       modelID,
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

// readRegularFileLimited reads path up to maxBytes after verifying that the
// resolved target is a regular file (supporting user dotfiles symlinks while
// blocking FIFOs, sockets, devices, directories, and oversized files).
func readRegularFileLimited(path string, maxBytes int64) ([]byte, bool) {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" || strings.ContainsRune(cleanPath, '\x00') {
		return nil, false
	}
	info, err := os.Stat(cleanPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return nil, false
	}
	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxBytes {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return nil, false
	}
	return data, true
}

func indexDefaultModels(defaults []ModelCapabilitySchema) map[string]*ModelCapabilitySchema {
	idx := make(map[string]*ModelCapabilitySchema, len(defaults))
	for i := range defaults {
		key := strings.ToLower(defaults[i].ModelID)
		m := defaults[i]
		idx[key] = &m
	}
	return idx
}

func cloneModelSchemas(in []ModelCapabilitySchema) []ModelCapabilitySchema {
	out := make([]ModelCapabilitySchema, 0, len(in))
	for _, m := range in {
		out = append(out, cloneModelSchema(m))
	}
	return out
}

func cloneModelSchema(m ModelCapabilitySchema) ModelCapabilitySchema {
	cp := m
	if m.RoutingGroup != nil {
		g := *m.RoutingGroup
		cp.RoutingGroup = &g
	}
	if m.CLIVersion != nil {
		v := *m.CLIVersion
		cp.CLIVersion = &v
	}
	if m.UpgradeHint != nil {
		h := *m.UpgradeHint
		cp.UpgradeHint = &h
	}
	if m.EffortLevels != nil {
		cp.EffortLevels = append([]string{}, m.EffortLevels...)
	} else {
		cp.EffortLevels = []string{}
	}
	if m.PricingPerMTok != nil {
		p := make(map[string]float64, len(m.PricingPerMTok))
		for k, v := range m.PricingPerMTok {
			p[k] = v
		}
		cp.PricingPerMTok = p
	}
	if m.ProviderCommands != nil {
		cp.ProviderCommands = append([]SlashCommandSpec{}, m.ProviderCommands...)
	}
	return cp
}
