// Package core defines the shared domain-agnostic harness runtime contracts,
// subprocess process-tree management, bidirectional JSON-RPC 2.0 transport,
// credential-filtering environment helpers, CLI version probing, and approval
// event helpers consumed by the claude, codex, agy, native, and skills
// sub-packages without cyclic dependencies.
package core

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/permission/shell"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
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
	HarnessID        sse.HarnessID           `json:"harness_id"`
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
	HarnessIDs []sse.HarnessID `json:"harness_ids,omitempty"`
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
// external harness subprocess or the in-process native runtime. Arguments
// carries the strongly-typed permission ToolInput (rejecting JSON null
// smuggling on command/path checks), while RawArguments preserves the
// normalized JSON object payload for protocol echo. OnRequested, when set, is
// invoked by the interactive approver strictly after a pending inbox_items row
// has been committed to SQLite.
type ApprovalRequest struct {
	RequestID       string
	RunID           string
	SessionID       string
	BotID           string
	HarnessID       sse.HarnessID
	ToolName        string
	Arguments       permission.ToolInput
	RawArguments    json.RawMessage
	PermissionMode  permission.Mode
	CWD             string
	Roots           []string
	AllowFullAccess bool
	OnRequested     func(ApprovalRequestedEventPayload)
}

// ApprovalDecision is the verdict returned to an external harness tool prompt.
// RememberScope carries the optional user-selected approval scope (such as
// "once", "session", or "project") when resolved via Inbox HITL.
type ApprovalDecision struct {
	Approved          bool
	Reason            string
	ReasonCode        string
	RememberScope     string
	ModifiedArguments json.RawMessage
}

// ApprovalBridge resolves interactive tool approval prompts via permission.Engine
// and optional human HITL callback.
type ApprovalBridge interface {
	Decide(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error)
}

// SkillRootProvider decouples NativeAdapter from concrete skills.SkillService
// so sub-packages depend only on core interfaces.
type SkillRootProvider interface {
	RootPaths() []string
}

// EventSink receives strongly-typed session SSE events emitted by a Runner.
// payload must be a JSON-object struct or canonical json.RawMessage.
type EventSink interface {
	Emit(sessionID string, eventType sse.EventType, harnessID sse.HarnessID, runID *string, payload any)
}

// SessionBusSink adapts session.EventBus to EventSink with JSON-safe
// SecretRedactor scrubbing.
type SessionBusSink struct {
	Bus      *sse.EventBus
	Redactor *eventbus.SecretRedactor
}

// Emit publishes payload to Bus. When Bus already has a SecretRedactor
// configured, payload is forwarded directly so EventBus.Publish serves as the
// single normalization, redaction, and canonical JSON encoding point. Only
// when Bus lacks a redactor does SessionBusSink apply s.Redactor as a fallback.
func (s *SessionBusSink) Emit(
	sessionID string,
	eventType sse.EventType,
	harnessID sse.HarnessID,
	runID *string,
	payload any,
) {
	if s == nil || s.Bus == nil || s.Bus.IsClosed() {
		return
	}
	if s.Redactor != nil && !s.Bus.HasRedactor() {
		raw, err := sse.NormalizeEventPayload(payload)
		if err != nil {
			return
		}
		_, _ = s.Bus.Publish(sessionID, eventType, harnessID, runID, sse.RedactEventPayload(s.Redactor, raw))
		return
	}
	_, _ = s.Bus.Publish(sessionID, eventType, harnessID, runID, payload)
}

// RunRequest carries all inputs and collaborators for executing a harness run.
type RunRequest struct {
	RunID                   string
	TraceID                 string
	SessionID               string
	BotID                   string
	BotName                 string
	ProjectID               string
	AllowedSkills           []string
	ScratchDir              string
	HarnessID               sse.HarnessID
	HarnessRef              *string
	RollbackTurns           int
	FallbackHandoffMarkdown string
	Model                   string
	FallbackModel           string
	Effort                  string
	EffortExplicit          bool
	Fast                    bool
	PermissionMode          permission.Mode
	SystemPrompt            string
	FirstRunPrompt          string
	HandoffMarkdown         string
	ContextDeltaMarkdown    string
	RefreshSystemPrompt     func(ctx context.Context) (systemPrompt string, contextDelta string, err error)
	PromptSuggestions       bool
	Inputs                  []scheduler.RunInputItem
	Boundary                ExecutionBoundary
	EventSink               EventSink
	Approval                ApprovalBridge
	Redactor                *eventbus.SecretRedactor
	// BridgeTokenCleanup revokes the single-run bridge token minted for this run.
	// Adapters that retain bridge credentials across idle turns (such as pooled
	// AGY ACP sessions) take ownership of this callback and report
	// RetainsBridgeToken() == true on their RunHandle so SessionRunnerBridge does
	// not prematurely revoke the token on normal end_turn.
	BridgeTokenCleanup func()
	// MintBridgeAuth optionally mints a fresh bridge token and env snapshot for
	// live-steered prompt rotation on long-lived session adapters.
	MintBridgeAuth func(ctx context.Context) (env map[string]string, cleanup func(), err error)
}

// BridgeTokenRetainer is an optional interface implemented by RunHandle
// instances whose adapter retains ownership of BridgeTokenCleanup across normal
// end_turn idle periods (rotating on next run/steer and revoking on stop/close).
type BridgeTokenRetainer interface {
	RetainsBridgeToken() bool
}

// GenerationUsageReporter is an optional interface implemented by RunHandle
// instances whose adapter records per-turn `ello.generation` OpenTelemetry
// spans carrying token usage and cost details. SessionRunnerBridge checks this
// before finalizing the parent `ello.run` span so usage and cost are never
// double-counted across parent and child observations in Langfuse.
type GenerationUsageReporter interface {
	EmittedGenerationUsage() bool
}

// RunHandle controls a live executing harness run.
type RunHandle interface {
	RunID() string
	PID() int
	Steer(ctx context.Context, item scheduler.RunInputItem) (bool, error)
	Cancel(ctx context.Context) error
	ForceKill(ctx context.Context) error
	Wait(ctx context.Context) (scheduler.RunOutcome, error)
}

// Runner is the unified interface implemented by Claude, Codex, AGY, and Native
// harness adapters.
type Runner interface {
	ID() sse.HarnessID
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

// VersionProbeOutcome distinguishes an absent CLI binary (`Installed: false`)
// from an installed-but-broken/unhealthy binary (`Installed: true, Healthy: false`)
// so probe UIs surface actionable remediation hints instead of falsely marking
// broken installations as missing.
type VersionProbeOutcome struct {
	Installed bool
	Healthy   bool
	Version   string
	Hint      string
}

// DetailedVersionProber inspects binary presence and `--version` health separately.
type DetailedVersionProber func(ctx context.Context, binary string) VersionProbeOutcome

// RunEnvBuilder optionally mints per-run subprocess environment variables (such
// as a single-run ELLO_RUN_TOKEN + ELLO_URL) along with explicit
// FilterSubprocessEnv extraPass allowlist entries and a cleanup callback invoked
// when the run terminates or fails to start.
type RunEnvBuilder func(ctx context.Context, req scheduler.RunExecRequest) (env map[string]string, extraPass map[string]struct{}, cleanup func())

const (
	maxTrackedApprovalSessions = 256
	maxSessionApprovalRules    = 256
)

// PermissionApprovalBridge evaluates harness tool prompts against permission.Engine
// before optionally consulting bounded per-session `remember_scope: "session"`
// or cold `approval_resume` grants and falling back to an interactive human
// approver callback.
//
// Concurrency invariant: stateMu guards sessionAllows, sessionOrder, and
// oneShotAllows; Engine.Decide and InteractiveApprover are never called while
// holding stateMu.
type PermissionApprovalBridge struct {
	Engine              *permission.Engine
	Policy              permission.Policy
	InteractiveApprover func(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error)

	stateMu       sync.Mutex
	sessionAllows map[string]map[string]struct{}
	sessionOrder  []string
	oneShotAllows map[string]map[string]int
}

// EffectivePolicy overlays per-request CWD, AllowedRoots, and AllowFullAccess
// onto b.Policy so controlled-mode containment and symlink/junction checks are
// evaluated against the active session's workspace roots.
func (b *PermissionApprovalBridge) EffectivePolicy(req ApprovalRequest) permission.Policy {
	var policy permission.Policy
	if b != nil {
		policy = b.Policy
	}
	if req.CWD != "" {
		policy.CWD = req.CWD
	}
	if len(req.Roots) > 0 {
		policy.AllowedRoots = slices.Clone(req.Roots)
	} else if len(policy.AllowedRoots) == 0 && policy.CWD != "" {
		policy.AllowedRoots = []string{policy.CWD}
	}
	if req.AllowFullAccess {
		policy.AllowFullAccess = true
	}
	return policy
}

// Decide evaluates req through permission.Engine (hard-blocking L3 and denied
// tools in controlled modes, auto-allowing permitted tools and `full_access`,
// honoring bounded per-session `remember_scope: "session"` and one-shot
// `approval_resume` grants on Ask verdicts, and forwarding remaining Ask
// verdicts to InteractiveApprover).
func (b *PermissionApprovalBridge) Decide(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error) {
	if b == nil || b.Engine == nil {
		if req.PermissionMode == permission.ModeFullAccess {
			return ApprovalDecision{Approved: true}, nil
		}
		return ApprovalDecision{Approved: false, Reason: "No permission engine configured."}, nil
	}
	policy := b.EffectivePolicy(req)
	decision, err := b.Engine.Decide(ctx, policy, req.PermissionMode, req.ToolName, req.Arguments, nil, "")
	if err != nil {
		return ApprovalDecision{Approved: false, Reason: err.Error()}, nil
	}
	switch decision.Action {
	case permission.ActionAllow:
		return ApprovalDecision{Approved: true}, nil
	case permission.ActionHardBlockedL3, permission.ActionDeny:
		return ApprovalDecision{Approved: false, Reason: decision.Reason, ReasonCode: decision.ReasonCode}, nil
	case permission.ActionAsk:
		if b.MatchPreApproved(req, policy) {
			return ApprovalDecision{Approved: true, Reason: "Approved via remembered session rule."}, nil
		}
		if b.InteractiveApprover != nil {
			verdict, iErr := b.InteractiveApprover(ctx, req)
			if iErr != nil {
				return verdict, iErr
			}
			if verdict.Approved && isSessionRememberScope(verdict.RememberScope) {
				b.RecordSessionApproval(req, policy)
			}
			return verdict, nil
		}
		return ApprovalDecision{Approved: false, Reason: "Requires explicit interactive user approval."}, nil
	default:
		return ApprovalDecision{Approved: false, Reason: decision.Reason}, nil
	}
}

// MatchPreApproved reports whether req matches a consumed one-shot cold-resume
// grant or an active `remember_scope: "session"` grant for req.SessionID.
// Callers must only invoke MatchPreApproved after verifying permission.Engine
// returned ActionAsk (never bypassing L3 blocks in controlled modes).
func (b *PermissionApprovalBridge) MatchPreApproved(req ApprovalRequest, policy permission.Policy) bool {
	if b == nil {
		return false
	}
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		return false
	}
	exactKey := exactApprovalRuleKey(req)
	sessKey := sessionApprovalRuleKey(req, policy)

	b.stateMu.Lock()
	defer b.stateMu.Unlock()
	if exactKey != "" {
		if byRule := b.oneShotAllows[sid]; len(byRule) > 0 {
			if n := byRule[exactKey]; n > 0 {
				if n == 1 {
					delete(byRule, exactKey)
					if len(byRule) == 0 {
						delete(b.oneShotAllows, sid)
					}
				} else {
					byRule[exactKey] = n - 1
				}
				return true
			}
			if n := byRule["tool:"+strings.ToLower(strings.TrimSpace(req.ToolName))]; n > 0 {
				k := "tool:" + strings.ToLower(strings.TrimSpace(req.ToolName))
				if n == 1 {
					delete(byRule, k)
					if len(byRule) == 0 {
						delete(b.oneShotAllows, sid)
					}
				} else {
					byRule[k] = n - 1
				}
				return true
			}
		}
	}
	if sessKey != "" {
		if rules := b.sessionAllows[sid]; len(rules) > 0 {
			if _, ok := rules[sessKey]; ok {
				return true
			}
		}
	}
	return false
}

// RecordSessionApproval stores a bounded in-memory session-scoped approval rule
// for req.SessionID so similar Ask-level actions auto-approve during the session.
func (b *PermissionApprovalBridge) RecordSessionApproval(req ApprovalRequest, policy permission.Policy) {
	if b == nil {
		return
	}
	sid := strings.TrimSpace(req.SessionID)
	ruleKey := sessionApprovalRuleKey(req, policy)
	if sid == "" || ruleKey == "" {
		return
	}
	b.stateMu.Lock()
	defer b.stateMu.Unlock()
	if b.sessionAllows == nil {
		b.sessionAllows = make(map[string]map[string]struct{}, 16)
	}
	rules, exists := b.sessionAllows[sid]
	if !exists {
		if len(b.sessionOrder) >= maxTrackedApprovalSessions {
			evict := b.sessionOrder[0]
			b.sessionOrder = b.sessionOrder[1:]
			delete(b.sessionAllows, evict)
			delete(b.oneShotAllows, evict)
		}
		b.sessionOrder = append(b.sessionOrder, sid)
		rules = make(map[string]struct{}, 8)
		b.sessionAllows[sid] = rules
	}
	if len(rules) < maxSessionApprovalRules {
		rules[ruleKey] = struct{}{}
	}
}

// PreApproveResume registers either a session-scoped or one-shot approval grant
// when a cold/orphaned Inbox approval item is approved by the user before
// spawning an `approval_resume` run.
func (b *PermissionApprovalBridge) PreApproveResume(
	sessionID, toolName string,
	args permission.ToolInput,
	cwd string,
	roots []string,
	rememberScope string,
) {
	if b == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	req := ApprovalRequest{
		SessionID: sid,
		ToolName:  toolName,
		Arguments: args,
		CWD:       cwd,
		Roots:     roots,
	}
	policy := b.EffectivePolicy(req)
	if isSessionRememberScope(rememberScope) {
		b.RecordSessionApproval(req, policy)
		return
	}
	exactKey := exactApprovalRuleKey(req)
	if exactKey == "" {
		exactKey = "tool:" + strings.ToLower(strings.TrimSpace(toolName))
	}
	b.stateMu.Lock()
	defer b.stateMu.Unlock()
	if b.oneShotAllows == nil {
		b.oneShotAllows = make(map[string]map[string]int, 16)
	}
	byRule := b.oneShotAllows[sid]
	if byRule == nil {
		if len(b.oneShotAllows) >= maxTrackedApprovalSessions {
			for k := range b.oneShotAllows {
				delete(b.oneShotAllows, k)
				break
			}
		}
		byRule = make(map[string]int, 4)
		b.oneShotAllows[sid] = byRule
	}
	if len(byRule) < maxSessionApprovalRules {
		byRule[exactKey]++
	}
}

func isSessionRememberScope(scope string) bool {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "session", "project", "always":
		return true
	default:
		return false
	}
}

func exactApprovalRuleKey(req ApprovalRequest) string {
	normTool := strings.ToLower(strings.TrimSpace(req.ToolName))
	if normTool == "" {
		return ""
	}
	if _, isShell := permission.ShellTools[normTool]; isShell {
		if cmd := strings.TrimSpace(permission.ExtractCommandText(req.Arguments)); cmd != "" {
			return "shell:exact:" + cmd
		}
	}
	paths := permission.CollectPaths(req.Arguments, permission.RiskMetadata{})
	if len(paths) > 0 {
		return "tool:" + normTool + ":path:" + filepath.Clean(paths[0])
	}
	return "tool:" + normTool
}

func sessionApprovalRuleKey(req ApprovalRequest, policy permission.Policy) string {
	normTool := strings.ToLower(strings.TrimSpace(req.ToolName))
	if normTool == "" {
		return ""
	}
	if _, isShell := permission.ShellTools[normTool]; isShell {
		cmds := permission.CollectCommands(req.Arguments)
		if len(cmds) == 1 {
			if parsed, err := shell.ParseAST(cmds[0], policy.PreserveWinBackslash); err == nil &&
				len(parsed.Commands) == 1 && len(parsed.Operators) == 0 && !parsed.HasSubshell {
				c := parsed.Commands[0]
				if len(c.Argv) > 0 && !c.InSubshell && !c.HasCmdSub && !c.HasProcSub &&
					len(c.Redirections) == 0 && len(c.EmbeddedSnippets) == 0 {
					exe := shell.NormalizeExecutableName(c.Argv[0])
					if exe != "" {
						if _, isWrap := shell.WrapperExecutables[exe]; !isWrap {
							return "shell:exe:" + exe
						}
					}
				}
			}
			if trimmed := strings.TrimSpace(cmds[0]); trimmed != "" {
				return "shell:exact:" + trimmed
			}
		}
		return ""
	}
	paths := permission.CollectPaths(req.Arguments, permission.RiskMetadata{})
	for _, p := range paths {
		chk := permission.InspectPath(p, policy, permission.InferIsWrite(normTool, permission.RiskMetadata{}))
		if !chk.WithinAllowedRoots && chk.ResolvedPath != "" {
			return "tool:" + normTool + ":dir:" + filepath.Clean(filepath.Dir(chk.ResolvedPath))
		}
	}
	return "tool:" + normTool
}

// Typed SSE event payloads shared across Claude, Codex, AGY, and Native runners.

// DeltaEventPayload carries an incremental text or reasoning delta.
// ItemIndex identifies the monotonic reasoning/text phase within the current
// run (starting at 0 and advancing after each tool invocation phase so
// post-tool deltas do not collapse back into item_index=0).
type DeltaEventPayload struct {
	Delta     string `json:"delta"`
	ItemIndex int    `json:"item_index,omitempty"`
}

// DeltaPhaseTracker maintains a monotonic item_index for text and reasoning
// deltas across tool-invocation boundaries within a single run. Calling
// MarkToolPhase on EventToolStarted or EventToolFinished latches a phase
// boundary so the next delta advances item_index by 1, coalescing parallel
// tool calls within the same batch into one step. Callers must synchronize
// access if methods are invoked from multiple goroutines.
type DeltaPhaseTracker struct {
	itemIndex     int
	toolPhaseSeen bool
}

// MarkToolPhase records that a tool invocation event occurred in the current phase.
func (t *DeltaPhaseTracker) MarkToolPhase() {
	t.toolPhaseSeen = true
}

// CurrentItemIndex returns the item_index for the next text or reasoning delta,
// advancing the phase once if a tool invocation occurred since the last delta.
func (t *DeltaPhaseTracker) CurrentItemIndex() int {
	if t.toolPhaseSeen {
		t.itemIndex++
		t.toolPhaseSeen = false
	}
	return t.itemIndex
}

// SuggestionEventPayload carries a generated follow-up prompt suggestion.
type SuggestionEventPayload struct {
	Suggestion string `json:"suggestion"`
}

// ToolStartedEventPayload reports the start of a tool invocation.
type ToolStartedEventPayload struct {
	CallID       string          `json:"call_id"`
	Name         string          `json:"name"`
	DisplayTitle string          `json:"display_title"`
	Arguments    json.RawMessage `json:"arguments,omitempty"`
}

// ToolFinishedEventPayload reports completion of a tool invocation.
type ToolFinishedEventPayload struct {
	CallID  string          `json:"call_id"`
	Name    string          `json:"name"`
	Outcome string          `json:"outcome"`
	Output  json.RawMessage `json:"output"`
}

// ApprovalRequestedEventPayload reports a pending interactive tool approval
// emitted strictly after its backing inbox_items row has been persisted.
type ApprovalRequestedEventPayload struct {
	RequestID   string          `json:"request_id"`
	InboxItemID string          `json:"inbox_item_id,omitempty"`
	ToolName    string          `json:"tool_name"`
	Arguments   json.RawMessage `json:"arguments"`
	Summary     string          `json:"summary,omitempty"`
	ArgsHash    string          `json:"args_hash,omitempty"`
	Revision    int64           `json:"revision,omitempty"`
	RiskLevel   string          `json:"risk_level,omitempty"`
}

// ApprovalResolvedEventPayload reports the verdict of an interactive tool approval prompt.
type ApprovalResolvedEventPayload struct {
	RequestID   string `json:"request_id"`
	InboxItemID string `json:"inbox_item_id,omitempty"`
	Approved    bool   `json:"approved"`
	Reason      string `json:"reason"`
}

// ContextBreakdownPayload breaks down estimated or exact context consumption.
type ContextBreakdownPayload struct {
	Precision         string `json:"precision"`
	Messages          int64  `json:"messages"`
	AutocompactBuffer int64  `json:"autocompact_buffer"`
	FreeSpace         int64  `json:"free_space"`
}

// ContextUpdatedEventPayload reports updated context window usage.
type ContextUpdatedEventPayload struct {
	Tokens     int64                    `json:"tokens"`
	PrevTokens *int64                   `json:"prev_tokens,omitempty"`
	Window     int64                    `json:"window"`
	Breakdown  *ContextBreakdownPayload `json:"breakdown,omitempty"`
}

// ErrorEventPayload reports a terminal or non-fatal runtime error over SSE
// using the flat RFC 9457 ProblemDetail contract (including trace_id).
type ErrorEventPayload = errno.ProblemDetail

// EmitErrorEvent formats err as a flat RFC 9457 ProblemDetail carrying the
// active run trace_id (when present) and emits it on sse.EventError.
func EmitErrorEvent(req RunRequest, err error) {
	if req.EventSink == nil {
		return
	}
	appErr := errno.FromError(err)
	EmitEvent(req, sse.EventError, appErr.ToProblemDetail("", "", req.TraceID))
}

// SystemNoticeEventPayload communicates operational notices (such as falling
// back from an expired remote session ID to a fresh session).
type SystemNoticeEventPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// EmitEvent emits a typed SSE event for req when req.EventSink is configured.
func EmitEvent(req RunRequest, evType sse.EventType, payload any) {
	if req.EventSink == nil {
		return
	}
	rid := req.RunID
	req.EventSink.Emit(req.SessionID, evType, req.HarnessID, &rid, payload)
}

// DecideApprovalWithEvents evaluates req.Approval fail-closed (surfacing
// redacted Decide errors instead of masking them as a missing bridge) and emits
// EventApprovalRequested strictly via ApprovalRequest.OnRequested after the
// backing inbox_items row is persisted. Auto-allowed, pre-approved, and
// policy-blocked tools emit zero approval SSE noise; EventApprovalResolved is
// emitted only when an interactive approval request was actually raised.
func DecideApprovalWithEvents(
	ctx context.Context,
	req RunRequest,
	redactor *eventbus.SecretRedactor,
	harnessID sse.HarnessID,
	requestID string,
	toolName string,
	arguments permission.ToolInput,
	rawArguments json.RawMessage,
) ApprovalDecision {
	r := DefaultRedactor(redactor)
	normArgs := NormalizeJSONObjectRaw(rawArguments)

	var (
		stateMu          sync.Mutex
		requestedEmitted bool
		inboxItemID      string
	)
	onRequested := func(payload ApprovalRequestedEventPayload) {
		stateMu.Lock()
		requestedEmitted = true
		if trimmedID := strings.TrimSpace(payload.InboxItemID); trimmedID != "" {
			inboxItemID = trimmedID
		}
		stateMu.Unlock()

		payload.RequestID = FirstNonEmpty(payload.RequestID, requestID)
		payload.ToolName = FirstNonEmpty(payload.ToolName, toolName)
		args := payload.Arguments
		if len(args) == 0 {
			args = normArgs
		}
		payload.Arguments = NormalizeJSONObjectRaw(RedactRawJSON(r, NormalizeJSONObjectRaw(args)))
		if payload.Summary != "" {
			payload.Summary = r.RedactText(payload.Summary)
		}
		EmitEvent(req, sse.EventApprovalRequested, payload)
	}

	var decision ApprovalDecision
	if req.Approval == nil {
		decision = ApprovalDecision{Approved: false, Reason: "No approval bridge configured."}
	} else {
		dec, err := req.Approval.Decide(ctx, ApprovalRequest{
			RequestID:       requestID,
			RunID:           req.RunID,
			SessionID:       req.SessionID,
			BotID:           req.BotID,
			HarnessID:       harnessID,
			ToolName:        toolName,
			Arguments:       arguments,
			RawArguments:    normArgs,
			PermissionMode:  req.PermissionMode,
			CWD:             req.Boundary.CWD,
			Roots:           slices.Clone(req.Boundary.Roots),
			AllowFullAccess: req.Boundary.AllowFullAccess,
			OnRequested:     onRequested,
		})
		if err != nil {
			reason := strings.TrimSpace(r.RedactText(err.Error()))
			if reason == "" {
				reason = "Approval evaluation failed."
			}
			decision = ApprovalDecision{Approved: false, Reason: reason}
		} else {
			decision = dec
			if decision.Reason != "" {
				decision.Reason = r.RedactText(decision.Reason)
			}
		}
	}

	stateMu.Lock()
	shouldEmitResolved := requestedEmitted
	resolvedInboxID := inboxItemID
	stateMu.Unlock()
	if shouldEmitResolved {
		EmitEvent(req, sse.EventApprovalResolved, ApprovalResolvedEventPayload{
			RequestID:   requestID,
			InboxItemID: resolvedInboxID,
			Approved:    decision.Approved,
			Reason:      decision.Reason,
		})
	}
	return decision
}

// IsNotFoundSessionError reports whether a resume/load RPC error specifically
// indicates that the remote thread/session no longer exists (expired or pruned)
// so adapters only fall back to starting a fresh session on genuine not-found
// errors and never silently drop context on auth, timeout, or process failures.
func IsNotFoundSessionError(err error) bool {
	if err == nil {
		return false
	}
	var rpcErr *JSONRPCError
	if errors.As(err, &rpcErr) && rpcErr != nil {
		// -32004 / 404 are common RPC not-found codes; fall through to message check as well.
		if rpcErr.Code == 404 || rpcErr.Code == -32004 {
			return true
		}
	}
	lower := strings.ToLower(err.Error())
	markers := []string{
		"not found",
		"not_found",
		"no such thread",
		"no such session",
		"unknown thread",
		"unknown session",
		"does not exist",
		"session expired",
		"thread expired",
		"could not find thread",
		"could not find session",
		"cannot find thread",
		"cannot find session",
	}
	for _, m := range markers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}
