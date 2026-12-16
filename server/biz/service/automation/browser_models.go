package automation

import (
	"strings"

	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
)

// BrowserProfileScope identifies the isolation scope of a browser profile.
type BrowserProfileScope string

// Canonical browser profile scopes enforced by the database constraint.
const (
	ProfileScopeGlobal  BrowserProfileScope = "global"
	ProfileScopeProject BrowserProfileScope = "project"
	ProfileScopeBot     BrowserProfileScope = "bot"
)

// BrowserHostKind identifies whether a tab executes on desktop or headless host.
type BrowserHostKind string

// Canonical browser tab host kinds.
const (
	HostKindDesktop  BrowserHostKind = "desktop"
	HostKindHeadless BrowserHostKind = "headless"
)

// BrowserControlOwner tracks whether agent or human currently owns a tab.
type BrowserControlOwner string

// Canonical tab control owners.
const (
	ControlOwnerAgent BrowserControlOwner = "agent"
	ControlOwnerHuman BrowserControlOwner = "human"
)

// BrowserActionKind enumerates supported single-step browser automation actions.
type BrowserActionKind string

// Canonical browser action kinds.
const (
	ActionGoto       BrowserActionKind = "goto"
	ActionClick      BrowserActionKind = "click"
	ActionFill       BrowserActionKind = "fill"
	ActionType       BrowserActionKind = "type"
	ActionSelect     BrowserActionKind = "select"
	ActionPress      BrowserActionKind = "press"
	ActionScroll     BrowserActionKind = "scroll"
	ActionHover      BrowserActionKind = "hover"
	ActionWait       BrowserActionKind = "wait"
	ActionUpload     BrowserActionKind = "upload"
	ActionDialog     BrowserActionKind = "dialog"
	ActionEval       BrowserActionKind = "eval"
	ActionRead       BrowserActionKind = "read"
	ActionScreenshot BrowserActionKind = "screenshot"
	ActionSnapshot   BrowserActionKind = "snapshot"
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

// BrowserProfileView is the read-only projection of a browser profile partition.
type BrowserProfileView struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	ScopeKind    BrowserProfileScope `json:"scope_kind"`
	OwnerID      *string             `json:"owner_id"`
	PartitionKey string              `json:"partition_key"`
	CreatedAt    string              `json:"created_at"`
}

// CreateProfileInput captures validated inputs for creating a browser profile.
type CreateProfileInput struct {
	Name         string
	ScopeKind    BrowserProfileScope
	OwnerID      *string
	PartitionKey *string
	ProfileID    *string
}

// BrowserTabView is the read-only projection of a controlled browser tab.
type BrowserTabView struct {
	BrowserTabID       string              `json:"browser_tab_id"`
	SessionID          *string             `json:"session_id"`
	ProjectID          *string             `json:"project_id"`
	ProfileID          string              `json:"profile_id"`
	URL                string              `json:"url"`
	Title              string              `json:"title"`
	HostKind           BrowserHostKind     `json:"host_kind"`
	IsPinned           bool                `json:"is_pinned"`
	OpenedBy           string              `json:"opened_by"`
	HandoffActive      bool                `json:"handoff_active"`
	HandoffInboxItemID *string             `json:"handoff_inbox_item_id"`
	ControlOwner       BrowserControlOwner `json:"control_owner"`
	ControlEpoch       int64               `json:"control_epoch"`
	LastActiveAt       string              `json:"last_active_at"`
	CreatedAt          string              `json:"created_at"`
}

// CreateTabInput captures inputs for opening a new controlled browser tab.
type CreateTabInput struct {
	ProfileID            string
	SessionID            *string
	ProjectID            *string
	URL                  string
	Title                string
	IsPinned             bool
	OpenedBy             string
	ComputerTarget       *string
	IsBackgroundWorkflow bool
	PreferredHostID      *string
	BrowserTabID         *string
}

// UpdateTabInput captures partial metadata updates for PATCH /v1/browser/tabs/:id.
// ClearSessionID and ClearProjectID distinguish explicit JSON null (SQL NULL)
// from omitted fields.
type UpdateTabInput struct {
	URL            *string
	Title          *string
	HostKind       *BrowserHostKind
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

// BrowserActionExtraArgs carries strongly typed action-specific extra options.
type BrowserActionExtraArgs struct {
	Annotate  bool   `json:"annotate,omitempty"`
	Direction string `json:"direction,omitempty"`
	Amount    int    `json:"amount,omitempty"`
	MS        int    `json:"ms,omitempty"`
}

// BrowserActionRequest specifies a single controlled browser action.
type BrowserActionRequest struct {
	Action          BrowserActionKind       `json:"action"`
	URL             *string                 `json:"url,omitempty"`
	Selector        *string                 `json:"selector,omitempty"`
	Ref             *string                 `json:"ref,omitempty"`
	Value           *string                 `json:"value,omitempty"`
	SecretRef       *SecretRef              `json:"secret_ref,omitempty"`
	Key             *string                 `json:"key,omitempty"`
	ExpectURL       *string                 `json:"expect_url,omitempty"`
	Delta           *bool                   `json:"delta,omitempty"`
	InteractiveOnly *bool                   `json:"interactive_only,omitempty"`
	Compact         *bool                   `json:"compact,omitempty"`
	TimeoutMS       int                     `json:"timeout_ms,omitempty"`
	Cursor          *CursorPosition         `json:"cursor,omitempty"`
	ExtraArgs       *BrowserActionExtraArgs `json:"extra_args,omitempty"`
}

// EffectiveTimeoutMS returns the normalized timeout in milliseconds.
func (r BrowserActionRequest) EffectiveTimeoutMS() int {
	if r.TimeoutMS <= 0 {
		return 15_000
	}
	return r.TimeoutMS
}

// EffectiveDelta returns true unless Delta was explicitly set to false.
func (r BrowserActionRequest) EffectiveDelta() bool {
	return r.Delta == nil || *r.Delta
}

// EffectiveInteractiveOnly returns true unless InteractiveOnly was set to false.
func (r BrowserActionRequest) EffectiveInteractiveOnly() bool {
	return r.InteractiveOnly == nil || *r.InteractiveOnly
}

// EffectiveCompact returns true unless Compact was set to false.
func (r BrowserActionRequest) EffectiveCompact() bool {
	return r.Compact == nil || *r.Compact
}

// SafeActionAudit builds a strongly typed audit/Inbox object that never
// exposes plaintext input values or resolved secrets.
type SafeActionAudit struct {
	StepIndex   *int              `json:"step_index,omitempty"`
	Action      BrowserActionKind `json:"action"`
	URL         *string           `json:"url,omitempty"`
	Selector    *string           `json:"selector,omitempty"`
	Ref         *string           `json:"ref,omitempty"`
	SecretRef   *string           `json:"secret_ref,omitempty"`
	ValueLength *int              `json:"value_length,omitempty"`
	Key         *string           `json:"key,omitempty"`
	ExpectURL   *string           `json:"expect_url,omitempty"`
}

// BuildSafeAudit constructs a SafeActionAudit with zero plaintext exposure.
func (r BrowserActionRequest) BuildSafeAudit(stepIndex *int) SafeActionAudit {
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

// BrowserActionEffects summarizes redacted side effects of a browser action.
type BrowserActionEffects struct {
	URL             string            `json:"url"`
	Title           string            `json:"title"`
	Navigated       bool              `json:"navigated"`
	NewTabIDs       []string          `json:"new_tab_ids"`
	ConsoleErrors   []string          `json:"console_errors"`
	Dialogs         []string          `json:"dialogs"`
	Downloads       []string          `json:"downloads"`
	BlockedPrint    bool              `json:"blocked_print"`
	DeltaSnapshot   *string           `json:"delta_snapshot"`
	HandoffDetected *HandoffDetection `json:"handoff_detected"`
}

func normalizedEffects(e BrowserActionEffects) BrowserActionEffects {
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
		e.Downloads = []string{}
	}
	return e
}

// BrowserActionResult is the redacted outcome of a single browser action.
type BrowserActionResult struct {
	BrowserTabID        string               `json:"browser_tab_id"`
	Action              BrowserActionKind    `json:"action"`
	OK                  bool                 `json:"ok"`
	HostKind            BrowserHostKind      `json:"host_kind"`
	Output              string               `json:"output"`
	Effects             BrowserActionEffects `json:"effects"`
	PausedForHandoff    bool                 `json:"paused_for_handoff"`
	HandoffInboxItemID  *string              `json:"handoff_inbox_item_id"`
	ApprovalRequired    bool                 `json:"approval_required"`
	ApprovalInboxItemID *string              `json:"approval_inbox_item_id"`
	ErrorCode           *string              `json:"error_code"`
	ErrorMessage        *string              `json:"error_message"`
}

// BrowserBatchRequest specifies a multi-step browser batch operation.
type BrowserBatchRequest struct {
	Steps     []BrowserActionRequest `json:"steps"`
	Bail      *bool                  `json:"bail,omitempty"`
	ExpectURL *string                `json:"expect_url,omitempty"`
}

// EffectiveBail returns true unless Bail was explicitly set to false.
func (b BrowserBatchRequest) EffectiveBail() bool {
	return b.Bail == nil || *b.Bail
}

// BrowserBatchStepResult records a single step inside a batch execution.
type BrowserBatchStepResult struct {
	Index        int                  `json:"index"`
	Action       BrowserActionKind    `json:"action"`
	OK           bool                 `json:"ok"`
	Output       string               `json:"output"`
	Effects      BrowserActionEffects `json:"effects"`
	ErrorCode    *string              `json:"error_code"`
	ErrorMessage *string              `json:"error_message"`
}

// BrowserBatchResult aggregates step results and final effects for a batch.
type BrowserBatchResult struct {
	BrowserTabID        string                   `json:"browser_tab_id"`
	HostKind            BrowserHostKind          `json:"host_kind"`
	OK                  bool                     `json:"ok"`
	Bail                bool                     `json:"bail"`
	CompletedSteps      int                      `json:"completed_steps"`
	TotalSteps          int                      `json:"total_steps"`
	StoppedAtIndex      *int                     `json:"stopped_at_index"`
	PausedForHandoff    bool                     `json:"paused_for_handoff"`
	HandoffInboxItemID  *string                  `json:"handoff_inbox_item_id"`
	ApprovalRequired    bool                     `json:"approval_required"`
	ApprovalInboxItemID *string                  `json:"approval_inbox_item_id"`
	ErrorCode           *string                  `json:"error_code"`
	ErrorMessage        *string                  `json:"error_message"`
	Results             []BrowserBatchStepResult `json:"results"`
	FinalEffects        BrowserActionEffects     `json:"final_effects"`
}

// BrowserSnapshotResult holds a compacted or delta DOM/accessibility snapshot.
type BrowserSnapshotResult struct {
	BrowserTabID    string          `json:"browser_tab_id"`
	HostKind        BrowserHostKind `json:"host_kind"`
	URL             string          `json:"url"`
	Title           string          `json:"title"`
	Snapshot        string          `json:"snapshot"`
	IsDelta         bool            `json:"is_delta"`
	ChangedLines    int             `json:"changed_lines"`
	FullCharCount   int             `json:"full_char_count"`
	OutputCharCount int             `json:"output_char_count"`
	SavingsRatio    float64         `json:"savings_ratio"`
	PreservedRefs   []string        `json:"preserved_refs"`
}

// BrowserExecutionContext carries caller permission, routing, and session
// metadata for browser actions and snapshots.
type BrowserExecutionContext struct {
	BotID                 string
	SessionID             *string
	RunID                 *string
	SessionPermissionMode permission.Mode
	BotPermissionMode     permission.Mode
	PermissionPolicy      permission.Policy
	ComputerTarget        *string
	IsBackgroundWorkflow  bool
	PreferredHostID       *string
	Harness               session.HarnessID
	Actor                 string
}

// Normalized returns a copy of c populated with safe defaults.
func (c BrowserExecutionContext) Normalized() (BrowserExecutionContext, error) {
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
	if strings.TrimSpace(out.Actor) == "" {
		out.Actor = "user"
	}
	actor, err := ValidateOpenedBy(out.Actor)
	if err != nil {
		return BrowserExecutionContext{}, err
	}
	out.Actor = actor
	return out, nil
}
