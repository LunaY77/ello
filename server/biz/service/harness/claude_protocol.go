package harness

import (
	"encoding/json"
	"io"
	"os"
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
	"ultra",
}

var canonicalEffortRank = map[string]int{
	"none":    0,
	"minimal": 1,
	"low":     2,
	"medium":  3,
	"high":    4,
	"xhigh":   5,
	"max":     6,
	"ultra":   7,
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

// fileStatFingerprint captures lightweight metadata for a local config file so
// adapters can detect on-disk modifications via os.Stat without reading bytes.
type fileStatFingerprint struct {
	path        string
	exists      bool
	size        int64
	modTimeNano int64
}

func statFileFingerprint(path string) fileStatFingerprint {
	clean := strings.TrimSpace(path)
	if clean == "" || strings.ContainsRune(clean, '\x00') {
		return fileStatFingerprint{}
	}
	info, err := os.Stat(clean)
	if err != nil {
		return fileStatFingerprint{path: clean}
	}
	return fileStatFingerprint{
		path:        clean,
		exists:      true,
		size:        info.Size(),
		modTimeNano: info.ModTime().UnixNano(),
	}
}

func splitTrailingEffort(s string) (prefix, effort string, ok bool) {
	colonIdx := strings.LastIndexByte(s, ':')
	if colonIdx <= 0 {
		return s, "", false
	}
	if canon, valid := isCanonicalEffort(s[colonIdx+1:]); valid {
		return s[:colonIdx], canon, true
	}
	return s, "", false
}

func splitTrailingContextSuffix(s string) (prefix, suffix string, ctxWin int64, ok bool) {
	if !strings.HasSuffix(s, "]") {
		return s, "", 0, false
	}
	openIdx := strings.LastIndexByte(s, '[')
	if openIdx <= 0 {
		return s, "", 0, false
	}
	inner := s[openIdx+1 : len(s)-1]
	parsedWin, valid := parseContextWindowString(inner)
	if !valid || parsedWin <= 0 {
		return s, "", 0, false
	}
	return s[:openIdx], s[openIdx:], parsedWin, true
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
