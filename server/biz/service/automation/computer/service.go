package computer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	botinbox "github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// ServiceConfig configures Service and its four safety layers.
type ServiceConfig struct {
	ElloHome       string
	Dispatcher     ports.HostBridgeDispatcher
	Permissions    ports.PermissionEvaluator
	Inbox          ports.InboxStore
	Waiters        *botinbox.AskWaiterRegistry
	SecretResolver ports.SecretResolver
	Redactor       *eventbus.SecretRedactor
	ScreenBounds   *ScreenRegionBounds
	RateLimiter    *RateLimiter
	AuditLog       *AuditLog
	LookupEnv      func(string) (string, bool)
	Clock          func() time.Time
	Logger         *slog.Logger
}

// Service enforces the four-layer Computer Use safety control plane.
type Service struct {
	toggle         *ToggleStore
	dispatcher     ports.HostBridgeDispatcher
	permissions    ports.PermissionEvaluator
	inbox          ports.InboxStore
	waiters        *botinbox.AskWaiterRegistry
	approvals      *ports.ApprovalCoordinator
	secretResolver ports.SecretResolver
	redactor       *eventbus.SecretRedactor
	screenBounds   *ScreenRegionBounds
	rateLimiter    *RateLimiter
	auditLog       *AuditLog
	clock          func() time.Time
	logger         *slog.Logger
}

// NewComputerService constructs a Service enforcing all four layers.
func NewComputerService(cfg ServiceConfig) *Service {
	clock := cfg.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	redactor := cfg.Redactor
	if redactor == nil {
		redactor = eventbus.NewSecretRedactor()
	}
	limiter := cfg.RateLimiter
	if limiter == nil {
		limiter = NewComputerRateLimiter(30, time.Minute, clock)
	}
	audit := cfg.AuditLog
	if audit == nil {
		audit = NewComputerAuditLog(defaultAuditCap, redactor)
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		toggle:         NewComputerToggleStore(cfg.ElloHome, cfg.LookupEnv, clock),
		dispatcher:     cfg.Dispatcher,
		permissions:    cfg.Permissions,
		inbox:          cfg.Inbox,
		waiters:        cfg.Waiters,
		approvals:      ports.NewApprovalCoordinator(clock),
		secretResolver: cfg.SecretResolver,
		redactor:       redactor,
		screenBounds:   cfg.ScreenBounds,
		rateLimiter:    limiter,
		auditLog:       audit,
		clock:          clock,
		logger:         logger,
	}
}

// RecentAuditEntries returns a copy of recorded redacted audit entries.
func (s *Service) RecentAuditEntries() []AuditEntry {
	return s.auditLog.Entries()
}

// GetToggleState returns the current default-off Computer Use toggle state.
func (s *Service) GetToggleState() ConfigState {
	return s.toggle.ReadState()
}

// SetEnabled enables or disables the persisted Computer Use master toggle.
func (s *Service) SetEnabled(enabled bool) (ConfigState, error) {
	return s.toggle.WriteEnabled(enabled)
}

// GetStatus queries an online macos_computer_use host for cua-driver status
// and OS permissions without faking online state or ignoring malformed JSON.
func (s *Service) GetStatus(ctx context.Context, preferredHostID string) StatusResult {
	toggle := s.toggle.ReadState()
	host, err := ports.ResolveComputerRoute(s.dispatcher, preferredHostID)
	if err != nil {
		msg := err.Error()
		return StatusResult{
			Enabled:           toggle.Enabled,
			ToggleSource:      toggle.Source,
			ConfigPath:        toggle.ConfigPath,
			DesktopHostOnline: false,
			Driver:            "cua-driver",
			License:           "MIT",
			Embedded:          true,
			Available:         false,
			Permissions:       PermissionsStatus{Guidance: DefaultPermissionsGuidance()},
			Error:             &msg,
		}
	}
	raw, err := s.dispatcher.CallHost(ctx, host.HostID, "computer.status", struct{}{}, 10*time.Second)
	if err != nil {
		msg := ports.SanitizeText(s.redactor, err.Error(), nil)
		return StatusResult{
			Enabled:           toggle.Enabled,
			ToggleSource:      toggle.Source,
			ConfigPath:        toggle.ConfigPath,
			DesktopHostOnline: true,
			HostID:            &host.HostID,
			Driver:            "cua-driver",
			License:           "MIT",
			Embedded:          true,
			Available:         false,
			Permissions:       PermissionsStatus{Guidance: DefaultPermissionsGuidance()},
			Error:             &msg,
		}
	}
	return buildComputerStatusResult(s.redactor, toggle, host.HostID, ports.FirstNonEmpty(host.Lease.Platform, host.OS), raw)
}

// ListApps queries running desktop applications and strips any L3-protected
// applications or security prompt windows from the response. Malformed JSON or
// missing "ok": true fails closed.
func (s *Service) ListApps(
	ctx context.Context,
	runningOnly, includeWindows bool,
	execCtx ExecutionContext,
) (AppsResult, error) {
	normCtx := execCtx.Normalized()
	if err := s.requireEnabled(); err != nil {
		s.recordAudit(normCtx, "computer.apps", "apps", "", "blocked", err, nil)
		return AppsResult{}, err
	}
	if err := s.rateLimiter.Allow(normCtx.CallerKey); err != nil {
		s.recordAudit(normCtx, "computer.apps", "apps", "", "rate_limited", err, nil)
		return AppsResult{}, err
	}
	host, err := ports.ResolveComputerRoute(s.dispatcher, ports.DerefStr(normCtx.PreferredHostID))
	if err != nil {
		s.recordAudit(normCtx, "computer.apps", "apps", "", "unavailable", err, nil)
		return AppsResult{}, err
	}
	params := struct {
		RunningOnly    bool `json:"running_only"`
		IncludeWindows bool `json:"include_windows"`
	}{RunningOnly: runningOnly, IncludeWindows: includeWindows}
	raw, err := s.dispatcher.CallHost(ctx, host.HostID, "computer.apps", params, 15*time.Second)
	if err != nil {
		translated := s.translateRPCError(err, "apps", nil)
		s.recordAudit(normCtx, "computer.apps", "apps", host.HostID, "error", translated, nil)
		return AppsResult{}, translated
	}

	var resp wireComputerApps
	if err := decodeComputerRPCResponse(raw, &resp, "computer.apps"); err != nil {
		s.recordAudit(normCtx, "computer.apps", "apps", host.HostID, "error", err, nil)
		return AppsResult{}, err
	}
	ok := resp.OK != nil && *resp.OK
	s.recordAudit(normCtx, "computer.apps", "apps", host.HostID, "ok", nil, nil)
	return AppsResult{
		OK:           ok,
		Driver:       "cua-driver",
		HostID:       &host.HostID,
		Permissions:  parseComputerPermissions(resp.Permissions),
		Apps:         filterSafeApps(resp.Apps),
		ErrorCode:    ports.NonEmptyStrPtr(resp.ErrorCode),
		ErrorMessage: ports.RedactedStrPtr(s.redactor, resp.ErrorMessage, nil),
	}, nil
}

// CaptureSnapshot captures a target window's accessibility tree after L3 and
// HITL policy checks, masking password fields, scrubbing secrets, and failing
// closed on malformed RPC responses or post-response L3 window titles.
func (s *Service) CaptureSnapshot(
	ctx context.Context,
	req SnapshotRequest,
	execCtx ExecutionContext,
) (SnapshotResult, error) {
	normCtx := execCtx.Normalized()
	if err := s.preflightComputerRead(req.Validate(), ports.DerefStr(req.App), ports.DerefStr(req.BundleID), normCtx, "computer.snapshot", "snapshot"); err != nil {
		return SnapshotResult{}, err
	}
	outcome, err := s.checkApprovalGate(
		ctx, "computer_state", ports.FirstNonEmpty(ports.DerefStr(req.App), ports.DerefStr(req.BundleID), "Window"),
		ports.FirstNonEmpty(ports.DerefStr(req.BundleID), ports.DerefStr(req.App), "window"),
		false, false, "Read accessibility snapshot", req, normCtx,
	)
	if err != nil {
		s.recordAudit(normCtx, "computer.snapshot", "snapshot", "", "blocked", err, nil)
		return SnapshotResult{}, err
	}
	if !outcome.Allowed {
		code := "PERMISSION_DENIED"
		if outcome.ApprovalRequired {
			code = "APPROVAL_REQUIRED"
		}
		msg := ports.FirstNonEmpty(outcome.Reason, "Computer snapshot requires approval or was denied.")
		return SnapshotResult{
			OK: false, Driver: "cua-driver", AppName: req.App, BundleID: req.BundleID, WindowID: req.WindowID,
			Elements: []SnapshotElement{}, ErrorCode: &code, ErrorMessage: &msg,
		}, nil
	}

	host, err := ports.ResolveComputerRoute(s.dispatcher, ports.DerefStr(normCtx.PreferredHostID))
	if err != nil {
		s.recordAudit(normCtx, "computer.snapshot", "snapshot", "", "unavailable", err, nil)
		return SnapshotResult{}, err
	}
	rpcParams := req
	if rpcParams.MaxElements == 0 {
		rpcParams.MaxElements = 200
	}
	raw, err := s.dispatcher.CallHost(ctx, host.HostID, "computer.snapshot", rpcParams, 20*time.Second)
	if err != nil {
		translated := s.translateRPCError(err, "snapshot", nil)
		s.recordAudit(normCtx, "computer.snapshot", "snapshot", host.HostID, "error", translated, nil)
		return SnapshotResult{}, translated
	}

	var resp wireComputerSnapshot
	if err := decodeComputerRPCResponse(raw, &resp, "computer.snapshot"); err != nil {
		s.recordAudit(normCtx, "computer.snapshot", "snapshot", host.HostID, "error", err, nil)
		return SnapshotResult{}, err
	}
	appName := ports.FirstNonEmpty(resp.AppName, ports.DerefStr(req.App))
	bundleID := ports.FirstNonEmpty(resp.BundleID, ports.DerefStr(req.BundleID))
	if err := AssertNotL3BlockedTarget(appName, bundleID, resp.WindowTitle); err != nil {
		s.recordAudit(normCtx, "computer.snapshot", "snapshot", host.HostID, "blocked", err, nil)
		return SnapshotResult{}, err
	}
	elements := sanitizeSnapshotElements(s.redactor, resp.Elements)
	elemCount := len(elements)
	if resp.ElementCount > 0 {
		elemCount = resp.ElementCount
	}
	totalCount := elemCount
	if resp.TotalElementCount > 0 {
		totalCount = resp.TotalElementCount
	}
	s.recordAudit(normCtx, "computer.snapshot", "snapshot", host.HostID, "ok", nil, nil)
	return SnapshotResult{
		OK:                resp.OK != nil && *resp.OK,
		Driver:            "cua-driver",
		HostID:            &host.HostID,
		SnapshotID:        ports.NonEmptyStrPtr(resp.SnapshotID),
		PID:               resp.PID,
		WindowID:          ports.NonEmptyStrPtr(ports.FirstNonEmpty(resp.WindowID, ports.DerefStr(req.WindowID))),
		AppName:           ports.NonEmptyStrPtr(appName),
		BundleID:          ports.NonEmptyStrPtr(bundleID),
		WindowTitle:       ports.SanitizeText(s.redactor, resp.WindowTitle, nil),
		TreeMarkdown:      ports.SanitizeText(s.redactor, resp.TreeMarkdown, nil),
		Elements:          elements,
		ElementCount:      elemCount,
		TotalElementCount: totalCount,
		Degraded:          resp.Degraded,
		DegradedReason:    ports.RedactedStrPtr(s.redactor, resp.DegradedReason, nil),
		Truncated:         resp.Truncated,
		TruncationHint:    ports.RedactedStrPtr(s.redactor, resp.TruncationHint, nil),
		ErrorCode:         ports.NonEmptyStrPtr(resp.ErrorCode),
		ErrorMessage:      ports.RedactedStrPtr(s.redactor, resp.ErrorMessage, nil),
	}, nil
}

// CaptureScreenshot captures a window or desktop screenshot after enforcing
// master toggle, L3 target blocklist, rate limit, HITL approval gate (desktop
// scope requires foreground approval), capability routing, strict RPC decode,
// and post-response L3 window title inspection.
func (s *Service) CaptureScreenshot(
	ctx context.Context,
	req ScreenshotRequest,
	execCtx ExecutionContext,
) (ScreenshotResult, error) {
	normCtx := execCtx.Normalized()
	if err := s.preflightComputerRead(req.Validate(), ports.DerefStr(req.App), ports.DerefStr(req.BundleID), normCtx, "computer.screenshot", "screenshot"); err != nil {
		return ScreenshotResult{}, err
	}
	scope := req.EffectiveScope()
	requiresFG := scope == ScopeDesktop
	toolName := "computer_state"
	if requiresFG {
		toolName = "computer_foreground"
	}
	outcome, err := s.checkApprovalGate(
		ctx, toolName, ports.FirstNonEmpty(ports.DerefStr(req.App), ports.DerefStr(req.BundleID), "Desktop"),
		ports.FirstNonEmpty(ports.DerefStr(req.BundleID), ports.DerefStr(req.App), "desktop"),
		requiresFG, false, fmt.Sprintf("Capture %s screenshot", scope), req, normCtx,
	)
	if err != nil {
		s.recordAudit(normCtx, "computer.screenshot", "screenshot", "", "blocked", err, nil)
		return ScreenshotResult{}, err
	}
	if !outcome.Allowed {
		code := "PERMISSION_DENIED"
		if outcome.ApprovalRequired {
			code = "APPROVAL_REQUIRED"
		}
		msg := ports.FirstNonEmpty(outcome.Reason, "Computer screenshot requires approval or was denied.")
		return ScreenshotResult{
			OK: false, Driver: "cua-driver", Scope: scope, AppName: req.App, BundleID: req.BundleID, WindowID: req.WindowID,
			ApprovalRequired: outcome.ApprovalRequired, ApprovalInboxItemID: outcome.ApprovalInboxItemID,
			ErrorCode: &code, ErrorMessage: &msg,
		}, nil
	}

	host, err := ports.ResolveComputerRoute(s.dispatcher, ports.DerefStr(normCtx.PreferredHostID))
	if err != nil {
		s.recordAudit(normCtx, "computer.screenshot", "screenshot", "", "unavailable", err, nil)
		return ScreenshotResult{}, err
	}
	rpcParams := req
	rpcParams.Scope = scope
	raw, err := s.dispatcher.CallHost(ctx, host.HostID, "computer.screenshot", rpcParams, 20*time.Second)
	if err != nil {
		translated := s.translateRPCError(err, "screenshot", nil)
		s.recordAudit(normCtx, "computer.screenshot", "screenshot", host.HostID, "error", translated, nil)
		return ScreenshotResult{}, translated
	}

	var resp wireComputerScreenshot
	if err := decodeComputerRPCResponse(raw, &resp, "computer.screenshot"); err != nil {
		s.recordAudit(normCtx, "computer.screenshot", "screenshot", host.HostID, "error", err, nil)
		return ScreenshotResult{}, err
	}
	appName := ports.FirstNonEmpty(resp.AppName, ports.DerefStr(req.App))
	bundleID := ports.FirstNonEmpty(resp.BundleID, ports.DerefStr(req.BundleID))
	if err := AssertNotL3BlockedTarget(appName, bundleID, resp.WindowTitle); err != nil {
		s.recordAudit(normCtx, "computer.screenshot", "screenshot", host.HostID, "blocked", err, nil)
		return ScreenshotResult{}, err
	}
	s.recordAudit(normCtx, "computer.screenshot", "screenshot", host.HostID, "ok", nil, nil)
	return ScreenshotResult{
		OK:           resp.OK != nil && *resp.OK,
		Driver:       "cua-driver",
		HostID:       &host.HostID,
		Scope:        scope,
		PID:          resp.PID,
		WindowID:     ports.NonEmptyStrPtr(ports.FirstNonEmpty(resp.WindowID, ports.DerefStr(req.WindowID))),
		AppName:      ports.NonEmptyStrPtr(appName),
		BundleID:     ports.NonEmptyStrPtr(bundleID),
		WindowTitle:  ports.SanitizeText(s.redactor, resp.WindowTitle, nil),
		MimeType:     ports.FirstNonEmpty(resp.MimeType, "image/png"),
		DataBase64:   resp.DataBase64,
		Width:        resp.Width,
		Height:       resp.Height,
		FrameValid:   resp.FrameValid,
		ErrorCode:    ports.NonEmptyStrPtr(resp.ErrorCode),
		ErrorMessage: ports.RedactedStrPtr(s.redactor, resp.ErrorMessage, nil),
	}, nil
}

// ExecuteAction runs all four Computer Use safety layers in order before
// dispatching computer.action to a capable macos_computer_use host.
func (s *Service) ExecuteAction(
	ctx context.Context,
	req ActionRequest,
	execCtx ExecutionContext,
) (ActionResult, error) {
	normCtx := execCtx.Normalized()
	if err := req.Validate(); err != nil {
		return ActionResult{}, err
	}
	auditArgs, _ := json.Marshal(req.BuildSafeAudit())

	if err := s.checkActionPreDispatchGuards(req, normCtx, auditArgs); err != nil {
		return ActionResult{}, err
	}

	// Layer 3: Fail-Closed HITL approval gate.
	requiresFG := RequiresL2ForegroundApproval(req)
	targetLabel := ports.FirstNonEmpty(ports.DerefStr(req.App), ports.DerefStr(req.BundleID), "Desktop")
	toolName := "computer_act"
	if requiresFG {
		toolName = "computer_foreground"
	}
	summary := fmt.Sprintf("computer %s on %s (scope=%s, delivery=%s)", req.Action, targetLabel, req.EffectiveScope(), req.EffectiveDeliveryMode())
	outcome, err := s.checkApprovalGate(
		ctx, toolName, ports.FirstNonEmpty(ports.DerefStr(req.App), targetLabel), ports.FirstNonEmpty(ports.DerefStr(req.BundleID), targetLabel),
		requiresFG, true, summary, req.BuildSafeAudit(), normCtx,
	)
	if err != nil {
		s.recordAudit(normCtx, "computer.action", string(req.Action), "", "blocked", err, auditArgs)
		return ActionResult{}, err
	}
	if !outcome.Allowed {
		auditOutcome := "denied"
		if outcome.ApprovalRequired {
			auditOutcome = "approval_required"
		}
		s.recordAudit(normCtx, "computer.action", string(req.Action), "", auditOutcome, nil, auditArgs)
		return approvalBlockedComputerResult(req, outcome.ApprovalRequired, outcome.ApprovalInboxItemID, outcome.Reason), nil
	}

	// Layer 1: Honest capability routing (macos_computer_use required; offline -> 503).
	host, err := ports.ResolveComputerRoute(s.dispatcher, ports.DerefStr(normCtx.PreferredHostID))
	if err != nil {
		s.recordAudit(normCtx, "computer.action", string(req.Action), "", "unavailable", err, auditArgs)
		return ActionResult{}, err
	}
	return s.dispatchComputerAction(ctx, host, req, normCtx, auditArgs)
}

func (s *Service) checkActionPreDispatchGuards(
	req ActionRequest,
	normCtx ExecutionContext,
	auditArgs json.RawMessage,
) error {
	if err := s.requireEnabled(); err != nil {
		s.recordAudit(normCtx, "computer.action", string(req.Action), "", "blocked", err, auditArgs)
		return err
	}
	if err := AssertNotL3BlockedTarget(ports.DerefStr(req.App), ports.DerefStr(req.BundleID), ""); err != nil {
		s.recordAudit(normCtx, "computer.action", string(req.Action), "", "blocked", err, auditArgs)
		return err
	}
	if err := ValidateComputerInputBounds(req, s.screenBounds); err != nil {
		s.recordAudit(normCtx, "computer.action", string(req.Action), "", "blocked", err, auditArgs)
		return err
	}
	if req.Action == ComputerActionHotkey || req.Action == ComputerActionPress || len(req.Keys) > 0 || req.Key != nil || len(req.Modifiers) > 0 {
		hostPlatform := s.resolveHostPlatform(ports.DerefStr(normCtx.PreferredHostID))
		if err := AssertNotBlockedHotkey(req.Keys, req.Key, req.Modifiers, hostPlatform); err != nil {
			s.recordAudit(normCtx, "computer.action", string(req.Action), "", "blocked", err, auditArgs)
			return err
		}
	}
	if err := s.rateLimiter.Allow(normCtx.CallerKey); err != nil {
		s.recordAudit(normCtx, "computer.action", string(req.Action), "", "rate_limited", err, auditArgs)
		return err
	}
	return nil
}

func (s *Service) dispatchComputerAction(
	ctx context.Context,
	host protocol.HostInfo,
	req ActionRequest,
	execCtx ExecutionContext,
	auditArgs json.RawMessage,
) (ActionResult, error) {
	resolvedSecret, hasSecret, err := s.resolveComputerSecret(ctx, req.SecretRef)
	if err != nil {
		s.recordAudit(execCtx, "computer.action", string(req.Action), host.HostID, "error", err, auditArgs)
		return ActionResult{}, err
	}

	effectiveText, effectiveValue := applyComputerSecret(req, resolvedSecret, hasSecret)
	isSensitive := req.SecretRef != nil || req.SensitiveInput
	extraSecrets := collectSensitiveInputs(resolvedSecret, hasSecret, isSensitive, effectiveText, effectiveValue)

	rpcParams := buildWireComputerActionParams(req, effectiveText, effectiveValue)
	raw, err := s.dispatcher.CallHost(ctx, host.HostID, "computer.action", rpcParams, 30*time.Second)
	if err != nil {
		translated := s.translateRPCError(err, string(req.Action), extraSecrets)
		s.recordAudit(execCtx, "computer.action", string(req.Action), host.HostID, "error", translated, auditArgs, extraSecrets...)
		return ActionResult{}, translated
	}

	return s.finalizeComputerActionResponse(host.HostID, req, effectiveValue, isSensitive, extraSecrets, execCtx, auditArgs, raw)
}

func (s *Service) finalizeComputerActionResponse(
	hostID string,
	req ActionRequest,
	effectiveValue *string,
	isSensitive bool,
	extraSecrets []string,
	execCtx ExecutionContext,
	auditArgs json.RawMessage,
	raw json.RawMessage,
) (ActionResult, error) {
	var resp wireComputerActionResp
	if err := decodeComputerRPCResponse(raw, &resp, "computer.action"); err != nil {
		s.recordAudit(execCtx, "computer.action", string(req.Action), hostID, "error", err, auditArgs, extraSecrets...)
		return ActionResult{}, err
	}
	if strings.EqualFold(strings.TrimSpace(resp.ErrorCode), "os_security_prompt") {
		l3Err := errno.HardBlockedL3.
			WithMessage(ports.FirstNonEmpty(ports.SanitizeText(s.redactor, resp.ErrorMessage, extraSecrets), "Blocked by OS security prompt guardrail.")).
			WithDetails(map[string]string{"reason_code": "l3_os_security_prompt", "action": string(req.Action)})
		s.recordAudit(execCtx, "computer.action", string(req.Action), hostID, "blocked", l3Err, auditArgs, extraSecrets...)
		return ActionResult{}, l3Err
	}
	resolvedAppName := ports.FirstNonEmpty(resp.AppName, resp.ProcessName, ports.DerefStr(req.App))
	resolvedBundleID := ports.FirstNonEmpty(resp.BundleID, ports.DerefStr(req.BundleID))
	if err := AssertNotL3BlockedTarget(resolvedAppName, resolvedBundleID, resp.WindowTitle); err != nil {
		s.recordAudit(execCtx, "computer.action", string(req.Action), hostID, "blocked", err, auditArgs, extraSecrets...)
		return ActionResult{}, err
	}
	if resp.ProcessName != "" && resp.ProcessName != resolvedAppName {
		if err := AssertNotL3BlockedTarget(resp.ProcessName, resolvedBundleID, resp.WindowTitle); err != nil {
			s.recordAudit(execCtx, "computer.action", string(req.Action), hostID, "blocked", err, auditArgs, extraSecrets...)
			return ActionResult{}, err
		}
	}

	expectedVal := req.ExpectedValue
	if expectedVal == nil && req.Action == ComputerActionSetValue {
		expectedVal = effectiveValue
	}
	verification := NormalizeActionVerification(RawVerificationInput{
		Effect:        resp.Effect,
		Route:         resp.Route,
		DeliveryMode:  resp.DeliveryMode,
		Committed:     resp.Committed,
		ErrorCode:     resp.ErrorCode,
		ObservedValue: resp.ObservedValue,
		Evidence:      resp.Evidence,
	}, req.Action, expectedVal, isSensitive)

	if verification.State == VerificationContradicted {
		verErr := errno.Conflict.
			WithMessage(verification.Reason).
			WithDetails(map[string]string{
				"reason_code":        "VERIFICATION_FAILED",
				"action":             string(req.Action),
				"verification_state": string(verification.State),
			})
		s.recordAudit(execCtx, "computer.action", string(req.Action), hostID, "contradicted", verErr, auditArgs, extraSecrets...)
		return ActionResult{}, verErr
	}

	summary := ports.SanitizeText(s.redactor, resp.Summary, extraSecrets)
	if isSensitive {
		summary = "Sensitive input dispatched (redacted)."
	}
	ok := resp.OK != nil && *resp.OK
	s.recordAudit(execCtx, "computer.action", string(req.Action), hostID, "ok", nil, auditArgs, extraSecrets...)
	return ActionResult{
		OK:           ok,
		Driver:       "cua-driver",
		HostID:       &hostID,
		Action:       req.Action,
		AppName:      ports.NonEmptyStrPtr(ports.FirstNonEmpty(resp.AppName, ports.DerefStr(req.App))),
		BundleID:     ports.NonEmptyStrPtr(ports.FirstNonEmpty(resp.BundleID, ports.DerefStr(req.BundleID))),
		WindowID:     ports.NonEmptyStrPtr(ports.FirstNonEmpty(resp.WindowID, ports.DerefStr(req.WindowID))),
		Summary:      summary,
		Verification: verification,
		ErrorCode:    ports.NonEmptyStrPtr(resp.ErrorCode),
		ErrorMessage: ports.RedactedStrPtr(s.redactor, resp.ErrorMessage, extraSecrets),
	}, nil
}

// --- Pre-flight, Policy Gate, Audit & Strict Wire Decoding ---

func (s *Service) preflightComputerRead(
	validateErr error,
	appName, bundleID string,
	normCtx ExecutionContext,
	method, action string,
) error {
	if validateErr != nil {
		return validateErr
	}
	if err := s.requireEnabled(); err != nil {
		s.recordAudit(normCtx, method, action, "", "blocked", err, nil)
		return err
	}
	if err := AssertNotL3BlockedTarget(appName, bundleID, ""); err != nil {
		s.recordAudit(normCtx, method, action, "", "blocked", err, nil)
		return err
	}
	if err := s.rateLimiter.Allow(normCtx.CallerKey); err != nil {
		s.recordAudit(normCtx, method, action, "", "rate_limited", err, nil)
		return err
	}
	return nil
}

func (s *Service) requireEnabled() error {
	state := s.toggle.ReadState()
	if !state.Enabled {
		return errno.Forbidden.
			WithMessage("Computer Use is disabled by default. Enable it via `ello computer enable` or set ELLO_ALLOW_COMPUTER_USE=1.").
			WithDetails(map[string]string{
				"reason_code":   "COMPUTER_USE_DISABLED",
				"config_path":   state.ConfigPath,
				"toggle_source": state.Source,
			})
	}
	return nil
}

func (s *Service) resolveHostPlatform(preferredHostID string) string {
	host, err := ports.ResolveComputerRoute(s.dispatcher, preferredHostID)
	if err != nil {
		return ""
	}
	return ports.FirstNonEmpty(host.Lease.Platform, host.OS)
}

func applyComputerSecret(req ActionRequest, resolvedSecret string, hasSecret bool) (text, val *string) {
	text = req.Text
	val = req.Value
	if !hasSecret {
		return text, val
	}
	switch req.Action {
	case ComputerActionType:
		text = &resolvedSecret
	case ComputerActionSetValue:
		val = &resolvedSecret
	}
	return text, val
}

func (s *Service) resolveComputerSecret(ctx context.Context, ref *ports.SecretRef) (string, bool, error) {
	if ref == nil {
		return "", false, nil
	}
	if s.secretResolver == nil {
		return "", false, errno.SecretRefResolutionFailed.
			WithMessage(fmt.Sprintf("No secret resolver configured for %q.", ref.SecretRef)).
			WithDetails(map[string]string{"secret_ref": ref.SecretRef})
	}
	val, err := s.secretResolver.Resolve(ctx, *ref)
	if err != nil {
		return "", false, errno.SecretRefResolutionFailed.
			WithMessage(fmt.Sprintf("Failed to resolve secret reference %q.", ref.SecretRef)).
			WithDetails(map[string]string{"secret_ref": ref.SecretRef})
	}
	return val, true, nil
}

// checkApprovalGate enforces Fail-Closed Layer 3 HITL approval: a nil
// PermissionEvaluator always denies, and an ASK decision delegates to
// ApprovalCoordinator for single-use approved consumption, pending dedup,
// and optional inline AskWaiterRegistry blocking.
func (s *Service) checkApprovalGate(
	ctx context.Context,
	tool, appName, bundleID string,
	requiresForeground, isWrite bool,
	summary string,
	safeArgs any,
	execCtx ExecutionContext,
) (ports.ApprovalOutcome, error) {
	if s.permissions == nil {
		return ports.ApprovalOutcome{
			Allowed:          false,
			ApprovalRequired: false,
			Reason:           "Permission evaluator is not configured (fail-closed).",
		}, nil
	}
	writeFlag := isWrite
	decision, err := s.permissions.Enforce(
		ctx,
		execCtx.PermissionPolicy,
		execCtx.SessionPermissionMode,
		tool,
		permission.ToolInputFromAny(safeArgs),
		&permission.RiskMetadata{
			AppName:            appName,
			AppBundleID:        bundleID,
			RequiresForeground: requiresForeground,
			IsWriteAction:      &writeFlag,
		},
		execCtx.BotPermissionMode,
	)
	if err != nil {
		return ports.ApprovalOutcome{}, err
	}
	if decision.Action == permission.ActionAllow {
		return ports.ApprovalOutcome{Allowed: true}, nil
	}
	if decision.Action == permission.ActionDeny {
		return ports.ApprovalOutcome{Allowed: false, ApprovalRequired: false, Reason: decision.Reason}, nil
	}
	if s.inbox == nil {
		return ports.ApprovalOutcome{
			Allowed:          false,
			ApprovalRequired: false,
			Reason:           "HITL inbox store is not configured (fail-closed).",
		}, nil
	}
	argsRaw, err := json.Marshal(safeArgs)
	if err != nil {
		return ports.ApprovalOutcome{}, fmt.Errorf("encode computer_foreground args: %w", err)
	}
	reqFG := requiresForeground
	payloadRaw, err := json.Marshal(struct {
		AppName            string          `json:"app_name"`
		BundleID           string          `json:"bundle_id"`
		ActionSummary      string          `json:"action_summary"`
		RequiresForeground *bool           `json:"requires_foreground"`
		ActionArgs         json.RawMessage `json:"action_args"`
	}{
		AppName:            appName,
		BundleID:           bundleID,
		ActionSummary:      summary,
		RequiresForeground: &reqFG,
		ActionArgs:         argsRaw,
	})
	if err != nil {
		return ports.ApprovalOutcome{}, fmt.Errorf("encode computer_foreground payload: %w", err)
	}
	return s.approvals.Evaluate(ctx, s.inbox, s.waiters, ports.ApprovalRequest{
		Kind:            botinbox.KindComputerForeground,
		BotID:           execCtx.BotID,
		SessionID:       execCtx.SessionID,
		RunID:           execCtx.RunID,
		Title:           fmt.Sprintf("Approve computer action on %s", appName),
		Summary:         summary,
		Payload:         payloadRaw,
		DenyReason:      decision.Reason,
		WaitForApproval: execCtx.WaitForApproval,
		WaitTimeout:     execCtx.ApprovalWaitTimeout,
	})
}

func (s *Service) translateRPCError(err error, action string, extraSecrets []string) error {
	var appErr errno.ErrNo
	if errors.As(err, &appErr) {
		appErr.Message = ports.SanitizeText(s.redactor, appErr.Message, extraSecrets)
		return appErr
	}
	msg := ports.SanitizeText(s.redactor, err.Error(), extraSecrets)
	upper := strings.ToUpper(msg)
	if strings.Contains(upper, "HARD_BLOCKED_L3") || strings.Contains(upper, "OS_SECURITY_PROMPT") {
		return errno.HardBlockedL3.WithMessage(msg).WithDetails(map[string]string{"action": action})
	}
	if strings.Contains(upper, "COMPUTER_DANGEROUS_HOTKEY_BLOCKED") {
		return errno.HardBlockedL3.WithMessage(msg).WithDetails(map[string]string{
			"action":      action,
			"reason_code": "COMPUTER_DANGEROUS_HOTKEY_BLOCKED",
		})
	}
	return errno.BrowserDriverError.WithMessage(msg).WithDetails(map[string]string{
		"action":      action,
		"reason_code": "COMPUTER_DRIVER_ERROR",
	})
}

func (s *Service) recordAudit(
	execCtx ExecutionContext,
	method, action, hostID, outcome string,
	err error,
	args json.RawMessage,
	extraSecrets ...string,
) {
	entry := AuditEntry{
		At:         s.clock().UTC().Format("2006-01-02T15:04:05.000Z"),
		CallerKey:  execCtx.CallerKey,
		BotID:      execCtx.BotID,
		Method:     method,
		Action:     action,
		HostID:     hostID,
		Outcome:    outcome,
		ArgsDigest: args,
	}
	if err != nil {
		e := errno.FromError(err)
		entry.ErrorCode = e.Key
		entry.Detail = e.Message
	}
	s.auditLog.Record(entry, extraSecrets...)
}

// --- Wire DTOs & Strict Fail-Closed Decoders ---

type wireComputerPermissions struct {
	Accessibility   bool                 `json:"accessibility"`
	ScreenRecording bool                 `json:"screen_recording"`
	Granted         *bool                `json:"granted"`
	Guidance        *PermissionsGuidance `json:"guidance"`
}

type wireComputerStatus struct {
	DriverVersion string                   `json:"driver_version"`
	Embedded      *bool                    `json:"embedded"`
	Platform      string                   `json:"platform"`
	Available     bool                     `json:"available"`
	Permissions   *wireComputerPermissions `json:"permissions"`
	Error         string                   `json:"error"`
}

type wireComputerApps struct {
	OK           *bool                    `json:"ok"`
	Permissions  *wireComputerPermissions `json:"permissions"`
	Apps         []AppInfo                `json:"apps"`
	ErrorCode    string                   `json:"error_code"`
	ErrorMessage string                   `json:"error_message"`
}

type wireComputerSnapshot struct {
	OK                *bool             `json:"ok"`
	SnapshotID        string            `json:"snapshot_id"`
	PID               *int              `json:"pid"`
	WindowID          string            `json:"window_id"`
	AppName           string            `json:"app_name"`
	BundleID          string            `json:"bundle_id"`
	WindowTitle       string            `json:"window_title"`
	TreeMarkdown      string            `json:"tree_markdown"`
	Elements          []SnapshotElement `json:"elements"`
	ElementCount      int               `json:"element_count"`
	TotalElementCount int               `json:"total_element_count"`
	Degraded          bool              `json:"degraded"`
	DegradedReason    string            `json:"degraded_reason"`
	Truncated         bool              `json:"truncated"`
	TruncationHint    string            `json:"truncation_hint"`
	ErrorCode         string            `json:"error_code"`
	ErrorMessage      string            `json:"error_message"`
}

type wireComputerScreenshot struct {
	OK           *bool  `json:"ok"`
	PID          *int   `json:"pid"`
	WindowID     string `json:"window_id"`
	AppName      string `json:"app_name"`
	BundleID     string `json:"bundle_id"`
	WindowTitle  string `json:"window_title"`
	MimeType     string `json:"mime_type"`
	DataBase64   string `json:"data_base64"`
	Width        *int   `json:"width"`
	Height       *int   `json:"height"`
	FrameValid   bool   `json:"frame_valid"`
	ErrorCode    string `json:"error_code"`
	ErrorMessage string `json:"error_message"`
}

type wireComputerActionParams struct {
	Action       ActionKind      `json:"action"`
	App          *string         `json:"app"`
	BundleID     *string         `json:"bundle_id"`
	PID          *int            `json:"pid"`
	WindowID     *string         `json:"window_id"`
	Scope        Scope           `json:"scope"`
	DeliveryMode DeliveryMode    `json:"delivery_mode"`
	Ref          *string         `json:"ref"`
	X            *float64        `json:"x"`
	Y            *float64        `json:"y"`
	ToX          *float64        `json:"to_x"`
	ToY          *float64        `json:"to_y"`
	Text         *string         `json:"text"`
	Value        *string         `json:"value"`
	Key          *string         `json:"key"`
	Modifiers    []string        `json:"modifiers"`
	Keys         []string        `json:"keys"`
	Direction    ScrollDirection `json:"direction"`
	Amount       int             `json:"amount"`
}

type wireComputerActionResp struct {
	OK            *bool                  `json:"ok"`
	Effect        string                 `json:"effect"`
	Route         string                 `json:"route"`
	DeliveryMode  string                 `json:"delivery_mode"`
	Committed     string                 `json:"committed"`
	Evidence      []VerificationEvidence `json:"evidence"`
	ObservedValue *string                `json:"observed_value"`
	Summary       string                 `json:"summary"`
	AppName       string                 `json:"app_name"`
	ProcessName   string                 `json:"process_name"`
	BundleID      string                 `json:"bundle_id"`
	WindowID      string                 `json:"window_id"`
	WindowTitle   string                 `json:"window_title"`
	ErrorCode     string                 `json:"error_code"`
	ErrorMessage  string                 `json:"error_message"`
}

// decodeComputerRPCResponse strictly decodes a JSON object RPC payload,
// failing closed on empty, non-object, or malformed JSON so corrupted frames
// can never forge OK=true or bypass post-response L3 window title checks.
func decodeComputerRPCResponse(raw json.RawMessage, dst any, method string) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errno.BrowserDriverError.WithMessage(
			fmt.Sprintf("Desktop host returned non-JSON payload for %s.", method),
		).WithDetails(map[string]string{"method": method, "reason_code": "COMPUTER_DRIVER_MALFORMED_RESPONSE"})
	}
	if err := json.Unmarshal(trimmed, dst); err != nil {
		return errno.BrowserDriverError.WithMessage(
			fmt.Sprintf("Desktop host returned malformed JSON for %s: %v", method, err),
		).WithDetails(map[string]string{"method": method, "reason_code": "COMPUTER_DRIVER_MALFORMED_RESPONSE"})
	}
	return nil
}

func buildWireComputerActionParams(req ActionRequest, text, value *string) wireComputerActionParams {
	return wireComputerActionParams{
		Action:       req.Action,
		App:          req.App,
		BundleID:     req.BundleID,
		PID:          req.PID,
		WindowID:     req.WindowID,
		Scope:        req.EffectiveScope(),
		DeliveryMode: req.EffectiveDeliveryMode(),
		Ref:          req.Ref,
		X:            req.X,
		Y:            req.Y,
		ToX:          req.ToX,
		ToY:          req.ToY,
		Text:         text,
		Value:        value,
		Key:          req.Key,
		Modifiers:    nonNilSlice(req.Modifiers),
		Keys:         nonNilSlice(req.Keys),
		Direction:    req.EffectiveDirection(),
		Amount:       req.EffectiveAmount(),
	}
}

func buildComputerStatusResult(
	redactor *eventbus.SecretRedactor,
	toggle ConfigState,
	hostID, fallbackPlatform string,
	raw json.RawMessage,
) StatusResult {
	var resp wireComputerStatus
	if err := decodeComputerRPCResponse(raw, &resp, "computer.status"); err != nil {
		msg := ports.SanitizeText(redactor, err.Error(), nil)
		return StatusResult{
			Enabled:           toggle.Enabled,
			ToggleSource:      toggle.Source,
			ConfigPath:        toggle.ConfigPath,
			DesktopHostOnline: true,
			HostID:            &hostID,
			Driver:            "cua-driver",
			License:           "MIT",
			Embedded:          true,
			Platform:          ports.NonEmptyStrPtr(fallbackPlatform),
			Available:         false,
			Permissions:       PermissionsStatus{Guidance: DefaultPermissionsGuidance()},
			Error:             &msg,
		}
	}
	platform := ports.FirstNonEmpty(resp.Platform, fallbackPlatform)
	embedded := resp.Embedded == nil || *resp.Embedded
	return StatusResult{
		Enabled:           toggle.Enabled,
		ToggleSource:      toggle.Source,
		ConfigPath:        toggle.ConfigPath,
		DesktopHostOnline: true,
		HostID:            &hostID,
		Driver:            "cua-driver",
		DriverVersion:     ports.NonEmptyStrPtr(resp.DriverVersion),
		License:           "MIT",
		Embedded:          embedded,
		Platform:          ports.NonEmptyStrPtr(platform),
		Available:         resp.Available && toggle.Enabled,
		Permissions:       parseComputerPermissions(resp.Permissions),
		Error:             ports.RedactedStrPtr(redactor, resp.Error, nil),
	}
}

func parseComputerPermissions(raw *wireComputerPermissions) PermissionsStatus {
	guidance := DefaultPermissionsGuidance()
	if raw == nil {
		return PermissionsStatus{Guidance: guidance}
	}
	if raw.Guidance != nil {
		if raw.Guidance.AccessibilitySettingsURL != "" {
			guidance.AccessibilitySettingsURL = raw.Guidance.AccessibilitySettingsURL
		}
		if raw.Guidance.ScreenRecordingSettingsURL != "" {
			guidance.ScreenRecordingSettingsURL = raw.Guidance.ScreenRecordingSettingsURL
		}
		guidance.Message = ports.CloneStrPtr(raw.Guidance.Message)
	}
	granted := raw.Accessibility && raw.ScreenRecording
	if raw.Granted != nil {
		granted = *raw.Granted
	}
	return PermissionsStatus{
		Accessibility:   raw.Accessibility,
		ScreenRecording: raw.ScreenRecording,
		Granted:         granted,
		Guidance:        guidance,
	}
}

func filterSafeApps(raw []AppInfo) []AppInfo {
	out := make([]AppInfo, 0, len(raw))
	for _, app := range raw {
		if strings.TrimSpace(app.Name) == "" {
			continue
		}
		if _, _, blocked := IsL3BlockedTarget(app.Name, ports.DerefStr(app.BundleID), ""); blocked {
			continue
		}
		safeWindows := make([]WindowInfo, 0, len(app.Windows))
		for _, w := range app.Windows {
			wApp := ports.FirstNonEmpty(w.AppName, app.Name)
			if _, _, blocked := IsL3BlockedTarget(wApp, ports.DerefStr(app.BundleID), w.Title); blocked {
				continue
			}
			w.AppName = wApp
			safeWindows = append(safeWindows, w)
		}
		app.Windows = safeWindows
		out = append(out, app)
	}
	return out
}

func sanitizeSnapshotElements(redactor *eventbus.SecretRedactor, raw []SnapshotElement) []SnapshotElement {
	out := make([]SnapshotElement, 0, len(raw))
	for _, el := range raw {
		if el.IsPassword {
			mask := ports.FixedPasswordMask
			el.Value = &mask
		} else if el.Value != nil {
			clean := ports.SanitizeText(redactor, *el.Value, nil)
			el.Value = &clean
		}
		if el.Label != nil {
			clean := ports.SanitizeText(redactor, *el.Label, nil)
			el.Label = &clean
		}
		if el.Actions == nil {
			el.Actions = []string{}
		}
		out = append(out, el)
	}
	return out
}

func approvalBlockedComputerResult(req ActionRequest, approvalRequired bool, approvalID *string, denyReason string) ActionResult {
	code := "PERMISSION_DENIED"
	if approvalRequired {
		code = "APPROVAL_REQUIRED"
	}
	msg := ports.FirstNonEmpty(denyReason, "Computer action requires approval or was denied.")
	hint := "Wait for user approval in Inbox before retrying."
	if !approvalRequired {
		hint = "User denied or policy blocked this computer action."
	}
	return ActionResult{
		OK:       false,
		Driver:   "cua-driver",
		Action:   req.Action,
		AppName:  req.App,
		BundleID: req.BundleID,
		WindowID: req.WindowID,
		Verification: ActionVerification{
			State:        VerificationUnverified,
			Reason:       msg,
			Effect:       "refused",
			Route:        "policy_gate",
			DeliveryMode: string(req.EffectiveDeliveryMode()),
			FollowUpHint: &hint,
		},
		ApprovalRequired:    approvalRequired,
		ApprovalInboxItemID: approvalID,
		ErrorCode:           &code,
		ErrorMessage:        &msg,
	}
}

func collectSensitiveInputs(secret string, hasSecret, isSensitive bool, text, value *string) []string {
	out := make([]string, 0, 3)
	if hasSecret && secret != "" {
		out = append(out, secret)
	}
	if isSensitive {
		if text != nil && *text != "" {
			out = append(out, *text)
		}
		if value != nil && *value != "" {
			out = append(out, *value)
		}
	}
	return out
}

func nonNilSlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
