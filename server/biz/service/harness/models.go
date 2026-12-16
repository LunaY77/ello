// Package harness implements the unified external/native Runner interface,
// Claude Code Stream-JSON bridge, Codex JSON-RPC 2.0 bridge, AGY ACP Pool +
// Google OAuth state machine + ToS Circuit Breaker + Quota poller, and
// harness capability registry/prober.
package harness

import (
	"context"
	"encoding/json"
	"os/exec"

	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// AuthMode describes how an external harness authenticates with its provider.
type AuthMode string

// Canonical AuthMode values for harness capability probes.
const (
	AuthModePersonalSubscription AuthMode = "personal_subscription"
	AuthModeAPIKey               AuthMode = "api_key"
	AuthModeEnterpriseADC        AuthMode = "enterprise_adc"
	AuthModeUnknown              AuthMode = "unknown"
)

// DefaultDeniedEnvNames lists sensitive host credentials stripped from child
// harness subprocess environments by default.
var DefaultDeniedEnvNames = map[string]struct{}{
	"ELLO_API_TOKEN":            {},
	"ELLO_AUTH_TOKEN":           {},
	"ELLO_SERVER_TOKEN":         {},
	"ELLO_TOKEN":                {},
	"ELLO_BRIDGE_TOKEN":         {},
	"ELLO_RUN_TOKEN":            {},
	"ELLO_SECRET":               {},
	"ELLO_SECRET_KEY":           {},
	"ELLO_ENCRYPTION_KEY":       {},
	"ELLO_MASTER_KEY":           {},
	"ELLO_KEYRING_SECRET":       {},
	"ELLO_STREAM_TICKET_SECRET": {},
	"OPENAI_API_KEY":            {},
	"ANTHROPIC_API_KEY":         {},
	"GEMINI_API_KEY":            {},
	"DEEPSEEK_API_KEY":          {},
	"LARK_APP_SECRET":           {},
	"LARK_ENCRYPT_KEY":          {},
	"LARK_VERIFICATION_TOKEN":   {},
	"ONEBOT_ACCESS_TOKEN":       {},
	"CONNECTOR_SECRET":          {},
	"CONNECTOR_TOKEN":           {},
	"LANGFUSE_PUBLIC_KEY":       {},
	"LANGFUSE_SECRET_KEY":       {},
	"AWS_SECRET_ACCESS_KEY":     {},
	"AWS_SESSION_TOKEN":         {},
}

// SlashCommandSpec describes one provider-level slash command for Composer.
type SlashCommandSpec struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	ArgsHint    *string `json:"args_hint,omitempty"`
	Source      string  `json:"source"`
}

// Capabilities declares runtime features supported by a harness adapter.
type Capabilities struct {
	StreamingText         bool `json:"streaming_text"`
	StreamingReasoning    bool `json:"streaming_reasoning"`
	StreamingToolEvents   bool `json:"streaming_tool_events"`
	LiveSteer             bool `json:"live_steer"`
	MidRunModelSwitch     bool `json:"mid_run_model_switch"`
	NativeForkAtHead      bool `json:"native_fork_at_head"`
	NativeForkAnyNode     bool `json:"native_fork_any_node"`
	NativeRewindAnyNode   bool `json:"native_rewind_any_node"`
	NativeCompact         bool `json:"native_compact"`
	InlineToolApproval    bool `json:"inline_tool_approval"`
	ExactContextBreakdown bool `json:"exact_context_breakdown"`
	PromptSuggestions     bool `json:"prompt_suggestions"`
	SupportsSmartAuto     bool `json:"supports_smart_auto"`
}

// ModelCapabilitySchema describes one model's dynamic capability envelope.
type ModelCapabilitySchema struct {
	ModelID          string             `json:"model_id"`
	DisplayName      string             `json:"display_name"`
	RoutingGroup     *string            `json:"routing_group,omitempty"`
	ContextWindow    int64              `json:"context_window"`
	Available        bool               `json:"available"`
	EffortLevels     []string           `json:"effort_levels"`
	Fast             bool               `json:"fast"`
	Ultracode        bool               `json:"ultracode"`
	SupportsVision   bool               `json:"supports_vision"`
	PricingPerMTok   map[string]float64 `json:"pricing_per_mtok_usd,omitempty"`
	CLIVersion       *string            `json:"cli_version,omitempty"`
	UpgradeHint      *string            `json:"upgrade_hint,omitempty"`
	ProviderCommands []SlashCommandSpec `json:"provider_commands"`
}

// CircuitBreakerSnapshot reports read-only ToS/health circuit breaker state.
type CircuitBreakerSnapshot struct {
	State           string  `json:"state"`
	TrippedAt       *string `json:"tripped_at,omitempty"`
	Reason          *string `json:"reason,omitempty"`
	ErrorCode       *string `json:"error_code,omitempty"`
	AppealURL       *string `json:"appeal_url,omitempty"`
	BlockedAttempts int     `json:"blocked_attempts"`
}

// ProbeResult summarizes one harness's install, version, capability, model,
// and circuit-breaker health status.
type ProbeResult struct {
	HarnessID        session.HarnessID       `json:"harness_id"`
	Installed        bool                    `json:"installed"`
	Healthy          bool                    `json:"healthy"`
	Authenticated    *bool                   `json:"authenticated,omitempty"`
	AuthMode         AuthMode                `json:"auth_mode"`
	CLIVersion       *string                 `json:"cli_version,omitempty"`
	LatestVersion    *string                 `json:"latest_version,omitempty"`
	UpgradeAvailable bool                    `json:"upgrade_available"`
	UpgradeHint      *string                 `json:"upgrade_hint,omitempty"`
	Capabilities     Capabilities            `json:"capabilities"`
	Models           []ModelCapabilitySchema `json:"models"`
	ProviderCommands []SlashCommandSpec      `json:"provider_commands"`
	SkillRoots       []string                `json:"skill_roots"`
	CircuitBreaker   CircuitBreakerSnapshot  `json:"circuit_breaker"`
	ProbedAt         string                  `json:"probed_at"`
}

// ListResponse wraps harness probe results for GET /v1/harnesses and POST /v1/harnesses/probe.
type ListResponse struct {
	Items []ProbeResult `json:"items"`
}

// ProbeRequest specifies an optional subset of harness IDs for POST /v1/harnesses/probe.
type ProbeRequest struct {
	HarnessIDs []session.HarnessID `json:"harness_ids,omitempty"`
}

// ToolsPolicy specifies per-run tool enablement flags passed to external CLIs.
type ToolsPolicy struct {
	Web         bool
	Browser     bool
	Terminal    bool
	ComputerUse bool
}

// ExecutionBoundary specifies cwd, extra writable roots, and env overrides.
type ExecutionBoundary struct {
	CWD             string
	Roots           []string
	Env             map[string]string
	ExtraPass       map[string]struct{}
	AllowFullAccess bool
}

// ApprovalRequest describes an interactive tool permission prompt raised by an
// external harness subprocess. Arguments carries the strongly-typed permission
// ToolInput (rejecting JSON null smuggling on command/path checks), while
// RawArguments preserves the normalized JSON object payload for protocol echo.
type ApprovalRequest struct {
	RequestID      string
	RunID          string
	SessionID      string
	BotID          string
	HarnessID      session.HarnessID
	ToolName       string
	Arguments      permission.ToolInput
	RawArguments   json.RawMessage
	PermissionMode permission.Mode
	CWD            string
}

// ApprovalDecision is the verdict returned to an external harness tool prompt.
type ApprovalDecision struct {
	Approved          bool
	Reason            string
	ModifiedArguments json.RawMessage
}

// ApprovalBridge resolves interactive tool approval prompts via permission.Engine
// and optional human HITL callback.
type ApprovalBridge interface {
	Decide(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error)
}

// EventSink receives strongly-typed session SSE events emitted by a Runner.
// payload must be a JSON-object struct or canonical json.RawMessage.
type EventSink interface {
	Emit(sessionID string, eventType session.SSEEventType, harnessID session.HarnessID, runID *string, payload any)
}

// SessionBusSink adapts session.EventBus to EventSink with JSON-safe
// SecretRedactor scrubbing.
type SessionBusSink struct {
	Bus      *session.EventBus
	Redactor *eventbus.SecretRedactor
}

// Emit normalizes payload into canonical JSON, applies JSON-safe secret
// redaction, and publishes the event to Bus.
func (s *SessionBusSink) Emit(
	sessionID string,
	eventType session.SSEEventType,
	harnessID session.HarnessID,
	runID *string,
	payload any,
) {
	if s == nil || s.Bus == nil || s.Bus.IsClosed() {
		return
	}
	raw, err := session.NormalizeEventPayload(payload)
	if err != nil {
		return
	}
	if s.Redactor != nil {
		raw = session.RedactEventPayload(s.Redactor, raw)
	}
	_, _ = s.Bus.Publish(sessionID, eventType, harnessID, runID, raw)
}

// RunRequest carries all inputs and collaborators for executing a harness run.
type RunRequest struct {
	RunID             string
	SessionID         string
	BotID             string
	HarnessID         session.HarnessID
	HarnessRef        *string
	Model             string
	FallbackModel     string
	Effort            string
	Fast              bool
	PermissionMode    permission.Mode
	SystemPrompt      string
	HandoffMarkdown   string
	PromptSuggestions bool
	Inputs            []session.RunInputItem
	ToolsPolicy       ToolsPolicy
	Boundary          ExecutionBoundary
	EventSink         EventSink
	Approval          ApprovalBridge
	Redactor          *eventbus.SecretRedactor
}

// RunHandle controls a live executing harness run.
type RunHandle interface {
	RunID() string
	PID() int
	Steer(ctx context.Context, item session.RunInputItem) (bool, error)
	Cancel(ctx context.Context) error
	ForceKill(ctx context.Context) error
	Wait(ctx context.Context) (session.RunOutcome, error)
}

// Runner is the unified interface implemented by Claude, Codex, AGY, and Native
// harness adapters.
type Runner interface {
	ID() session.HarnessID
	Capabilities() Capabilities
	Probe(ctx context.Context) (ProbeResult, error)
	Start(ctx context.Context, req RunRequest) (RunHandle, error)
	Close() error
}

// CommandFactory constructs an *exec.Cmd for subprocess execution (injectable
// in unit tests to spawn local Go helper processes without network/paid APIs).
type CommandFactory func(ctx context.Context, name string, args ...string) *exec.Cmd

// VersionProber probes whether a local CLI binary is installed and returns its version.
type VersionProber func(ctx context.Context, binary string) (installed bool, version string)

// RunEnvBuilder optionally mints per-run subprocess environment variables (such
// as a single-run ELLO_RUN_TOKEN + ELLO_INTERNAL_URL) along with explicit
// FilterSubprocessEnv extraPass allowlist entries and a cleanup callback invoked
// when the run terminates or fails to start.
type RunEnvBuilder func(ctx context.Context, req session.RunExecRequest) (env map[string]string, extraPass map[string]struct{}, cleanup func())

// PermissionApprovalBridge evaluates harness tool prompts against permission.Engine
// before optionally falling back to an interactive human approver callback.
type PermissionApprovalBridge struct {
	Engine              *permission.Engine
	Policy              permission.Policy
	InteractiveApprover func(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error)
}

// Decide evaluates req through permission.Engine (hard-blocking L3 and denied
// tools, auto-allowing permitted tools, and forwarding Ask verdicts).
func (b *PermissionApprovalBridge) Decide(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error) {
	if b == nil || b.Engine == nil {
		if req.PermissionMode == permission.ModeFullAccess {
			return ApprovalDecision{Approved: true}, nil
		}
		return ApprovalDecision{Approved: false, Reason: "No permission engine configured."}, nil
	}
	decision, err := b.Engine.Decide(ctx, b.Policy, req.PermissionMode, req.ToolName, req.Arguments, nil, "")
	if err != nil {
		return ApprovalDecision{Approved: false, Reason: err.Error()}, nil
	}
	switch decision.Action {
	case permission.ActionAllow:
		return ApprovalDecision{Approved: true}, nil
	case permission.ActionHardBlockedL3, permission.ActionDeny:
		return ApprovalDecision{Approved: false, Reason: decision.Reason}, nil
	case permission.ActionAsk:
		if b.InteractiveApprover != nil {
			return b.InteractiveApprover(ctx, req)
		}
		return ApprovalDecision{Approved: false, Reason: "Requires explicit interactive user approval."}, nil
	default:
		return ApprovalDecision{Approved: false, Reason: decision.Reason}, nil
	}
}
