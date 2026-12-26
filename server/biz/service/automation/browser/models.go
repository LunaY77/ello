// Package browser implements Ello's browser automation control plane:
// isolated browser profiles, tab ownership ledger, single and batched action
// execution, bounded LRU unified-diff accessibility snapshots, 18-category
// human-handoff boundary detection, and headless browser pool fallback.
//
// Security & Concurrency Invariants:
//   - All browser identifiers use the canonical browser_tab_id (btab_*) contract;
//     forbidden browser_page_id keys are rejected fail-closed with 422.
//   - SecretRef credentials are resolved only at the final execution boundary,
//     transmitted to local headless subprocesses via stdin (never argv), and
//     scrubbed from all outputs, errors, and audit payloads.
//   - Control ownership transitions (agent <-> human) are serialized per tab
//     via PageLedger.TabMutex and guarded by a monotonically increasing
//     control_epoch.
package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// ErrNoActiveHandoff is returned with HTTP 409 when handoff_resume is invoked
// on a tab that is not currently in an active human handoff state.
var ErrNoActiveHandoff = errno.Conflict.
	WithMessage("Browser tab does not have an active human handoff.").
	WithDetails(map[string]string{"reason": "no_active_handoff"}).
	WithDiagnosis(errno.CategoryConflict, errno.StageService, "no_active_handoff")

// ProfileScope identifies the isolation scope of a browser profile.
type ProfileScope string

// Canonical browser profile scopes enforced by the database constraint.
const (
	ProfileScopeGlobal  ProfileScope = "global"
	ProfileScopeProject ProfileScope = "project"
	ProfileScopeBot     ProfileScope = "bot"
)

// HostKind identifies whether a tab executes on desktop or headless host.
type HostKind string

// Canonical browser tab host kinds.
const (
	HostKindDesktop  HostKind = "desktop"
	HostKindHeadless HostKind = "headless"
)

// ControlOwner tracks whether agent or human currently owns a tab.
type ControlOwner string

// Canonical tab control owners.
const (
	ControlOwnerAgent ControlOwner = "agent"
	ControlOwnerHuman ControlOwner = "human"
)

// ActionKind enumerates supported single-step browser automation actions.
type ActionKind string

// Canonical browser action kinds.
const (
	ActionGoto       ActionKind = "goto"
	ActionClick      ActionKind = "click"
	ActionFill       ActionKind = "fill"
	ActionType       ActionKind = "type"
	ActionSelect     ActionKind = "select"
	ActionPress      ActionKind = "press"
	ActionScroll     ActionKind = "scroll"
	ActionHover      ActionKind = "hover"
	ActionWait       ActionKind = "wait"
	ActionUpload     ActionKind = "upload"
	ActionDialog     ActionKind = "dialog"
	ActionEval       ActionKind = "eval"
	ActionRead       ActionKind = "read"
	ActionScreenshot ActionKind = "screenshot"
	ActionSnapshot   ActionKind = "snapshot"
)

// RealtimeHandoffReason categorizes Session SSE handoff_required payloads.
type RealtimeHandoffReason string

// Canonical Session SSE handoff reasons.
const (
	RealtimeReasonPasskey    RealtimeHandoffReason = "passkey"
	RealtimeReasonCaptcha    RealtimeHandoffReason = "captcha"
	RealtimeReasonLogin      RealtimeHandoffReason = "login"
	RealtimeReasonPayment    RealtimeHandoffReason = "payment"
	RealtimeReasonPermission RealtimeHandoffReason = "permission"
	RealtimeReasonOther      RealtimeHandoffReason = "other"
)

// TabUpdatedEvent is the strongly typed Global SSE payload emitted on
// browser.tab_updated notifications.
type TabUpdatedEvent struct {
	BrowserTabID string       `json:"browser_tab_id"`
	BotID        *string      `json:"bot_id,omitempty"`
	SessionID    *string      `json:"session_id,omitempty"`
	ProjectID    *string      `json:"project_id,omitempty"`
	ProfileID    string       `json:"profile_id"`
	URL          string       `json:"url"`
	Title        string       `json:"title"`
	HostKind     HostKind     `json:"host_kind"`
	IsPinned     bool         `json:"is_pinned"`
	ControlOwner ControlOwner `json:"control_owner"`
	ControlEpoch int64        `json:"control_epoch"`
	Status       string       `json:"status,omitempty"`
}

// AgentCursorEvent is the strongly typed Session SSE payload emitted on
// browser.agent_cursor frames.
type AgentCursorEvent struct {
	BrowserTabID string  `json:"browser_tab_id"`
	X            float64 `json:"x"`
	Y            float64 `json:"y"`
	Action       string  `json:"action"`
	Label        string  `json:"label,omitempty"`
}

// HandoffRequiredEvent is the strongly typed Session SSE payload emitted
// on browser.handoff_required frames.
type HandoffRequiredEvent struct {
	BrowserTabID       string                `json:"browser_tab_id"`
	Reason             RealtimeHandoffReason `json:"reason"`
	ReasonLabel        string                `json:"reason_label,omitempty"`
	Category           HandoffCategory       `json:"category,omitempty"`
	Origin             string                `json:"origin"`
	Domain             string                `json:"domain,omitempty"`
	TriggerAction      string                `json:"trigger_action,omitempty"`
	TriggerSelector    string                `json:"trigger_selector,omitempty"`
	MatchedRule        string                `json:"matched_rule,omitempty"`
	InitiatedByBotID   string                `json:"initiated_by_bot_id,omitempty"`
	InitiatedByBotName string                `json:"initiated_by_bot_name,omitempty"`
	InboxItemID        string                `json:"inbox_item_id,omitempty"`
	Message            string                `json:"message"`
}

// RealtimePublisher receives typed browser realtime notifications
// for broadcast onto Global SSE and Session SSE streams.
type RealtimePublisher interface {
	PublishBrowserTabUpdated(ctx context.Context, op string, payload TabUpdatedEvent)
	PublishBrowserAgentCursor(ctx context.Context, sessionID string, harness sse.HarnessID, runID *string, payload AgentCursorEvent)
	PublishBrowserHandoffRequired(ctx context.Context, sessionID string, harness sse.HarnessID, runID *string, payload HandoffRequiredEvent)
}

// ProfileView is the read-only projection of a browser profile partition.
type ProfileView struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	ScopeKind    ProfileScope `json:"scope_kind"`
	OwnerID      *string      `json:"owner_id"`
	PartitionKey string       `json:"partition_key"`
	CreatedAt    string       `json:"created_at"`
}

// CreateProfileInput captures validated inputs for creating a browser profile.
type CreateProfileInput struct {
	Name         string
	ScopeKind    ProfileScope
	OwnerID      *string
	PartitionKey *string
	ProfileID    *string
}

// TabView is the read-only projection of a controlled browser tab.
type TabView struct {
	BrowserTabID       string            `json:"browser_tab_id"`
	SessionID          *string           `json:"session_id"`
	ProjectID          *string           `json:"project_id"`
	ProfileID          string            `json:"profile_id"`
	URL                string            `json:"url"`
	Title              string            `json:"title"`
	HostKind           HostKind          `json:"host_kind"`
	IsPinned           bool              `json:"is_pinned"`
	OpenedBy           string            `json:"opened_by"`
	HandoffActive      bool              `json:"handoff_active"`
	HandoffInboxItemID *string           `json:"handoff_inbox_item_id"`
	HandoffDetection   *HandoffDetection `json:"handoff_detection,omitempty"`
	ControlOwner       ControlOwner      `json:"control_owner"`
	ControlEpoch       int64             `json:"control_epoch"`
	LastActiveAt       string            `json:"last_active_at"`
	CreatedAt          string            `json:"created_at"`
}

// CreateTabInput captures inputs for opening a new controlled browser tab.
type CreateTabInput struct {
	ProfileID              string
	SessionID              *string
	ProjectID              *string
	URL                    string
	Title                  string
	IsPinned               bool
	OpenedBy               string
	ComputerTarget         *string
	IsBackgroundAutomation bool
	PreferredHostID        *string
	BrowserTabID           *string
}

// UpdateTabInput captures partial metadata updates for PATCH /v1/browser/tabs/:id.
// ClearSessionID and ClearProjectID distinguish explicit JSON null (SQL NULL)
// from omitted fields.
type UpdateTabInput struct {
	URL            *string
	Title          *string
	HostKind       *HostKind
	IsPinned       *bool
	SessionID      *string
	ClearSessionID bool
	ProjectID      *string
	ClearProjectID bool
}

// CursorPosition carries optional virtual cursor coordinates for Session SSE.
type CursorPosition struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	Label *string `json:"label,omitempty"`
}

// ActionExtraArgs carries strongly typed action-specific extra options.
type ActionExtraArgs struct {
	Annotate   bool   `json:"annotate,omitempty"`
	Direction  string `json:"direction,omitempty"`
	Amount     int    `json:"amount,omitempty"`
	MS         int    `json:"ms,omitempty"`
	PromptText string `json:"prompt_text,omitempty"`
}

// ActionRequest specifies a single controlled browser action.
type ActionRequest struct {
	Action          ActionKind       `json:"action"`
	URL             *string          `json:"url,omitempty"`
	Selector        *string          `json:"selector,omitempty"`
	Ref             *string          `json:"ref,omitempty"`
	Value           *string          `json:"value,omitempty"`
	SecretRef       *ports.SecretRef `json:"secret_ref,omitempty"`
	Key             *string          `json:"key,omitempty"`
	ExpectURL       *string          `json:"expect_url,omitempty"`
	Delta           *bool            `json:"delta,omitempty"`
	InteractiveOnly *bool            `json:"interactive_only,omitempty"`
	Compact         *bool            `json:"compact,omitempty"`
	TimeoutMS       int              `json:"timeout_ms,omitempty"`
	Cursor          *CursorPosition  `json:"cursor,omitempty"`
	ExtraArgs       *ActionExtraArgs `json:"extra_args,omitempty"`
}

// EffectiveTimeoutMS returns the normalized timeout in milliseconds.
func (r ActionRequest) EffectiveTimeoutMS() int {
	if r.TimeoutMS <= 0 {
		return 15_000
	}
	return r.TimeoutMS
}

// EffectiveDelta returns true unless Delta was explicitly set to false.
func (r ActionRequest) EffectiveDelta() bool {
	return r.Delta == nil || *r.Delta
}

// EffectiveInteractiveOnly returns true unless InteractiveOnly was set to false.
func (r ActionRequest) EffectiveInteractiveOnly() bool {
	return r.InteractiveOnly == nil || *r.InteractiveOnly
}

// EffectiveCompact returns true unless Compact was set to false.
func (r ActionRequest) EffectiveCompact() bool {
	return r.Compact == nil || *r.Compact
}

// SafeActionAudit builds a strongly typed audit/Inbox object that never
// exposes plaintext input values or resolved secrets.
type SafeActionAudit struct {
	StepIndex   *int       `json:"step_index,omitempty"`
	Action      ActionKind `json:"action"`
	URL         *string    `json:"url,omitempty"`
	Selector    *string    `json:"selector,omitempty"`
	Ref         *string    `json:"ref,omitempty"`
	SecretRef   *string    `json:"secret_ref,omitempty"`
	ValueLength *int       `json:"value_length,omitempty"`
	Key         *string    `json:"key,omitempty"`
	ExpectURL   *string    `json:"expect_url,omitempty"`
}

// BuildSafeAudit constructs a SafeActionAudit with zero plaintext exposure.
func (r ActionRequest) BuildSafeAudit(stepIndex *int) SafeActionAudit {
	audit := SafeActionAudit{
		StepIndex: stepIndex,
		Action:    r.Action,
		URL:       r.URL,
		Selector:  r.Selector,
		Ref:       r.Ref,
		Key:       r.Key,
		ExpectURL: r.ExpectURL,
	}
	if r.SecretRef != nil {
		ref := r.SecretRef.SecretRef
		audit.SecretRef = &ref
	} else if r.Value != nil {
		n := len(*r.Value)
		audit.ValueLength = &n
	}
	return audit
}

// DownloadEffect records a browser file download triggered during an action
// along with the initiating Bot attribution metadata.
type DownloadEffect struct {
	Filename           string `json:"filename"`
	URL                string `json:"url"`
	MimeType           string `json:"mime_type,omitempty"`
	SizeBytes          int64  `json:"size_bytes,omitempty"`
	InitiatedByBotID   string `json:"initiated_by_bot_id,omitempty"`
	InitiatedByBotName string `json:"initiated_by_bot_name,omitempty"`
}

// ActionEffects summarizes redacted side effects of a browser action.
type ActionEffects struct {
	URL             string            `json:"url"`
	Title           string            `json:"title"`
	Navigated       bool              `json:"navigated"`
	NewTabIDs       []string          `json:"new_tab_ids"`
	ConsoleErrors   []string          `json:"console_errors"`
	Dialogs         []string          `json:"dialogs"`
	Downloads       []DownloadEffect  `json:"downloads"`
	BlockedPrint    bool              `json:"blocked_print"`
	DeltaSnapshot   *string           `json:"delta_snapshot"`
	HandoffDetected *HandoffDetection `json:"handoff_detected"`
}

func normalizedEffects(e ActionEffects) ActionEffects {
	if e.NewTabIDs == nil {
		e.NewTabIDs = []string{}
	}
	if e.ConsoleErrors == nil {
		e.ConsoleErrors = []string{}
	}
	if e.Dialogs == nil {
		e.Dialogs = []string{}
	}
	if e.Downloads == nil {
		e.Downloads = []DownloadEffect{}
	}
	return e
}

// ActionResult is the redacted outcome of a single browser action.
type ActionResult struct {
	BrowserTabID        string        `json:"browser_tab_id"`
	Action              ActionKind    `json:"action"`
	OK                  bool          `json:"ok"`
	HostKind            HostKind      `json:"host_kind"`
	Output              string        `json:"output"`
	Effects             ActionEffects `json:"effects"`
	PausedForHandoff    bool          `json:"paused_for_handoff"`
	HandoffInboxItemID  *string       `json:"handoff_inbox_item_id"`
	ApprovalRequired    bool          `json:"approval_required"`
	ApprovalInboxItemID *string       `json:"approval_inbox_item_id"`
	ErrorCode           *string       `json:"error_code"`
	ErrorMessage        *string       `json:"error_message"`
}

// BatchRequest specifies a multi-step browser batch operation.
type BatchRequest struct {
	Steps     []ActionRequest `json:"steps"`
	Bail      *bool           `json:"bail,omitempty"`
	ExpectURL *string         `json:"expect_url,omitempty"`
}

// EffectiveBail returns true unless Bail was explicitly set to false.
func (b BatchRequest) EffectiveBail() bool {
	return b.Bail == nil || *b.Bail
}

// BatchStepResult records a single step inside a batch execution.
type BatchStepResult struct {
	Index        int           `json:"index"`
	Action       ActionKind    `json:"action"`
	OK           bool          `json:"ok"`
	Output       string        `json:"output"`
	Effects      ActionEffects `json:"effects"`
	ErrorCode    *string       `json:"error_code"`
	ErrorMessage *string       `json:"error_message"`
}

// BatchResult aggregates step results and final effects for a batch.
type BatchResult struct {
	BrowserTabID        string            `json:"browser_tab_id"`
	HostKind            HostKind          `json:"host_kind"`
	OK                  bool              `json:"ok"`
	Bail                bool              `json:"bail"`
	CompletedSteps      int               `json:"completed_steps"`
	TotalSteps          int               `json:"total_steps"`
	StoppedAtIndex      *int              `json:"stopped_at_index"`
	PausedForHandoff    bool              `json:"paused_for_handoff"`
	HandoffInboxItemID  *string           `json:"handoff_inbox_item_id"`
	ApprovalRequired    bool              `json:"approval_required"`
	ApprovalInboxItemID *string           `json:"approval_inbox_item_id"`
	ErrorCode           *string           `json:"error_code"`
	ErrorMessage        *string           `json:"error_message"`
	Results             []BatchStepResult `json:"results"`
	FinalEffects        ActionEffects     `json:"final_effects"`
}

// SnapshotResult holds a compacted or delta DOM/accessibility snapshot.
type SnapshotResult struct {
	BrowserTabID    string   `json:"browser_tab_id"`
	HostKind        HostKind `json:"host_kind"`
	URL             string   `json:"url"`
	Title           string   `json:"title"`
	Snapshot        string   `json:"snapshot"`
	IsDelta         bool     `json:"is_delta"`
	ChangedLines    int      `json:"changed_lines"`
	FullCharCount   int      `json:"full_char_count"`
	OutputCharCount int      `json:"output_char_count"`
	SavingsRatio    float64  `json:"savings_ratio"`
	PreservedRefs   []string `json:"preserved_refs"`
}

// ExecutionContext carries caller permission, routing, and session
// metadata for browser actions and snapshots.
type ExecutionContext struct {
	BotID string
	// HostControl marks authenticated host control-plane calls (public
	// /v1/browser/* endpoints invoked without an Agent bot_id). Host calls
	// execute directly as the authenticated host operator without looking up a
	// synthetic bot row or creating human-facing Inbox approval cards.
	HostControl            bool
	SessionID              *string
	RunID                  *string
	SessionPermissionMode  permission.Mode
	BotPermissionMode      permission.Mode
	PermissionPolicy       permission.Policy
	ComputerTarget         *string
	IsBackgroundAutomation bool
	PreferredHostID        *string
	Harness                sse.HarnessID
	Actor                  string
	// WaitForApproval instructs browser_write approval gates to block inline
	// on AskWaiterRegistry (when configured) until the human approves/denies
	// or ctx is cancelled, instead of immediately returning APPROVAL_REQUIRED.
	WaitForApproval bool
	// ApprovalWaitTimeout caps how long an inline approval waiter blocks before
	// discarding the waiter and returning APPROVAL_REQUIRED with the pending card.
	// Zero inherits ctx's deadline without adding an extra cap.
	ApprovalWaitTimeout time.Duration
}

// Normalized returns a copy of c populated with safe defaults.
// Security invariant (fail-closed): empty BotID is NEVER promoted to
// HostControl; callers MUST either pass an explicit non-empty BotID (Agent
// runs) or explicitly set HostControl=true from an authenticated host
// control-plane route. Conflicting HostControl+BotID identities are also rejected.
func (c ExecutionContext) Normalized() (ExecutionContext, error) {
	out := c
	out.BotID = strings.TrimSpace(out.BotID)
	if out.HostControl && out.BotID != "" {
		return ExecutionContext{}, errno.AuthForbidden.WithMessage(
			"Conflicting browser execution identity: host control context cannot specify bot_id.",
		)
	}
	if !out.HostControl && out.BotID == "" {
		return ExecutionContext{}, errno.AuthForbidden.WithMessage(
			"Browser execution requires an authenticated host control context or a non-empty bot_id.",
		)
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
	if strings.TrimSpace(out.Actor) == "" {
		out.Actor = "user"
	}
	actor, err := ValidateOpenedBy(out.Actor)
	if err != nil {
		return ExecutionContext{}, err
	}
	out.Actor = actor
	return out, nil
}

// HTTP response envelopes shared with biz/handler/automation.

// ProfileListResponse is the JSON envelope for GET /v1/browser/profiles.
type ProfileListResponse struct {
	Items []ProfileView `json:"items"`
}

// TabListResponse is the JSON envelope for GET /v1/browser/tabs.
type TabListResponse struct {
	Items []TabView `json:"items"`
}

// HandoffTakeoverResponse is returned by POST /v1/browser/tabs/:browser_tab_id/handoff/takeover.
type HandoffTakeoverResponse struct {
	Tab TabView `json:"tab"`
}

// HandoffResumeResponse is returned by POST /v1/browser/tabs/:browser_tab_id/handoff/resume.
type HandoffResumeResponse struct {
	Tab                 TabView `json:"tab"`
	ResolvedInboxItemID *string `json:"resolved_inbox_item_id"`
	SessionWoken        *bool   `json:"session_woken,omitempty"`
	WakeRunID           *string `json:"wake_run_id,omitempty"`
}

// InternalBrowserCloseData is returned inside data for browser close responses.
type InternalBrowserCloseData struct {
	BrowserTabID string `json:"browser_tab_id"`
	Closed       bool   `json:"closed"`
}

// InternalBrowserResponse is the structured envelope for browser action results.
type InternalBrowserResponse struct {
	OK     bool   `json:"ok"`
	Action string `json:"action"`
	Data   any    `json:"data"`
}

var (
	safeProfileIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
	botOwnerRe      = regexp.MustCompile(`^bot:[A-Za-z0-9._-]+$`)
	validActions    = map[ActionKind]struct{}{
		ActionGoto: {}, ActionClick: {}, ActionFill: {}, ActionType: {},
		ActionSelect: {}, ActionPress: {}, ActionScroll: {}, ActionHover: {},
		ActionWait: {}, ActionUpload: {}, ActionDialog: {}, ActionEval: {},
		ActionRead: {}, ActionScreenshot: {}, ActionSnapshot: {},
	}
	allowedSecretRefKeys = map[string]struct{}{"secret_ref": {}}
	nonNullSecretRefKeys = map[string]struct{}{"secret_ref": {}}
	allowedCursorKeys    = map[string]struct{}{"x": {}, "y": {}, "label": {}}
	nonNullCursorKeys    = map[string]struct{}{"x": {}, "y": {}}
	allowedExtraArgsKeys = map[string]struct{}{"annotate": {}, "direction": {}, "amount": {}, "ms": {}, "prompt_text": {}}
	nonNullExtraArgsKeys = map[string]struct{}{"annotate": {}, "direction": {}, "amount": {}, "ms": {}, "prompt_text": {}}
	allowedBatchStepKeys = map[string]struct{}{
		"action": {}, "url": {}, "selector": {}, "ref": {}, "value": {},
		"secret_ref": {}, "key": {}, "expect_url": {}, "delta": {},
		"interactive_only": {}, "compact": {}, "timeout_ms": {},
		"cursor": {}, "extra_args": {},
	}
)

// ValidateProfileID enforces strict single-segment identifier syntax for
// browser profile IDs, rejecting traversal, Windows reserved device names
// (via safefs), and leading/trailing spaces.
func ValidateProfileID(profileID string) (string, error) {
	if profileID == "" || profileID != strings.TrimSpace(profileID) {
		return "", errno.ValidationError.WithMessage("Browser profile_id must not be blank or padded with spaces.")
	}
	if !safeProfileIDRe.MatchString(profileID) {
		return "", errno.ValidationError.
			WithMessage(fmt.Sprintf("Browser profile_id %q contains forbidden characters.", profileID)).
			WithDetails(map[string]string{"profile_id": profileID})
	}
	if safefs.IsWindowsReservedDeviceName(profileID) {
		return "", errno.ValidationError.
			WithMessage(fmt.Sprintf("Browser profile_id %q uses a reserved device name.", profileID)).
			WithDetails(map[string]string{"profile_id": profileID})
	}
	return profileID, nil
}

// ValidateProfileScope checks that scope is one of global, project, or bot.
func ValidateProfileScope(scope ProfileScope) error {
	switch scope {
	case ProfileScopeGlobal, ProfileScopeProject, ProfileScopeBot:
		return nil
	default:
		return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid browser profile scope_kind %q.", scope))
	}
}

// ValidateHostKind checks that hostKind is desktop or headless.
func ValidateHostKind(hostKind HostKind) error {
	switch hostKind {
	case HostKindDesktop, HostKindHeadless:
		return nil
	default:
		return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid browser host_kind %q.", hostKind))
	}
}

// ValidateBrowserTabID enforces the canonical btab_ prefix for browser_tab_id.
func ValidateBrowserTabID(tabID string) (string, error) {
	cleaned := strings.TrimSpace(tabID)
	if !strings.HasPrefix(cleaned, constants.PrefixBrowserTab) || len(cleaned) <= len(constants.PrefixBrowserTab) {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("browser_tab_id must start with %q, got %q.", constants.PrefixBrowserTab, tabID),
		)
	}
	return cleaned, nil
}

// ValidateOpenedBy enforces that tab ownership actors are either "user" or "bot:<id>".
func ValidateOpenedBy(actor string) (string, error) {
	cleaned := strings.TrimSpace(actor)
	if cleaned == "user" || botOwnerRe.MatchString(cleaned) {
		return cleaned, nil
	}
	return "", errno.ValidationError.WithMessage(fmt.Sprintf("opened_by must be 'user' or 'bot:<id>', got %q.", actor))
}

// ValidateActionKind verifies that action is a supported browser action.
func ValidateActionKind(action ActionKind) error {
	if _, ok := validActions[action]; !ok {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported browser action %q.", action))
	}
	return nil
}

// Validate checks single-step browser action invariants and navigation URLs.
func (r ActionRequest) Validate(allowedRoots []string) error {
	if err := ValidateActionKind(r.Action); err != nil {
		return err
	}
	if r.SecretRef != nil {
		if r.Value != nil {
			return errno.ValidationError.WithMessage("Cannot specify both plaintext 'value' and 'secret_ref' in the same action.")
		}
		if strings.TrimSpace(r.SecretRef.SecretRef) == "" {
			return errno.ValidationError.WithMessage("secret_ref must not be empty.")
		}
		if r.Action != ActionFill && r.Action != ActionType {
			return errno.ValidationError.WithMessage("'secret_ref' is only permitted for 'fill' or 'type' actions.")
		}
	}
	if r.Action == ActionGoto {
		if r.URL == nil || strings.TrimSpace(*r.URL) == "" {
			return errno.ValidationError.WithMessage("'goto' action requires non-empty 'url'.")
		}
		if err := ValidateNavigationURL(*r.URL, allowedRoots, false); err != nil {
			return err
		}
	} else if r.URL != nil && strings.TrimSpace(*r.URL) != "" {
		if err := ValidateNavigationURL(*r.URL, allowedRoots, false); err != nil {
			return err
		}
	}
	if r.ExpectURL != nil && strings.TrimSpace(*r.ExpectURL) != "" {
		if err := ValidateNavigationURL(*r.ExpectURL, allowedRoots, true); err != nil {
			return err
		}
	}
	if r.ExtraArgs != nil && strings.TrimSpace(r.ExtraArgs.Direction) != "" {
		if _, err := validateDriverDirection(r.ExtraArgs.Direction); err != nil {
			return err
		}
	}
	if r.TimeoutMS != 0 && (r.TimeoutMS < 100 || r.TimeoutMS > 120_000) {
		return errno.ValidationError.WithMessage("timeout_ms must be between 100 and 120000.")
	}
	return nil
}

// Validate checks batch step count, expect_url, and validates every step.
func (b BatchRequest) Validate(allowedRoots []string) error {
	if len(b.Steps) == 0 || len(b.Steps) > 50 {
		return errno.ValidationError.WithMessage("Batch request requires between 1 and 50 steps.")
	}
	if b.ExpectURL != nil && strings.TrimSpace(*b.ExpectURL) != "" {
		if err := ValidateNavigationURL(*b.ExpectURL, allowedRoots, true); err != nil {
			return err
		}
	}
	for i, step := range b.Steps {
		if err := step.Validate(allowedRoots); err != nil {
			return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid batch step[%d]: %v", i, err))
		}
	}
	return nil
}

// RejectBrowserPageIDJSON scans arbitrary JSON recursively and returns 422
// VALIDATION_ERROR if any object contains "browser_page_id" in any letter case.
func RejectBrowserPageIDJSON(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	return scanJSONForForbiddenKey(trimmed)
}

func scanJSONForForbiddenKey(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	switch trimmed[0] {
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil
		}
		for k, v := range obj {
			if strings.EqualFold(k, "browser_page_id") {
				return errno.ValidationError.WithMessage("Use 'browser_tab_id' instead of forbidden 'browser_page_id'.")
			}
			if err := scanJSONForForbiddenKey(v); err != nil {
				return err
			}
		}
	case '[':
		var arr []json.RawMessage
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return nil
		}
		for _, item := range arr {
			if err := scanJSONForForbiddenKey(item); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidateStrictActionPayloadJSON verifies that nested secret_ref, cursor, and
// extra_args objects in an action request use exact case-sensitive keys and
// never assign explicit JSON null to non-pointer fields.
func ValidateStrictActionPayloadJSON(rawBody []byte) error {
	trimmed := bytes.TrimSpace(rawBody)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &root); err != nil {
		return nil
	}
	return validateNestedActionObjects(root, "")
}

// ValidateStrictNestedStepKeys ensures nested step objects (and their nested
// secret_ref, cursor, and extra_args objects) in a batch request reject
// case-variant keys and explicit JSON null on non-nullable fields.
func ValidateStrictNestedStepKeys(rawBody []byte) error {
	trimmed := bytes.TrimSpace(rawBody)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &root); err != nil {
		return nil
	}
	rawSteps, ok := root["steps"]
	if !ok {
		return nil
	}
	if bytes.Equal(bytes.TrimSpace(rawSteps), []byte("null")) {
		return errno.ValidationError.WithMessage("field \"steps\" must not be null")
	}
	var steps []json.RawMessage
	if err := json.Unmarshal(rawSteps, &steps); err != nil {
		return errno.ValidationError.WithMessage("field \"steps\" must be a JSON array")
	}
	for i, stepRaw := range steps {
		if err := validateSingleBatchStepJSON(i, stepRaw); err != nil {
			return err
		}
	}
	return nil
}

func validateSingleBatchStepJSON(idx int, stepRaw json.RawMessage) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(stepRaw), &fields); err != nil || fields == nil {
		return errno.ValidationError.WithMessage(fmt.Sprintf("steps[%d] must be a JSON object", idx))
	}
	for k, v := range fields {
		if strings.EqualFold(k, "browser_page_id") {
			return errno.ValidationError.WithMessage("Use 'browser_tab_id' instead of forbidden 'browser_page_id'.")
		}
		if _, ok := allowedBatchStepKeys[k]; !ok {
			return errno.ValidationError.WithMessage(fmt.Sprintf("json: unknown field %q in steps[%d]", k, idx))
		}
		if (k == "action" || k == "timeout_ms" || k == "delta" || k == "interactive_only" || k == "compact") &&
			bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return errno.ValidationError.WithMessage(fmt.Sprintf("field %q in steps[%d] must not be null", k, idx))
		}
	}
	return validateNestedActionObjects(fields, fmt.Sprintf("steps[%d].", idx))
}

func validateNestedActionObjects(fields map[string]json.RawMessage, prefix string) error {
	nestedSpecs := []struct {
		key     string
		allowed map[string]struct{}
		nonNull map[string]struct{}
	}{
		{"secret_ref", allowedSecretRefKeys, nonNullSecretRefKeys},
		{"cursor", allowedCursorKeys, nonNullCursorKeys},
		{"extra_args", allowedExtraArgsKeys, nonNullExtraArgsKeys},
	}
	for _, spec := range nestedSpecs {
		raw, ok := fields[spec.key]
		if !ok {
			continue
		}
		if err := validateStrictJSONObject(raw, prefix+spec.key, spec.allowed, spec.nonNull); err != nil {
			return err
		}
	}
	return nil
}

func validateStrictJSONObject(
	raw json.RawMessage,
	path string,
	allowed map[string]struct{},
	nonNull map[string]struct{},
) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return errno.ValidationError.WithMessage(fmt.Sprintf("field %q must be a JSON object", path))
	}
	for k, v := range obj {
		if strings.EqualFold(k, "browser_page_id") {
			return errno.ValidationError.WithMessage("Use 'browser_tab_id' instead of forbidden 'browser_page_id'.")
		}
		if _, ok := allowed[k]; !ok {
			return errno.ValidationError.WithMessage(fmt.Sprintf("json: unknown field %q in %s", k, path))
		}
		if _, mustNonNull := nonNull[k]; mustNonNull && bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return errno.ValidationError.WithMessage(fmt.Sprintf("field %q in %s must not be null", k, path))
		}
	}
	return nil
}
