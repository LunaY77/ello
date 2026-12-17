package harness

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode"

	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// MinClaudeVersion is the recommended minimum Claude Code CLI version.
const MinClaudeVersion = "1.0.0"

var claudeEfforts = map[string]struct{}{
	"low": {}, "medium": {}, "high": {}, "xhigh": {}, "max": {},
}

// DefaultClaudeCommands lists the canonical slash commands exposed by Claude Code.
var DefaultClaudeCommands = []SlashCommandSpec{
	{Name: "/compact", Description: "Compress Claude Code session context", Source: "provider"},
	{Name: "/clear", Description: "Clear current context and start fresh", Source: "provider"},
	{Name: "/cost", Description: "Show session token and estimated cost", Source: "provider"},
	{Name: "/review", Description: "Review current workspace changes", Source: "provider"},
	{Name: "/init", Description: "Initialize project CLAUDE.md instructions", Source: "provider"},
	{Name: "/mcp", Description: "Inspect mounted MCP servers and tools", Source: "provider"},
	{Name: "/permissions", Description: "Inspect active Claude Code permission mode", Source: "provider"},
}

// DefaultClaudeModels lists the default Claude model schemas when local settings are absent.
var DefaultClaudeModels = []ModelCapabilitySchema{
	{
		ModelID:          "claude-opus-4-6",
		DisplayName:      "Claude Opus 4.6",
		RoutingGroup:     strPtr("Opus"),
		ContextWindow:    1_000_000,
		Available:        true,
		EffortLevels:     []string{"low", "medium", "high", "xhigh", "max"},
		Fast:             true,
		Ultracode:        true,
		SupportsVision:   true,
		PricingPerMTok:   map[string]float64{"input": 15.0, "output": 75.0, "cache_read": 1.5, "cache_write": 18.75},
		ProviderCommands: DefaultClaudeCommands,
	},
	{
		ModelID:          "claude-sonnet-4-6",
		DisplayName:      "Claude Sonnet 4.6",
		RoutingGroup:     strPtr("Sonnet"),
		ContextWindow:    1_000_000,
		Available:        true,
		EffortLevels:     []string{"low", "medium", "high", "xhigh"},
		Fast:             true,
		Ultracode:        false,
		SupportsVision:   true,
		PricingPerMTok:   map[string]float64{"input": 3.0, "output": 15.0, "cache_read": 0.3, "cache_write": 3.75},
		ProviderCommands: DefaultClaudeCommands,
	},
}

// ClaudePermissionFlags maps unified 4-level permission modes to Claude CLI flags.
func ClaudePermissionFlags(mode permission.Mode) []string {
	switch mode {
	case permission.ModeAsk:
		return []string{"--permission-mode", "manual", "--permission-prompts", "host", "--permission-prompt-tool", "stdio"}
	case permission.ModeAcceptEdits:
		return []string{"--permission-mode", "acceptEdits", "--permission-prompts", "host", "--permission-prompt-tool", "stdio"}
	case permission.ModeSmartAuto:
		return []string{"--permission-mode", "auto", "--permission-prompts", "host", "--permission-prompt-tool", "stdio"}
	case permission.ModeFullAccess:
		return []string{"--permission-mode", "bypassPermissions"}
	default:
		return []string{"--permission-mode", "acceptEdits", "--permission-prompts", "host", "--permission-prompt-tool", "stdio"}
	}
}

// ClaudeControlRequest represents an interactive permission prompt emitted by Claude CLI.
type ClaudeControlRequest struct {
	RequestID    string
	ToolName     string
	Arguments    permission.ToolInput
	RawArguments json.RawMessage
}

type claudeControlFrame struct {
	Type      json.RawMessage `json:"type"`
	RequestID json.RawMessage `json:"request_id"`
	ToolName  json.RawMessage `json:"tool_name"`
	Name      json.RawMessage `json:"name"`
	Input     json.RawMessage `json:"input"`
	Arguments json.RawMessage `json:"arguments"`
	Request   json.RawMessage `json:"request"`
}

type claudeControlInner struct {
	Subtype  json.RawMessage `json:"subtype"`
	ToolName json.RawMessage `json:"tool_name"`
	Name     json.RawMessage `json:"name"`
	Input    json.RawMessage `json:"input"`
}

// ExtractClaudeControlRequest extracts an interactive tool approval request frame
// from raw NDJSON bytes while rejecting JSON null smuggling.
func ExtractClaudeControlRequest(raw json.RawMessage) *ClaudeControlRequest {
	if !isJSONObject(raw) {
		return nil
	}
	var frame claudeControlFrame
	if err := json.Unmarshal(raw, &frame); err != nil {
		return nil
	}
	fType, ok := extractStrictJSONString(frame.Type)
	if !ok {
		return nil
	}
	switch fType {
	case "control_request":
		reqID, _ := extractStrictJSONString(frame.RequestID)
		if reqID == "" || !isJSONObject(frame.Request) {
			return nil
		}
		var inner claudeControlInner
		if err := json.Unmarshal(frame.Request, &inner); err != nil {
			return nil
		}
		subtype, _ := extractStrictJSONString(inner.Subtype)
		if subtype != "can_use_tool" && subtype != "permission_request" && subtype != "tool_approval" {
			return nil
		}
		t1, _ := extractStrictJSONString(inner.ToolName)
		t2, _ := extractStrictJSONString(inner.Name)
		toolName := firstNonEmpty(t1, t2, "unknown")
		rawArgs := normalizeJSONObjectRaw(inner.Input)
		return &ClaudeControlRequest{
			RequestID:    reqID,
			ToolName:     toolName,
			Arguments:    permission.ToolInputFromJSON(rawArgs),
			RawArguments: rawArgs,
		}
	case "permission_request":
		reqID, _ := extractStrictJSONString(frame.RequestID)
		if reqID == "" {
			return nil
		}
		t1, _ := extractStrictJSONString(frame.ToolName)
		t2, _ := extractStrictJSONString(frame.Name)
		toolName := firstNonEmpty(t1, t2, "unknown")
		rawArgs := frame.Input
		if !isJSONObject(rawArgs) {
			rawArgs = frame.Arguments
		}
		rawArgs = normalizeJSONObjectRaw(rawArgs)
		return &ClaudeControlRequest{
			RequestID:    reqID,
			ToolName:     toolName,
			Arguments:    permission.ToolInputFromJSON(rawArgs),
			RawArguments: rawArgs,
		}
	default:
		return nil
	}
}

// ClassifyClaudeErrorText maps Claude CLI error messages to canonical errno codes.
func ClassifyClaudeErrorText(text string) *errno.ErrNo {
	lower := strings.ToLower(text)
	authMarkers := []string{"401", "unauthorized", "authentication required", "not logged in", "please run /login", "claude login"}
	for _, m := range authMarkers {
		if strings.Contains(lower, m) {
			e := errno.HarnessAuthRequired.WithMessage("Claude Code authentication required; run 'claude auth login' in terminal.")
			return &e
		}
	}
	quotaMarkers := []string{"429", "rate limit", "overloaded", "quota exceeded"}
	for _, m := range quotaMarkers {
		if strings.Contains(lower, m) {
			e := errno.HarnessQuotaExceeded.WithMessage("Claude Code rate limit or quota exceeded.")
			return &e
		}
	}
	return nil
}

const (
	maxDiscoveredModels = 512
	maxModelIDBytes     = 256
)

var canonicalEffortOrder = []string{
	"none",
	"minimal",
	"low",
	"medium",
	"high",
	"xhigh",
	"max",
}

var canonicalEffortRank = map[string]int{
	"none":    0,
	"minimal": 1,
	"low":     2,
	"medium":  3,
	"high":    4,
	"xhigh":   5,
	"max":     6,
}

func parseContextWindowRaw(raws ...json.RawMessage) int64 {
	for _, raw := range raws {
		if n := parsePositiveJSONInt64(raw); n > 0 {
			return n
		}
		if s, ok := extractStrictJSONString(raw); ok {
			if n, valid := parseContextWindowString(s); valid && n > 0 {
				return n
			}
		}
	}
	return 0
}

// parseContextWindowString parses integer or shorthand ("200k", "1m") token
// context window sizes, returning false for non-positive or malformed inputs.
func parseContextWindowString(raw string) (int64, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return 0, false
	}
	var mult int64 = 1
	switch {
	case strings.HasSuffix(s, "m"):
		mult = 1_000_000
		s = strings.TrimSuffix(s, "m")
	case strings.HasSuffix(s, "k"):
		mult = 1_000
		s = strings.TrimSuffix(s, "k")
	}
	if s == "" {
		return 0, false
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		return n * mult, true
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && f > 0 && mult > 1 {
		n := int64(f * float64(mult))
		if n > 0 {
			return n, true
		}
	}
	return 0, false
}

func isCanonicalEffort(raw string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if _, ok := canonicalEffortRank[lower]; ok {
		return lower, true
	}
	return "", false
}

// canonicalizeEffortLevels deduplicates effort levels and orders them in the
// canonical low-to-high progression defined by canonicalEffortOrder.
func canonicalizeEffortLevels(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		if canon, ok := isCanonicalEffort(item); ok {
			seen[canon] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for _, level := range canonicalEffortOrder {
		if _, ok := seen[level]; ok {
			out = append(out, level)
		}
	}
	return out
}

// sanitizeModelID trims raw and rejects empty values, IDs longer than
// maxModelIDBytes, leading '-' (CLI flag injection guard), control characters,
// and embedded whitespace.
func sanitizeModelID(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxModelIDBytes || strings.HasPrefix(trimmed, "-") {
		return "", false
	}
	for _, r := range trimmed {
		if r == 0 || r < 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return "", false
		}
	}
	return trimmed, true
}

func firstStrictJSONString(raws ...json.RawMessage) string {
	for _, raw := range raws {
		if s, ok := extractStrictJSONString(raw); ok {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func firstStrictJSONBool(raws ...json.RawMessage) (bool, bool) {
	for _, raw := range raws {
		if b, ok := parseStrictJSONBool(raw); ok {
			return b, true
		}
	}
	return false, false
}

func parseLooseBool(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	default:
		return false, false
	}
}
