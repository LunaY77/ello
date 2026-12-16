package automation

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ComputerActionKind enumerates supported native desktop computer actions
// aligned with the cua-driver JSON-RPC payload contract.
type ComputerActionKind string

// Canonical Computer Use action kinds.
const (
	ComputerActionClick       ComputerActionKind = "click"
	ComputerActionDoubleClick ComputerActionKind = "double_click"
	ComputerActionRightClick  ComputerActionKind = "right_click"
	ComputerActionSetValue    ComputerActionKind = "set_value"
	ComputerActionType        ComputerActionKind = "type"
	ComputerActionPress       ComputerActionKind = "press"
	ComputerActionHotkey      ComputerActionKind = "hotkey"
	ComputerActionScroll      ComputerActionKind = "scroll"
	ComputerActionDrag        ComputerActionKind = "drag"
)

// ComputerDeliveryMode specifies background or foreground input delivery.
type ComputerDeliveryMode string

// Supported input delivery modes.
const (
	DeliveryBackground ComputerDeliveryMode = "background"
	DeliveryForeground ComputerDeliveryMode = "foreground"
)

// ComputerScope specifies single-window or full-desktop targeting.
type ComputerScope string

// Supported computer action scopes.
const (
	ScopeWindow  ComputerScope = "window"
	ScopeDesktop ComputerScope = "desktop"
)

// ComputerScrollDirection specifies valid scroll directions.
type ComputerScrollDirection string

// Supported scroll directions.
const (
	ScrollUp    ComputerScrollDirection = "up"
	ScrollDown  ComputerScrollDirection = "down"
	ScrollLeft  ComputerScrollDirection = "left"
	ScrollRight ComputerScrollDirection = "right"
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

// ComputerPermissionsGuidance holds macOS System Settings guidance links.
type ComputerPermissionsGuidance struct {
	AccessibilitySettingsURL   string  `json:"accessibility_settings_url"`
	ScreenRecordingSettingsURL string  `json:"screen_recording_settings_url"`
	Message                    *string `json:"message"`
}

// DefaultPermissionsGuidance returns canonical macOS TCC guidance links.
func DefaultPermissionsGuidance() ComputerPermissionsGuidance {
	return ComputerPermissionsGuidance{
		AccessibilitySettingsURL:   "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility",
		ScreenRecordingSettingsURL: "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture",
	}
}

// ComputerPermissionsStatus reports macOS TCC Accessibility and Screen
// Recording grants reported by the desktop host.
type ComputerPermissionsStatus struct {
	Accessibility   bool                        `json:"accessibility"`
	ScreenRecording bool                        `json:"screen_recording"`
	Granted         bool                        `json:"granted"`
	Guidance        ComputerPermissionsGuidance `json:"guidance"`
}

// ComputerConfigState records the persisted or env-driven master toggle state.
type ComputerConfigState struct {
	Enabled    bool    `json:"enabled"`
	Source     string  `json:"source"`
	ConfigPath string  `json:"config_path"`
	UpdatedAt  *string `json:"updated_at"`
}

// ComputerStatusResult aggregates master toggle, host availability, cua-driver
// metadata, and macOS TCC permission status.
type ComputerStatusResult struct {
	Enabled           bool                      `json:"enabled"`
	ToggleSource      string                    `json:"toggle_source"`
	ConfigPath        string                    `json:"config_path"`
	DesktopHostOnline bool                      `json:"desktop_host_online"`
	HostID            *string                   `json:"host_id"`
	Driver            string                    `json:"driver"`
	DriverVersion     *string                   `json:"driver_version"`
	License           string                    `json:"license"`
	Embedded          bool                      `json:"embedded"`
	Platform          *string                   `json:"platform"`
	Available         bool                      `json:"available"`
	Permissions       ComputerPermissionsStatus `json:"permissions"`
	Error             *string                   `json:"error"`
}

// ComputerWindowBounds represents a native desktop window rectangle.
type ComputerWindowBounds struct {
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

// ComputerWindowInfo describes one visible desktop window.
type ComputerWindowInfo struct {
	WindowID   string               `json:"window_id"`
	PID        int                  `json:"pid"`
	AppName    string               `json:"app_name"`
	Title      string               `json:"title"`
	IsOnScreen bool                 `json:"is_on_screen"`
	Minimized  bool                 `json:"minimized"`
	Bounds     ComputerWindowBounds `json:"bounds"`
}

// ComputerAppInfo describes an allowed desktop application and its windows.
type ComputerAppInfo struct {
	PID      *int                 `json:"pid"`
	Name     string               `json:"name"`
	BundleID *string              `json:"bundle_id"`
	Running  bool                 `json:"running"`
	Active   bool                 `json:"active"`
	Windows  []ComputerWindowInfo `json:"windows"`
}

// ComputerAppsResult is returned by computer.apps after L3 filtering.
type ComputerAppsResult struct {
	OK           bool                      `json:"ok"`
	Driver       string                    `json:"driver"`
	HostID       *string                   `json:"host_id"`
	Permissions  ComputerPermissionsStatus `json:"permissions"`
	Apps         []ComputerAppInfo         `json:"apps"`
	ErrorCode    *string                   `json:"error_code"`
	ErrorMessage *string                   `json:"error_message"`
}

// ComputerSnapshotElement represents one node in a window accessibility tree.
type ComputerSnapshotElement struct {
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

// ComputerSnapshotRequest requests an accessibility tree snapshot for a target window.
type ComputerSnapshotRequest struct {
	App         *string `json:"app,omitempty"`
	BundleID    *string `json:"bundle_id,omitempty"`
	PID         *int    `json:"pid,omitempty"`
	WindowID    *string `json:"window_id,omitempty"`
	Query       *string `json:"query,omitempty"`
	MaxElements int     `json:"max_elements,omitempty"`
	MaxDepth    *int    `json:"max_depth,omitempty"`
}

// Validate enforces required target selectors and element bounds.
func (r ComputerSnapshotRequest) Validate() error {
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

// ComputerSnapshotResult is the redacted accessibility snapshot payload.
type ComputerSnapshotResult struct {
	OK                bool                      `json:"ok"`
	Driver            string                    `json:"driver"`
	HostID            *string                   `json:"host_id"`
	SnapshotID        *string                   `json:"snapshot_id"`
	PID               *int                      `json:"pid"`
	WindowID          *string                   `json:"window_id"`
	AppName           *string                   `json:"app_name"`
	BundleID          *string                   `json:"bundle_id"`
	WindowTitle       string                    `json:"window_title"`
	TreeMarkdown      string                    `json:"tree_markdown"`
	Elements          []ComputerSnapshotElement `json:"elements"`
	ElementCount      int                       `json:"element_count"`
	TotalElementCount int                       `json:"total_element_count"`
	Degraded          bool                      `json:"degraded"`
	DegradedReason    *string                   `json:"degraded_reason"`
	Truncated         bool                      `json:"truncated"`
	TruncationHint    *string                   `json:"truncation_hint"`
	ErrorCode         *string                   `json:"error_code"`
	ErrorMessage      *string                   `json:"error_message"`
}

// ComputerScreenshotRequest requests a window or desktop screenshot.
type ComputerScreenshotRequest struct {
	App               *string       `json:"app,omitempty"`
	BundleID          *string       `json:"bundle_id,omitempty"`
	PID               *int          `json:"pid,omitempty"`
	WindowID          *string       `json:"window_id,omitempty"`
	Scope             ComputerScope `json:"scope,omitempty"`
	MaxImageDimension int           `json:"max_image_dimension,omitempty"`
}

// Validate verifies target presence and image dimension bounds.
func (r ComputerScreenshotRequest) Validate() error {
	scope := r.Scope
	if scope == "" {
		scope = ScopeWindow
	}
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

// ComputerScreenshotResult carries screenshot metadata and base64 bytes.
type ComputerScreenshotResult struct {
	OK                  bool          `json:"ok"`
	Driver              string        `json:"driver"`
	HostID              *string       `json:"host_id"`
	Scope               ComputerScope `json:"scope"`
	PID                 *int          `json:"pid"`
	WindowID            *string       `json:"window_id"`
	AppName             *string       `json:"app_name"`
	BundleID            *string       `json:"bundle_id"`
	WindowTitle         string        `json:"window_title"`
	MimeType            string        `json:"mime_type"`
	DataBase64          string        `json:"data_base64"`
	Width               *int          `json:"width"`
	Height              *int          `json:"height"`
	FrameValid          bool          `json:"frame_valid"`
	ApprovalRequired    bool          `json:"approval_required"`
	ApprovalInboxItemID *string       `json:"approval_inbox_item_id"`
	ErrorCode           *string       `json:"error_code"`
	ErrorMessage        *string       `json:"error_message"`
}

// ComputerExecutionContext carries caller permission and routing context.
type ComputerExecutionContext struct {
	BotID                 string
	SessionID             *string
	RunID                 *string
	SessionPermissionMode permission.Mode
	BotPermissionMode     permission.Mode
	PermissionPolicy      permission.Policy
	PreferredHostID       *string
	Harness               session.HarnessID
	CallerKey             string
}

// Normalized populates safe defaults on ComputerExecutionContext.
func (c ComputerExecutionContext) Normalized() ComputerExecutionContext {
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
		out.Harness = session.HarnessNative
	}
	if strings.TrimSpace(out.CallerKey) == "" {
		out.CallerKey = out.BotID
	}
	return out
}

// ComputerAuditEntry is a redacted audit record emitted for every computer.*
// command attempt (allowed, blocked, or failed).
type ComputerAuditEntry struct {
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

func isValidComputerActionKind(kind ComputerActionKind) bool {
	switch kind {
	case ComputerActionClick, ComputerActionDoubleClick, ComputerActionRightClick,
		ComputerActionSetValue, ComputerActionType, ComputerActionPress,
		ComputerActionHotkey, ComputerActionScroll, ComputerActionDrag:
		return true
	default:
		return false
	}
}
