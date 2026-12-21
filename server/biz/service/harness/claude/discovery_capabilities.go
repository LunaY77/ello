package claude

import (
	"encoding/json"
	"sort"
	"strings"
	"unicode"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
)

// Capability overrides decoded from modelSettings, modelCapabilities, and the
// CLAUDE_CODE_MODEL_CAPABILITIES JSON/DSL environment variable.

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
