package harness

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// ACPNotification represents one inbound `session/update` or ACP notification frame.
type ACPNotification struct {
	Method string
	Params json.RawMessage
}

// ACPNotificationHandler receives routed ACP notifications for one sessionId.
type ACPNotificationHandler func(n ACPNotification)

// ACPUsageData captures strongly-typed token usage returned by `session/prompt`.
type ACPUsageData struct {
	InputTokens          json.RawMessage `json:"inputTokens"`
	InputTokensSnake     json.RawMessage `json:"input_tokens"`
	OutputTokens         json.RawMessage `json:"outputTokens"`
	OutputTokensSnake    json.RawMessage `json:"output_tokens"`
	CacheReadTokens      json.RawMessage `json:"cacheReadTokens"`
	CacheReadTokensSnake json.RawMessage `json:"cache_read_tokens"`
}

// ACPPromptResult carries the strongly-typed result of an ACP `session/prompt` turn.
type ACPPromptResult struct {
	Text  string
	Usage *ACPUsageData
}

// ACPUpdate is the parsed representation of one ACP `session/update` notification.
type ACPUpdate struct {
	Kind      string
	Text      string
	ToolID    string
	ToolName  string
	Status    string
	RawInput  json.RawMessage
	RawOutput json.RawMessage
}

// ACPAvailableModel represents one model variant returned by ACP `session/new`.
type ACPAvailableModel struct {
	ModelID     string `json:"modelId"`
	ModelIDAlt  string `json:"model_id,omitempty"`
	ID          string `json:"id,omitempty"`
	Name        string `json:"name,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
	Description string `json:"description,omitempty"`
}

// EffectiveID returns the canonical non-empty model identifier.
func (m ACPAvailableModel) EffectiveID() string {
	return firstNonEmpty(
		strings.TrimSpace(m.ModelID),
		strings.TrimSpace(m.ModelIDAlt),
		strings.TrimSpace(m.ID),
	)
}

// EffectiveName returns the preferred human-readable model label.
func (m ACPAvailableModel) EffectiveName() string {
	return firstNonEmpty(
		strings.TrimSpace(m.Name),
		strings.TrimSpace(m.DisplayName),
	)
}

// ACPConfigOptionChoice represents one selectable choice (or nested group) in
// an ACP session config option.
type ACPConfigOptionChoice struct {
	Value       string                  `json:"value"`
	Name        string                  `json:"name,omitempty"`
	Description string                  `json:"description,omitempty"`
	Group       string                  `json:"group,omitempty"`
	Options     []ACPConfigOptionChoice `json:"options,omitempty"`
}

// ACPConfigOption represents one strongly-typed ACP session config option
// (such as `model` or `thought_level`).
type ACPConfigOption struct {
	ID           string                  `json:"id"`
	Name         string                  `json:"name,omitempty"`
	Category     string                  `json:"category,omitempty"`
	Type         string                  `json:"type,omitempty"`
	CurrentValue string                  `json:"currentValue,omitempty"`
	Options      []ACPConfigOptionChoice `json:"options,omitempty"`
}

// FlatChoices flattens top-level and grouped option choices in declaration order.
func (o ACPConfigOption) FlatChoices() []ACPConfigOptionChoice {
	out := make([]ACPConfigOptionChoice, 0, len(o.Options))
	for _, ch := range o.Options {
		if len(ch.Options) > 0 {
			for _, nested := range ch.Options {
				if strings.TrimSpace(nested.Value) != "" {
					out = append(out, nested)
				}
			}
			continue
		}
		if strings.TrimSpace(ch.Value) != "" {
			out = append(out, ch)
		}
	}
	return out
}

// ACPSessionResult holds the strongly-typed session metadata returned by ACP
// `session/new`, including available models and configurable session options.
type ACPSessionResult struct {
	SessionID       string
	AvailableModels []ACPAvailableModel
	CurrentModelID  string
	ConfigOptions   []ACPConfigOption
}

type acpFSCapabilities struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

type acpClientCapabilities struct {
	FS       acpFSCapabilities `json:"fs"`
	Terminal bool              `json:"terminal"`
}

type acpInitializeParams struct {
	ProtocolVersion    int                   `json:"protocolVersion"`
	ClientInfo         AgyClientInfo         `json:"clientInfo"`
	ClientCapabilities acpClientCapabilities `json:"clientCapabilities"`
}

type acpInitializeResult struct {
	ProtocolVersion      json.RawMessage `json:"protocolVersion"`
	ProtocolVersionSnake json.RawMessage `json:"protocol_version"`
}

type acpNewSessionParams struct {
	CWD        string            `json:"cwd"`
	MCPServers []json.RawMessage `json:"mcpServers"`
	Model      string            `json:"model,omitempty"`
}

type acpLoadSessionParams struct {
	SessionID  string            `json:"sessionId"`
	CWD        string            `json:"cwd"`
	MCPServers []json.RawMessage `json:"mcpServers"`
}

type acpPromptBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type acpPromptParams struct {
	SessionID string           `json:"sessionId"`
	Prompt    []acpPromptBlock `json:"prompt"`
}

type acpSessionIDParam struct {
	SessionID string `json:"sessionId"`
}

type acpSetConfigOptionParams struct {
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     string `json:"value"`
}

type acpSetModelParams struct {
	SessionID string `json:"sessionId"`
	ModelID   string `json:"modelId"`
}

type acpSessionModelsRaw struct {
	AvailableModels      []ACPAvailableModel `json:"availableModels"`
	AvailableModelsSnake []ACPAvailableModel `json:"available_models"`
	CurrentModelID       string              `json:"currentModelId"`
	CurrentModelIDSnake  string              `json:"current_model_id"`
}

type acpSessionResultRaw struct {
	SessionID          json.RawMessage   `json:"sessionId"`
	SessionIDSnake     json.RawMessage   `json:"session_id"`
	ID                 json.RawMessage   `json:"id"`
	Models             json.RawMessage   `json:"models"`
	ConfigOptions      []ACPConfigOption `json:"configOptions"`
	ConfigOptionsSnake []ACPConfigOption `json:"config_options"`
}

type acpConfigOptionsResultRaw struct {
	ConfigOptions      []ACPConfigOption `json:"configOptions"`
	ConfigOptionsSnake []ACPConfigOption `json:"config_options"`
}

type acpSessionIDResult struct {
	SessionID      json.RawMessage `json:"sessionId"`
	SessionIDSnake json.RawMessage `json:"session_id"`
	ID             json.RawMessage `json:"id"`
}

type acpPromptResultRaw struct {
	Text  json.RawMessage `json:"text"`
	Usage json.RawMessage `json:"usage"`
}

type acpUpdateEnvelope struct {
	Update        json.RawMessage `json:"update"`
	SessionUpdate json.RawMessage `json:"sessionUpdate"`
	Type          json.RawMessage `json:"type"`
	Text          json.RawMessage `json:"text"`
	Delta         json.RawMessage `json:"delta"`
	Content       json.RawMessage `json:"content"`
	ToolCallID    json.RawMessage `json:"toolCallId"`
	ID            json.RawMessage `json:"id"`
	Title         json.RawMessage `json:"title"`
	Kind          json.RawMessage `json:"kind"`
	Name          json.RawMessage `json:"name"`
	Status        json.RawMessage `json:"status"`
	RawInput      json.RawMessage `json:"rawInput"`
	RawOutput     json.RawMessage `json:"rawOutput"`
}

type acpContentText struct {
	Text json.RawMessage `json:"text"`
}

// ValidateInitializeResult strictly validates an ACP `initialize` response
// ensuring it is a JSON object with a positive integer protocolVersion.
func ValidateInitializeResult(raw json.RawMessage) (int, error) {
	if !isJSONObject(raw) {
		return 0, errno.HarnessProcessError.WithMessage("invalid ACP initialize result: expected JSON object")
	}
	var res acpInitializeResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return 0, errno.HarnessProcessError.WithMessage("invalid ACP initialize result: malformed JSON object")
	}
	pv := parseStrictACPProtocolVersion(res.ProtocolVersion, res.ProtocolVersionSnake)
	if pv < agyACPProtocolVersion {
		return 0, errno.HarnessProcessError.WithMessage("invalid ACP initialize result: unsupported protocolVersion")
	}
	return pv, nil
}

func parseStrictACPProtocolVersion(candidates ...json.RawMessage) int {
	for _, raw := range candidates {
		if f, ok := parseStrictJSONNumber(raw); ok && f >= 1 && math.Trunc(f) == f {
			return int(f)
		}
	}
	return 0
}

func decodeACPPromptResult(raw json.RawMessage) ACPPromptResult {
	if !isJSONObject(raw) {
		return ACPPromptResult{}
	}
	var parsed acpPromptResultRaw
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return ACPPromptResult{}
	}
	out := ACPPromptResult{}
	out.Text, _ = extractStrictJSONString(parsed.Text)
	if isJSONObject(parsed.Usage) {
		var u ACPUsageData
		if err := json.Unmarshal(parsed.Usage, &u); err == nil {
			out.Usage = &u
		}
	}
	return out
}

func extractACPSessionID(raw json.RawMessage) string {
	if !isJSONObject(raw) {
		return ""
	}
	var res acpSessionIDResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return ""
	}
	s1, _ := extractStrictJSONString(res.SessionID)
	s2, _ := extractStrictJSONString(res.SessionIDSnake)
	s3, _ := extractStrictJSONString(res.ID)
	return firstNonEmpty(s1, s2, s3)
}

func decodeACPSessionResult(raw json.RawMessage) ACPSessionResult {
	if !isJSONObject(raw) {
		return ACPSessionResult{}
	}
	var parsed acpSessionResultRaw
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return ACPSessionResult{}
	}
	s1, _ := extractStrictJSONString(parsed.SessionID)
	s2, _ := extractStrictJSONString(parsed.SessionIDSnake)
	s3, _ := extractStrictJSONString(parsed.ID)
	out := ACPSessionResult{
		SessionID: firstNonEmpty(s1, s2, s3),
	}
	if len(parsed.ConfigOptions) > 0 {
		out.ConfigOptions = parsed.ConfigOptions
	} else if len(parsed.ConfigOptionsSnake) > 0 {
		out.ConfigOptions = parsed.ConfigOptionsSnake
	}
	if isJSONObject(parsed.Models) {
		var modelsRaw acpSessionModelsRaw
		if err := json.Unmarshal(parsed.Models, &modelsRaw); err == nil {
			if len(modelsRaw.AvailableModels) > 0 {
				out.AvailableModels = modelsRaw.AvailableModels
			} else if len(modelsRaw.AvailableModelsSnake) > 0 {
				out.AvailableModels = modelsRaw.AvailableModelsSnake
			}
			out.CurrentModelID = firstNonEmpty(
				strings.TrimSpace(modelsRaw.CurrentModelID),
				strings.TrimSpace(modelsRaw.CurrentModelIDSnake),
			)
		}
	}
	return out
}

func decodeACPConfigOptions(raw json.RawMessage) []ACPConfigOption {
	if !isJSONObject(raw) {
		return nil
	}
	var parsed acpConfigOptionsResultRaw
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	if len(parsed.ConfigOptions) > 0 {
		return parsed.ConfigOptions
	}
	if len(parsed.ConfigOptionsSnake) > 0 {
		return parsed.ConfigOptionsSnake
	}
	return nil
}

// ComputeEnvHash returns a deterministic short hash of sorted sanitized env entries.
func ComputeEnvHash(env []string) string {
	sorted := make([]string, len(env))
	copy(sorted, env)
	slices.Sort(sorted)
	var h uint64 = 14695981039346656037
	const prime uint64 = 1099511628211
	for _, kv := range sorted {
		for i := 0; i < len(kv); i++ {
			h ^= uint64(kv[i])
			h *= prime
		}
		h ^= 0
		h *= prime
	}
	return fmt.Sprintf("%016x", h)
}

// ParseAgyACPUpdate maps an ACP `session/update` notification into a typed ACPUpdate.
func ParseAgyACPUpdate(params json.RawMessage) ACPUpdate {
	if !isJSONObject(params) {
		return ACPUpdate{}
	}
	var root acpUpdateEnvelope
	if err := json.Unmarshal(params, &root); err != nil {
		return ACPUpdate{}
	}
	update := root
	if isJSONObject(root.Update) {
		var nested acpUpdateEnvelope
		if err := json.Unmarshal(root.Update, &nested); err == nil {
			update = nested
		}
	}
	su, _ := extractStrictJSONString(update.SessionUpdate)
	ty, _ := extractStrictJSONString(update.Type)
	kind := strings.TrimSpace(firstNonEmpty(su, ty))
	out := ACPUpdate{Kind: kind}
	switch kind {
	case "agent_message_chunk", "text_delta", "agent_thought_chunk", "thinking_delta":
		out.Text = extractACPContentText(update)
	case "tool_call", "tool_call_update":
		tid, _ := extractStrictJSONString(update.ToolCallID)
		id, _ := extractStrictJSONString(update.ID)
		title, _ := extractStrictJSONString(update.Title)
		uKind, _ := extractStrictJSONString(update.Kind)
		name, _ := extractStrictJSONString(update.Name)
		status, _ := extractStrictJSONString(update.Status)
		out.ToolID = firstNonEmpty(tid, id, "tool")
		out.ToolName = firstNonEmpty(title, uKind, name, "tool")
		out.Status = strings.ToLower(strings.TrimSpace(status))
		out.RawInput = cloneRawJSON(update.RawInput)
		out.RawOutput = cloneRawJSON(update.RawOutput)
	}
	return out
}

func extractACPContentText(update acpUpdateEnvelope) string {
	if s, ok := extractStrictJSONString(update.Text); ok && s != "" {
		return s
	}
	if s, ok := extractStrictJSONString(update.Delta); ok && s != "" {
		return s
	}
	if isJSONObject(update.Content) {
		var content acpContentText
		if err := json.Unmarshal(update.Content, &content); err == nil {
			if s, ok := extractStrictJSONString(content.Text); ok {
				return s
			}
		}
	}
	return ""
}
