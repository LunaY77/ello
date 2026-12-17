// Package hostbridge provides transitional type, constant, and function aliases
// over hostbridge/protocol, hostbridge/hub, and hostbridge/node so existing
// callers across biz/app, biz/service/automation, and cmd/ello-node compile
// without disruption while migrating to direct sub-package imports.
package hostbridge

import (
	"github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/node"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
)

// Protocol constants re-exported from hostbridge/protocol.
const (
	DefaultHeartbeatInterval      = protocol.DefaultHeartbeatInterval
	DefaultHeartbeatTimeout       = protocol.DefaultHeartbeatTimeout
	DefaultRPCTimeout             = protocol.DefaultRPCTimeout
	DefaultMaxInlineArtifactBytes = protocol.DefaultMaxInlineArtifactBytes
	DefaultMaxUploadArtifactBytes = protocol.DefaultMaxUploadArtifactBytes
	DefaultMaxHosts               = protocol.DefaultMaxHosts
	DefaultChannel                = protocol.DefaultChannel
	LocalFSReadMaxBytes           = protocol.LocalFSReadMaxBytes
	HostDisconnectedErrorCode     = protocol.HostDisconnectedErrorCode

	JSONRPCInvalidRequest = protocol.JSONRPCInvalidRequest
	JSONRPCMethodNotFound = protocol.JSONRPCMethodNotFound
	JSONRPCInvalidParams  = protocol.JSONRPCInvalidParams
	JSONRPCInternalError  = protocol.JSONRPCInternalError

	CapabilityWebviewBrowser     = protocol.CapabilityWebviewBrowser
	CapabilityDesignMode         = protocol.CapabilityDesignMode
	CapabilityMacOSComputerUse   = protocol.CapabilityMacOSComputerUse
	CapabilityLinuxShell         = protocol.CapabilityLinuxShell
	CapabilityDockerOps          = protocol.CapabilityDockerOps
	CapabilityLocalGit           = protocol.CapabilityLocalGit
	CapabilityLocalFS            = protocol.CapabilityLocalFS
	CapabilityWindowsComputerUse = protocol.CapabilityWindowsComputerUse

	NodeKindDesktop      = protocol.NodeKindDesktop
	NodeKindHeadlessNode = protocol.NodeKindHeadlessNode

	TransportDirect = protocol.TransportDirect
	TransportRelay  = protocol.TransportRelay

	BrowserTargetDesktop  = protocol.BrowserTargetDesktop
	BrowserTargetHeadless = protocol.BrowserTargetHeadless

	ExecStreamStdout   = protocol.ExecStreamStdout
	ExecStreamStderr   = protocol.ExecStreamStderr
	ExecStreamProgress = protocol.ExecStreamProgress

	ExecStatusOK        = protocol.ExecStatusOK
	ExecStatusError     = protocol.ExecStatusError
	ExecStatusCancelled = protocol.ExecStatusCancelled
	ExecStatusTimeout   = protocol.ExecStatusTimeout

	ExecCancelCancelling = protocol.ExecCancelCancelling
	ExecCancelOK         = protocol.ExecCancelOK
	ExecCancelError      = protocol.ExecCancelError
	ExecCancelCancelled  = protocol.ExecCancelCancelled
	ExecCancelTimeout    = protocol.ExecCancelTimeout
	ExecCancelNotFound   = protocol.ExecCancelNotFound

	DefaultNodeConfigFilename = node.DefaultNodeConfigFilename
	DefaultCompletedJobTTL    = node.DefaultCompletedJobTTL
	DefaultMaxCompletedJobs   = node.DefaultMaxCompletedJobs
)

// Protocol types re-exported from hostbridge/protocol.

type (
	// Capability is a transitional alias for protocol.Capability.
	Capability = protocol.Capability
	// NodeKind is a transitional alias for protocol.NodeKind.
	NodeKind = protocol.NodeKind
	// TransportKind is a transitional alias for protocol.TransportKind.
	TransportKind = protocol.TransportKind
	// BrowserRouteTarget is a transitional alias for protocol.BrowserRouteTarget.
	BrowserRouteTarget = protocol.BrowserRouteTarget
	// Config is a transitional alias for protocol.Config.
	Config = protocol.Config
	// LeaseMetadata is a transitional alias for protocol.LeaseMetadata.
	LeaseMetadata = protocol.LeaseMetadata
	// RegisterParams is a transitional alias for protocol.RegisterParams.
	RegisterParams = protocol.RegisterParams
	// RegisterResult is a transitional alias for protocol.RegisterResult.
	RegisterResult = protocol.RegisterResult
	// HeartbeatParams is a transitional alias for protocol.HeartbeatParams.
	HeartbeatParams = protocol.HeartbeatParams
	// HeartbeatResult is a transitional alias for protocol.HeartbeatResult.
	HeartbeatResult = protocol.HeartbeatResult
	// UnregisterParams is a transitional alias for protocol.UnregisterParams.
	UnregisterParams = protocol.UnregisterParams
	// UnregisterResult is a transitional alias for protocol.UnregisterResult.
	UnregisterResult = protocol.UnregisterResult
	// HostInfo is a transitional alias for protocol.HostInfo.
	HostInfo = protocol.HostInfo
	// HostListResponse is a transitional alias for protocol.HostListResponse.
	HostListResponse = protocol.HostListResponse
	// ArtifactUploadResponse is a transitional alias for protocol.ArtifactUploadResponse.
	ArtifactUploadResponse = protocol.ArtifactUploadResponse
	// ArtifactUploadPathParams is a transitional alias for protocol.ArtifactUploadPathParams.
	ArtifactUploadPathParams = protocol.ArtifactUploadPathParams
	// RouteDecision is a transitional alias for protocol.RouteDecision.
	RouteDecision = protocol.RouteDecision
	// ExecStreamKind is a transitional alias for protocol.ExecStreamKind.
	ExecStreamKind = protocol.ExecStreamKind
	// ExecStatus is a transitional alias for protocol.ExecStatus.
	ExecStatus = protocol.ExecStatus
	// ExecCancelStatus is a transitional alias for protocol.ExecCancelStatus.
	ExecCancelStatus = protocol.ExecCancelStatus
	// ExecArtifactRef is a transitional alias for protocol.ExecArtifactRef.
	ExecArtifactRef = protocol.ExecArtifactRef
	// ExecArgs is a transitional alias for protocol.ExecArgs.
	ExecArgs = protocol.ExecArgs
	// ExecStartParams is a transitional alias for protocol.ExecStartParams.
	ExecStartParams = protocol.ExecStartParams
	// ExecStartResult is a transitional alias for protocol.ExecStartResult.
	ExecStartResult = protocol.ExecStartResult
	// ExecChunkParams is a transitional alias for protocol.ExecChunkParams.
	ExecChunkParams = protocol.ExecChunkParams
	// ExecFinishParams is a transitional alias for protocol.ExecFinishParams.
	ExecFinishParams = protocol.ExecFinishParams
	// ExecCancelParams is a transitional alias for protocol.ExecCancelParams.
	ExecCancelParams = protocol.ExecCancelParams
	// ExecCancelResult is a transitional alias for protocol.ExecCancelResult.
	ExecCancelResult = protocol.ExecCancelResult
	// ExecOutcome is a transitional alias for protocol.ExecOutcome.
	ExecOutcome = protocol.ExecOutcome
	// BrowserEventParams is a transitional alias for protocol.BrowserEventParams.
	BrowserEventParams = protocol.BrowserEventParams
	// RPCError is a transitional alias for protocol.RPCError.
	RPCError = protocol.RPCError
	// RPCFrame is a transitional alias for protocol.RPCFrame.
	RPCFrame = protocol.RPCFrame
	// HostDisconnectedError is a transitional alias for protocol.HostDisconnectedError.
	HostDisconnectedError = protocol.HostDisconnectedError
	// CommandSpec is a transitional alias for protocol.CommandSpec.
	CommandSpec = protocol.CommandSpec
)

// Control-plane hub types re-exported from hostbridge/hub.

type (
	// Bridge is a transitional alias for hub.Bridge.
	Bridge = hub.Bridge
	// BridgeOption is a transitional alias for hub.BridgeOption.
	BridgeOption = hub.BridgeOption
	// FrameReader is a transitional alias for hub.FrameReader.
	FrameReader = hub.FrameReader
	// HostEventHook is a transitional alias for hub.HostEventHook.
	HostEventHook = hub.HostEventHook
	// ExecChunkHook is a transitional alias for hub.ExecChunkHook.
	ExecChunkHook = hub.ExecChunkHook
	// ExecRequest is a transitional alias for hub.ExecRequest.
	ExecRequest = hub.ExecRequest
	// PeerConn is a transitional alias for hub.PeerConn.
	PeerConn = hub.PeerConn
	// HostEventPayload is a transitional alias for hub.HostEventPayload.
	HostEventPayload = hub.HostEventPayload
	// ToolDeltaEvent is a transitional alias for hub.ToolDeltaEvent.
	ToolDeltaEvent = hub.ToolDeltaEvent
	// EventPublisher is a transitional alias for hub.EventPublisher.
	EventPublisher = hub.EventPublisher
	// RegistryOption is a transitional alias for hub.RegistryOption.
	RegistryOption = hub.RegistryOption
	// Registry is a transitional alias for hub.Registry.
	Registry = hub.Registry
	// HeadlessExecutor is a transitional alias for hub.HeadlessExecutor.
	HeadlessExecutor = hub.HeadlessExecutor
	// Router is a transitional alias for hub.Router.
	Router = hub.Router
	// StoredArtifact is a transitional alias for hub.StoredArtifact.
	StoredArtifact = hub.StoredArtifact
	// ArtifactStore is a transitional alias for hub.ArtifactStore.
	ArtifactStore = hub.ArtifactStore
)

// Execution-node types re-exported from hostbridge/node.

type (
	// TransportFactory is a transitional alias for node.TransportFactory.
	TransportFactory = node.TransportFactory
	// SleepFunc is a transitional alias for node.SleepFunc.
	SleepFunc = node.SleepFunc
	// NodeAgentOptions is a transitional alias for node.AgentOptions.
	NodeAgentOptions = node.AgentOptions
	// NodeAgent is a transitional alias for node.Agent.
	NodeAgent = node.Agent
	// ChunkEmitter is a transitional alias for node.ChunkEmitter.
	ChunkEmitter = node.ChunkEmitter
	// FinishEmitter is a transitional alias for node.FinishEmitter.
	FinishEmitter = node.FinishEmitter
	// ArtifactUploader is a transitional alias for node.ArtifactUploader.
	ArtifactUploader = node.ArtifactUploader
	// NodeExecutorConfig is a transitional alias for node.ExecutorConfig.
	NodeExecutorConfig = node.ExecutorConfig
	// NodeExecutor is a transitional alias for node.Executor.
	NodeExecutor = node.Executor
	// NodeConfig is a transitional alias for node.Config.
	NodeConfig = node.Config
	// NodeConfigSummary is a transitional alias for node.ConfigSummary.
	NodeConfigSummary = node.ConfigSummary
	// ParsedPairingURI is a transitional alias for node.ParsedPairingURI.
	ParsedPairingURI = node.ParsedPairingURI
	// JoinNodeOptions is a transitional alias for node.JoinNodeOptions.
	JoinNodeOptions = node.JoinNodeOptions
	// BridgeCloseError is a transitional alias for node.BridgeCloseError.
	BridgeCloseError = node.BridgeCloseError
	// BridgeTransport is a transitional alias for node.BridgeTransport.
	BridgeTransport = node.BridgeTransport
	// DirectWSTransport is a transitional alias for node.DirectWSTransport.
	DirectWSTransport = node.DirectWSTransport
)

// Sentinel errors and function aliases re-exported from sub-packages.
var (
	// Protocol functions.
	ComputerUseCapabilities   = protocol.ComputerUseCapabilities
	IsValidCapability         = protocol.IsValidCapability
	KnownCapabilities         = protocol.KnownCapabilities
	DefaultConfig             = protocol.DefaultConfig
	NormalizeArtifactMimeType = protocol.NormalizeArtifactMimeType
	ShouldInlineArtifact      = protocol.ShouldInlineArtifact
	BuildInlineArtifactRef    = protocol.BuildInlineArtifactRef
	DecodeStrictObject        = protocol.DecodeStrictObject
	ValidateExecPolicy        = protocol.ValidateExecPolicy
	BuildCommandSpec          = protocol.BuildCommandSpec
	ValidateSafeHostID        = protocol.ValidateSafeHostID
	ValidatePathSyntax        = protocol.ValidatePathSyntax
	AssertNoReparseChain      = protocol.AssertNoReparseChain
	ValidateFSPath            = protocol.ValidateFSPath

	// Hub constructors and options.
	NewBridge          = hub.NewBridge
	WithEventPublisher = hub.WithEventPublisher
	WithSecretRedactor = hub.WithSecretRedactor
	WithHostEventHook  = hub.WithHostEventHook
	WithArtifactsRoot  = hub.WithArtifactsRoot
	WithClock          = hub.WithClock
	NewRegistry        = hub.NewRegistry
	WithRegistryClock  = hub.WithRegistryClock
	NewRouter          = hub.NewRouter
	NewArtifactStore   = hub.NewArtifactStore

	// Node constructors and helpers.
	ErrRelayTransportUnsupported   = node.ErrRelayTransportUnsupported
	DefaultShellVersion            = node.DefaultShellVersion
	NewNodeAgent                   = node.NewNodeAgent
	NewNodeExecutor                = node.NewNodeExecutor
	NewHTTPArtifactUploader        = node.NewHTTPArtifactUploader
	DefaultNodeCapabilities        = node.DefaultNodeCapabilities
	DefaultNodeCapabilitiesForOS   = node.DefaultNodeCapabilitiesForOS
	DetectNodePlatform             = node.DetectNodePlatform
	DetectNodeOSArch               = node.DetectNodeOSArch
	GenerateDefaultHostID          = node.GenerateDefaultHostID
	ResolveDefaultNodeConfigPath   = node.ResolveDefaultNodeConfigPath
	SaveNodeConfig                 = node.SaveNodeConfig
	LoadNodeConfig                 = node.LoadNodeConfig
	ReadSecretFile                 = node.ReadSecretFile
	WriteSecretFileAtomic          = node.WriteSecretFileAtomic
	ParsePairingURI                = node.ParsePairingURI
	VerifyPairingExchangeSignature = node.VerifyPairingExchangeSignature
	JoinNode                       = node.JoinNode
	BuildBridgeWSURL               = node.BuildBridgeWSURL
	NewDirectWSTransport           = node.NewDirectWSTransport
)
