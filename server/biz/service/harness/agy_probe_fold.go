package harness

import (
	"slices"
	"strings"
)

// agyEffortRank defines canonical ascending ordering for folded ACP effort
// suffixes so UI selectors display effort tiers deterministically regardless
// of the order returned by `agy acp`.
var agyEffortRank = map[string]int{
	"none":    0,
	"minimal": 1,
	"low":     2,
	"medium":  3,
	"high":    4,
	"xhigh":   5,
	"max":     6,
}

// agyDisplayEffortSuffixes lists parenthesized trailing effort descriptors
// stripped from variant display names (e.g. "Gemini 4 Neon (High)" ->
// "Gemini 4 Neon") while preserving non-effort qualifiers such as "(Neon)".
var agyDisplayEffortSuffixes = map[string]struct{}{
	"none":     {},
	"minimal":  {},
	"low":      {},
	"medium":   {},
	"high":     {},
	"xhigh":    {},
	"max":      {},
	"extra":    {},
	"thinking": {},
}

type agyFoldEntry struct {
	id          string
	displayName string
	efforts     map[string]struct{}
}

// FoldAgyACPDiscovery folds ACP `session/new` availableModels variants and
// configOptions model families into canonical UI-ready ModelCapabilitySchema
// entries with deterministically ordered effort levels and routing groups.
func FoldAgyACPDiscovery(availableModels []ACPAvailableModel, configOptions []ACPConfigOption) []ModelCapabilitySchema {
	order, families, declaredSet := collectDeclaredAgyFamilies(configOptions, len(availableModels))
	order = mergeAgyAvailableModels(order, families, declaredSet, availableModels)

	out := make([]ModelCapabilitySchema, 0, len(order))
	for _, famID := range order {
		entry := families[famID]
		lowerID := strings.ToLower(entry.id)
		out = append(out, ModelCapabilitySchema{
			ModelID:          entry.id,
			DisplayName:      entry.displayName,
			RoutingGroup:     strPtr(deriveAgyRoutingGroup(entry.id, entry.displayName)),
			ContextWindow:    agyDefaultContextWindow,
			Available:        true,
			EffortLevels:     sortAgyEfforts(entry.efforts),
			Fast:             isAgyFastModel(lowerID),
			Ultracode:        isAgyUltracodeModel(lowerID),
			SupportsVision:   true,
			ProviderCommands: slices.Clone(DefaultAgyCommands),
		})
	}
	return out
}

// collectDeclaredAgyFamilies extracts the authoritative model-family list from
// the ACP `model` configOption, preserving server order and recording exact
// declared IDs so variant splitting never strips suffixes from standalone
// family identifiers.
func collectDeclaredAgyFamilies(
	configOptions []ACPConfigOption,
	hintCap int,
) ([]string, map[string]*agyFoldEntry, map[string]struct{}) {
	order := make([]string, 0, hintCap)
	families := make(map[string]*agyFoldEntry, hintCap)
	declaredSet := make(map[string]struct{})
	modelOpt, ok := findACPConfigOption(configOptions, "model")
	if !ok {
		return order, families, declaredSet
	}
	for _, ch := range modelOpt.FlatChoices() {
		famID := strings.TrimSpace(ch.Value)
		if famID == "" {
			continue
		}
		declaredSet[famID] = struct{}{}
		if _, exists := families[famID]; exists {
			continue
		}
		name := cleanAgyDisplayName(ch.Name)
		if name == "" {
			name = famID
		}
		families[famID] = &agyFoldEntry{id: famID, displayName: name, efforts: make(map[string]struct{})}
		order = append(order, famID)
	}
	return order, families, declaredSet
}

// mergeAgyAvailableModels folds flat availableModels entries into their parent
// families, collecting discovered effort suffixes and appending any unlisted
// families after configOptions entries in first-seen order.
func mergeAgyAvailableModels(
	order []string,
	families map[string]*agyFoldEntry,
	declaredSet map[string]struct{},
	availableModels []ACPAvailableModel,
) []string {
	for _, am := range availableModels {
		rawID := am.EffectiveID()
		if rawID == "" {
			continue
		}
		baseID, effort := splitAgyModelVariant(rawID, declaredSet)
		entry, exists := families[baseID]
		if !exists {
			name := cleanAgyDisplayName(am.EffectiveName())
			if name == "" {
				name = baseID
			}
			entry = &agyFoldEntry{id: baseID, displayName: name, efforts: make(map[string]struct{})}
			families[baseID] = entry
			order = append(order, baseID)
		} else if entry.displayName == "" || entry.displayName == entry.id {
			if cleaned := cleanAgyDisplayName(am.EffectiveName()); cleaned != "" {
				entry.displayName = cleaned
			}
		}
		if effort != "" {
			entry.efforts[effort] = struct{}{}
		}
	}
	return order
}

// splitAgyModelVariant splits trailing `-<effort>` or `:<effort>` variant
// suffixes (e.g. `gemini-4-neon-high` or `gemini-4-flash:low`) into
// `(baseFamilyID, effort)`. Exact matches in declaredSet are never split so
// standalone family IDs remain intact.
func splitAgyModelVariant(rawID string, declaredSet map[string]struct{}) (string, string) {
	if _, exact := declaredSet[rawID]; exact {
		return rawID, ""
	}
	idx := strings.LastIndexAny(rawID, "-:")
	if idx <= 0 || idx >= len(rawID)-1 {
		return rawID, ""
	}
	suffix := strings.ToLower(strings.TrimSpace(rawID[idx+1:]))
	if _, ok := agyEffortRank[suffix]; !ok {
		return rawID, ""
	}
	return strings.TrimSpace(rawID[:idx]), suffix
}

// cleanAgyDisplayName strips a trailing parenthesized effort label (such as
// "(High)" or "(Thinking)") while keeping non-effort qualifiers like "(Neon)".
func cleanAgyDisplayName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !strings.HasSuffix(trimmed, ")") {
		return trimmed
	}
	openIdx := strings.LastIndexByte(trimmed, '(')
	if openIdx <= 0 {
		return trimmed
	}
	inner := strings.ToLower(strings.TrimSpace(trimmed[openIdx+1 : len(trimmed)-1]))
	if _, isEffortTag := agyDisplayEffortSuffixes[inner]; !isEffortTag {
		return trimmed
	}
	return strings.TrimSpace(trimmed[:openIdx])
}

// sortAgyEfforts returns the collected effort set sorted by agyEffortRank.
func sortAgyEfforts(set map[string]struct{}) []string {
	if len(set) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(set))
	for level := range set {
		out = append(out, level)
	}
	slices.SortFunc(out, func(a, b string) int {
		ra, rb := agyEffortRank[a], agyEffortRank[b]
		if ra != rb {
			return ra - rb
		}
		return strings.Compare(a, b)
	})
	return out
}

func isAgyFastModel(lowerID string) bool {
	return strings.Contains(lowerID, "flash") ||
		strings.Contains(lowerID, "fast") ||
		strings.Contains(lowerID, "haiku")
}

func isAgyUltracodeModel(lowerID string) bool {
	return strings.Contains(lowerID, "ultracode") ||
		strings.Contains(lowerID, "opus") ||
		strings.Contains(lowerID, "orchestrator")
}
