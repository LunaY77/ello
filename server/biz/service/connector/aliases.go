// Package connector re-exports the cohesive connector sub-packages:
//   - connector/core: control-plane Manager, secret vault, ACL/compliance, and Outbox;
//   - connector/feishu: Feishu WebSocket & REST adapter;
//   - connector/github: GitHub REST/CLI/webhook adapter and watch-pr service.
//
// This root package provides zero-break transitional aliases for external
// callers (such as biz/app) while new and refactored packages import
// connector/core, connector/feishu, and connector/github directly.
package connector

import (
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/biz/service/connector/feishu"
	gh "github.com/LunaY77/ello/server/biz/service/connector/github"
)

// Core constants.
const (
	TransportForward             = core.TransportForward
	TransportReverse             = core.TransportReverse
	TransportWebsocket           = core.TransportWebsocket
	TransportPolling             = core.TransportPolling
	StateConnected               = core.StateConnected
	StateConnecting              = core.StateConnecting
	StateDisconnected            = core.StateDisconnected
	StateError                   = core.StateError
	PeerKindDM                   = core.PeerKindDM
	PeerKindGroup                = core.PeerKindGroup
	SecretSourceVault            = core.SecretSourceVault
	SecretSourceEnv              = core.SecretSourceEnv
	SecretSourceNone             = core.SecretSourceNone
	OutboxKindReply              = core.OutboxKindReply
	OutboxKindProactive          = core.OutboxKindProactive
	OutboxKindInboxPrompt        = core.OutboxKindInboxPrompt
	OutboxKindWorkflow           = core.OutboxKindWorkflow
	OutboxStatusPending          = core.OutboxStatusPending
	OutboxStatusSending          = core.OutboxStatusSending
	OutboxStatusSent             = core.OutboxStatusSent
	OutboxStatusUncertain        = core.OutboxStatusUncertain
	OutboxStatusDead             = core.OutboxStatusDead
	OutboxStatusCancelled        = core.OutboxStatusCancelled
	AuthModeAPIKey               = core.AuthModeAPIKey
	AuthModeEnterpriseADC        = core.AuthModeEnterpriseADC
	AuthModePersonalSubscription = core.AuthModePersonalSubscription
	AuthModeUnknown              = core.AuthModeUnknown
	EncryptKeyRefField           = core.EncryptKeyRefField
	DefaultOutboxChunkLimit      = core.DefaultOutboxChunkLimit
	DeliveryOutcomeRejected      = core.DeliveryOutcomeRejected
	DeliveryOutcomeUnknown       = core.DeliveryOutcomeUnknown
)

// Feishu constants.
const (
	KindFeishu          = feishu.KindFeishu
	DefaultFeishuDomain = feishu.DefaultFeishuDomain
)

// GitHub constants.
const (
	KindGitHub                   = gh.KindGitHub
	GitHubAuthCLI                = gh.GitHubAuthCLI
	GitHubAuthPAT                = gh.GitHubAuthPAT
	GitHubAuthApp                = gh.GitHubAuthApp
	GitHubActorSystem            = gh.GitHubActorSystem
	GitHubActorOwner             = gh.GitHubActorOwner
	GitHubActorMember            = gh.GitHubActorMember
	GitHubActorOther             = gh.GitHubActorOther
	GitHubUIDPrefix              = gh.GitHubUIDPrefix
	DefaultWatchPRTimeoutSeconds = gh.DefaultWatchPRTimeoutSeconds
)

// Core types.

type (
	// TransportMode is a transitional alias for core.TransportMode.
	TransportMode = core.TransportMode
	// ConnectionState is a transitional alias for core.ConnectionState.
	ConnectionState = core.ConnectionState
	// PeerKind is a transitional alias for core.PeerKind.
	PeerKind = core.PeerKind
	// SecretSource is a transitional alias for core.SecretSource.
	SecretSource = core.SecretSource
	// OutboxKind is a transitional alias for core.OutboxKind.
	OutboxKind = core.OutboxKind
	// OutboxStatus is a transitional alias for core.OutboxStatus.
	OutboxStatus = core.OutboxStatus
	// AuthMode is a transitional alias for core.AuthMode.
	AuthMode = core.AuthMode
	// DeliveryOutcome is a transitional alias for core.DeliveryOutcome.
	DeliveryOutcome = core.DeliveryOutcome
	// DeliveryError is a transitional alias for core.DeliveryError.
	DeliveryError = core.DeliveryError
	// SecretRedactor is a transitional alias for core.SecretRedactor.
	SecretRedactor = core.SecretRedactor
	// SecretRegistrar is a transitional alias for core.SecretRegistrar.
	SecretRegistrar = core.SecretRegistrar
	// DrainChecker is a transitional alias for core.DrainChecker.
	DrainChecker = core.DrainChecker
	// SecretStore is a transitional alias for core.SecretStore.
	SecretStore = core.SecretStore
	// VaultBackend is a transitional alias for core.VaultBackend.
	VaultBackend = core.VaultBackend
	// AESGCMVault is a transitional alias for core.AESGCMVault.
	AESGCMVault = core.AESGCMVault
	// PluggableSecretStore is a transitional alias for core.PluggableSecretStore.
	PluggableSecretStore = core.PluggableSecretStore
	// SecretStoreOption is a transitional alias for core.SecretStoreOption.
	SecretStoreOption = core.SecretStoreOption
	// AuthModeResolver is a transitional alias for core.AuthModeResolver.
	AuthModeResolver = core.AuthModeResolver
	// StaticAuthModeResolver is a transitional alias for core.StaticAuthModeResolver.
	StaticAuthModeResolver = core.StaticAuthModeResolver
	// CallerScope is a transitional alias for core.CallerScope.
	CallerScope = core.CallerScope
	// InboundAttachment is a transitional alias for core.InboundAttachment.
	InboundAttachment = core.InboundAttachment
	// InboundMessage is a transitional alias for core.InboundMessage.
	InboundMessage = core.InboundMessage
	// InboundDispatchResult is a transitional alias for core.InboundDispatchResult.
	InboundDispatchResult = core.InboundDispatchResult
	// InboundSink is a transitional alias for core.InboundSink.
	InboundSink = core.InboundSink
	// OutboundPayload is a transitional alias for core.OutboundPayload.
	OutboundPayload = core.OutboundPayload
	// DeliveryReceipt is a transitional alias for core.DeliveryReceipt.
	DeliveryReceipt = core.DeliveryReceipt
	// AdapterHealth is a transitional alias for core.AdapterHealth.
	AdapterHealth = core.AdapterHealth
	// AdapterProbeResult is a transitional alias for core.AdapterProbeResult.
	AdapterProbeResult = core.AdapterProbeResult
	// RuntimeConfig is a transitional alias for core.RuntimeConfig.
	RuntimeConfig = core.RuntimeConfig
	// RuntimeContext is a transitional alias for core.RuntimeContext.
	RuntimeContext = core.RuntimeContext
	// Adapter is a transitional alias for core.Adapter.
	Adapter = core.Adapter
	// AdapterFactory is a transitional alias for core.AdapterFactory.
	AdapterFactory = core.AdapterFactory
	// AdapterRegistry is a transitional alias for core.AdapterRegistry.
	AdapterRegistry = core.AdapterRegistry
	// Manager is a transitional alias for core.Manager.
	Manager = core.Manager
	// ManagerOption is a transitional alias for core.ManagerOption.
	ManagerOption = core.ManagerOption
	// View is a transitional alias for core.View.
	View = core.View
	// CreateInput is a transitional alias for core.CreateInput.
	CreateInput = core.CreateInput
	// UpdateInput is a transitional alias for core.UpdateInput.
	UpdateInput = core.UpdateInput
	// ListFilter is a transitional alias for core.ListFilter.
	ListFilter = core.ListFilter
	// ListResult is a transitional alias for core.ListResult.
	ListResult = core.ListResult
	// WhitelistMemberInput is a transitional alias for core.WhitelistMemberInput.
	WhitelistMemberInput = core.WhitelistMemberInput
	// WhitelistMemberView is a transitional alias for core.WhitelistMemberView.
	WhitelistMemberView = core.WhitelistMemberView
	// BotACLEntryView is a transitional alias for core.BotACLEntryView.
	BotACLEntryView = core.BotACLEntryView
	// Outbox is a transitional alias for core.Outbox.
	Outbox = core.Outbox
	// OutboxAdapterLookup is a transitional alias for core.OutboxAdapterLookup.
	OutboxAdapterLookup = core.OutboxAdapterLookup
	// OutboxConfig is a transitional alias for core.OutboxConfig.
	OutboxConfig = core.OutboxConfig
	// OutboxEnqueueInput is a transitional alias for core.OutboxEnqueueInput.
	OutboxEnqueueInput = core.OutboxEnqueueInput
	// OutboxDeliveryResult is a transitional alias for core.OutboxDeliveryResult.
	OutboxDeliveryResult = core.OutboxDeliveryResult
)

// Feishu types.

type (
	// FeishuAdapterConfig is a transitional alias for feishu.AdapterConfig.
	FeishuAdapterConfig = feishu.AdapterConfig
	// FeishuInboundFrame is a transitional alias for feishu.InboundFrame.
	FeishuInboundFrame = feishu.InboundFrame
	// FeishuSocketParams is a transitional alias for feishu.SocketParams.
	FeishuSocketParams = feishu.SocketParams
	// FeishuSocketRunner is a transitional alias for feishu.SocketRunner.
	FeishuSocketRunner = feishu.SocketRunner
	// FeishuAPI is a transitional alias for feishu.API.
	FeishuAPI = feishu.API
	// FeishuAPIFactory is a transitional alias for feishu.APIFactory.
	FeishuAPIFactory = feishu.APIFactory
	// FeishuClientOption is a transitional alias for feishu.ClientOption.
	FeishuClientOption = feishu.ClientOption
	// SDKFeishuClient is a transitional alias for feishu.SDKFeishuClient.
	SDKFeishuClient = feishu.SDKFeishuClient
	// SDKFeishuSocketRunner is a transitional alias for feishu.SDKFeishuSocketRunner.
	SDKFeishuSocketRunner = feishu.SDKFeishuSocketRunner
	// FeishuAdapter is a transitional alias for feishu.Adapter.
	FeishuAdapter = feishu.Adapter
	// FeishuAdapterFactory is a transitional alias for feishu.AdapterFactory.
	FeishuAdapterFactory = feishu.AdapterFactory
)

// GitHub types.

type (
	// GitHubAuthMode is a transitional alias for gh.AuthMode.
	GitHubAuthMode = gh.AuthMode
	// GitHubActorLevel is a transitional alias for gh.ActorLevel.
	GitHubActorLevel = gh.ActorLevel
	// GitHubAccountBinding is a transitional alias for gh.AccountBinding.
	GitHubAccountBinding = gh.AccountBinding
	// GhAccountInfo is a transitional alias for gh.GhAccountInfo.
	GhAccountInfo = gh.GhAccountInfo
	// GhScopeCheck is a transitional alias for gh.GhScopeCheck.
	GhScopeCheck = gh.GhScopeCheck
	// GhAuthInventory is a transitional alias for gh.GhAuthInventory.
	GhAuthInventory = gh.GhAuthInventory
	// RateLimitSnapshot is a transitional alias for gh.RateLimitSnapshot.
	RateLimitSnapshot = gh.RateLimitSnapshot
	// GitHubLinkSnapshotView is a transitional alias for gh.LinkSnapshotView.
	GitHubLinkSnapshotView = gh.LinkSnapshotView
	// GitHubRepoMappingView is a transitional alias for gh.RepoMappingView.
	GitHubRepoMappingView = gh.RepoMappingView
	// GitHubConnectorStatusView is a transitional alias for gh.ConnectorStatusView.
	GitHubConnectorStatusView = gh.ConnectorStatusView
	// GitHubNormalizedEvent is a transitional alias for gh.NormalizedEvent.
	GitHubNormalizedEvent = gh.NormalizedEvent
	// WatchPRInput is a transitional alias for gh.WatchPRInput.
	WatchPRInput = gh.WatchPRInput
	// WatchPRView is a transitional alias for gh.WatchPRView.
	WatchPRView = gh.WatchPRView
	// CancelWatchResult is a transitional alias for gh.CancelWatchResult.
	CancelWatchResult = gh.CancelWatchResult
	// PRViewResult is a transitional alias for gh.PRViewResult.
	PRViewResult = gh.PRViewResult
	// ViewPROptions is a transitional alias for gh.ViewPROptions.
	ViewPROptions = gh.ViewPROptions
	// GitHubStatusOptions is a transitional alias for gh.StatusOptions.
	GitHubStatusOptions = gh.StatusOptions
	// SnapshotUpsertInput is a transitional alias for gh.SnapshotUpsertInput.
	SnapshotUpsertInput = gh.SnapshotUpsertInput
	// GitHubWebhookResult is a transitional alias for gh.WebhookResult.
	GitHubWebhookResult = gh.WebhookResult
	// GitHubEventCallback is a transitional alias for gh.EventCallback.
	GitHubEventCallback = gh.EventCallback
	// GitHubAdapterConfig is a transitional alias for gh.AdapterConfig.
	GitHubAdapterConfig = gh.AdapterConfig
	// CommandResult is a transitional alias for gh.CommandResult.
	CommandResult = gh.CommandResult
	// CommandRunner is a transitional alias for gh.CommandRunner.
	CommandRunner = gh.CommandRunner
	// ParsedGitHubRef is a transitional alias for gh.ParsedGitHubRef.
	ParsedGitHubRef = gh.ParsedGitHubRef
	// ProcCommandRunner is a transitional alias for gh.ProcCommandRunner.
	ProcCommandRunner = gh.ProcCommandRunner
	// GhAuthService is a transitional alias for gh.GhAuthService.
	GhAuthService = gh.GhAuthService
	// GitHubRateLimitTracker is a transitional alias for gh.RateLimitTracker.
	GitHubRateLimitTracker = gh.RateLimitTracker
	// BoundedETagCache is a transitional alias for gh.BoundedETagCache.
	BoundedETagCache = gh.BoundedETagCache
	// RevalidatedResponse is a transitional alias for gh.RevalidatedResponse.
	RevalidatedResponse = gh.RevalidatedResponse
	// GitHubHTTPClient is a transitional alias for gh.HTTPClient.
	GitHubHTTPClient = gh.HTTPClient
	// GitHubService is a transitional alias for gh.Service.
	GitHubService = gh.Service
	// GitHubAdapter is a transitional alias for gh.Adapter.
	GitHubAdapter = gh.Adapter
	// GitHubAdapterFactory is a transitional alias for gh.AdapterFactory.
	GitHubAdapterFactory = gh.AdapterFactory
)

// Core functions.
var (
	IsValidTransportMode               = core.IsValidTransportMode
	NewAdapterRegistry                 = core.NewAdapterRegistry
	NewAESGCMVault                     = core.NewAESGCMVault
	NewPluggableSecretStore            = core.NewPluggableSecretStore
	WithEnvLookup                      = core.WithEnvLookup
	WithStoreSecretRegistrar           = core.WithStoreSecretRegistrar
	ValidateSecretRef                  = core.ValidateSecretRef
	ClassifySecretSource               = core.ClassifySecretSource
	HasSecretRef                       = core.HasSecretRef
	AssertConfigHasNoPlaintextSecrets  = core.AssertConfigHasNoPlaintextSecrets
	NewManager                         = core.NewManager
	WithSecrets                        = core.WithSecrets
	WithMasterKey                      = core.WithMasterKey
	WithRedactor                       = core.WithRedactor
	WithSecretRegistrar                = core.WithSecretRegistrar
	WithDrainChecker                   = core.WithDrainChecker
	WithInboundSink                    = core.WithInboundSink
	WithAuthModeResolver               = core.WithAuthModeResolver
	NewStaticAuthModeResolver          = core.NewStaticAuthModeResolver
	IsPersonalSubscriptionCLI          = core.IsPersonalSubscriptionCLI
	ResolveEffectiveAuthMode           = core.ResolveEffectiveAuthMode
	ExtractOwnerPeerID                 = core.ExtractOwnerPeerID
	EnforceBotBindingCompliance        = core.EnforceBotBindingCompliance
	EnforceWhitelistAdditionCompliance = core.EnforceWhitelistAdditionCompliance
	EnforceInboundRoutingCompliance    = core.EnforceInboundRoutingCompliance
	AssertNoPermissionEscalation       = core.AssertNoPermissionEscalation
	NewOutbox                          = core.NewOutbox
	SplitParagraphs                    = core.SplitParagraphs
)

// Feishu functions.
var (
	NewSDKFeishuClient      = feishu.NewSDKFeishuClient
	WithFeishuBaseURL       = feishu.WithFeishuBaseURL
	WithFeishuHTTPClient    = feishu.WithFeishuHTTPClient
	WithFeishuClock         = feishu.WithFeishuClock
	ParseFeishuInboundFrame = feishu.ParseFeishuInboundFrame
	NewFeishuAdapter        = feishu.NewFeishuAdapter
	RegisterFeishuAdapter   = feishu.RegisterFeishuAdapter
)

// GitHub functions.
var (
	ValidateGitHubHost                       = gh.ValidateGitHubHost
	BuildGitHubAPIBaseURL                    = gh.BuildGitHubAPIBaseURL
	ParseGitHubRef                           = gh.ParseGitHubRef
	IsProtectedBranch                        = gh.IsProtectedBranch
	NormalizeGitHubHTTPPath                  = gh.NormalizeGitHubHTTPPath
	AssertGitHubHTTPOperationAllowed         = gh.AssertGitHubHTTPOperationAllowed
	AssertGitHubHTTPOperationAllowedWithBody = gh.AssertGitHubHTTPOperationAllowedWithBody
	AssertGitHubCLIArgvAllowed               = gh.AssertGitHubCLIArgvAllowed
	FormatGitHubActorID                      = gh.FormatGitHubActorID
	ClassifyGitHubActorLevel                 = gh.ClassifyGitHubActorLevel
	BuildSafeSubprocessEnv                   = gh.BuildSafeSubprocessEnv
	ParseGitRemoteGitHub                     = gh.ParseGitRemoteGitHub
	NewGhAuthService                         = gh.NewGhAuthService
	ParseGhAuthStatus                        = gh.ParseGhAuthStatus
	SignGitHubAppJWT                         = gh.SignGitHubAppJWT
	NewGitHubRateLimitTracker                = gh.NewGitHubRateLimitTracker
	NewBoundedETagCache                      = gh.NewBoundedETagCache
	NewGitHubHTTPClient                      = gh.NewGitHubHTTPClient
	NewGitHubService                         = gh.NewGitHubService
	SummarizeCheckRuns                       = gh.SummarizeCheckRuns
	CountUnresolvedReviewThreads             = gh.CountUnresolvedReviewThreads
	NewGitHubAdapter                         = gh.NewGitHubAdapter
	RegisterGitHubAdapter                    = gh.RegisterGitHubAdapter
	ComputeGitHubSignature256                = gh.ComputeGitHubSignature256
	VerifyGitHubWebhookSignature             = gh.VerifyGitHubWebhookSignature
	NormalizeGitHubWebhookPayload            = gh.NormalizeGitHubWebhookPayload
)
