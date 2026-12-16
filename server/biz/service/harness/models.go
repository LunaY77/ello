// Package harness implements the unified external/native Runner interface,
// Claude Code Stream-JSON bridge, Codex JSON-RPC 2.0 bridge, AGY ACP Pool +
// Google OAuth state machine + ToS Circuit Breaker + Quota poller, and
// harness capability registry/prober.
package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// AuthMode describes how an external harness authenticates with its provider.
type AuthMode string

// Canonical AuthMode values aligned with legacy harness/models.py.
const (
	AuthModePersonalSubscription AuthMode = "personal_subscription"
	AuthModeAPIKey               AuthMode = "api_key"
	AuthModeEnterpriseADC        AuthMode = "enterprise_adc"
	AuthModeUnknown              AuthMode = "unknown"
)

// DefaultDeniedEnvNames lists sensitive host credentials stripped from child
// harness subprocess environments by default.
var DefaultDeniedEnvNames = map[string]struct{}{
	"ELLO_API_TOKEN":           {},
	"ELLO_AUTH_TOKEN":          {},
	"ELLO_SERVER_TOKEN":        {},
	"ELLO_TOKEN":               {},
	"ELLO_BRIDGE_TOKEN":        {},
	"ELLO_RUN_TOKEN":           {},
	"ELLO_SECRET":              {},
	"ELLO_SECRET_KEY":          {},
	"ELLO_ENCRYPTION_KEY":      {},
	"ELLO_MASTER_KEY":          {},
	"ELLO_KEYRING_SECRET":      {},
	"ELLO_STREAM_TICKET_SECRET": {},
	"OPENAI_API_KEY":           {},
	"ANTHROPIC_API_KEY":        {},
	"GEMINI_API_KEY":           {},
	"DEEPSEEK_API_KEY":         {},
	"LARK_APP_SECRET":          {},
	"LARK_ENCRYPT_KEY":         {},
	"LARK_VERIFICATION_TOKEN":  {},
	"ONEBOT_ACCESS_TOKEN":      {},
	"CONNECTOR_SECRET":         {},
	"CONNECTOR_TOKEN":          {},
	"LANGFUSE_PUBLIC_KEY":      {},
	"LANGFUSE_SECRET_KEY":      {},
	"AWS_SECRET_ACCESS_KEY":    {},
	"AWS_SESSION_TOKEN":        {},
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
// external harness subprocess.
type ApprovalRequest struct {
	RequestID      string
	RunID          string
	SessionID      string
	BotID          string
	HarnessID      session.HarnessID
	ToolName       string
	Arguments      map[string]any
	PermissionMode permission.Mode
	CWD            string
}

// ApprovalDecision is the verdict returned to an external harness tool prompt.
type ApprovalDecision struct {
	Approved          bool
	Reason            string
	ModifiedArguments map[string]any
}

// ApprovalBridge resolves interactive tool approval prompts via permission.Engine
// and optional human HITL callback.
type ApprovalBridge interface {
	Decide(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error)
}

// EventSink receives strongly-typed session SSE events emitted by a Runner.
type EventSink interface {
	Emit(sessionID string, eventType session.SSEEventType, harnessID session.HarnessID, runID *string, payload map[string]any)
}

// SessionBusSink adapts session.EventBus to EventSink with SecretRedactor scrubbing.
type SessionBusSink struct {
	Bus      *session.EventBus
	Redactor *eventbus.SecretRedactor
}

// Emit redacts payload and publishes it to Bus.
func (s *SessionBusSink) Emit(
	sessionID string,
	eventType session.SSEEventType,
	harnessID session.HarnessID,
	runID *string,
	payload map[string]any,
) {
	if s == nil || s.Bus == nil || s.Bus.IsClosed() {
		return
	}
	cleanPayload := payload
	if s.Redactor != nil && payload != nil {
		if m, ok := s.Redactor.RedactValue(payload, nil, nil).(map[string]any); ok {
			cleanPayload = m
		}
	}
	_, _ = s.Bus.Publish(sessionID, eventType, harnessID, runID, cleanPayload)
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
	decision, err := b.Engine.Decide(ctx, b.Policy, req.PermissionMode, req.ToolName, permission.ToolInputFromAny(req.Arguments), nil, "")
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

// NeverOverrideEnvNames lists host master credentials that must NEVER be
// injected into external harness subprocesses via overrides or extraPass.
var NeverOverrideEnvNames = map[string]struct{}{
	"ELLO_API_TOKEN":            {},
	"ELLO_AUTH_TOKEN":           {},
	"ELLO_SERVER_TOKEN":         {},
	"ELLO_TOKEN":                {},
	"ELLO_BRIDGE_TOKEN":         {},
	"ELLO_SECRET":               {},
	"ELLO_SECRET_KEY":           {},
	"ELLO_ENCRYPTION_KEY":       {},
	"ELLO_MASTER_KEY":           {},
	"ELLO_KEYRING_SECRET":       {},
	"ELLO_STREAM_TICKET_SECRET": {},
	"LANGFUSE_PUBLIC_KEY":       {},
	"LANGFUSE_SECRET_KEY":       {},
}

var deniedEnvSuffixes = []string{
	"_APP_SECRET",
	"_ENCRYPT_KEY",
	"_VERIFICATION_TOKEN",
	"_TENANT_ACCESS_TOKEN",
	"_TOKEN",
	"_SECRET",
	"_KEY",
	"_PASSWORD",
}

const minBlockedSecretValueLen = 6

func isDeniedEnvName(upper string) bool {
	if _, denied := DefaultDeniedEnvNames[upper]; denied {
		return true
	}
	if _, protected := NeverOverrideEnvNames[upper]; protected {
		return true
	}
	for _, suffix := range deniedEnvSuffixes {
		if strings.HasSuffix(upper, suffix) {
			return true
		}
	}
	return strings.HasPrefix(upper, "ELLO_") && strings.HasSuffix(upper, "_APP_ID")
}

func isEnvKeyBlocked(upper string, extraPass map[string]struct{}) bool {
	if _, protected := NeverOverrideEnvNames[upper]; protected {
		return true
	}
	if !isDeniedEnvName(upper) {
		return false
	}
	_, allowed := extraPass[upper]
	return !allowed
}

// FilterSubprocessEnv merges base and overrides, then uniformly enforces the
// host credential denylist (exact names, sensitive suffixes, never-override
// master keys, and secret-value alias fingerprinting) so overrides can never
// re-inject host secrets into external subprocesses.
func FilterSubprocessEnv(base []string, overrides map[string]string, extraPass map[string]struct{}) []string {
	blockedValues := make(map[string]struct{})
	candidates := make(map[string]string, len(base)+len(overrides))
	keyByUpper := make(map[string]string, len(base)+len(overrides))

	for _, kv := range base {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(k)
		if isEnvKeyBlocked(upper, extraPass) && len(v) >= minBlockedSecretValueLen {
			blockedValues[v] = struct{}{}
		}
		candidates[k] = v
		keyByUpper[upper] = k
	}
	for k, v := range overrides {
		upper := strings.ToUpper(k)
		if prevKey, exists := keyByUpper[upper]; exists && prevKey != k {
			delete(candidates, prevKey)
		}
		candidates[k] = v
		keyByUpper[upper] = k
	}

	out := make([]string, 0, len(candidates))
	for k, v := range candidates {
		upper := strings.ToUpper(k)
		if isEnvKeyBlocked(upper, extraPass) {
			continue
		}
		if len(v) >= minBlockedSecretValueLen {
			if _, leaked := blockedValues[v]; leaked {
				continue
			}
		}
		out = append(out, k+"="+v)
	}
	return out
}

// MarshalCanonicalJSON encodes v without HTML escaping (`&`, `<`, `>` remain literal).
func MarshalCanonicalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// RenderRunInputs flattens structured session.RunInputItem entries into plain prompt text.
func RenderRunInputs(inputs []session.RunInputItem) string {
	chunks := make([]string, 0, len(inputs))
	for _, item := range inputs {
		if t := strings.TrimSpace(item.Text); t != "" {
			chunks = append(chunks, t)
		}
	}
	return strings.Join(chunks, "\n\n")
}

// DefaultVersionProber runs `<binary> --version` with a short timeout under
// proc.TreeGuard using cmdFactory (or exec.CommandContext when nil).
func DefaultVersionProber(cmdFactory CommandFactory) VersionProber {
	return func(ctx context.Context, binary string) (bool, string) {
		if _, err := exec.LookPath(binary); err != nil && cmdFactory == nil {
			return false, ""
		}
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		stdout, stderr, _, err := runGuardedCommandOutput(
			probeCtx, cmdFactory, binary, []string{"--version"}, nil, 16*1024, 16*1024,
		)
		if err != nil {
			return false, ""
		}
		combined := strings.TrimSpace(string(stdout))
		if combined == "" {
			combined = strings.TrimSpace(string(stderr))
		}
		return true, parseSemverToken(combined)
	}
}

func parseSemverToken(raw string) string {
	fields := strings.Fields(raw)
	for _, f := range fields {
		clean := strings.TrimPrefix(strings.Trim(f, "(),[]"), "v")
		parts := strings.Split(clean, ".")
		if len(parts) >= 2 && isDigits(parts[0]) && isDigits(strings.Split(parts[1], "-")[0]) {
			return clean
		}
	}
	return strings.TrimSpace(raw)
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// VersionIsBelow compares dotted semver strings and returns true when current < minVer.
func VersionIsBelow(current, minVer string) bool {
	curParts := parseVersionInts(current)
	minParts := parseVersionInts(minVer)
	if len(curParts) == 0 || len(minParts) == 0 {
		return false
	}
	n := max(len(curParts), len(minParts))
	for i := 0; i < n; i++ {
		c, m := 0, 0
		if i < len(curParts) {
			c = curParts[i]
		}
		if i < len(minParts) {
			m = minParts[i]
		}
		if c != m {
			return c < m
		}
	}
	return false
}

func parseVersionInts(v string) []int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if v == "" {
		return nil
	}
	mainPart, _, _ := strings.Cut(v, "-")
	segs := strings.Split(mainPart, ".")
	out := make([]int, 0, len(segs))
	for _, seg := range segs {
		if !isDigits(seg) {
			return nil
		}
		val := 0
		for i := 0; i < len(seg); i++ {
			val = val*10 + int(seg[i]-'0')
		}
		out = append(out, val)
	}
	return out
}

func nowISO(clock func() time.Time) string {
	if clock == nil {
		return dal.FormatISO(time.Now().UTC())
	}
	return dal.FormatISO(clock().UTC())
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func defaultRedactor(r *eventbus.SecretRedactor) *eventbus.SecretRedactor {
	if r != nil {
		return r
	}
	return eventbus.NewSecretRedactor()
}

func defaultCmdFactory(f CommandFactory) CommandFactory {
	if f != nil {
		return f
	}
	return exec.CommandContext
}

// RunEnvBuilder optionally mints per-run subprocess environment variables (such
// as a single-run ELLO_RUN_TOKEN + ELLO_INTERNAL_URL) along with explicit
// FilterSubprocessEnv extraPass allowlist entries and a cleanup callback invoked
// when the run terminates or fails to start.
type RunEnvBuilder func(ctx context.Context, req session.RunExecRequest) (env map[string]string, extraPass map[string]struct{}, cleanup func())

// SessionRunnerBridge adapts Registry to session.RunnerPort so session.RunScheduler
// can execute runs through Claude, Codex, AGY, or Native runners without circular imports.
type SessionRunnerBridge struct {
	Registry   *Registry
	Approval   ApprovalBridge
	Redactor   *eventbus.SecretRedactor
	EnvBuilder RunEnvBuilder
}

type cleanupRunHandle struct {
	inner   RunHandle
	once    sync.Once
	cleanup func()
}

// RunID delegates to the wrapped RunHandle.
func (h *cleanupRunHandle) RunID() string { return h.inner.RunID() }

// PID delegates to the wrapped RunHandle.
func (h *cleanupRunHandle) PID() int { return h.inner.PID() }

// Steer delegates live steering to the wrapped RunHandle.
func (h *cleanupRunHandle) Steer(ctx context.Context, item session.RunInputItem) (bool, error) {
	return h.inner.Steer(ctx, item)
}

// Cancel revokes per-run credentials immediately and requests cooperative
// cancellation on the wrapped RunHandle.
func (h *cleanupRunHandle) Cancel(ctx context.Context) error {
	h.once.Do(h.cleanup)
	return h.inner.Cancel(ctx)
}

// ForceKill terminates the wrapped RunHandle and revokes per-run credentials once.
func (h *cleanupRunHandle) ForceKill(ctx context.Context) error {
	defer h.once.Do(h.cleanup)
	return h.inner.ForceKill(ctx)
}

// Wait awaits run completion on the wrapped RunHandle and revokes per-run credentials once.
func (h *cleanupRunHandle) Wait(ctx context.Context) (session.RunOutcome, error) {
	defer h.once.Do(h.cleanup)
	return h.inner.Wait(ctx)
}

// Capabilities exposes session.RunnerCapabilities for harnessID.
func (b *SessionRunnerBridge) Capabilities(harnessID session.HarnessID) session.RunnerCapabilities {
	if b == nil || b.Registry == nil {
		return session.RunnerCapabilities{}
	}
	adapter, err := b.Registry.Get(harnessID)
	if err != nil {
		return session.RunnerCapabilities{}
	}
	caps := adapter.Capabilities()
	return session.RunnerCapabilities{
		LiveSteer:           caps.LiveSteer,
		NativeRewindAnyNode: caps.NativeRewindAnyNode,
		NativeForkAtHead:    caps.NativeForkAtHead,
		NativeCompact:       caps.NativeCompact,
	}
}

// StartRun adapts session.RunExecRequest into RunRequest and launches the target adapter.
func (b *SessionRunnerBridge) StartRun(ctx context.Context, req session.RunExecRequest) (session.RunHandle, error) {
	if b == nil || b.Registry == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Harness registry is not configured.")
	}
	adapter, err := b.Registry.Get(req.HarnessID)
	if err != nil {
		return nil, err
	}
	redactor := defaultRedactor(b.Redactor)
	var sink EventSink
	if req.EventBus != nil {
		sink = &SessionBusSink{Bus: req.EventBus, Redactor: redactor}
	}
	mode := permission.Mode(req.PermissionMode)
	if mode == "" {
		mode = permission.ModeAcceptEdits
	}
	boundary := ExecutionBoundary{CWD: req.CWD}
	var cleanup func()
	if b.EnvBuilder != nil {
		env, extraPass, fn := b.EnvBuilder(ctx, req)
		boundary.Env = env
		boundary.ExtraPass = extraPass
		cleanup = fn
	}
	handle, startErr := adapter.Start(ctx, RunRequest{
		RunID:           req.RunID,
		SessionID:       req.SessionID,
		BotID:           req.BotID,
		HarnessID:       req.HarnessID,
		HarnessRef:      req.HarnessRef,
		Model:           req.Model,
		Effort:          req.Effort,
		Fast:            req.Fast,
		PermissionMode:  mode,
		HandoffMarkdown: req.HandoffMarkdown,
		Inputs:          req.Inputs,
		ToolsPolicy:     ToolsPolicy{Web: true, Browser: true, Terminal: true},
		Boundary:        boundary,
		EventSink:       sink,
		Approval:        b.Approval,
		Redactor:        redactor,
	})
	if startErr != nil {
		if cleanup != nil {
			cleanup()
		}
		return nil, startErr
	}
	if cleanup != nil {
		return &cleanupRunHandle{inner: handle, cleanup: cleanup}, nil
	}
	return handle, nil
}

func baseHostEnv() []string {
	return os.Environ()
}

func mapErrCode(err error) string {
	if err == nil {
		return ""
	}
	var e errno.ErrNo
	if errors.As(err, &e) && e.Key != "" {
		return e.Key
	}
	if strings.Contains(err.Error(), "401") {
		return errno.HarnessAuthRequired.Key
	}
	return errno.HarnessProcessError.Key
}
