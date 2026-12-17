package harness

// Slim backward-compatible aliases re-exporting sub-package symbols so external
// callers (biz/app, biz/handler/harness, tests/integration, and harness_test)
// compile with zero breaking changes during parallel domain refactoring.

import (
	"github.com/LunaY77/ello/server/biz/service/harness/agy"
	"github.com/LunaY77/ello/server/biz/service/harness/claude"
	"github.com/LunaY77/ello/server/biz/service/harness/codex"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/harness/native"
	"github.com/LunaY77/ello/server/biz/service/harness/skills"
)

// Core types and constants.
type (
	// AuthMode aliases core.AuthMode.
	AuthMode = core.AuthMode
	// SlashCommandSpec aliases core.SlashCommandSpec.
	SlashCommandSpec = core.SlashCommandSpec
	// Capabilities aliases core.Capabilities.
	Capabilities = core.Capabilities
	// ModelCapabilitySchema aliases core.ModelCapabilitySchema.
	ModelCapabilitySchema = core.ModelCapabilitySchema
	// CircuitBreakerSnapshot aliases core.CircuitBreakerSnapshot.
	CircuitBreakerSnapshot = core.CircuitBreakerSnapshot
	// ProbeResult aliases core.ProbeResult.
	ProbeResult = core.ProbeResult
	// ListResponse aliases core.ListResponse.
	ListResponse = core.ListResponse
	// ProbeRequest aliases core.ProbeRequest.
	ProbeRequest = core.ProbeRequest
	// ToolsPolicy aliases core.ToolsPolicy.
	ToolsPolicy = core.ToolsPolicy
	// ExecutionBoundary aliases core.ExecutionBoundary.
	ExecutionBoundary = core.ExecutionBoundary
	// ApprovalRequest aliases core.ApprovalRequest.
	ApprovalRequest = core.ApprovalRequest
	// ApprovalDecision aliases core.ApprovalDecision.
	ApprovalDecision = core.ApprovalDecision
	// ApprovalBridge aliases core.ApprovalBridge.
	ApprovalBridge = core.ApprovalBridge
	// SkillRootProvider aliases core.SkillRootProvider.
	SkillRootProvider = core.SkillRootProvider
	// EventSink aliases core.EventSink.
	EventSink = core.EventSink
	// SessionBusSink aliases core.SessionBusSink.
	SessionBusSink = core.SessionBusSink
	// RunRequest aliases core.RunRequest.
	RunRequest = core.RunRequest
	// RunHandle aliases core.RunHandle.
	RunHandle = core.RunHandle
	// Runner aliases core.Runner.
	Runner = core.Runner
	// CommandFactory aliases core.CommandFactory.
	CommandFactory = core.CommandFactory
	// VersionProber aliases core.VersionProber.
	VersionProber = core.VersionProber
	// VersionProbeOutcome aliases core.VersionProbeOutcome.
	VersionProbeOutcome = core.VersionProbeOutcome
	// DetailedVersionProber aliases core.DetailedVersionProber.
	DetailedVersionProber = core.DetailedVersionProber
	// RunEnvBuilder aliases core.RunEnvBuilder.
	RunEnvBuilder = core.RunEnvBuilder
	// PermissionApprovalBridge aliases core.PermissionApprovalBridge.
	PermissionApprovalBridge = core.PermissionApprovalBridge
	// JSONRPCError aliases core.JSONRPCError.
	JSONRPCError = core.JSONRPCError
	// RPCRequestHandler aliases core.RPCRequestHandler.
	RPCRequestHandler = core.RPCRequestHandler
	// RPCNotificationHandler aliases core.RPCNotificationHandler.
	RPCNotificationHandler = core.RPCNotificationHandler
	// JSONRPCClient aliases core.JSONRPCClient.
	JSONRPCClient = core.JSONRPCClient
)

// Authentication mode constants re-exported from harness/core.
const (
	AuthModePersonalSubscription = core.AuthModePersonalSubscription
	AuthModeAPIKey               = core.AuthModeAPIKey
	AuthModeEnterpriseADC        = core.AuthModeEnterpriseADC
	AuthModeUnknown              = core.AuthModeUnknown
)

// Shared harness helpers and JSON-RPC constructors re-exported from harness/core.
var (
	DefaultDeniedEnvNames        = core.DefaultDeniedEnvNames
	NeverOverrideEnvNames        = core.NeverOverrideEnvNames
	FilterSubprocessEnv          = core.FilterSubprocessEnv
	MarshalCanonicalJSON         = core.MarshalCanonicalJSON
	RenderRunInputs              = core.RenderRunInputs
	DefaultVersionProber         = core.DefaultVersionProber
	DefaultDetailedVersionProber = core.DefaultDetailedVersionProber
	VersionIsBelow               = core.VersionIsBelow
	NewJSONRPCClient             = core.NewJSONRPCClient
)

// Claude sub-package aliases.
type (
	// ClaudeOptions aliases claude.Options.
	ClaudeOptions = claude.Options
	// ClaudeAdapter aliases claude.Adapter.
	ClaudeAdapter = claude.Adapter
	// ClaudeControlRequest aliases claude.ControlRequest.
	ClaudeControlRequest = claude.ControlRequest
)

// MinClaudeVersion aliases claude.MinClaudeVersion.
const MinClaudeVersion = claude.MinClaudeVersion

// Claude adapter constructors and helpers re-exported from harness/claude.
var (
	DefaultClaudeCommands       = claude.DefaultClaudeCommands
	DefaultClaudeModels         = claude.DefaultClaudeModels
	NewClaudeAdapter            = claude.NewAdapter
	ValidateClaudeRunRequest    = claude.ValidateRunRequest
	ClaudePermissionFlags       = claude.PermissionFlags
	ExtractClaudeControlRequest = claude.ExtractControlRequest
	ClassifyClaudeErrorText     = claude.ClassifyErrorText
)

// Codex sub-package aliases.
type (
	// CodexOptions aliases codex.Options.
	CodexOptions = codex.Options
	// CodexAdapter aliases codex.Adapter.
	CodexAdapter = codex.Adapter
)

// MinCodexVersion aliases codex.MinCodexVersion.
const MinCodexVersion = codex.MinCodexVersion

// Codex adapter constructors and helpers re-exported from harness/codex.
var (
	DefaultCodexCommands = codex.DefaultCodexCommands
	DefaultCodexModels   = codex.DefaultCodexModels
	NewCodexAdapter      = codex.NewAdapter
	CodexApprovalPolicy  = codex.ApprovalPolicy
)

// AGY sub-package aliases.
type (
	// AgyOptions aliases agy.Options.
	AgyOptions = agy.Options
	// AgyAdapter aliases agy.Adapter.
	AgyAdapter = agy.Adapter
	// AgyClientInfo aliases agy.ClientInfo.
	AgyClientInfo = agy.ClientInfo
	// AgyToSMatch aliases agy.ToSMatch.
	AgyToSMatch = agy.ToSMatch
	// AgyCircuitBreaker aliases agy.CircuitBreaker.
	AgyCircuitBreaker = agy.CircuitBreaker
	// ACPNotification aliases agy.ACPNotification.
	ACPNotification = agy.ACPNotification
	// ACPNotificationHandler aliases agy.ACPNotificationHandler.
	ACPNotificationHandler = agy.ACPNotificationHandler
	// ACPUsageData aliases agy.ACPUsageData.
	ACPUsageData = agy.ACPUsageData
	// ACPPromptResult aliases agy.ACPPromptResult.
	ACPPromptResult = agy.ACPPromptResult
	// ACPUpdate aliases agy.ACPUpdate.
	ACPUpdate = agy.ACPUpdate
	// ACPAvailableModel aliases agy.ACPAvailableModel.
	ACPAvailableModel = agy.ACPAvailableModel
	// ACPConfigOptionChoice aliases agy.ACPConfigOptionChoice.
	ACPConfigOptionChoice = agy.ACPConfigOptionChoice
	// ACPConfigOption aliases agy.ACPConfigOption.
	ACPConfigOption = agy.ACPConfigOption
	// ACPSessionResult aliases agy.ACPSessionResult.
	ACPSessionResult = agy.ACPSessionResult
	// AgyACPClient aliases agy.ACPClient.
	AgyACPClient = agy.ACPClient
	// ACPPoolKey aliases agy.ACPPoolKey.
	ACPPoolKey = agy.ACPPoolKey
	// ACPPoolStats aliases agy.ACPPoolStats.
	ACPPoolStats = agy.ACPPoolStats
	// ACPClientDialer aliases agy.ACPClientDialer.
	ACPClientDialer = agy.ACPClientDialer
	// AgyACPPool aliases agy.ACPPool.
	AgyACPPool = agy.ACPPool
	// ACPPoolOptions aliases agy.ACPPoolOptions.
	ACPPoolOptions = agy.ACPPoolOptions
	// AgySignInIntent aliases agy.SignInIntent.
	AgySignInIntent = agy.SignInIntent
	// AgySignInPhase aliases agy.SignInPhase.
	AgySignInPhase = agy.SignInPhase
	// AgyAuthLoginRequest aliases agy.AuthLoginRequest.
	AgyAuthLoginRequest = agy.AuthLoginRequest
	// AgyAuthCompleteRequest aliases agy.AuthCompleteRequest.
	AgyAuthCompleteRequest = agy.AuthCompleteRequest
	// AgyAuthCancelRequest aliases agy.AuthCancelRequest.
	AgyAuthCancelRequest = agy.AuthCancelRequest
	// AgyAuthFlowStatus aliases agy.AuthFlowStatus.
	AgyAuthFlowStatus = agy.AuthFlowStatus
	// AgyAuthStatusResponse aliases agy.AuthStatusResponse.
	AgyAuthStatusResponse = agy.AuthStatusResponse
	// LoginProcess aliases agy.LoginProcess.
	LoginProcess = agy.LoginProcess
	// AgySignInOptions aliases agy.SignInOptions.
	AgySignInOptions = agy.SignInOptions
	// AgySignInManager aliases agy.SignInManager.
	AgySignInManager = agy.SignInManager
	// AgyQuotaWindow aliases agy.QuotaWindow.
	AgyQuotaWindow = agy.QuotaWindow
	// AgyQuotaStatus aliases agy.QuotaStatus.
	AgyQuotaStatus = agy.QuotaStatus
	// AgyQuotaBucket aliases agy.QuotaBucket.
	AgyQuotaBucket = agy.QuotaBucket
	// AgyQuotaSnapshot aliases agy.QuotaSnapshot.
	AgyQuotaSnapshot = agy.QuotaSnapshot
	// AgyUsageProbeFunc aliases agy.UsageProbeFunc.
	AgyUsageProbeFunc = agy.UsageProbeFunc
	// AgyQuotaOptions aliases agy.QuotaOptions.
	AgyQuotaOptions = agy.QuotaOptions
	// AgyQuotaPoller aliases agy.QuotaPoller.
	AgyQuotaPoller = agy.QuotaPoller
)

// AGY client, concurrency, sign-in, and quota constants re-exported from harness/agy.
const (
	MinAgyVersion                    = agy.MinAgyVersion
	AgyClientName                    = agy.ClientName
	AgyClientTitle                   = agy.ClientTitle
	AgyClientVersion                 = agy.ClientVersion
	AgyDefaultAppealURL              = agy.DefaultAppealURL
	AgyMaxConcurrentRuns             = agy.MaxConcurrentRuns
	AgyMinStaggerMS                  = agy.MinStaggerMS
	AgySignInIntentSignIn            = agy.SignInIntentSignIn
	AgySignInIntentChangeAccount     = agy.SignInIntentChangeAccount
	AgySignInStarting                = agy.SignInStarting
	AgySignInWaiting                 = agy.SignInWaiting
	AgySignInVerifying               = agy.SignInVerifying
	AgySignInSignedIn                = agy.SignInSignedIn
	AgySignInFailed                  = agy.SignInFailed
	AgySignInCancelled               = agy.SignInCancelled
	AgySignInExpired                 = agy.SignInExpired
	AgyQuotaWindow5h                 = agy.QuotaWindow5h
	AgyQuotaWindowWeekly             = agy.QuotaWindowWeekly
	AgyQuotaWindowUnknown            = agy.QuotaWindowUnknown
	AgyQuotaStatusOK                 = agy.QuotaStatusOK
	AgyQuotaStatusMissingCredentials = agy.QuotaStatusMissingCredentials
	AgyQuotaStatusNoSubscription     = agy.QuotaStatusNoSubscription
	AgyQuotaStatusRateLimited        = agy.QuotaStatusRateLimited
	AgyQuotaStatusUnavailable        = agy.QuotaStatusUnavailable
	AgyQuotaStatusError              = agy.QuotaStatusError
)

// AGY adapter, ACP pool, sign-in, and quota constructors re-exported from harness/agy.
var (
	AgyProhibitedSpoofNames        = agy.ProhibitedSpoofNames
	AgyStrippedACPEnvNames         = agy.StrippedACPEnvNames
	DefaultAgyCommands             = agy.DefaultAgyCommands
	DefaultAgyModels               = agy.DefaultAgyModels
	NewAgyAdapter                  = agy.NewAdapter
	BuildAgyClientInfo             = agy.BuildClientInfo
	AssertNotToollessProxyArgv     = agy.AssertNotToollessProxyArgv
	SanitizeAgyACPEnv              = agy.SanitizeACPEnv
	SanitizeAgyACPEnvWithExtraPass = agy.SanitizeACPEnvWithExtraPass
	DetectToSViolation             = agy.DetectToSViolation
	ClassifyAgyError               = agy.ClassifyError
	NewAgyCircuitBreaker           = agy.NewCircuitBreaker
	FoldAgyModelFamilies           = agy.FoldModelFamilies
	FoldAgyACPDiscovery            = agy.FoldACPDiscovery
	NewAgyACPClient                = agy.NewACPClient
	ValidateInitializeResult       = agy.ValidateInitializeResult
	ComputeEnvHash                 = agy.ComputeEnvHash
	ParseAgyACPUpdate              = agy.ParseACPUpdate
	NewAgyACPPool                  = agy.NewACPPool
	ValidateAgyOAuthURL            = agy.ValidateOAuthURL
	ExtractValidAgyOAuthURL        = agy.ExtractValidOAuthURL
	ExtractAgyLoginAnswer          = agy.ExtractLoginAnswer
	DetectOpensHostBrowser         = agy.DetectOpensHostBrowser
	NewAgySignInManager            = agy.NewSignInManager
	NewAgyQuotaPoller              = agy.NewQuotaPoller
	ParseAgyUsageJSON              = agy.ParseUsageJSON
	ClassifyAgyUsageError          = agy.ClassifyUsageError
)

// Native sub-package aliases.
type (
	// NativeOptions aliases native.Options.
	NativeOptions = native.Options
	// NativeAdapter aliases native.Adapter.
	NativeAdapter = native.Adapter
	// NativeModelCatalog aliases native.ModelCatalog.
	NativeModelCatalog = native.ModelCatalog
	// NativeModelsFileEntry aliases native.ModelsFileEntry.
	NativeModelsFileEntry = native.ModelsFileEntry
	// NativeModelsFile aliases native.ModelsFile.
	NativeModelsFile = native.ModelsFile
	// NativeDomainServices aliases native.DomainServices.
	NativeDomainServices = native.DomainServices
)

// Native adapter constructors and approver helpers re-exported from harness/native.
var (
	NewNativeAdapter            = native.NewAdapter
	DefaultNativeModelCatalog   = native.DefaultModelCatalog
	NewInboxInteractiveApprover = native.NewInboxInteractiveApprover
)

// Skills sub-package aliases.
type (
	// SkillSource aliases skills.SkillSource.
	SkillSource = skills.SkillSource
	// SkillDescriptor aliases skills.SkillDescriptor.
	SkillDescriptor = skills.SkillDescriptor
	// SkillScanProblem aliases skills.SkillScanProblem.
	SkillScanProblem = skills.SkillScanProblem
	// SkillListResponse aliases skills.SkillListResponse.
	SkillListResponse = skills.SkillListResponse
	// SkillRootSpec aliases skills.SkillRootSpec.
	SkillRootSpec = skills.SkillRootSpec
	// SkillListQuery aliases skills.SkillListQuery.
	SkillListQuery = skills.SkillListQuery
	// SkillServiceOptions aliases skills.SkillServiceOptions.
	SkillServiceOptions = skills.SkillServiceOptions
	// SkillService aliases skills.SkillService.
	SkillService = skills.SkillService
)

// Skill source classification constants re-exported from harness/skills.
const (
	SkillSourceBuiltin  = skills.SkillSourceBuiltin
	SkillSourcePlugin   = skills.SkillSourcePlugin
	SkillSourcePersonal = skills.SkillSourcePersonal
	SkillSourceBot      = skills.SkillSourceBot
	SkillSourceProject  = skills.SkillSourceProject
)

// NewSkillService aliases skills.NewSkillService.
var NewSkillService = skills.NewSkillService
