// Package permission implements Ello's 4-level (L0-L3) unified permission
// policy engine, POSIX/Windows Shell Token/AST security analyzer, and
// cross-platform realpath / symlink / NTFS ADS / Junction guardrails.
package permission

import (
	"bytes"
	"encoding/json"
	"sort"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// RiskLevel classifies operation impact from read-only (L0) to non-bypassable
// hard-blocked security boundaries (L3).
type RiskLevel string

// Canonical operation risk levels in ascending severity order.
const (
	RiskL0 RiskLevel = "L0"
	RiskL1 RiskLevel = "L1"
	RiskL2 RiskLevel = "L2"
	RiskL3 RiskLevel = "L3"
)

// Severity returns the comparable numeric severity (0..3) of r.
func (r RiskLevel) Severity() int {
	switch r {
	case RiskL0:
		return 0
	case RiskL1:
		return 1
	case RiskL2:
		return 2
	case RiskL3:
		return 3
	default:
		return 2
	}
}

// MaxRisk returns the highest severity RiskLevel from levels, or RiskL0 when empty.
func MaxRisk(levels ...RiskLevel) RiskLevel {
	if len(levels) == 0 {
		return RiskL0
	}
	best := levels[0]
	for _, lv := range levels[1:] {
		if lv.Severity() > best.Severity() {
			best = lv
		}
	}
	return best
}

// Action represents the final enforcement decision emitted by the permission engine.
type Action string

// Canonical permission decision actions.
const (
	ActionAllow         Action = "allow"
	ActionAsk           Action = "ask"
	ActionDeny          Action = "deny"
	ActionHardBlockedL3 Action = "HARD_BLOCKED_L3"
)

// Category classifies an action for evaluation against the 4-tier mode matrix.
type Category string

// Canonical action categories evaluated by the 4-tier permission matrix.
const (
	CategoryReadOnly                Category = "read_only"
	CategoryWorkspaceFileEdit       Category = "workspace_file_edit"
	CategoryShellCommand            Category = "shell_command"
	CategoryBrowserLocalhostWrite   Category = "browser_localhost_write"
	CategoryBrowserExternalWrite    Category = "browser_external_write"
	CategoryBrowserHandoff          Category = "browser_handoff"
	CategoryComputerBackgroundWrite Category = "computer_background_write"
	CategoryComputerForeground      Category = "computer_foreground"
	CategorySensitivePath           Category = "sensitive_path"
	CategoryOutOfRootAccess         Category = "out_of_root_access"
	CategoryHardBlocked             Category = "hard_blocked"
)

// Mode represents the configured bot or session permission mode.
type Mode string

// Canonical permission modes. ModeInherit is valid only for bot/session defaults
// and resolves down to one of the four concrete execution modes.
const (
	ModeInherit     Mode = "inherit"
	ModeAsk         Mode = "ask"
	ModeAcceptEdits Mode = "accept_edits"
	ModeSmartAuto   Mode = "smart_auto"
	ModeFullAccess  Mode = "full_access"
)

// RiskMetadata carries contextual metadata attached to a tool invocation for
// Browser, Computer, path containment, and harness capability checks.
type RiskMetadata struct {
	URLOrigin                string
	AppBundleID              string
	AppName                  string
	RequiresForeground       bool
	TargetPaths              []string
	HarnessSupportsSmartAuto *bool
	IsWriteAction            *bool
	HandoffReason            string
}

// SupportsSmartAuto reports whether the active harness supports smart_auto mode.
// It defaults to true when HarnessSupportsSmartAuto is nil.
func (m RiskMetadata) SupportsSmartAuto() bool {
	if m.HarnessSupportsSmartAuto == nil {
		return true
	}
	return *m.HarnessSupportsSmartAuto
}

// Policy defines host and session execution boundary security settings.
type Policy struct {
	DefaultMode             Mode
	ProjectDefaultMode      Mode
	AllowFullAccess         bool
	AllowedRoots            []string
	CWD                     string
	ElloHome                string
	DenyTools               map[string]struct{}
	AskTools                map[string]struct{}
	WhitelistedComputerApps map[string]struct{}
	ExtraSafeCommands       map[string]struct{}
	RaiseOnL3               bool
	// PreserveWinBackslash optionally overrides OS detection for shell lexer
	// backslash handling (nil defaults to runtime.GOOS == "windows").
	PreserveWinBackslash *bool
}

// effectiveDefaultMode returns the normalized fallback default mode ("accept_edits").
func (p Policy) effectiveDefaultMode() Mode {
	if p.DefaultMode == "" || p.DefaultMode == ModeInherit {
		return ModeAcceptEdits
	}
	return p.DefaultMode
}

// PathCheckResult summarizes realpath containment, symlink/junction escape,
// Windows path smuggling, and sensitive-path classification for one path.
type PathCheckResult struct {
	RawPath            string    `json:"raw_path"`
	ResolvedPath       string    `json:"resolved_path"`
	WithinAllowedRoots bool      `json:"within_allowed_roots"`
	IsSymlinkEscape    bool      `json:"is_symlink_escape"`
	RiskLevel          RiskLevel `json:"risk_level"`
	ReasonCode         string    `json:"reason_code"`
	Reason             string    `json:"reason"`
}

// ShellRedirectionInfo describes a parsed POSIX shell redirection node.
type ShellRedirectionInfo struct {
	Operator string `json:"operator"`
	FD       string `json:"fd,omitempty"`
	Target   string `json:"target"`
	IsOutput bool   `json:"is_output"`
}

// ShellSubcommandInfo summarizes a single parsed simple shell command.
type ShellSubcommandInfo struct {
	Executable     string                 `json:"executable,omitempty"`
	Argv           []string               `json:"argv,omitempty"`
	EnvAssignments []string               `json:"env_assignments,omitempty"`
	Redirections   []ShellRedirectionInfo `json:"redirections,omitempty"`
	InSubshell     bool                   `json:"in_subshell"`
	IsSafe         bool                   `json:"is_safe"`
	Reason         string                 `json:"reason,omitempty"`
}

// ShellAnalysisResult contains the complete Shell Token/AST security verdict.
type ShellAnalysisResult struct {
	RawCommand             string                `json:"raw_command"`
	Subcommands            []ShellSubcommandInfo `json:"subcommands,omitempty"`
	Operators              []string              `json:"operators,omitempty"`
	ParseError             string                `json:"parse_error,omitempty"`
	HasCompound            bool                  `json:"has_compound"`
	HasPipe                bool                  `json:"has_pipe"`
	HasSubshell            bool                  `json:"has_subshell"`
	HasCommandSubstitution bool                  `json:"has_command_substitution"`
	HasVariableExpansion   bool                  `json:"has_variable_expansion"`
	HasProcessSubstitution bool                  `json:"has_process_substitution"`
	HasOutputRedirection   bool                  `json:"has_output_redirection"`
	HasBackground          bool                  `json:"has_background"`
	HasEnvOverride         bool                  `json:"has_env_override"`
	HasWrapperExec         bool                  `json:"has_wrapper_exec"`
	ReferencedPaths        []string              `json:"referenced_paths,omitempty"`
	RiskLevel              RiskLevel             `json:"risk_level"`
	IsSafeL1               bool                  `json:"is_safe_l1"`
	IsElloHostPrimitive    bool                  `json:"is_ello_host_primitive"`
	Reasons                []string              `json:"reasons,omitempty"`
}

// Decision represents the final 4-level permission engine verdict.
type Decision struct {
	Action          Action               `json:"action"`
	RiskLevel       RiskLevel            `json:"risk_level"`
	EffectiveMode   Mode                 `json:"effective_mode"`
	RequestedMode   Mode                 `json:"requested_mode"`
	Category        Category             `json:"category"`
	Reason          string               `json:"reason"`
	ReasonCode      string               `json:"reason_code"`
	ErrorCode       *errno.ErrNo         `json:"error_code,omitempty"`
	ShellAnalysis   *ShellAnalysisResult `json:"shell_analysis,omitempty"`
	PathChecks      []PathCheckResult    `json:"path_checks,omitempty"`
	FallbackApplied bool                 `json:"fallback_applied"`
}

// ToolInput carries strongly-typed tool arguments inspected by the permission
// engine (shell command text, target file paths, and optional raw JSON object
// fields) without relying on untyped map[string]any bags.
type ToolInput struct {
	Command string
	Paths   []string
	Fields  map[string]json.RawMessage
}

// NewCommandInput constructs a ToolInput carrying a shell command string.
func NewCommandInput(command string) ToolInput {
	return ToolInput{Command: command}
}

// NewPathInput constructs a ToolInput carrying one or more target file paths.
func NewPathInput(paths ...string) ToolInput {
	return ToolInput{Paths: append([]string(nil), paths...)}
}

// ToolInputFromJSON decodes a raw JSON object into a ToolInput. Non-object
// inputs (including JSON null, arrays, and primitives) yield an empty ToolInput.
func ToolInputFromJSON(raw json.RawMessage) ToolInput {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ToolInput{}
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return ToolInput{}
	}
	return ToolInput{Fields: fields}
}

// ToolInputFromAny converts an arbitrary JSON-serializable object (for example
// a harness callback payload) into a typed ToolInput.
func ToolInputFromAny(raw any) ToolInput {
	if raw == nil {
		return ToolInput{}
	}
	if ti, ok := raw.(ToolInput); ok {
		return ti
	}
	if tip, ok := raw.(*ToolInput); ok {
		if tip == nil {
			return ToolInput{}
		}
		return *tip
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return ToolInput{}
	}
	return ToolInputFromJSON(encoded)
}

// StringField extracts a JSON string field by key from input.Fields (matching
// case-insensitively with exact-case precedence). Non-string JSON tokens
// (including JSON null, which encoding/json otherwise silently decodes into "")
// return ("", false).
func (t ToolInput) StringField(key string) (string, bool) {
	vals := t.StringFieldsFold(key)
	if len(vals) == 0 {
		return "", false
	}
	return vals[0], true
}

// StringFieldsFold extracts all JSON string values from input.Fields whose key
// matches key case-insensitively (exact match first, then sorted key order).
// Non-string JSON tokens (including JSON null) are skipped rather than decoded
// into empty strings so case-variant shadowing cannot hide dangerous inputs.
func (t ToolInput) StringFieldsFold(key string) []string {
	if len(t.Fields) == 0 {
		return nil
	}
	keys := matchingFoldKeys(t.Fields, key)
	if len(keys) == 0 {
		return nil
	}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if s, ok := decodeStrictJSONString(t.Fields[k]); ok {
			out = append(out, s)
		}
	}
	return out
}

// StringSliceField extracts all JSON string elements from every JSON array field
// matching key case-insensitively. Non-array values (including JSON null) and
// non-string array elements (including JSON null) are skipped.
func (t ToolInput) StringSliceField(key string) []string {
	return t.StringSliceFieldsFold(key)
}

// StringSliceFieldsFold extracts all JSON string elements from every JSON array
// field in input.Fields whose key matches key case-insensitively (exact match
// first, then sorted key order).
func (t ToolInput) StringSliceFieldsFold(key string) []string {
	if len(t.Fields) == 0 {
		return nil
	}
	keys := matchingFoldKeys(t.Fields, key)
	if len(keys) == 0 {
		return nil
	}
	var out []string
	for _, k := range keys {
		trimmed := bytes.TrimSpace(t.Fields[k])
		if len(trimmed) == 0 || trimmed[0] != '[' {
			continue
		}
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			continue
		}
		for _, item := range items {
			if s, ok := decodeStrictJSONString(item); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func matchingFoldKeys(fields map[string]json.RawMessage, key string) []string {
	var matched []string
	hasExact := false
	for k := range fields {
		if k == key {
			hasExact = true
			continue
		}
		if strings.EqualFold(k, key) {
			matched = append(matched, k)
		}
	}
	if len(matched) > 1 {
		sort.Strings(matched)
	}
	if hasExact {
		out := make([]string, 0, len(matched)+1)
		out = append(out, key)
		out = append(out, matched...)
		return out
	}
	return matched
}

func decodeStrictJSONString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", false
	}
	return s, true
}
