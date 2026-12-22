package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
)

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
