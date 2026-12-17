package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/permission"
)

// MinCodexVersion is the recommended minimum Codex CLI version.
const MinCodexVersion = "0.20.0"

// DefaultCodexCommands lists canonical Codex slash commands.
var DefaultCodexCommands = []SlashCommandSpec{
	{Name: "/compact", Description: "Compact active Codex thread context", Source: "provider"},
	{Name: "/diff", Description: "Inspect workspace git diff", Source: "provider"},
	{Name: "/review", Description: "Run Codex code review on changes", Source: "provider"},
	{Name: "/model", Description: "Switch Codex model", Source: "provider"},
}

// DefaultCodexModels lists default Codex models when live model/list is unavailable.
var DefaultCodexModels = []ModelCapabilitySchema{
	{
		ModelID:          "gpt-5.4",
		DisplayName:      "GPT-5.4",
		RoutingGroup:     strPtr("Codex"),
		ContextWindow:    400_000,
		Available:        true,
		EffortLevels:     []string{"low", "medium", "high", "xhigh"},
		Fast:             true,
		Ultracode:        false,
		SupportsVision:   true,
		PricingPerMTok:   map[string]float64{"input": 2.5, "output": 10.0, "cache_read": 0.25},
		ProviderCommands: DefaultCodexCommands,
	},
	{
		ModelID:          "gpt-5.3-codex",
		DisplayName:      "GPT-5.3 Codex",
		RoutingGroup:     strPtr("Codex"),
		ContextWindow:    272_000,
		Available:        true,
		EffortLevels:     []string{"low", "medium", "high", "xhigh"},
		Fast:             true,
		Ultracode:        false,
		SupportsVision:   true,
		PricingPerMTok:   map[string]float64{"input": 1.5, "output": 6.0, "cache_read": 0.15},
		ProviderCommands: DefaultCodexCommands,
	},
}

// CodexApprovalPolicy maps unified Ello permission modes to Codex app-server
// approvalPolicy and sandbox values.
func CodexApprovalPolicy(mode permission.Mode) (approvalPolicy, sandbox string) {
	switch mode {
	case permission.ModeAsk:
		return "untrusted", "workspace-write"
	case permission.ModeAcceptEdits:
		return "on-request", "workspace-write"
	case permission.ModeSmartAuto:
		return "on-failure", "workspace-write"
	case permission.ModeFullAccess:
		return "never", "danger-full-access"
	default:
		return "on-request", "workspace-write"
	}
}

type codexClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type codexInitializeParams struct {
	ClientInfo codexClientInfo `json:"clientInfo"`
}

type codexEmptyParams struct{}

type codexModelListParams struct {
	Cursor string `json:"cursor,omitempty"`
}

type codexModelListResult struct {
	Data          []json.RawMessage `json:"data"`
	Models        []json.RawMessage `json:"models"`
	NextCursor    json.RawMessage   `json:"nextCursor"`
	NextCursorSnk json.RawMessage   `json:"next_cursor"`
}

type codexTextInput struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type codexThreadResumeParams struct {
	ThreadID       string `json:"threadId"`
	CWD            string `json:"cwd"`
	ApprovalPolicy string `json:"approvalPolicy"`
	Sandbox        string `json:"sandbox"`
}

type codexThreadStartParams struct {
	CWD                   string `json:"cwd"`
	ApprovalPolicy        string `json:"approvalPolicy"`
	Sandbox               string `json:"sandbox"`
	Model                 string `json:"model,omitempty"`
	DeveloperInstructions string `json:"developerInstructions,omitempty"`
}

type codexTurnStartParams struct {
	ThreadID string           `json:"threadId"`
	Input    []codexTextInput `json:"input"`
	Model    string           `json:"model,omitempty"`
	Effort   string           `json:"effort,omitempty"`
}

type codexTurnSteerParams struct {
	ThreadID string           `json:"threadId"`
	TurnID   string           `json:"turnId"`
	Input    []codexTextInput `json:"input"`
}

type codexTurnInterruptParams struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
}

type codexNestedID struct {
	ID json.RawMessage `json:"id"`
}

type codexTurnStartResult struct {
	TurnID json.RawMessage `json:"turnId"`
	Turn   json.RawMessage `json:"turn"`
}

type codexThreadResult struct {
	ThreadID json.RawMessage `json:"threadId"`
	ID       json.RawMessage `json:"id"`
	Thread   json.RawMessage `json:"thread"`
}

func extractCodexThreadID(raw json.RawMessage) string {
	if !isJSONObject(raw) {
		return ""
	}
	var res codexThreadResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return ""
	}
	t1, _ := extractStrictJSONString(res.ThreadID)
	t2 := extractNestedJSONID(res.Thread)
	t3, _ := extractStrictJSONString(res.ID)
	return firstNonEmpty(t1, t2, t3)
}

func extractCodexTurnID(raw json.RawMessage) string {
	if !isJSONObject(raw) {
		return ""
	}
	var res codexTurnStartResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return ""
	}
	t1, _ := extractStrictJSONString(res.TurnID)
	t2 := extractNestedJSONID(res.Turn)
	return firstNonEmpty(t1, t2)
}

func extractNestedJSONID(raw json.RawMessage) string {
	if !isJSONObject(raw) {
		return ""
	}
	var nested codexNestedID
	if err := json.Unmarshal(raw, &nested); err != nil {
		return ""
	}
	id, _ := extractStrictJSONString(nested.ID)
	return id
}

const maxCodexModelListPages = 5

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

// fetchCodexModelListPages queries `codex app-server`'s paginated `model/list`
// RPC up to maxCodexModelListPages pages, stopping on cursor cycles, RPC errors,
// or when maxDiscoveredModels is reached.
func fetchCodexModelListPages(ctx context.Context, rpc *JSONRPCClient) []codexModelRecord {
	var records []codexModelRecord
	cursor := ""
	for range maxCodexModelListPages {
		rawRes, err := rpc.Call(ctx, "model/list", codexModelListParams{Cursor: cursor})
		if err != nil || !isJSONObject(rawRes) {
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
				if len(records) >= maxDiscoveredModels {
					return records
				}
			}
		}
		nextCursor := firstStrictJSONString(pageRes.NextCursor, pageRes.NextCursorSnk)
		if nextCursor == "" || nextCursor == cursor {
			break
		}
		cursor = nextCursor
	}
	return records
}

// loadCodexCatalogFile reads a bounded local model catalog JSON file accepting
// either a top-level array or an object with a `models` / `data` array.
func loadCodexCatalogFile(path string) []codexModelRecord {
	raw, ok := readRegularFileLimited(path, maxLocalConfigFileBytes)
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
			if len(out) >= maxDiscoveredModels {
				break
			}
		}
	}
	return out
}

// parseCodexModelRecord decodes one RPC or catalog model entry into a
// sanitized codexModelRecord, rejecting malformed entries or unsafe model IDs.
func parseCodexModelRecord(raw json.RawMessage) (codexModelRecord, bool) {
	if !isJSONObject(raw) {
		return codexModelRecord{}, false
	}
	var entry codexRawModelEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return codexModelRecord{}, false
	}
	rawID := firstStrictJSONString(entry.ID, entry.Model, entry.Slug)
	id, ok := sanitizeModelID(rawID)
	if !ok {
		return codexModelRecord{}, false
	}
	rec := codexModelRecord{
		id:            id,
		key:           strings.ToLower(id),
		displayName:   firstStrictJSONString(entry.DisplayName, entry.DisplayNameSnake, entry.Name),
		contextWindow: parseContextWindowRaw(entry.ContextWindow, entry.ContextWindowSnake, entry.Context),
	}
	if levels, has := parseEffortFieldRaw(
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
	if h, ok := firstStrictJSONBool(entry.Hidden); ok {
		rec.hidden = h
	}
	if d, ok := firstStrictJSONBool(entry.IsDefault, entry.IsDefaultSnake); ok {
		rec.isDefault = d
	}
	return rec, true
}

func parseCodexVision(entry codexRawModelEntry) (bool, bool) {
	if v, ok := firstStrictJSONBool(entry.SupportsVision, entry.SupportsVisionSnake, entry.Images); ok {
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
			if s, ok := extractStrictJSONString(m); ok {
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
