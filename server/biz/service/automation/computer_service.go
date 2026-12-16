package automation

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// ComputerServiceConfig configures ComputerService and its four safety layers.
type ComputerServiceConfig struct {
	ElloHome       string
	Dispatcher     HostBridgeDispatcher
	Permissions    PermissionEvaluator
	Inbox          InboxStore
	SecretResolver SecretResolver
	Redactor       *eventbus.SecretRedactor
	ScreenBounds   *ScreenRegionBounds
	RateLimiter    *ComputerRateLimiter
	AuditLog       *ComputerAuditLog
	LookupEnv      func(string) (string, bool)
	Clock          func() time.Time
	Logger         *slog.Logger
}

// ComputerService enforces the four-layer Computer Use safety control plane:
//  1. Target host capability routing (macos_computer_use; honest 503 offline);
//  2. App/bundle/window L3 blocklist, screen region/input bounds, and normalized
//     dangerous hotkey filtering;
//  3. Fail-Closed HITL approval gate via PermissionEvaluator + InboxStore;
//  4. Sliding-window rate limiting, SecretRedactor scrubbing, three-state
//     verification, and redacted audit recording.
type ComputerService struct {
	toggle         *ComputerToggleStore
	dispatcher     HostBridgeDispatcher
	permissions    PermissionEvaluator
	inbox          InboxStore
	secretResolver SecretResolver
	redactor       *eventbus.SecretRedactor
	screenBounds   *ScreenRegionBounds
	rateLimiter    *ComputerRateLimiter
	auditLog       *ComputerAuditLog
	clock          func() time.Time
	logger         *slog.Logger
}

// NewComputerService constructs a ComputerService enforcing all four layers.
func NewComputerService(cfg ComputerServiceConfig) *ComputerService {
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
	return &ComputerService{
		toggle:         NewComputerToggleStore(cfg.ElloHome, cfg.LookupEnv, clock),
		dispatcher:     cfg.Dispatcher,
		permissions:    cfg.Permissions,
		inbox:          cfg.Inbox,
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
func (s *ComputerService) RecentAuditEntries() []ComputerAuditEntry {
	return s.auditLog.Entries()
}

// GetToggleState returns the current default-off Computer Use toggle state.
func (s *ComputerService) GetToggleState() ComputerConfigState {
	return s.toggle.ReadState()
}

// SetEnabled enables or disables the persisted Computer Use master toggle.
func (s *ComputerService) SetEnabled(enabled bool) (ComputerConfigState, error) {
	return s.toggle.WriteEnabled(enabled)
}

// GetStatus queries an online macos_computer_use host for cua-driver status
// and macOS TCC permissions without faking online state.
func (s *ComputerService) GetStatus(ctx context.Context, preferredHostID string) ComputerStatusResult {
	toggle := s.toggle.ReadState()
	host, err := ResolveComputerRoute(s.dispatcher, preferredHostID)
	if err != nil {
		msg := err.Error()
		return ComputerStatusResult{
			Enabled:           toggle.Enabled,
			ToggleSource:      toggle.Source,
			ConfigPath:        toggle.ConfigPath,
			DesktopHostOnline: false,
			Driver:            "cua-driver",
			License:           "MIT",
			Embedded:          true,
			Available:         false,
			Permissions:       ComputerPermissionsStatus{Guidance: DefaultPermissionsGuidance()},
			Error:             &msg,
		}
	}
	raw, err := s.dispatcher.CallHost(ctx, host.HostID, "computer.status", struct{}{}, 10*time.Second)
	if err != nil {
		msg := sanitizeText(s.redactor, err.Error(), nil)
		return ComputerStatusResult{
			Enabled:           toggle.Enabled,
			ToggleSource:      toggle.Source,
			ConfigPath:        toggle.ConfigPath,
			DesktopHostOnline: true,
			HostID:            &host.HostID,
			Driver:            "cua-driver",
			License:           "MIT",
			Embedded:          true,
			Available:         false,
			Permissions:       ComputerPermissionsStatus{Guidance: DefaultPermissionsGuidance()},
			Error:             &msg,
		}
	}
	return buildComputerStatusResult(s.redactor, toggle, host.HostID, firstNonEmpty(host.Lease.Platform, host.OS), raw)
}

// ListApps queries running desktop applications and strips any L3-protected
// applications or security prompt windows from the response.
func (s *ComputerService) ListApps(
	ctx context.Context,
	runningOnly, includeWindows bool,
	execCtx ComputerExecutionContext,
) (ComputerAppsResult, error) {
	normCtx := execCtx.Normalized()
	if err := s.requireEnabled(); err != nil {
		s.recordAudit(normCtx, "computer.apps", "apps", "", "blocked", err, nil)
		return ComputerAppsResult{}, err
	}
	if err := s.rateLimiter.Allow(normCtx.CallerKey); err != nil {
		s.recordAudit(normCtx, "computer.apps", "apps", "", "rate_limited", err, nil)
		return ComputerAppsResult{}, err
	}
	host, err := ResolveComputerRoute(s.dispatcher, derefStr(normCtx.PreferredHostID))
	if err != nil {
		s.recordAudit(normCtx, "computer.apps", "apps", "", "unavailable", err, nil)
		return ComputerAppsResult{}, err
	}
	params := struct {
		RunningOnly    bool `json:"running_only"`
		IncludeWindows bool `json:"include_windows"`
	}{RunningOnly: runningOnly, IncludeWindows: includeWindows}
	raw, err := s.dispatcher.CallHost(ctx, host.HostID, "computer.apps", params, 15*time.Second)
	if err != nil {
		translated := s.translateRPCError(err, "apps", nil)
		s.recordAudit(normCtx, "computer.apps", "apps", host.HostID, "error", translated, nil)
		return ComputerAppsResult{}, translated
	}

	var resp wireComputerApps
	_ = json.Unmarshal(raw, &resp)
	ok := resp.OK == nil || *resp.OK
	s.recordAudit(normCtx, "computer.apps", "apps", host.HostID, "ok", nil, nil)
	return ComputerAppsResult{
		OK:           ok,
		Driver:       "cua-driver",
		HostID:       &host.HostID,
		Permissions:  parseComputerPermissions(resp.Permissions),
		Apps:         filterSafeApps(resp.Apps),
		ErrorCode:    nonEmptyStrPtr(resp.ErrorCode),
		ErrorMessage: redactedStrPtr(s.redactor, resp.ErrorMessage, nil),
	}, nil
}

// CaptureSnapshot captures a target window's accessibility tree after L3 and
// HITL policy checks, masking password fields and scrubbing secrets.
func (s *ComputerService) CaptureSnapshot(
	ctx context.Context,
	req ComputerSnapshotRequest,
	execCtx ComputerExecutionContext,
) (ComputerSnapshotResult, error) {
	normCtx := execCtx.Normalized()
	if err := s.preflightComputerRead(req.Validate(), derefStr(req.App), derefStr(req.BundleID), normCtx, "computer.snapshot", "snapshot"); err != nil {
		return ComputerSnapshotResult{}, err
	}
	allowed, _, denyReason, err := s.checkApprovalGate(
		ctx, "computer_state", firstNonEmpty(derefStr(req.App), derefStr(req.BundleID), "Window"),
		firstNonEmpty(derefStr(req.BundleID), derefStr(req.App), "window"),
		false, false, "Read accessibility snapshot", req, normCtx,
	)
	if err != nil {
		s.recordAudit(normCtx, "computer.snapshot", "snapshot", "", "blocked", err, nil)
		return ComputerSnapshotResult{}, err
	}
	if !allowed {
		code := "PERMISSION_DENIED"
		msg := firstNonEmpty(denyReason, "Computer snapshot requires approval or was denied.")
		return ComputerSnapshotResult{
			OK: false, Driver: "cua-driver", AppName: req.App, BundleID: req.BundleID, WindowID: req.WindowID,
			Elements: []ComputerSnapshotElement{}, ErrorCode: &code, ErrorMessage: &msg,
		}, nil
	}

	host, err := ResolveComputerRoute(s.dispatcher, derefStr(normCtx.PreferredHostID))
	if err != nil {
		s.recordAudit(normCtx, "computer.snapshot", "snapshot", "", "unavailable", err, nil)
		return ComputerSnapshotResult{}, err
	}
	rpcParams := req
	if rpcParams.MaxElements == 0 {
		rpcParams.MaxElements = 200
	}
	raw, err := s.dispatcher.CallHost(ctx, host.HostID, "computer.snapshot", rpcParams, 20*time.Second)
	if err != nil {
		translated := s.translateRPCError(err, "snapshot", nil)
		s.recordAudit(normCtx, "computer.snapshot", "snapshot", host.HostID, "error", translated, nil)
		return ComputerSnapshotResult{}, translated
	}
	return s.parseSnapshotResponse(normCtx, host.HostID, req, raw)
}

func (s *ComputerService) parseSnapshotResponse(
	normCtx ComputerExecutionContext,
	hostID string,
	req ComputerSnapshotRequest,
	raw json.RawMessage,
) (ComputerSnapshotResult, error) {
	var resp wireComputerSnapshot
	_ = json.Unmarshal(raw, &resp)
	appName := firstNonEmpty(resp.AppName, derefStr(req.App))
	bundleID := firstNonEmpty(resp.BundleID, derefStr(req.BundleID))
	if err := AssertNotL3BlockedTarget(appName, bundleID, resp.WindowTitle); err != nil {
		s.recordAudit(normCtx, "computer.snapshot", "snapshot", hostID, "blocked", err, nil)
		return ComputerSnapshotResult{}, err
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
	s.recordAudit(normCtx, "computer.snapshot", "snapshot", hostID, "ok", nil, nil)
	return ComputerSnapshotResult{
		OK:                resp.OK == nil || *resp.OK,
		Driver:            "cua-driver",
		HostID:            &hostID,
		SnapshotID:        nonEmptyStrPtr(resp.SnapshotID),
		PID:               resp.PID,
		WindowID:          nonEmptyStrPtr(firstNonEmpty(resp.WindowID, derefStr(req.WindowID))),
		AppName:           nonEmptyStrPtr(appName),
		BundleID:          nonEmptyStrPtr(bundleID),
		WindowTitle:       sanitizeText(s.redactor, resp.WindowTitle, nil),
		TreeMarkdown:      sanitizeText(s.redactor, resp.TreeMarkdown, nil),
		Elements:          elements,
		ElementCount:      elemCount,
		TotalElementCount: totalCount,
		Degraded:          resp.Degraded,
		DegradedReason:    redactedStrPtr(s.redactor, resp.DegradedReason, nil),
		Truncated:         resp.Truncated,
		TruncationHint:    redactedStrPtr(s.redactor, resp.TruncationHint, nil),
		ErrorCode:         nonEmptyStrPtr(resp.ErrorCode),
		ErrorMessage:      redactedStrPtr(s.redactor, resp.ErrorMessage, nil),
	}, nil
}

func (s *ComputerService) preflightComputerRead(
	validateErr error,
	appName, bundleID string,
	normCtx ComputerExecutionContext,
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

func (s *ComputerService) requireEnabled() error {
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

func (s *ComputerService) resolveHostPlatform(preferredHostID string) string {
	host, err := ResolveComputerRoute(s.dispatcher, preferredHostID)
	if err != nil {
		return ""
	}
	return firstNonEmpty(host.Lease.Platform, host.OS)
}
