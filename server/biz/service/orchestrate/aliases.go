// Package orchestrate provides multi-bot Swarm orchestration, persistent Bot
// Mailbox communication, and the Workflow / Cron / OnceWait automation engine.
//
// Implementation is organized into acyclic subpackages:
//   - orchestrate/ports: leaf port interfaces, CallerScope, JSON/redaction/POSIX argv helpers.
//   - orchestrate/routing: Swarm-scoped Bot/Session resolution with pkg/keylock.
//   - orchestrate/swarm: Swarm task lifecycle, atomic active_dispatch_id fencing, and verification.
//   - orchestrate/mailbox: Bot Mailbox Send/Ask/Reply/Inbox, deadlock-free hot waiters, delivery claims.
//   - orchestrate/workflow: Cron/Interval/Event/OnceWait engine, CLI compliance, precheck pipelines.
//
// This root package exposes transitional type aliases and constructor wrappers
// so server/biz/app and external callers compile without churn while the
// parallel domain refactors land.
package orchestrate

import (
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/workflow"
)

// AuthMode aliases ports.AuthMode.
type (
	AuthMode = ports.AuthMode
	// CallerScope aliases ports.CallerScope.
	CallerScope = ports.CallerScope
	// RunSubmissionRequest aliases ports.RunSubmissionRequest.
	RunSubmissionRequest = ports.RunSubmissionRequest
	// RunSubmissionResult aliases ports.RunSubmissionResult.
	RunSubmissionResult = ports.RunSubmissionResult
	// RunSchedulerPort aliases ports.RunSchedulerPort.
	RunSchedulerPort = ports.RunSchedulerPort
	// WorktreePort aliases ports.WorktreePort.
	WorktreePort = ports.WorktreePort
	// EventPublisher aliases ports.EventPublisher.
	EventPublisher = ports.EventPublisher
	// SecretRedactor aliases ports.SecretRedactor.
	SecretRedactor = ports.SecretRedactor
	// DrainChecker aliases ports.DrainChecker.
	DrainChecker = ports.DrainChecker
	// AuthModeResolver aliases ports.AuthModeResolver.
	AuthModeResolver = ports.AuthModeResolver
	// WorkflowRunSource aliases ports.WorkflowRunSource.
	WorkflowRunSource = ports.WorkflowRunSource
	// WorkflowExecutionRequest aliases ports.WorkflowExecutionRequest.
	WorkflowExecutionRequest = ports.WorkflowExecutionRequest
	// WorkflowExecutionOutcome aliases ports.WorkflowExecutionOutcome.
	WorkflowExecutionOutcome = ports.WorkflowExecutionOutcome
	// WorkflowExecutorPort aliases ports.WorkflowExecutorPort.
	WorkflowExecutorPort = ports.WorkflowExecutorPort
	// WorkflowDeliveryRequest aliases ports.WorkflowDeliveryRequest.
	WorkflowDeliveryRequest = ports.WorkflowDeliveryRequest
	// WorkflowDeliveryResult aliases ports.WorkflowDeliveryResult.
	WorkflowDeliveryResult = ports.WorkflowDeliveryResult
	// DeliveryPort aliases ports.DeliveryPort.
	DeliveryPort = ports.DeliveryPort
	// InboxFailureInput aliases ports.InboxFailureInput.
	InboxFailureInput = ports.InboxFailureInput
	// InboxFailureRecorder aliases ports.InboxFailureRecorder.
	InboxFailureRecorder = ports.InboxFailureRecorder
)

// AuthMode and WorkflowRunSource constants.
const (
	AuthModeAPIKey         = ports.AuthModeAPIKey
	AuthModeEnterpriseADC  = ports.AuthModeEnterpriseADC
	AuthModeSubscription   = ports.AuthModeSubscription
	AuthModeUnknown        = ports.AuthModeUnknown
	WorkflowSourceSchedule = ports.WorkflowSourceSchedule
	WorkflowSourceManual   = ports.WorkflowSourceManual
	WorkflowSourceEvent    = ports.WorkflowSourceEvent
)

// ScopedBotRouter aliases routing.ScopedBotRouter.
type (
	ScopedBotRouter = routing.ScopedBotRouter
	// ResolvePeerOptions aliases routing.ResolvePeerOptions.
	ResolvePeerOptions = routing.ResolvePeerOptions
	// ResolvedPeerTarget aliases routing.ResolvedPeerTarget.
	ResolvedPeerTarget = routing.ResolvedPeerTarget
	// PeerResolutionScope aliases routing.PeerResolutionScope.
	PeerResolutionScope = routing.PeerResolutionScope
)

// PeerResolutionScope constants.
const (
	PeerScopeExplicitSession  = routing.PeerScopeExplicitSession
	PeerScopeSwarmExisting    = routing.PeerScopeSwarmExisting
	PeerScopeWorktreeExisting = routing.PeerScopeWorktreeExisting
	PeerScopeSwarmCreated     = routing.PeerScopeSwarmCreated
)

// Routing constructors and helpers.
var (
	NewScopedBotRouter    = routing.NewScopedBotRouter
	FindSwarmIDForSession = routing.FindSwarmIDForSession
	ResolveCallerSwarmID  = routing.ResolveCallerSwarmID
)

// SwarmService aliases swarm.Service.
type (
	SwarmService = swarm.Service
	// SwarmOption aliases swarm.Option.
	SwarmOption = swarm.Option
	// SwarmVerifierGate aliases swarm.VerifierGate.
	SwarmVerifierGate = swarm.VerifierGate
	// VerifierExecFunc aliases swarm.VerifierExecFunc.
	VerifierExecFunc = swarm.VerifierExecFunc
	// SwarmTaskStatus aliases swarm.TaskStatus.
	SwarmTaskStatus = swarm.TaskStatus
	// SwarmDispatchStatus aliases swarm.DispatchStatus.
	SwarmDispatchStatus = swarm.DispatchStatus
	// SwarmWorktreeMode aliases swarm.WorktreeMode.
	SwarmWorktreeMode = swarm.WorktreeMode
	// VerificationVerdict aliases swarm.VerificationVerdict.
	VerificationVerdict = swarm.VerificationVerdict
	// SwarmTaskView aliases swarm.TaskView.
	SwarmTaskView = swarm.TaskView
	// SwarmDispatchView aliases swarm.DispatchView.
	SwarmDispatchView = swarm.DispatchView
	// VerificationReceiptView aliases swarm.VerificationReceiptView.
	VerificationReceiptView = swarm.VerificationReceiptView
	// HandoffChangedFile aliases swarm.HandoffChangedFile.
	HandoffChangedFile = swarm.HandoffChangedFile
	// HandoffPayload aliases swarm.HandoffPayload.
	HandoffPayload = swarm.HandoffPayload
	// VerificationPolicy aliases swarm.VerificationPolicy.
	VerificationPolicy = swarm.VerificationPolicy
	// SwarmSpawnSpec aliases swarm.SpawnSpec.
	SwarmSpawnSpec = swarm.SpawnSpec
	// SpawnTaskInput aliases swarm.SpawnTaskInput.
	SpawnTaskInput = swarm.SpawnTaskInput
	// SpawnBatchInput aliases swarm.SpawnBatchInput.
	SpawnBatchInput = swarm.SpawnBatchInput
	// SwarmSpawnResult aliases swarm.SpawnResult.
	SwarmSpawnResult = swarm.SpawnResult
	// SwarmStatusInput aliases swarm.StatusInput.
	SwarmStatusInput = swarm.StatusInput
	// SwarmStatusSnapshot aliases swarm.StatusSnapshot.
	SwarmStatusSnapshot = swarm.StatusSnapshot
	// SwarmTaskListResponse aliases swarm.TaskListResponse.
	SwarmTaskListResponse = swarm.TaskListResponse
	// ListSwarmTasksInput aliases swarm.ListSwarmTasksInput.
	ListSwarmTasksInput = swarm.ListSwarmTasksInput
	// ReassignTaskInput aliases swarm.ReassignTaskInput.
	ReassignTaskInput = swarm.ReassignTaskInput
	// CompleteTaskInput aliases swarm.CompleteTaskInput.
	CompleteTaskInput = swarm.CompleteTaskInput
	// CompleteTaskResult aliases swarm.CompleteTaskResult.
	CompleteTaskResult = swarm.CompleteTaskResult
	// SubmitTaskInput aliases swarm.SubmitTaskInput.
	SubmitTaskInput = swarm.SubmitTaskInput
	// ReviewTaskInput aliases swarm.ReviewTaskInput.
	ReviewTaskInput = swarm.ReviewTaskInput
	// SwarmVerificationOutcome aliases swarm.VerificationOutcome.
	SwarmVerificationOutcome = swarm.VerificationOutcome
	// DagConvergenceReport aliases swarm.DagConvergenceReport.
	DagConvergenceReport = swarm.DagConvergenceReport
	// DeterministicGateInput aliases swarm.DeterministicGateInput.
	DeterministicGateInput = swarm.DeterministicGateInput
	// RecordReviewInput aliases swarm.RecordReviewInput.
	RecordReviewInput = swarm.RecordReviewInput
)

// Swarm constants.
const (
	SwarmTaskPending                   = swarm.SwarmTaskPending
	SwarmTaskReady                     = swarm.SwarmTaskReady
	SwarmTaskRunning                   = swarm.SwarmTaskRunning
	SwarmTaskAwaitingVerification      = swarm.SwarmTaskAwaitingVerification
	SwarmTaskBlocked                   = swarm.SwarmTaskBlocked
	SwarmTaskCompleted                 = swarm.SwarmTaskCompleted
	SwarmTaskFailed                    = swarm.SwarmTaskFailed
	SwarmTaskCancelled                 = swarm.SwarmTaskCancelled
	SwarmDispatchRunning               = swarm.SwarmDispatchRunning
	SwarmDispatchCompleted             = swarm.SwarmDispatchCompleted
	SwarmDispatchFailed                = swarm.SwarmDispatchFailed
	SwarmDispatchStale                 = swarm.SwarmDispatchStale
	SwarmDispatchCancelled             = swarm.SwarmDispatchCancelled
	SwarmDispatchCircuitBroken         = swarm.SwarmDispatchCircuitBroken
	WorktreeModeNewChild               = swarm.WorktreeModeNewChild
	WorktreeModeExistingSharedReadonly = swarm.WorktreeModeExistingSharedReadonly
	WorktreeModeExistingExclusive      = swarm.WorktreeModeExistingExclusive
	VerdictApproved                    = swarm.VerdictApproved
	VerdictChangesRequested            = swarm.VerdictChangesRequested
	NestedWorkerMaxDepth               = swarm.NestedWorkerMaxDepth
	MaxHandoffPayloadBytes             = swarm.MaxHandoffPayloadBytes
	MaxReceiptStdoutBytes              = swarm.MaxReceiptStdoutBytes
	DefaultVerifierTimeoutSeconds      = swarm.DefaultVerifierTimeoutSeconds
	DefaultMaxAttempts                 = swarm.DefaultMaxAttempts
	MaxTaskAttempts                    = swarm.MaxTaskAttempts
)

// Swarm constructors and options.
var (
	NewSwarmService         = swarm.NewSwarmService
	NewSwarmVerifierGate    = swarm.NewSwarmVerifierGate
	WithSwarmScheduler      = swarm.WithSwarmScheduler
	WithSwarmWorktreePort   = swarm.WithSwarmWorktreePort
	WithSwarmEvents         = swarm.WithSwarmEvents
	WithSwarmRedactor       = swarm.WithSwarmRedactor
	WithSwarmVerifier       = swarm.WithSwarmVerifier
	WithSwarmRouter         = swarm.WithSwarmRouter
	WithSwarmLogger         = swarm.WithSwarmLogger
	ValidateHandoffPayload  = swarm.ValidateHandoffPayload
	ParseVerificationPolicy = swarm.ParseVerificationPolicy
)

// MailboxService aliases mailbox.Service.
type (
	MailboxService = mailbox.Service
	// MailboxOption aliases mailbox.Option.
	MailboxOption = mailbox.Option
	// BotMessageKind aliases mailbox.BotMessageKind.
	BotMessageKind = mailbox.BotMessageKind
	// BotMessageStatus aliases mailbox.BotMessageStatus.
	BotMessageStatus = mailbox.BotMessageStatus
	// MailAskStatus aliases mailbox.MailAskStatus.
	MailAskStatus = mailbox.MailAskStatus
	// MailWakeMode aliases mailbox.MailWakeMode.
	MailWakeMode = mailbox.MailWakeMode
	// BotMessageView aliases mailbox.BotMessageView.
	BotMessageView = mailbox.BotMessageView
	// SwarmMessageListResponse aliases mailbox.SwarmMessageListResponse.
	SwarmMessageListResponse = mailbox.SwarmMessageListResponse
	// MailSendInput aliases mailbox.MailSendInput.
	MailSendInput = mailbox.MailSendInput
	// MailSendResult aliases mailbox.MailSendResult.
	MailSendResult = mailbox.MailSendResult
	// MailAskInput aliases mailbox.MailAskInput.
	MailAskInput = mailbox.MailAskInput
	// MailAskResult aliases mailbox.MailAskResult.
	MailAskResult = mailbox.MailAskResult
	// MailReplyInput aliases mailbox.MailReplyInput.
	MailReplyInput = mailbox.MailReplyInput
	// MailInboxInput aliases mailbox.MailInboxInput.
	MailInboxInput = mailbox.MailInboxInput
	// ListSwarmMessagesInput aliases mailbox.ListSwarmMessagesInput.
	ListSwarmMessagesInput = mailbox.ListSwarmMessagesInput
)

// Mailbox constants.
const (
	BotMessageKindTask        = mailbox.BotMessageKindTask
	BotMessageKindQuestion    = mailbox.BotMessageKindQuestion
	BotMessageKindReply       = mailbox.BotMessageKindReply
	BotMessageKindBroadcast   = mailbox.BotMessageKindBroadcast
	BotMessageKindHandoff     = mailbox.BotMessageKindHandoff
	BotMessageKindStatus      = mailbox.BotMessageKindStatus
	BotMessageStatusPending   = mailbox.BotMessageStatusPending
	BotMessageStatusDelivered = mailbox.BotMessageStatusDelivered
	BotMessageStatusConsumed  = mailbox.BotMessageStatusConsumed
	BotMessageStatusExpired   = mailbox.BotMessageStatusExpired
	MailAskPending            = mailbox.MailAskPending
	MailAskReplied            = mailbox.MailAskReplied
	MailAskTimeout            = mailbox.MailAskTimeout
	MailAskCancelled          = mailbox.MailAskCancelled
	MailWakeNone              = mailbox.MailWakeNone
	MailWakeHot               = mailbox.MailWakeHot
	MailWakeColdFallback      = mailbox.MailWakeColdFallback
	DefaultHotWaitTimeout     = mailbox.DefaultHotWaitTimeout
	DefaultMaxPendingWaiters  = mailbox.DefaultMaxPendingWaiters
	DefaultMaxThreadHops      = mailbox.DefaultMaxThreadHops
)

// Mailbox constructors and options.
var (
	NewMailboxService    = mailbox.NewMailboxService
	WithMailboxScheduler = mailbox.WithMailboxScheduler
	WithMailboxEvents    = mailbox.WithMailboxEvents
	WithMailboxRedactor  = mailbox.WithMailboxRedactor
	WithMailboxRouter    = mailbox.WithMailboxRouter
	WithMailboxTimeouts  = mailbox.WithMailboxTimeouts
	WithMailboxLogger    = mailbox.WithMailboxLogger
)

// WorkflowEngine aliases workflow.Engine.
type (
	WorkflowEngine = workflow.Engine
	// WorkflowOption aliases workflow.Option.
	WorkflowOption = workflow.Option
	// OnceWaitService aliases workflow.OnceWaitService.
	OnceWaitService = workflow.OnceWaitService
	// OnceWaitWakeFunc aliases workflow.OnceWaitWakeFunc.
	OnceWaitWakeFunc = workflow.OnceWaitWakeFunc
	// CronSchedule aliases workflow.CronSchedule.
	CronSchedule = workflow.CronSchedule
	// EventTrustContext aliases workflow.EventTrustContext.
	EventTrustContext = workflow.EventTrustContext
	// WorkflowTriggerKind aliases workflow.TriggerKind.
	WorkflowTriggerKind = workflow.TriggerKind
	// WorkflowOverlapPolicy aliases workflow.OverlapPolicy.
	WorkflowOverlapPolicy = workflow.OverlapPolicy
	// WorkflowDeliveryPolicy aliases workflow.DeliveryPolicy.
	WorkflowDeliveryPolicy = workflow.DeliveryPolicy
	// WorkflowLastStatus aliases workflow.LastStatus.
	WorkflowLastStatus = workflow.LastStatus
	// WorkflowRunStatus aliases workflow.RunStatus.
	WorkflowRunStatus = workflow.RunStatus
	// WorkflowDeliveryStatus aliases workflow.DeliveryStatus.
	WorkflowDeliveryStatus = workflow.DeliveryStatus
	// OnceWaitState aliases workflow.OnceWaitState.
	OnceWaitState = workflow.OnceWaitState
	// TriggerDisposition aliases workflow.TriggerDisposition.
	TriggerDisposition = workflow.TriggerDisposition
	// WorkflowView aliases workflow.View.
	WorkflowView = workflow.View
	// WorkflowRunView aliases workflow.RunView.
	WorkflowRunView = workflow.RunView
	// WorkflowPage aliases workflow.Page.
	WorkflowPage = workflow.Page
	// WorkflowRunPage aliases workflow.RunPage.
	WorkflowRunPage = workflow.RunPage
	// TriggerWorkflowResponse aliases workflow.TriggerWorkflowResponse.
	TriggerWorkflowResponse = workflow.TriggerWorkflowResponse
	// TriggerEventResponse aliases workflow.TriggerEventResponse.
	TriggerEventResponse = workflow.TriggerEventResponse
	// OnceWaitView aliases workflow.OnceWaitView.
	OnceWaitView = workflow.OnceWaitView
	// CreateWorkflowInput aliases workflow.CreateWorkflowInput.
	CreateWorkflowInput = workflow.CreateWorkflowInput
	// UpdateWorkflowInput aliases workflow.UpdateWorkflowInput.
	UpdateWorkflowInput = workflow.UpdateWorkflowInput
	// ListWorkflowsOptions aliases workflow.ListWorkflowsOptions.
	ListWorkflowsOptions = workflow.ListWorkflowsOptions
	// ListWorkflowRunsOptions aliases workflow.ListWorkflowRunsOptions.
	ListWorkflowRunsOptions = workflow.ListWorkflowRunsOptions
	// TriggerWorkflowInput aliases workflow.TriggerWorkflowInput.
	TriggerWorkflowInput = workflow.TriggerWorkflowInput
	// CreateOnceWaitInput aliases workflow.CreateOnceWaitInput.
	CreateOnceWaitInput = workflow.CreateOnceWaitInput
	// PrecheckResult aliases workflow.PrecheckResult.
	PrecheckResult = workflow.PrecheckResult
	// PrecheckRunner aliases workflow.PrecheckRunner.
	PrecheckRunner = workflow.PrecheckRunner
)

// Workflow constants.
const (
	WorkflowTriggerCron              = workflow.WorkflowTriggerCron
	WorkflowTriggerInterval          = workflow.WorkflowTriggerInterval
	WorkflowTriggerEvent             = workflow.WorkflowTriggerEvent
	WorkflowTriggerManual            = workflow.WorkflowTriggerManual
	WorkflowOverlapSkip              = workflow.WorkflowOverlapSkip
	WorkflowOverlapQueue             = workflow.WorkflowOverlapQueue
	WorkflowOverlapParallel          = workflow.WorkflowOverlapParallel
	WorkflowDeliveryAlways           = workflow.WorkflowDeliveryAlways
	WorkflowDeliveryOnNonEmpty       = workflow.WorkflowDeliveryOnNonEmpty
	WorkflowDeliveryOnAlert          = workflow.WorkflowDeliveryOnAlert
	WorkflowDeliveryNever            = workflow.WorkflowDeliveryNever
	WorkflowLastIdle                 = workflow.WorkflowLastIdle
	WorkflowLastRunning              = workflow.WorkflowLastRunning
	WorkflowLastCompleted            = workflow.WorkflowLastCompleted
	WorkflowLastFailed               = workflow.WorkflowLastFailed
	WorkflowLastSkippedPrecheck      = workflow.WorkflowLastSkippedPrecheck
	WorkflowRunQueued                = workflow.WorkflowRunQueued
	WorkflowRunPrechecking           = workflow.WorkflowRunPrechecking
	WorkflowRunSkippedPrecheck       = workflow.WorkflowRunSkippedPrecheck
	WorkflowRunRunning               = workflow.WorkflowRunRunning
	WorkflowRunCompleted             = workflow.WorkflowRunCompleted
	WorkflowRunFailed                = workflow.WorkflowRunFailed
	WorkflowDeliveryStatusPending    = workflow.WorkflowDeliveryStatusPending
	WorkflowDeliveryStatusSent       = workflow.WorkflowDeliveryStatusSent
	WorkflowDeliveryStatusFailed     = workflow.WorkflowDeliveryStatusFailed
	WorkflowDeliveryStatusSkipped    = workflow.WorkflowDeliveryStatusSkipped
	OnceWaitArmed                    = workflow.OnceWaitArmed
	OnceWaitFired                    = workflow.OnceWaitFired
	OnceWaitExpired                  = workflow.OnceWaitExpired
	OnceWaitCancelled                = workflow.OnceWaitCancelled
	TriggerDispositionQueued         = workflow.TriggerDispositionQueued
	TriggerDispositionSkippedOverlap = workflow.TriggerDispositionSkippedOverlap
	DefaultSchedulerPollInterval     = workflow.DefaultSchedulerPollInterval
	MaxIntervalSeconds               = workflow.MaxIntervalSeconds
	CLIMinCadenceSeconds             = workflow.CLIMinCadenceSeconds
	DefaultPrecheckTimeoutS          = workflow.DefaultPrecheckTimeoutS
	DefaultPrecheckMaxOutBytes       = workflow.DefaultPrecheckMaxOutBytes
	MaxUntrustedEventFieldChars      = workflow.MaxUntrustedEventFieldChars
)

// Workflow constructors, options, and helpers.
var (
	NewWorkflowEngine            = workflow.NewWorkflowEngine
	NewOnceWaitService           = workflow.NewOnceWaitService
	NewExecPrecheckRunner        = workflow.NewExecPrecheckRunner
	WithWorkflowExecutor         = workflow.WithWorkflowExecutor
	WithWorkflowDelivery         = workflow.WithWorkflowDelivery
	WithWorkflowPrecheck         = workflow.WithWorkflowPrecheck
	WithWorkflowAuthResolver     = workflow.WithWorkflowAuthResolver
	WithWorkflowEvents           = workflow.WithWorkflowEvents
	WithWorkflowInboxRecorder    = workflow.WithWorkflowInboxRecorder
	WithWorkflowRedactor         = workflow.WithWorkflowRedactor
	WithWorkflowDrainChecker     = workflow.WithWorkflowDrainChecker
	WithWorkflowPollInterval     = workflow.WithWorkflowPollInterval
	WithWorkflowWorkspaceRoot    = workflow.WithWorkflowWorkspaceRoot
	WithWorkflowLogger           = workflow.WithWorkflowLogger
	WithWorkflowSpawner          = workflow.WithWorkflowSpawner
	ValidateTimezone             = workflow.ValidateTimezone
	ParseCron                    = workflow.ParseCron
	NextCronFire                 = workflow.NextCronFire
	MinCronIntervalSeconds       = workflow.MinCronIntervalSeconds
	ParseIntervalSeconds         = workflow.ParseIntervalSeconds
	ValidateEventPattern         = workflow.ValidateEventPattern
	MatchesEventPattern          = workflow.MatchesEventPattern
	ValidateScheduleForTrigger   = workflow.ValidateScheduleForTrigger
	ComputeNextFireAt            = workflow.ComputeNextFireAt
	MatchesEventFilter           = workflow.MatchesEventFilter
	EncodePairCursor             = workflow.EncodePairCursor
	DecodePairCursor             = workflow.DecodePairCursor
	BuildEventTrustHeader        = workflow.BuildEventTrustHeader
	RenderWorkflowPrompt         = workflow.RenderWorkflowPrompt
	ShouldDeliverSummary         = workflow.ShouldDeliverSummary
	IsPersonalSubscriptionCLI    = workflow.IsPersonalSubscriptionCLI
	EnforceWorkflowCLICompliance = workflow.EnforceWorkflowCLICompliance
	ParsePrecheckPipeline        = workflow.ParsePrecheckPipeline
)
