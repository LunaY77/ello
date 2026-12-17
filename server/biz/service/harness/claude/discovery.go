package claude

// Claude Code dynamic model discovery and capability override merging.
//
// Reads ONLY allowlisted non-secret model selection and capability keys from
// `$CLAUDE_CONFIG_DIR` (or `~/.claude`) settings files (`settings.json` and
// `settings.local.json`) plus allowlisted model env vars (`ANTHROPIC_MODEL`,
// tier defaults, and `CLAUDE_CODE_MODEL_CAPABILITIES` JSON/DSL).
//
// Security invariant: secret keys (ANTHROPIC_AUTH_TOKEN, ANTHROPIC_API_KEY,
// ANTHROPIC_BASE_URL, apiKeyHelper) are excluded from the decode structs, file
// reads are bounded to regular files <= core.MaxLocalConfigFileBytes, and model
// IDs reject leading '-' to prevent CLI flag injection.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
)

const defaultCustomClaudeContextWindow = 200_000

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
// from settings.json / settings.local.json.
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
	baseSettings   core.FileStatFingerprint
	localSettings  core.FileStatFingerprint
	envFingerprint string
}

func (a *Adapter) captureLocalSnapshot() claudeLocalSnapshot {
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
		baseSettings:   core.StatFileFingerprint(filepath.Join(dir, "settings.json")),
		localSettings:  core.StatFileFingerprint(filepath.Join(dir, "settings.local.json")),
		envFingerprint: strings.Join(envParts, "\x00"),
	}
}

// IsProbeCacheStale reports whether local Claude settings files or allowlisted
// model environment variables changed since the last Probe call.
func (a *Adapter) IsProbeCacheStale() bool {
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
	if len(c.order) >= core.MaxDiscoveredModels {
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
func (a *Adapter) discoverModels() []core.ModelCapabilitySchema {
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
		return core.CloneModelSchemas(DefaultClaudeModels)
	}

	known := core.IndexDefaultModels(DefaultClaudeModels)
	out := make([]core.ModelCapabilitySchema, 0, len(collector.order))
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
	if envDir := strings.TrimSpace(a.getenv("CLAUDE_CONFIG_DIR")); envDir != "" {
		return envDir
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".claude")
}

func (a *Adapter) collectPrimaryClaudeModels(
	c *claudeModelCollector,
	base claudeSettingsFile,
	local claudeSettingsFile,
) {
	c.add(a.getenv("ANTHROPIC_MODEL"), "")
	c.add(core.FirstStrictJSONString(local.Model), "")
	c.add(core.FirstStrictJSONString(base.Model), "")
	c.add(core.FirstStrictJSONString(local.Env.AnthropicModel), "")
	c.add(core.FirstStrictJSONString(base.Env.AnthropicModel), "")
}

func collectClaudeAvailableModels(
	c *claudeModelCollector,
	local claudeSettingsFile,
	base claudeSettingsFile,
) {
	for _, raw := range local.AvailableModels {
		if s, ok := core.ExtractStrictJSONString(raw); ok {
			c.add(s, "")
		}
	}
	for _, raw := range base.AvailableModels {
		if s, ok := core.ExtractStrictJSONString(raw); ok {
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
		if s, ok := core.ExtractStrictJSONString(raw); ok {
			c.add(s, "")
			continue
		}
		if !core.IsJSONObject(raw) {
			continue
		}
		var opt claudeModelPickerOption
		if err := json.Unmarshal(raw, &opt); err != nil {
			continue
		}
		modelSpec := core.FirstStrictJSONString(opt.Model, opt.ID)
		label := core.FirstStrictJSONString(opt.Label, opt.DisplayName, opt.DisplayNameSnake)
		c.add(modelSpec, label)
	}
}

func (a *Adapter) collectClaudeTierDefaults(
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
		c.add(core.FirstStrictJSONString(t.localRaw), "")
		c.add(core.FirstStrictJSONString(t.baseRaw), "")
	}
}

func (a *Adapter) buildClaudeCapStore(base, local claudeSettingsFile) *claudeCapStore {
	store := newClaudeCapStore()
	parseClaudeCapMap(base.ModelSettings, store)
	parseClaudeCapMap(base.ModelCapabilities, store)
	if s := core.FirstStrictJSONString(base.Env.ModelCapabilities); s != "" {
		parseClaudeCapEnvValue(s, store)
	}
	parseClaudeCapMap(local.ModelSettings, store)
	parseClaudeCapMap(local.ModelCapabilities, store)
	if s := core.FirstStrictJSONString(local.Env.ModelCapabilities); s != "" {
		parseClaudeCapEnvValue(s, store)
	}
	if envCaps := a.getenv("CLAUDE_CODE_MODEL_CAPABILITIES"); strings.TrimSpace(envCaps) != "" {
		parseClaudeCapEnvValue(envCaps, store)
	}
	return store
}

func buildClaudeModelSchema(
	entry *claudeDiscoveredEntry,
	known *core.ModelCapabilitySchema,
	ov *claudeCapOverride,
) core.ModelCapabilitySchema {
	var schema core.ModelCapabilitySchema
	if known != nil {
		schema = core.CloneModelSchema(*known)
	} else {
		schema = core.ModelCapabilitySchema{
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
	schema.EffortLevels = core.CanonicalizeEffortLevels(schema.EffortLevels)
	return schema
}

func applyClaudeOverrideToSchema(schema *core.ModelCapabilitySchema, ov *claudeCapOverride) {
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
// `model[ctx]:effort` and `model:effort[ctx]` while rejecting bare aliases
// (such as "sonnet" or "auto") and leading '-' flag injections.
func parseClaudeModelSpec(raw string) (parsedClaudeSpec, bool) {
	sanitized, ok := core.SanitizeModelID(raw)
	if !ok {
		return parsedClaudeSpec{}, false
	}

	rest := sanitized
	effort := ""
	ctxSuffix := ""
	var ctxWin int64

	if prefix, canon, matched := core.SplitTrailingEffort(rest); matched {
		effort = canon
		rest = prefix
	}
	if prefix, suffix, parsedWin, matched := core.SplitTrailingContextSuffix(rest); matched {
		ctxSuffix = suffix
		ctxWin = parsedWin
		rest = prefix
	}
	if effort == "" && ctxSuffix != "" {
		if prefix, canon, matched := core.SplitTrailingEffort(rest); matched {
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
	raw, ok := core.ReadRegularFileLimited(path, core.MaxLocalConfigFileBytes)
	if !ok {
		return claudeSettingsFile{}
	}
	var parsed claudeSettingsFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return claudeSettingsFile{}
	}
	return parsed
}

// --- Capability Overrides (modelSettings, modelCapabilities, DSL) ---

type claudeCapOverride struct {
	displayName     *string
	routingGroup    *string
	contextWindow   *int64
	effortLevels    []string
	hasEffortLevels bool
	addedEfforts    map[string]struct{}
	removedEfforts  map[string]struct{}
	fast            *bool
	ultracode       *bool
	supportsVision  *bool
}

func (ov *claudeCapOverride) isEffortRemoved(level string) bool {
	if ov == nil || len(ov.removedEfforts) == 0 {
		return false
	}
	_, ok := ov.removedEfforts[strings.ToLower(strings.TrimSpace(level))]
	return ok
}

func (ov *claudeCapOverride) addEffortTier(level string) {
	canon, ok := core.IsCanonicalEffort(level)
	if !ok {
		return
	}
	delete(ov.removedEfforts, canon)
	if ov.hasEffortLevels {
		ov.effortLevels = core.CanonicalizeEffortLevels(append(ov.effortLevels, canon))
		return
	}
	if ov.addedEfforts == nil {
		ov.addedEfforts = make(map[string]struct{})
	}
	ov.addedEfforts[canon] = struct{}{}
}

func (ov *claudeCapOverride) removeEffortTier(level string) {
	canon, ok := core.IsCanonicalEffort(level)
	if !ok {
		return
	}
	delete(ov.addedEfforts, canon)
	if ov.hasEffortLevels {
		filtered := make([]string, 0, len(ov.effortLevels))
		for _, existing := range ov.effortLevels {
			if existing != canon {
				filtered = append(filtered, existing)
			}
		}
		ov.effortLevels = filtered
	}
	if ov.removedEfforts == nil {
		ov.removedEfforts = make(map[string]struct{})
	}
	ov.removedEfforts[canon] = struct{}{}
}

type claudeCapEntry struct {
	spec     parsedClaudeSpec
	override claudeCapOverride
}

type claudeCapStore struct {
	order   []string
	entries map[string]*claudeCapEntry
}

func newClaudeCapStore() *claudeCapStore {
	return &claudeCapStore{
		entries: make(map[string]*claudeCapEntry),
	}
}

func (s *claudeCapStore) merge(rawSpec string, ov claudeCapOverride) {
	spec, ok := parseClaudeModelSpec(rawSpec)
	if !ok {
		return
	}
	existing, exists := s.entries[spec.baseKey]
	if !exists {
		s.order = append(s.order, spec.baseKey)
		s.entries[spec.baseKey] = &claudeCapEntry{spec: spec, override: ov}
		return
	}
	if existing.spec.contextWindow == 0 && spec.contextWindow > 0 {
		existing.spec.contextWindow = spec.contextWindow
	}
	mergeClaudeCapOverride(&existing.override, ov)
}

func mergeClaudeCapOverride(dst *claudeCapOverride, src claudeCapOverride) {
	if src.displayName != nil {
		dst.displayName = src.displayName
	}
	if src.routingGroup != nil {
		dst.routingGroup = src.routingGroup
	}
	if src.contextWindow != nil {
		dst.contextWindow = src.contextWindow
	}
	if src.hasEffortLevels {
		dst.hasEffortLevels = true
		dst.effortLevels = append([]string{}, src.effortLevels...)
		dst.addedEfforts = nil
		dst.removedEfforts = nil
	}
	for level := range src.addedEfforts {
		dst.addEffortTier(level)
	}
	for level := range src.removedEfforts {
		dst.removeEffortTier(level)
	}
	if src.fast != nil {
		dst.fast = src.fast
	}
	if src.ultracode != nil {
		dst.ultracode = src.ultracode
	}
	if src.supportsVision != nil {
		dst.supportsVision = src.supportsVision
	}
}

type claudeCapJSONEntry struct {
	EffortLevels     json.RawMessage `json:"effort_levels"`
	EffortLevelsAlt  json.RawMessage `json:"effortLevels"`
	Efforts          json.RawMessage `json:"efforts"`
	Thinking         json.RawMessage `json:"thinking"`
	ContextWindow    json.RawMessage `json:"context_window"`
	ContextWindowAlt json.RawMessage `json:"contextWindow"`
	Context          json.RawMessage `json:"context"`
	Fast             json.RawMessage `json:"fast"`
	Ultracode        json.RawMessage `json:"ultracode"`
	UltracodeAlt     json.RawMessage `json:"ultraCode"`
	SupportsVision   json.RawMessage `json:"supports_vision"`
	SupportsVisionCC json.RawMessage `json:"supportsVision"`
	Vision           json.RawMessage `json:"vision"`
	Images           json.RawMessage `json:"images"`
	DisplayName      json.RawMessage `json:"display_name"`
	DisplayNameCC    json.RawMessage `json:"displayName"`
	Label            json.RawMessage `json:"label"`
	RoutingGroup     json.RawMessage `json:"routing_group"`
	RoutingGroupCC   json.RawMessage `json:"routingGroup"`
}

func parseClaudeCapMap(rawMap map[string]json.RawMessage, store *claudeCapStore) {
	if len(rawMap) == 0 {
		return
	}
	keys := make([]string, 0, len(rawMap))
	for k := range rawMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		ov, ok := parseClaudeCapJSONObject(rawMap[k])
		if !ok {
			continue
		}
		store.merge(k, ov)
	}
}

func parseClaudeCapJSONObject(raw json.RawMessage) (claudeCapOverride, bool) {
	if !core.IsJSONObject(raw) {
		return claudeCapOverride{}, false
	}
	var entry claudeCapJSONEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return claudeCapOverride{}, false
	}
	var ov claudeCapOverride
	if label := core.FirstStrictJSONString(entry.DisplayName, entry.DisplayNameCC, entry.Label); label != "" {
		ov.displayName = &label
	}
	if group := core.FirstStrictJSONString(entry.RoutingGroup, entry.RoutingGroupCC); group != "" {
		ov.routingGroup = &group
	}
	if ctxWin := core.ParseContextWindowRaw(entry.ContextWindow, entry.ContextWindowAlt, entry.Context); ctxWin > 0 {
		ov.contextWindow = &ctxWin
	}
	if levels, has := core.ParseEffortFieldRaw(entry.EffortLevels, entry.EffortLevelsAlt, entry.Efforts, entry.Thinking); has {
		ov.hasEffortLevels = true
		ov.effortLevels = levels
	}
	if v, ok := core.FirstStrictJSONBool(entry.Fast); ok {
		ov.fast = &v
	}
	if v, ok := core.FirstStrictJSONBool(entry.Ultracode, entry.UltracodeAlt); ok {
		ov.ultracode = &v
	}
	if v, ok := core.FirstStrictJSONBool(entry.SupportsVision, entry.SupportsVisionCC, entry.Vision, entry.Images); ok {
		ov.supportsVision = &v
	}
	return ov, true
}

func parseClaudeCapEnvValue(raw string, store *claudeCapStore) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return
	}
	if strings.HasPrefix(trimmed, "{") {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(trimmed), &obj); err == nil {
			parseClaudeCapMap(obj, store)
			return
		}
	}
	parseClaudeCapDSL(trimmed, store)
}

func parseClaudeCapDSL(raw string, store *claudeCapStore) {
	segments := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ';' || r == '\n'
	})
	for _, seg := range segments {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		modelSpec, attrsRaw, hasAttrs := strings.Cut(seg, "=")
		modelSpec = strings.TrimSpace(modelSpec)
		if modelSpec == "" {
			continue
		}
		var ov claudeCapOverride
		if hasAttrs {
			ov = parseClaudeCapDSLAttrs(attrsRaw)
		}
		store.merge(modelSpec, ov)
	}
}

func parseClaudeCapDSLAttrs(attrsRaw string) claudeCapOverride {
	var ov claudeCapOverride
	for _, tok := range strings.Split(attrsRaw, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		key, val, hasVal := splitDSLAttr(tok)
		applyClaudeCapDSLAttr(&ov, strings.ToLower(key), val, hasVal)
	}
	return ov
}

func splitDSLAttr(tok string) (key, val string, hasVal bool) {
	eqIdx := strings.IndexByte(tok, '=')
	colIdx := strings.IndexByte(tok, ':')
	idx := -1
	if eqIdx >= 0 && (colIdx < 0 || eqIdx < colIdx) {
		idx = eqIdx
	} else if colIdx >= 0 {
		idx = colIdx
	}
	if idx < 0 {
		return strings.TrimSpace(tok), "", false
	}
	return strings.TrimSpace(tok[:idx]), strings.TrimSpace(tok[idx+1:]), true
}

func applyClaudeCapDSLAttr(ov *claudeCapOverride, key, val string, hasVal bool) {
	if !hasVal {
		applyClaudeCapDSLBareFlag(ov, key)
		return
	}
	switch key {
	case "effort_levels", "efforts", "effort", "thinking":
		applyEffortDSLValue(ov, val)
	case "context_window", "context":
		if n, ok := core.ParseContextWindowString(val); ok && n > 0 {
			ov.contextWindow = &n
		}
	case "fast":
		if b, ok := core.ParseLooseBool(val); ok {
			ov.fast = &b
		}
	case "ultracode":
		if b, ok := core.ParseLooseBool(val); ok {
			ov.ultracode = &b
		}
	case "supports_vision", "vision", "images":
		if b, ok := core.ParseLooseBool(val); ok {
			ov.supportsVision = &b
		}
	case "display_name", "label":
		if val != "" {
			v := val
			ov.displayName = &v
		}
	case "routing_group", "group":
		if val != "" {
			v := val
			ov.routingGroup = &v
		}
	}
}

func applyClaudeCapDSLBareFlag(ov *claudeCapOverride, flag string) {
	neg, name := splitDSLBareNegation(flag)
	val := !neg
	switch name {
	case "fast":
		ov.fast = &val
	case "ultracode":
		ov.ultracode = &val
	case "supports_vision", "vision", "images":
		ov.supportsVision = &val
	case "thinking", "effort":
		applyBaseEffortFlag(ov, val)
	case "xhigh_effort":
		applyEffortTierFlag(ov, "xhigh", val)
	case "max_effort":
		applyEffortTierFlag(ov, "max", val)
	}
}

func splitDSLBareNegation(flag string) (neg bool, name string) {
	for _, prefix := range []string{"!", "no-", "no_", "-"} {
		if rest, ok := strings.CutPrefix(flag, prefix); ok && rest != "" {
			return true, rest
		}
	}
	return false, flag
}

func applyBaseEffortFlag(ov *claudeCapOverride, enabled bool) {
	if !enabled {
		ov.hasEffortLevels = true
		ov.effortLevels = []string{}
		ov.addedEfforts = nil
		ov.removedEfforts = nil
		return
	}
	ov.hasEffortLevels = true
	for _, base := range []string{"low", "medium", "high"} {
		delete(ov.removedEfforts, base)
		ov.effortLevels = append(ov.effortLevels, base)
	}
	for level := range ov.addedEfforts {
		ov.effortLevels = append(ov.effortLevels, level)
	}
	ov.addedEfforts = nil
	ov.effortLevels = core.CanonicalizeEffortLevels(ov.effortLevels)
}

func applyEffortTierFlag(ov *claudeCapOverride, tier string, enabled bool) {
	if enabled {
		ov.addEffortTier(tier)
		return
	}
	ov.removeEffortTier(tier)
}

func applyEffortDSLValue(ov *claudeCapOverride, val string) {
	if b, ok := core.ParseLooseBool(val); ok {
		ov.hasEffortLevels = true
		if b {
			ov.effortLevels = []string{"low", "medium", "high"}
		} else {
			ov.effortLevels = []string{}
		}
		return
	}
	parts := strings.FieldsFunc(val, func(r rune) bool {
		return r == '|' || r == '/' || r == '+' || unicode.IsSpace(r)
	})
	levels := core.CanonicalizeEffortLevels(parts)
	if len(levels) > 0 {
		ov.hasEffortLevels = true
		ov.effortLevels = levels
	}
}
