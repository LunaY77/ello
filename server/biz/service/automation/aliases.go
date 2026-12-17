// Package automation re-exports Ello's browser and computer automation
// subpackages (ports, browser, computer) as transitional aliases so assembly
// packages (biz/app) and router middleware continue to compile seamlessly
// while domain handlers import the subpackages directly.
package automation

import (
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	"github.com/LunaY77/ello/server/biz/service/automation/computer"
	"github.com/LunaY77/ello/server/biz/service/automation/ports"
)

// HostBridgeDispatcher aliases ports.HostBridgeDispatcher.
type (
	HostBridgeDispatcher = ports.HostBridgeDispatcher
	// SecretRef aliases ports.SecretRef.
	SecretRef = ports.SecretRef
	// SecretResolver aliases ports.SecretResolver.
	SecretResolver = ports.SecretResolver
	// InboxStore aliases ports.InboxStore.
	InboxStore = ports.InboxStore
	// PermissionEvaluator aliases ports.PermissionEvaluator.
	PermissionEvaluator = ports.PermissionEvaluator
)

// FixedPasswordMask masks password readbacks to a constant length.
const FixedPasswordMask = ports.FixedPasswordMask

// Shared ports helper aliases.
var (
	ResolveBrowserRoute    = ports.ResolveBrowserRoute
	ResolveComputerRoute   = ports.ResolveComputerRoute
	NormalizePasswordMasks = ports.NormalizePasswordMasks
)

// BrowserProfileScope aliases browser.ProfileScope.
type (
	BrowserProfileScope = browser.ProfileScope
	// BrowserHostKind aliases browser.HostKind.
	BrowserHostKind = browser.HostKind
	// BrowserControlOwner aliases browser.ControlOwner.
	BrowserControlOwner = browser.ControlOwner
	// BrowserActionKind aliases browser.ActionKind.
	BrowserActionKind = browser.ActionKind
	// RealtimeHandoffReason aliases browser.RealtimeHandoffReason.
	RealtimeHandoffReason = browser.RealtimeHandoffReason
	// BrowserTabUpdatedEvent aliases browser.TabUpdatedEvent.
	BrowserTabUpdatedEvent = browser.TabUpdatedEvent
	// DesignAnnotationsChangedEvent aliases browser.DesignAnnotationsChangedEvent.
	DesignAnnotationsChangedEvent = browser.DesignAnnotationsChangedEvent
	// BrowserAgentCursorEvent aliases browser.AgentCursorEvent.
	BrowserAgentCursorEvent = browser.AgentCursorEvent
	// BrowserHandoffRequiredEvent aliases browser.HandoffRequiredEvent.
	BrowserHandoffRequiredEvent = browser.HandoffRequiredEvent
	// RealtimePublisher aliases browser.RealtimePublisher.
	RealtimePublisher = browser.RealtimePublisher
	// BrowserProfileView aliases browser.ProfileView.
	BrowserProfileView = browser.ProfileView
	// CreateProfileInput aliases browser.CreateProfileInput.
	CreateProfileInput = browser.CreateProfileInput
	// BrowserTabView aliases browser.TabView.
	BrowserTabView = browser.TabView
	// CreateTabInput aliases browser.CreateTabInput.
	CreateTabInput = browser.CreateTabInput
	// UpdateTabInput aliases browser.UpdateTabInput.
	UpdateTabInput = browser.UpdateTabInput
	// CursorPosition aliases browser.CursorPosition.
	CursorPosition = browser.CursorPosition
	// BrowserActionExtraArgs aliases browser.ActionExtraArgs.
	BrowserActionExtraArgs = browser.ActionExtraArgs
	// BrowserActionRequest aliases browser.ActionRequest.
	BrowserActionRequest = browser.ActionRequest
	// SafeActionAudit aliases browser.SafeActionAudit.
	SafeActionAudit = browser.SafeActionAudit
	// BrowserActionEffects aliases browser.ActionEffects.
	BrowserActionEffects = browser.ActionEffects
	// BrowserActionResult aliases browser.ActionResult.
	BrowserActionResult = browser.ActionResult
	// BrowserBatchRequest aliases browser.BatchRequest.
	BrowserBatchRequest = browser.BatchRequest
	// BrowserBatchStepResult aliases browser.BatchStepResult.
	BrowserBatchStepResult = browser.BatchStepResult
	// BrowserBatchResult aliases browser.BatchResult.
	BrowserBatchResult = browser.BatchResult
	// BrowserSnapshotResult aliases browser.SnapshotResult.
	BrowserSnapshotResult = browser.SnapshotResult
	// BrowserExecutionContext aliases browser.ExecutionContext.
	BrowserExecutionContext = browser.ExecutionContext
	// PageAnnotationView aliases browser.PageAnnotationView.
	PageAnnotationView = browser.PageAnnotationView
	// CreateAnnotationInput aliases browser.CreateAnnotationInput.
	CreateAnnotationInput = browser.CreateAnnotationInput
	// UpdateAnnotationInput aliases browser.UpdateAnnotationInput.
	UpdateAnnotationInput = browser.UpdateAnnotationInput
	// BrowserProfileListResponse aliases browser.ProfileListResponse.
	BrowserProfileListResponse = browser.ProfileListResponse
	// BrowserTabListResponse aliases browser.TabListResponse.
	BrowserTabListResponse = browser.TabListResponse
	// HandoffTakeoverResponse aliases browser.HandoffTakeoverResponse.
	HandoffTakeoverResponse = browser.HandoffTakeoverResponse
	// HandoffResumeResponse aliases browser.HandoffResumeResponse.
	HandoffResumeResponse = browser.HandoffResumeResponse
	// InternalBrowserCloseData aliases browser.InternalBrowserCloseData.
	InternalBrowserCloseData = browser.InternalBrowserCloseData
	// InternalBrowserResponse aliases browser.InternalBrowserResponse.
	InternalBrowserResponse = browser.InternalBrowserResponse
	// HandoffCategory aliases browser.HandoffCategory.
	HandoffCategory = browser.HandoffCategory
	// HandoffDetection aliases browser.HandoffDetection.
	HandoffDetection = browser.HandoffDetection
	// HandoffSignals aliases browser.HandoffSignals.
	HandoffSignals = browser.HandoffSignals
	// HandoffDetectInput aliases browser.HandoffDetectInput.
	HandoffDetectInput = browser.HandoffDetectInput
	// HandoffDetector aliases browser.HandoffDetector.
	HandoffDetector = browser.HandoffDetector
	// PageLedgerEntry aliases browser.PageLedgerEntry.
	PageLedgerEntry = browser.PageLedgerEntry
	// PageLedger aliases browser.PageLedger.
	PageLedger = browser.PageLedger
	// SnapshotDiff aliases browser.SnapshotDiff.
	SnapshotDiff = browser.SnapshotDiff
	// SnapshotDeltaTracker aliases browser.SnapshotDeltaTracker.
	SnapshotDeltaTracker = browser.SnapshotDeltaTracker
	// SubprocessResult aliases browser.SubprocessResult.
	SubprocessResult = browser.SubprocessResult
	// CommandRunner aliases browser.CommandRunner.
	CommandRunner = browser.CommandRunner
	// DriverOutput aliases browser.DriverOutput.
	DriverOutput = browser.DriverOutput
	// DriverBatchStepOutput aliases browser.DriverBatchStepOutput.
	DriverBatchStepOutput = browser.DriverBatchStepOutput
	// ProcCommandRunner aliases browser.ProcCommandRunner.
	ProcCommandRunner = browser.ProcCommandRunner
	// HeadlessDriver aliases browser.HeadlessDriver.
	HeadlessDriver = browser.HeadlessDriver
	// HeadlessBrowserPoolConfig aliases browser.HeadlessBrowserPoolConfig.
	HeadlessBrowserPoolConfig = browser.HeadlessBrowserPoolConfig
	// HeadlessBrowserPool aliases browser.HeadlessBrowserPool.
	HeadlessBrowserPool = browser.HeadlessBrowserPool
	// BrowserServiceConfig aliases browser.ServiceConfig.
	BrowserServiceConfig = browser.ServiceConfig
	// BrowserService aliases browser.Service.
	BrowserService = browser.Service
)

// Browser subpackage constant aliases.
const (
	ProfileScopeGlobal  = browser.ProfileScopeGlobal
	ProfileScopeProject = browser.ProfileScopeProject
	ProfileScopeBot     = browser.ProfileScopeBot

	HostKindDesktop  = browser.HostKindDesktop
	HostKindHeadless = browser.HostKindHeadless

	ControlOwnerAgent = browser.ControlOwnerAgent
	ControlOwnerHuman = browser.ControlOwnerHuman

	ActionGoto       = browser.ActionGoto
	ActionClick      = browser.ActionClick
	ActionFill       = browser.ActionFill
	ActionType       = browser.ActionType
	ActionSelect     = browser.ActionSelect
	ActionPress      = browser.ActionPress
	ActionScroll     = browser.ActionScroll
	ActionHover      = browser.ActionHover
	ActionWait       = browser.ActionWait
	ActionUpload     = browser.ActionUpload
	ActionDialog     = browser.ActionDialog
	ActionEval       = browser.ActionEval
	ActionRead       = browser.ActionRead
	ActionScreenshot = browser.ActionScreenshot
	ActionSnapshot   = browser.ActionSnapshot

	RealtimeReasonPasskey    = browser.RealtimeReasonPasskey
	RealtimeReasonCaptcha    = browser.RealtimeReasonCaptcha
	RealtimeReasonLogin      = browser.RealtimeReasonLogin
	RealtimeReasonPayment    = browser.RealtimeReasonPayment
	RealtimeReasonPermission = browser.RealtimeReasonPermission
	RealtimeReasonOther      = browser.RealtimeReasonOther

	HandoffPasskeyWebAuthn           = browser.HandoffPasskeyWebAuthn
	HandoffOAuthSSO                  = browser.HandoffOAuthSSO
	HandoffTwoFactorOTP              = browser.HandoffTwoFactorOTP
	HandoffCaptchaTurnstile          = browser.HandoffCaptchaTurnstile
	HandoffPaymentCheckout           = browser.HandoffPaymentCheckout
	HandoffFilePicker                = browser.HandoffFilePicker
	HandoffOSPermissionNotifications = browser.HandoffOSPermissionNotifications
	HandoffOSPermissionGeolocation   = browser.HandoffOSPermissionGeolocation
	HandoffOSPermissionCamera        = browser.HandoffOSPermissionCamera
	HandoffOSPermissionMicrophone    = browser.HandoffOSPermissionMicrophone
	HandoffOSPermissionClipboard     = browser.HandoffOSPermissionClipboard
	HandoffOSPermissionUSBBluetooth  = browser.HandoffOSPermissionUSBBluetooth
	HandoffOSPermissionLocalNetwork  = browser.HandoffOSPermissionLocalNetwork
	HandoffPasswordManagerDialog     = browser.HandoffPasswordManagerDialog
	HandoffLoginWall                 = browser.HandoffLoginWall
	HandoffNativeDialogPrint         = browser.HandoffNativeDialogPrint
	HandoffCertificateClientAuth     = browser.HandoffCertificateClientAuth
	HandoffManualTakeover            = browser.HandoffManualTakeover
)

// Browser subpackage constructor and helper aliases.
var (
	NewBrowserService               = browser.NewBrowserService
	NewHeadlessDriver               = browser.NewHeadlessDriver
	NewProcCommandRunner            = browser.NewProcCommandRunner
	NewHeadlessBrowserPool          = browser.NewHeadlessBrowserPool
	NewPageLedger                   = browser.NewPageLedger
	NewHandoffDetector              = browser.NewHandoffDetector
	NewSnapshotDeltaTracker         = browser.NewSnapshotDeltaTracker
	CompactSnapshotText             = browser.CompactSnapshotText
	ValidateNavigationURL           = browser.ValidateNavigationURL
	ExtractOrigin                   = browser.ExtractOrigin
	RedactURL                       = browser.RedactURL
	ValidateProfileID               = browser.ValidateProfileID
	ValidateProfileScope            = browser.ValidateProfileScope
	ValidateHostKind                = browser.ValidateHostKind
	ValidateBrowserTabID            = browser.ValidateBrowserTabID
	ValidateOpenedBy                = browser.ValidateOpenedBy
	ValidateActionKind              = browser.ValidateActionKind
	RejectBrowserPageIDJSON         = browser.RejectBrowserPageIDJSON
	ValidateStrictActionPayloadJSON = browser.ValidateStrictActionPayloadJSON
	ValidateStrictNestedStepKeys    = browser.ValidateStrictNestedStepKeys
)

// ComputerActionKind aliases computer.ActionKind.
type (
	ComputerActionKind = computer.ActionKind
	// ComputerDeliveryMode aliases computer.DeliveryMode.
	ComputerDeliveryMode = computer.DeliveryMode
	// ComputerScope aliases computer.Scope.
	ComputerScope = computer.Scope
	// ComputerScrollDirection aliases computer.ScrollDirection.
	ComputerScrollDirection = computer.ScrollDirection
	// VerificationState aliases computer.VerificationState.
	VerificationState = computer.VerificationState
	// ActionVerification aliases computer.ActionVerification.
	ActionVerification = computer.ActionVerification
	// ComputerPermissionsGuidance aliases computer.PermissionsGuidance.
	ComputerPermissionsGuidance = computer.PermissionsGuidance
	// ComputerPermissionsStatus aliases computer.PermissionsStatus.
	ComputerPermissionsStatus = computer.PermissionsStatus
	// ComputerConfigState aliases computer.ConfigState.
	ComputerConfigState = computer.ConfigState
	// ComputerStatusResult aliases computer.StatusResult.
	ComputerStatusResult = computer.StatusResult
	// ComputerWindowBounds aliases computer.WindowBounds.
	ComputerWindowBounds = computer.WindowBounds
	// ScreenRegionBounds aliases computer.ScreenRegionBounds.
	ScreenRegionBounds = computer.ScreenRegionBounds
	// ComputerWindowInfo aliases computer.WindowInfo.
	ComputerWindowInfo = computer.WindowInfo
	// ComputerAppInfo aliases computer.AppInfo.
	ComputerAppInfo = computer.AppInfo
	// ComputerAppsResult aliases computer.AppsResult.
	ComputerAppsResult = computer.AppsResult
	// ComputerSnapshotElement aliases computer.SnapshotElement.
	ComputerSnapshotElement = computer.SnapshotElement
	// ComputerSnapshotRequest aliases computer.SnapshotRequest.
	ComputerSnapshotRequest = computer.SnapshotRequest
	// ComputerSnapshotResult aliases computer.SnapshotResult.
	ComputerSnapshotResult = computer.SnapshotResult
	// ComputerScreenshotRequest aliases computer.ScreenshotRequest.
	ComputerScreenshotRequest = computer.ScreenshotRequest
	// ComputerScreenshotResult aliases computer.ScreenshotResult.
	ComputerScreenshotResult = computer.ScreenshotResult
	// ComputerActionRequest aliases computer.ActionRequest.
	ComputerActionRequest = computer.ActionRequest
	// SafeComputerAudit aliases computer.SafeComputerAudit.
	SafeComputerAudit = computer.SafeComputerAudit
	// ComputerActionResult aliases computer.ActionResult.
	ComputerActionResult = computer.ActionResult
	// ComputerExecutionContext aliases computer.ExecutionContext.
	ComputerExecutionContext = computer.ExecutionContext
	// ComputerAuditEntry aliases computer.AuditEntry.
	ComputerAuditEntry = computer.AuditEntry
	// VerificationEvidence aliases computer.VerificationEvidence.
	VerificationEvidence = computer.VerificationEvidence
	// RawVerificationInput aliases computer.RawVerificationInput.
	RawVerificationInput = computer.RawVerificationInput
	// ComputerToggleStore aliases computer.ToggleStore.
	ComputerToggleStore = computer.ToggleStore
	// ComputerRateLimiter aliases computer.RateLimiter.
	ComputerRateLimiter = computer.RateLimiter
	// ComputerAuditLog aliases computer.AuditLog.
	ComputerAuditLog = computer.AuditLog
	// ComputerServiceConfig aliases computer.ServiceConfig.
	ComputerServiceConfig = computer.ServiceConfig
	// ComputerService aliases computer.Service.
	ComputerService = computer.Service
)

// Computer subpackage constant aliases.
const (
	ComputerActionClick       = computer.ComputerActionClick
	ComputerActionDoubleClick = computer.ComputerActionDoubleClick
	ComputerActionRightClick  = computer.ComputerActionRightClick
	ComputerActionSetValue    = computer.ComputerActionSetValue
	ComputerActionType        = computer.ComputerActionType
	ComputerActionPress       = computer.ComputerActionPress
	ComputerActionHotkey      = computer.ComputerActionHotkey
	ComputerActionScroll      = computer.ComputerActionScroll
	ComputerActionDrag        = computer.ComputerActionDrag

	DeliveryBackground = computer.DeliveryBackground
	DeliveryForeground = computer.DeliveryForeground

	ScopeWindow  = computer.ScopeWindow
	ScopeDesktop = computer.ScopeDesktop

	ScrollUp    = computer.ScrollUp
	ScrollDown  = computer.ScrollDown
	ScrollLeft  = computer.ScrollLeft
	ScrollRight = computer.ScrollRight

	VerificationVerified     = computer.VerificationVerified
	VerificationUnverified   = computer.VerificationUnverified
	VerificationContradicted = computer.VerificationContradicted

	ComputerUseEnvVar         = computer.ComputerUseEnvVar
	ComputerUseConfigFilename = computer.ComputerUseConfigFilename
	MaxComputerInputRunes     = computer.MaxComputerInputRunes
)

// Computer subpackage constructor and helper aliases.
var (
	NewComputerService           = computer.NewComputerService
	NewComputerToggleStore       = computer.NewComputerToggleStore
	NewComputerRateLimiter       = computer.NewComputerRateLimiter
	NewComputerAuditLog          = computer.NewComputerAuditLog
	DefaultPermissionsGuidance   = computer.DefaultPermissionsGuidance
	NormalizeActionVerification  = computer.NormalizeActionVerification
	NormalizeAppNameForPolicy    = computer.NormalizeAppNameForPolicy
	IsL3BlockedTarget            = computer.IsL3BlockedTarget
	AssertNotL3BlockedTarget     = computer.AssertNotL3BlockedTarget
	NormalizeKeyCombo            = computer.NormalizeKeyCombo
	AssertNotBlockedHotkey       = computer.AssertNotBlockedHotkey
	ValidateComputerInputBounds  = computer.ValidateComputerInputBounds
	RequiresL2ForegroundApproval = computer.RequiresL2ForegroundApproval
)
