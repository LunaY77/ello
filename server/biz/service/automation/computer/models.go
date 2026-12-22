// Package computer implements Ello's four-layer Computer Use safety control
// plane over native desktop hosts advertising the macos_computer_use capability.
//
// Four-Layer Safety Invariants:
//  1. Honest capability routing: requires an online desktop host advertising
//     macos_computer_use; offline or lacking hosts always return 503
//     DESKTOP_HOST_UNAVAILABLE without fabricating availability.
//  2. Non-bypassable L3 guardrails: password managers, keychains, OS security
//     prompts (macOS, Windows, and Linux), out-of-bounds coordinates, and
//     destructive cross-platform hotkeys are hard-blocked even under full_access.
//  3. Fail-closed HITL policy gate: a nil PermissionEvaluator or missing
//     InboxStore on ASK always refuses execution.
//  4. Strict RPC decoding, rate limiting (x/time/rate with bounded idle bucket
//     eviction), SecretRedactor scrubbing, honest three-state verification
//     (verified / unverified / contradicted), and redacted audit recording.
package computer

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ActionKind enumerates supported native desktop computer actions
// aligned with the cua-driver JSON-RPC payload contract.
type ActionKind string

// Canonical Computer Use action kinds.
const (
	ComputerActionClick       ActionKind = "click"
	ComputerActionDoubleClick ActionKind = "double_click"
	ComputerActionRightClick  ActionKind = "right_click"
	ComputerActionSetValue    ActionKind = "set_value"
	ComputerActionType        ActionKind = "type"
	ComputerActionPress       ActionKind = "press"
	ComputerActionHotkey      ActionKind = "hotkey"
	ComputerActionScroll      ActionKind = "scroll"
	ComputerActionDrag        ActionKind = "drag"
)

// DeliveryMode specifies background or foreground input delivery.
type DeliveryMode string

// Supported input delivery modes.
const (
	DeliveryBackground DeliveryMode = "background"
	DeliveryForeground DeliveryMode = "foreground"
)

// Scope specifies single-window or full-desktop targeting.
type Scope string

// Supported computer action scopes.
const (
	ScopeWindow  Scope = "window"
	ScopeDesktop Scope = "desktop"
)

// ScrollDirection specifies valid scroll directions.
type ScrollDirection string

// Supported scroll directions.
const (
	ScrollUp    ScrollDirection = "up"
	ScrollDown  ScrollDirection = "down"
	ScrollLeft  ScrollDirection = "left"
	ScrollRight ScrollDirection = "right"
)

// VerificationState classifies honest post-action readback verification.
type VerificationState string

// Three-state verification outcomes preventing unconfirmed UI success claims.
const (
	VerificationVerified     VerificationState = "verified"
	VerificationUnverified   VerificationState = "unverified"
	VerificationContradicted VerificationState = "contradicted"
)

// ActionVerification summarizes normalized post-action verification evidence.
type ActionVerification struct {
	State        VerificationState `json:"state"`
	Reason       string            `json:"reason"`
	Effect       string            `json:"effect"`
	Route        string            `json:"route"`
	DeliveryMode string            `json:"delivery_mode"`
	Committed    *string           `json:"committed"`
	ObservedVal  *string           `json:"observed_value"`
	ExpectedVal  *string           `json:"expected_value"`
	FollowUpHint *string           `json:"follow_up_hint"`
}

// PermissionsGuidance holds OS System Settings guidance links.
type PermissionsGuidance struct {
	AccessibilitySettingsURL   string  `json:"accessibility_settings_url"`
	ScreenRecordingSettingsURL string  `json:"screen_recording_settings_url"`
	Message                    *string `json:"message"`
}

// DefaultPermissionsGuidance returns canonical macOS TCC guidance links.
func DefaultPermissionsGuidance() PermissionsGuidance {
	return PermissionsGuidance{
		AccessibilitySettingsURL:   "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility",
		ScreenRecordingSettingsURL: "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture",
	}
}

// PermissionsStatus reports OS Accessibility and Screen Recording
// grants reported by the desktop host.
type PermissionsStatus struct {
	Accessibility   bool                `json:"accessibility"`
	ScreenRecording bool                `json:"screen_recording"`
	Granted         bool                `json:"granted"`
	Guidance        PermissionsGuidance `json:"guidance"`
}

// ConfigState records the persisted or env-driven master toggle state.
type ConfigState struct {
	Enabled    bool    `json:"enabled"`
	Source     string  `json:"source"`
	ConfigPath string  `json:"config_path"`
	UpdatedAt  *string `json:"updated_at"`
}

// StatusResult aggregates master toggle, host availability, cua-driver
// metadata, and OS permission status.
type StatusResult struct {
	Enabled           bool              `json:"enabled"`
	ToggleSource      string            `json:"toggle_source"`
	ConfigPath        string            `json:"config_path"`
	DesktopHostOnline bool              `json:"desktop_host_online"`
	HostID            *string           `json:"host_id"`
	Driver            string            `json:"driver"`
	DriverVersion     *string           `json:"driver_version"`
	License           string            `json:"license"`
	Embedded          bool              `json:"embedded"`
	Platform          *string           `json:"platform"`
	Available         bool              `json:"available"`
	Permissions       PermissionsStatus `json:"permissions"`
	Error             *string           `json:"error"`
}

// WindowBounds represents a native desktop window rectangle.
type WindowBounds struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// ScreenRegionBounds constrains allowed pointer coordinates for computer actions.
type ScreenRegionBounds struct {
	MinX float64
	MinY float64
	MaxX float64
	MaxY float64
}

// Contains reports whether (x, y) lies inside b.
func (b ScreenRegionBounds) Contains(x, y float64) bool {
	return x >= b.MinX && x <= b.MaxX && y >= b.MinY && y <= b.MaxY
}

// WindowInfo describes one visible desktop window.
type WindowInfo struct {
	WindowID   string       `json:"window_id"`
	PID        int          `json:"pid"`
	AppName    string       `json:"app_name"`
	Title      string       `json:"title"`
	IsOnScreen bool         `json:"is_on_screen"`
	Minimized  bool         `json:"minimized"`
	Bounds     WindowBounds `json:"bounds"`
}

// AppInfo describes an allowed desktop application and its windows.
type AppInfo struct {
	PID      *int         `json:"pid"`
	Name     string       `json:"name"`
	BundleID *string      `json:"bundle_id"`
	Running  bool         `json:"running"`
	Active   bool         `json:"active"`
	Windows  []WindowInfo `json:"windows"`
}

// AppsResult is returned by computer.apps after L3 filtering.
type AppsResult struct {
	OK           bool              `json:"ok"`
	Driver       string            `json:"driver"`
	HostID       *string           `json:"host_id"`
	Permissions  PermissionsStatus `json:"permissions"`
	Apps         []AppInfo         `json:"apps"`
	ErrorCode    *string           `json:"error_code"`
	ErrorMessage *string           `json:"error_message"`
}

// SnapshotElement represents one node in a window accessibility tree.
type SnapshotElement struct {
	ElementIndex int      `json:"element_index"`
	ElementToken *string  `json:"element_token"`
	Role         string   `json:"role"`
	Depth        int      `json:"depth"`
	Label        *string  `json:"label"`
	Value        *string  `json:"value"`
	Enabled      *bool    `json:"enabled"`
	Selected     *bool    `json:"selected"`
	IsPassword   bool     `json:"is_password"`
	Actions      []string `json:"actions"`
}

// SnapshotRequest requests an accessibility tree snapshot for a target window.
type SnapshotRequest struct {
	App         *string `json:"app,omitempty"`
	BundleID    *string `json:"bundle_id,omitempty"`
	PID         *int    `json:"pid,omitempty"`
	WindowID    *string `json:"window_id,omitempty"`
	Query       *string `json:"query,omitempty"`
	MaxElements int     `json:"max_elements,omitempty"`
	MaxDepth    *int    `json:"max_depth,omitempty"`
}

// Validate enforces required target selectors and element bounds.
func (r SnapshotRequest) Validate() error {
	if !hasComputerTarget(r.App, r.BundleID, r.PID, r.WindowID) {
		return errno.ValidationError.WithMessage("At least one of 'app', 'bundle_id', 'pid', or 'window_id' is required.")
	}
	if r.MaxElements != 0 && (r.MaxElements < 1 || r.MaxElements > 1000) {
		return errno.ValidationError.WithMessage("max_elements must be between 1 and 1000.")
	}
	if r.MaxDepth != nil && (*r.MaxDepth < 1 || *r.MaxDepth > 64) {
		return errno.ValidationError.WithMessage("max_depth must be between 1 and 64.")
	}
	return nil
}

// SnapshotResult is the redacted accessibility snapshot payload.
type SnapshotResult struct {
	OK                bool              `json:"ok"`
	Driver            string            `json:"driver"`
	HostID            *string           `json:"host_id"`
	SnapshotID        *string           `json:"snapshot_id"`
	PID               *int              `json:"pid"`
	WindowID          *string           `json:"window_id"`
	AppName           *string           `json:"app_name"`
	BundleID          *string           `json:"bundle_id"`
	WindowTitle       string            `json:"window_title"`
	TreeMarkdown      string            `json:"tree_markdown"`
	Elements          []SnapshotElement `json:"elements"`
	ElementCount      int               `json:"element_count"`
	TotalElementCount int               `json:"total_element_count"`
	Degraded          bool              `json:"degraded"`
	DegradedReason    *string           `json:"degraded_reason"`
	Truncated         bool              `json:"truncated"`
	TruncationHint    *string           `json:"truncation_hint"`
	ErrorCode         *string           `json:"error_code"`
	ErrorMessage      *string           `json:"error_message"`
}

// ScreenshotRequest requests a window or desktop screenshot.
type ScreenshotRequest struct {
	App               *string `json:"app,omitempty"`
	BundleID          *string `json:"bundle_id,omitempty"`
	PID               *int    `json:"pid,omitempty"`
	WindowID          *string `json:"window_id,omitempty"`
	Scope             Scope   `json:"scope,omitempty"`
	MaxImageDimension int     `json:"max_image_dimension,omitempty"`
}

// EffectiveScope returns ScopeWindow when Scope is unset.
func (r ScreenshotRequest) EffectiveScope() Scope {
	if r.Scope == "" {
		return ScopeWindow
	}
	return r.Scope
}

// Validate verifies target presence and image dimension bounds.
func (r ScreenshotRequest) Validate() error {
	scope := r.EffectiveScope()
	if scope != ScopeWindow && scope != ScopeDesktop {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid screenshot scope %q.", scope))
	}
	if scope == ScopeWindow && !hasComputerTarget(r.App, r.BundleID, r.PID, r.WindowID) {
		return errno.ValidationError.WithMessage("Window-scoped screenshot requires at least one of 'app', 'bundle_id', 'pid', or 'window_id'.")
	}
	if r.MaxImageDimension != 0 && (r.MaxImageDimension < 128 || r.MaxImageDimension > 8192) {
		return errno.ValidationError.WithMessage("max_image_dimension must be between 128 and 8192.")
	}
	return nil
}

// ScreenshotResult carries screenshot metadata and base64 bytes.
type ScreenshotResult struct {
	OK                  bool    `json:"ok"`
	Driver              string  `json:"driver"`
	HostID              *string `json:"host_id"`
	Scope               Scope   `json:"scope"`
	PID                 *int    `json:"pid"`
	WindowID            *string `json:"window_id"`
	AppName             *string `json:"app_name"`
	BundleID            *string `json:"bundle_id"`
	WindowTitle         string  `json:"window_title"`
	MimeType            string  `json:"mime_type"`
	DataBase64          string  `json:"data_base64"`
	Width               *int    `json:"width"`
	Height              *int    `json:"height"`
	FrameValid          bool    `json:"frame_valid"`
	ApprovalRequired    bool    `json:"approval_required"`
	ApprovalInboxItemID *string `json:"approval_inbox_item_id"`
	ErrorCode           *string `json:"error_code"`
	ErrorMessage        *string `json:"error_message"`
}

// ActionRequest matches the cua-driver computer.action JSON-RPC schema.
type ActionRequest struct {
	Action         ActionKind       `json:"action"`
	App            *string          `json:"app,omitempty"`
	BundleID       *string          `json:"bundle_id,omitempty"`
	PID            *int             `json:"pid,omitempty"`
	WindowID       *string          `json:"window_id,omitempty"`
	Scope          Scope            `json:"scope,omitempty"`
	DeliveryMode   DeliveryMode     `json:"delivery_mode,omitempty"`
	Ref            *string          `json:"ref,omitempty"`
	X              *float64         `json:"x,omitempty"`
	Y              *float64         `json:"y,omitempty"`
	ToX            *float64         `json:"to_x,omitempty"`
	ToY            *float64         `json:"to_y,omitempty"`
	Text           *string          `json:"text,omitempty"`
	Value          *string          `json:"value,omitempty"`
	SecretRef      *ports.SecretRef `json:"secret_ref,omitempty"`
	SensitiveInput bool             `json:"sensitive_input,omitempty"`
	Key            *string          `json:"key,omitempty"`
	Modifiers      []string         `json:"modifiers,omitempty"`
	Keys           []string         `json:"keys,omitempty"`
	Direction      ScrollDirection  `json:"direction,omitempty"`
	Amount         int              `json:"amount,omitempty"`
	ExpectedValue  *string          `json:"expected_value,omitempty"`
}

// EffectiveScope returns ScopeWindow when Scope is unset.
func (r ActionRequest) EffectiveScope() Scope {
	if r.Scope == "" {
		return ScopeWindow
	}
	return r.Scope
}

// EffectiveDeliveryMode returns DeliveryBackground when DeliveryMode is unset.
func (r ActionRequest) EffectiveDeliveryMode() DeliveryMode {
	if r.DeliveryMode == "" {
		return DeliveryBackground
	}
	return r.DeliveryMode
}

// EffectiveDirection returns ScrollDown when Direction is unset.
func (r ActionRequest) EffectiveDirection() ScrollDirection {
	if r.Direction == "" {
		return ScrollDown
	}
	return r.Direction
}

// EffectiveAmount returns 3 when Amount is unset.
func (r ActionRequest) EffectiveAmount() int {
	if r.Amount <= 0 {
		return 3
	}
	return r.Amount
}

// Validate checks action schema, coordinate finiteness, and secret_ref rules.
func (r ActionRequest) Validate() error {
	if !isValidComputerActionKind(r.Action) {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported computer action %q.", r.Action))
	}
	scope := r.EffectiveScope()
	if scope != ScopeWindow && scope != ScopeDesktop {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid computer scope %q.", scope))
	}
	delivery := r.EffectiveDeliveryMode()
	if delivery != DeliveryBackground && delivery != DeliveryForeground {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid computer delivery_mode %q.", delivery))
	}
	if r.SecretRef != nil && (r.Text != nil || r.Value != nil) {
		return errno.ValidationError.WithMessage("Cannot specify both plaintext 'text'/'value' and 'secret_ref' in the same action.")
	}
	if r.SecretRef != nil && r.Action != ComputerActionType && r.Action != ComputerActionSetValue {
		return errno.ValidationError.WithMessage("'secret_ref' is only permitted for 'type' or 'set_value' actions.")
	}
	if scope == ScopeWindow && !hasComputerTarget(r.App, r.BundleID, r.PID, r.WindowID) {
		return errno.ValidationError.WithMessage("Window-scoped computer action requires at least one of 'app', 'bundle_id', 'pid', or 'window_id'.")
	}
	switch r.Action {
	case ComputerActionPress:
		if r.Key == nil || strings.TrimSpace(*r.Key) == "" {
			return errno.ValidationError.WithMessage("'press' action requires non-empty 'key'.")
		}
		if len(r.Keys) > 0 {
			return errno.ValidationError.WithMessage("'press' action cannot combine 'keys' with 'key'; use 'hotkey'.")
		}
	case ComputerActionHotkey:
		if len(r.Keys) == 0 {
			return errno.ValidationError.WithMessage("'hotkey' action requires non-empty 'keys'.")
		}
		if r.Key != nil || len(r.Modifiers) > 0 {
			return errno.ValidationError.WithMessage("'hotkey' action cannot combine 'key'/'modifiers' with 'keys'.")
		}
	case ComputerActionSetValue:
		if r.Ref == nil || strings.TrimSpace(*r.Ref) == "" {
			return errno.ValidationError.WithMessage("'set_value' action requires 'ref'.")
		}
	case ComputerActionDrag:
		if r.X == nil || r.Y == nil || r.ToX == nil || r.ToY == nil {
			return errno.ValidationError.WithMessage("'drag' action requires 'x', 'y', 'to_x', and 'to_y'.")
		}
	}
	if r.Amount != 0 && (r.Amount < 1 || r.Amount > 50) {
		return errno.ValidationError.WithMessage("amount must be between 1 and 50.")
	}
	for _, coord := range []*float64{r.X, r.Y, r.ToX, r.ToY} {
		if coord != nil && (math.IsNaN(*coord) || math.IsInf(*coord, 0) || *coord < 0) {
			return errno.ValidationError.WithMessage("Coordinates must be finite non-negative numbers.")
		}
	}
	return nil
}

// SafeComputerAudit holds redacted action parameters for Inbox cards and audits.
type SafeComputerAudit struct {
	Action         ActionKind   `json:"action"`
	Scope          Scope        `json:"scope"`
	DeliveryMode   DeliveryMode `json:"delivery_mode"`
	App            *string      `json:"app,omitempty"`
	BundleID       *string      `json:"bundle_id,omitempty"`
	PID            *int         `json:"pid,omitempty"`
	WindowID       *string      `json:"window_id,omitempty"`
	Ref            *string      `json:"ref,omitempty"`
	Key            *string      `json:"key,omitempty"`
	X              *float64     `json:"x,omitempty"`
	Y              *float64     `json:"y,omitempty"`
	SecretRef      *string      `json:"secret_ref,omitempty"`
	SensitiveInput bool         `json:"sensitive_input,omitempty"`
	TextLength     *int         `json:"text_length,omitempty"`
	ValueLength    *int         `json:"value_length,omitempty"`
	Modifiers      []string     `json:"modifiers,omitempty"`
	Keys           []string     `json:"keys,omitempty"`
}

// BuildSafeAudit returns a secret-free audit representation of r.
func (r ActionRequest) BuildSafeAudit() SafeComputerAudit {
	a := SafeComputerAudit{
		Action:       r.Action,
		Scope:        r.EffectiveScope(),
		DeliveryMode: r.EffectiveDeliveryMode(),
		App:          r.App,
		BundleID:     r.BundleID,
		PID:          r.PID,
		WindowID:     r.WindowID,
		Ref:          r.Ref,
		Key:          r.Key,
		Modifiers:    r.Modifiers,
		Keys:         r.Keys,
	}
	if r.X != nil && r.Y != nil {
		a.X = r.X
		a.Y = r.Y
	}
	if r.SecretRef != nil {
		ref := r.SecretRef.SecretRef
		a.SecretRef = &ref
		a.SensitiveInput = true
	} else if r.Text != nil {
		n := len(*r.Text)
		a.TextLength = &n
		a.SensitiveInput = r.SensitiveInput
	} else if r.Value != nil {
		n := len(*r.Value)
		a.ValueLength = &n
		a.SensitiveInput = r.SensitiveInput
	}
	return a
}

// ActionResult is the redacted final result of a computer.action call.
type ActionResult struct {
	OK                  bool               `json:"ok"`
	Driver              string             `json:"driver"`
	HostID              *string            `json:"host_id"`
	Action              ActionKind         `json:"action"`
	AppName             *string            `json:"app_name"`
	BundleID            *string            `json:"bundle_id"`
	WindowID            *string            `json:"window_id"`
	Summary             string             `json:"summary"`
	Verification        ActionVerification `json:"verification"`
	ApprovalRequired    bool               `json:"approval_required"`
	ApprovalInboxItemID *string            `json:"approval_inbox_item_id"`
	ErrorCode           *string            `json:"error_code"`
	ErrorMessage        *string            `json:"error_message"`
}

// ExecutionContext carries caller permission and routing context.
type ExecutionContext struct {
	BotID                 string
	SessionID             *string
	RunID                 *string
	SessionPermissionMode permission.Mode
	BotPermissionMode     permission.Mode
	PermissionPolicy      permission.Policy
	PreferredHostID       *string
	Harness               sse.HarnessID
	CallerKey             string
	// WaitForApproval instructs computer_foreground approval gates to block
	// inline on AskWaiterRegistry (when configured) until the human resolves
	// the Inbox card or ctx is cancelled.
	WaitForApproval bool
	// ApprovalWaitTimeout caps how long an inline approval waiter blocks before
	// returning APPROVAL_REQUIRED. Zero inherits ctx's deadline.
	ApprovalWaitTimeout time.Duration
}

// Normalized populates safe defaults on ExecutionContext.
func (c ExecutionContext) Normalized() ExecutionContext {
	out := c
	if strings.TrimSpace(out.BotID) == "" {
		out.BotID = "bot_system"
	}
	if out.SessionPermissionMode == "" {
		out.SessionPermissionMode = permission.ModeAcceptEdits
	}
	if out.BotPermissionMode == "" {
		out.BotPermissionMode = permission.ModeInherit
	}
	if out.Harness == "" {
		out.Harness = sse.HarnessNative
	}
	if strings.TrimSpace(out.CallerKey) == "" {
		out.CallerKey = out.BotID
	}
	return out
}

// AuditEntry is a redacted audit record emitted for every computer.*
// command attempt (allowed, blocked, or failed).
type AuditEntry struct {
	At         string          `json:"at"`
	CallerKey  string          `json:"caller_key"`
	BotID      string          `json:"bot_id"`
	Method     string          `json:"method"`
	Action     string          `json:"action"`
	HostID     string          `json:"host_id,omitempty"`
	Outcome    string          `json:"outcome"`
	ErrorCode  string          `json:"error_code,omitempty"`
	Detail     string          `json:"detail,omitempty"`
	ArgsDigest json.RawMessage `json:"args,omitempty"`
}

func hasComputerTarget(app, bundleID *string, pid *int, windowID *string) bool {
	return (app != nil && strings.TrimSpace(*app) != "") ||
		(bundleID != nil && strings.TrimSpace(*bundleID) != "") ||
		pid != nil ||
		(windowID != nil && strings.TrimSpace(*windowID) != "")
}

func isValidComputerActionKind(kind ActionKind) bool {
	switch kind {
	case ComputerActionClick, ComputerActionDoubleClick, ComputerActionRightClick,
		ComputerActionSetValue, ComputerActionType, ComputerActionPress,
		ComputerActionHotkey, ComputerActionScroll, ComputerActionDrag:
		return true
	default:
		return false
	}
}
