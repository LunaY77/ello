package session

import (
	"github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/biz/service/session/visuals"
)

// Root-level type aliases, constants, and constructor forwarders keep existing
// callers (biz/app, sibling domains, integration tests) compiling seamlessly
// while new code imports session/{sse,journal,scheduler,visuals} directly.

// --- session/sse re-exports ---

type (
	// HarnessID aliases sse.HarnessID.
	HarnessID = sse.HarnessID
	// ContextBreakdown aliases sse.ContextBreakdown.
	ContextBreakdown = sse.ContextBreakdown
	// SSEEventType aliases sse.EventType.
	SSEEventType = sse.EventType
	// ResyncReason aliases sse.ResyncReason.
	ResyncReason = sse.ResyncReason
	// StreamEvent aliases sse.StreamEvent.
	StreamEvent = sse.StreamEvent
	// ResyncEvent aliases sse.ResyncEvent.
	ResyncEvent = sse.ResyncEvent
	// StreamItem aliases sse.StreamItem.
	StreamItem = sse.StreamItem
	// RunStateEventPayload aliases sse.RunStateEventPayload.
	RunStateEventPayload = sse.RunStateEventPayload
	// QueueUpdatedEventPayload aliases sse.QueueUpdatedEventPayload.
	QueueUpdatedEventPayload = sse.QueueUpdatedEventPayload
	// ContextUpdatedEventPayload aliases sse.ContextUpdatedEventPayload.
	ContextUpdatedEventPayload = sse.ContextUpdatedEventPayload
	// ErrorEventPayload aliases sse.ErrorEventPayload.
	ErrorEventPayload = sse.ErrorEventPayload
	// BusOptions aliases sse.BusOptions.
	BusOptions = sse.BusOptions
	// EventBus aliases sse.EventBus.
	EventBus = sse.EventBus
	// Subscription aliases sse.Subscription.
	Subscription = sse.Subscription
)

// Session SSE event, harness, resync, and framing constants re-exported from session/sse.
const (
	HarnessNative = sse.HarnessNative
	HarnessClaude = sse.HarnessClaude
	HarnessCodex  = sse.HarnessCodex
	HarnessAgy    = sse.HarnessAgy

	EventRunState               = sse.EventRunState
	EventTextDelta              = sse.EventTextDelta
	EventThinkingDelta          = sse.EventThinkingDelta
	EventToolStarted            = sse.EventToolStarted
	EventToolDelta              = sse.EventToolDelta
	EventToolFinished           = sse.EventToolFinished
	EventApprovalRequested      = sse.EventApprovalRequested
	EventApprovalResolved       = sse.EventApprovalResolved
	EventContextUpdated         = sse.EventContextUpdated
	EventSubagentStarted        = sse.EventSubagentStarted
	EventSubagentProgress       = sse.EventSubagentProgress
	EventSubagentCompleted      = sse.EventSubagentCompleted
	EventQueueUpdated           = sse.EventQueueUpdated
	EventBrowserAgentCursor     = sse.EventBrowserAgentCursor
	EventBrowserHandoffRequired = sse.EventBrowserHandoffRequired
	EventWorkbenchCommand       = sse.EventWorkbenchCommand
	EventSuggestionGenerated    = sse.EventSuggestionGenerated
	EventSystemNotice           = sse.EventSystemNotice
	EventError                  = sse.EventError
	EventResyncRequired         = sse.EventResyncRequired

	ResyncCursorEvicted = sse.ResyncCursorEvicted
	ResyncCursorAhead   = sse.ResyncCursorAhead
	ResyncInvalidCursor = sse.ResyncInvalidCursor

	DefaultSessionReplayCapacity = sse.DefaultSessionReplayCapacity
	DefaultMaxTrackedSessions    = sse.DefaultMaxTrackedSessions
	DefaultSubscriberQueueSize   = sse.DefaultSubscriberQueueSize
	SSEConnectedFrame            = sse.SSEConnectedFrame
	SSEHeartbeatFrame            = sse.SSEHeartbeatFrame
)

// Session SSE constructors, sentinels, and payload helpers re-exported from session/sse.
var (
	CanonicalHarnessOrder = sse.CanonicalHarnessOrder
	ErrSessionBusClosed   = sse.ErrSessionBusClosed
	NormalizeHarnessID    = sse.NormalizeHarnessID
	IsValidHarnessID      = sse.IsValidHarnessID
	NewEventBus           = sse.NewEventBus
	NormalizeEventPayload = sse.NormalizeEventPayload
	RedactEventPayload    = sse.RedactEventPayload
)

// --- session/journal re-exports ---

type (
	// JournalCoordinator aliases journal.Coordinator.
	JournalCoordinator = journal.Coordinator
	// ItemUsage aliases journal.ItemUsage.
	ItemUsage = journal.ItemUsage
	// OutputContentPart aliases journal.OutputContentPart.
	OutputContentPart = journal.OutputContentPart
	// AppendItemParams aliases journal.AppendItemParams.
	AppendItemParams = journal.AppendItemParams
	// AppendReasoningParams aliases journal.AppendReasoningParams.
	AppendReasoningParams = journal.AppendReasoningParams
	// AppendFunctionCallParams aliases journal.AppendFunctionCallParams.
	AppendFunctionCallParams = journal.AppendFunctionCallParams
	// AppendFunctionCallOutputParams aliases journal.AppendFunctionCallOutputParams.
	AppendFunctionCallOutputParams = journal.AppendFunctionCallOutputParams
	// HandoffStrategy aliases journal.HandoffStrategy.
	HandoffStrategy = journal.HandoffStrategy
	// SideChatMergeMode aliases journal.SideChatMergeMode.
	SideChatMergeMode = journal.SideChatMergeMode
	// HandoffPackInput aliases journal.HandoffPackInput.
	HandoffPackInput = journal.HandoffPackInput
)

// Handoff and side-chat merge mode constants re-exported from session/journal.
const (
	HandoffLatestStatus       = journal.HandoffLatestStatus
	HandoffRecentTurns        = journal.HandoffRecentTurns
	HandoffFullTranscript     = journal.HandoffFullTranscript
	SideChatMergeSummary      = journal.SideChatMergeSummary
	SideChatMergeVerbatimTail = journal.SideChatMergeVerbatimTail
)

// Journal coordinator and handoff helpers re-exported from session/journal.
var (
	NewJournalCoordinator = journal.NewCoordinator
	CompileHandoffPack    = journal.CompileHandoffPack
	CompileSideChatMerge  = journal.CompileSideChatMerge
	FormatSessionURI      = journal.FormatSessionURI
)

// --- session/visuals re-exports ---

type (
	// VisualScratchService aliases visuals.VisualScratchService.
	VisualScratchService = visuals.VisualScratchService
	// VisualResponse aliases visuals.VisualResponse.
	VisualResponse = visuals.VisualResponse
	// SafeImageReadResult aliases visuals.SafeImageReadResult.
	SafeImageReadResult = visuals.SafeImageReadResult
)

// Visual scratch safety limits re-exported from session/visuals.
const (
	VisualMaxHTMLBytes       = visuals.VisualMaxHTMLBytes
	VisualMaxImageBytes      = visuals.VisualMaxImageBytes
	VisualMaxPageImagesBytes = visuals.VisualMaxPageImagesBytes
	VisualMaxPageImagesCount = visuals.VisualMaxPageImagesCount
	VisualMaxFilenameLen     = visuals.VisualMaxFilenameLen
)

// Visual scratch constructors and validators re-exported from session/visuals.
var (
	NewVisualScratchService = visuals.NewVisualScratchService
	ValidateVisualFilename  = visuals.ValidateVisualFilename
	SniffImageMIME          = visuals.SniffImageMIME
)

// --- session/scheduler re-exports ---

type (
	// RunScheduler aliases scheduler.RunScheduler.
	RunScheduler = scheduler.RunScheduler
	// RunSchedulerOptions aliases scheduler.RunSchedulerOptions.
	RunSchedulerOptions = scheduler.RunSchedulerOptions
	// ConcurrencyPolicy aliases scheduler.ConcurrencyPolicy.
	ConcurrencyPolicy = scheduler.ConcurrencyPolicy
	// ConcurrencyGate aliases scheduler.ConcurrencyGate.
	ConcurrencyGate = scheduler.ConcurrencyGate
	// SlotPermit aliases scheduler.SlotPermit.
	SlotPermit = scheduler.SlotPermit
	// ConcurrencySnapshot aliases scheduler.ConcurrencySnapshot.
	ConcurrencySnapshot = scheduler.ConcurrencySnapshot
	// EffectiveConfig aliases scheduler.EffectiveConfig.
	EffectiveConfig = scheduler.EffectiveConfig
	// RunStatus aliases scheduler.RunStatus.
	RunStatus = scheduler.RunStatus
	// DeliveryMode aliases scheduler.DeliveryMode.
	DeliveryMode = scheduler.DeliveryMode
	// QueueItemStatus aliases scheduler.QueueItemStatus.
	QueueItemStatus = scheduler.QueueItemStatus
	// SubmissionDisposition aliases scheduler.SubmissionDisposition.
	SubmissionDisposition = scheduler.SubmissionDisposition
	// RunInputItem aliases scheduler.RunInputItem.
	RunInputItem = scheduler.RunInputItem
	// RunSubmissionResult aliases scheduler.RunSubmissionResult.
	RunSubmissionResult = scheduler.RunSubmissionResult
	// StartupRecoveryReport aliases scheduler.StartupRecoveryReport.
	StartupRecoveryReport = scheduler.StartupRecoveryReport
	// RunnerCapabilities aliases scheduler.RunnerCapabilities.
	RunnerCapabilities = scheduler.RunnerCapabilities
	// RunToolsPolicy aliases scheduler.RunToolsPolicy.
	RunToolsPolicy = scheduler.RunToolsPolicy
	// RunExecRequest aliases scheduler.RunExecRequest.
	RunExecRequest = scheduler.RunExecRequest
	// RunUsage aliases scheduler.RunUsage.
	RunUsage = scheduler.RunUsage
	// RunOutcome aliases scheduler.RunOutcome.
	RunOutcome = scheduler.RunOutcome
	// RunHandle aliases scheduler.RunHandle.
	RunHandle = scheduler.RunHandle
	// RunnerPort aliases scheduler.RunnerPort.
	RunnerPort = scheduler.RunnerPort
	// GitCheckpointPort aliases scheduler.GitCheckpointPort.
	GitCheckpointPort = scheduler.GitCheckpointPort
	// ResumeSessionRequest aliases scheduler.ResumeSessionRequest.
	ResumeSessionRequest = scheduler.ResumeSessionRequest
	// QueueItemResponse aliases scheduler.QueueItemResponse.
	QueueItemResponse = scheduler.QueueItemResponse
)

// Scheduler status, delivery, queue, and priority constants re-exported from session/scheduler.
const (
	DefaultMaxGlobalRuns        = scheduler.DefaultMaxGlobalRuns
	DefaultMaxRunsPerBot        = scheduler.DefaultMaxRunsPerBot
	DefaultMaxBackgroundRuns    = scheduler.DefaultMaxBackgroundRuns
	DefaultExternalHarnessLimit = scheduler.DefaultExternalHarnessLimit
	DefaultLaunchStagger        = scheduler.DefaultLaunchStagger

	RunStatusQueued         = scheduler.RunStatusQueued
	RunStatusRunning        = scheduler.RunStatusRunning
	RunStatusWaitingForUser = scheduler.RunStatusWaitingForUser
	RunStatusWaitingForPeer = scheduler.RunStatusWaitingForPeer
	RunStatusCompleted      = scheduler.RunStatusCompleted
	RunStatusFailed         = scheduler.RunStatusFailed
	RunStatusCancelled      = scheduler.RunStatusCancelled
	RunStatusInterrupted    = scheduler.RunStatusInterrupted

	DeliveryAuto      = scheduler.DeliveryAuto
	DeliverySteer     = scheduler.DeliverySteer
	DeliveryQueue     = scheduler.DeliveryQueue
	DeliveryInterrupt = scheduler.DeliveryInterrupt

	QueueStatusQueued    = scheduler.QueueStatusQueued
	QueueStatusSteering  = scheduler.QueueStatusSteering
	QueueStatusInjected  = scheduler.QueueStatusInjected
	QueueStatusConsumed  = scheduler.QueueStatusConsumed
	QueueStatusCancelled = scheduler.QueueStatusCancelled

	DispositionStarted      = scheduler.DispositionStarted
	DispositionSteered      = scheduler.DispositionSteered
	DispositionQueued       = scheduler.DispositionQueued
	DispositionInterrupting = scheduler.DispositionInterrupting

	PriorityInteractive = scheduler.PriorityInteractive
	PriorityDelegation  = scheduler.PriorityDelegation
	PriorityConnector   = scheduler.PriorityConnector
	PriorityBackground  = scheduler.PriorityBackground
)

// Scheduler constructors, sentinels, and helpers re-exported from session/scheduler.
var (
	ErrNoRecoverableRun       = scheduler.ErrNoRecoverableRun
	ErrRunnerUnavailable      = scheduler.ErrRunnerUnavailable
	NewRunScheduler           = scheduler.NewRunScheduler
	DefaultConcurrencyPolicy  = scheduler.DefaultConcurrencyPolicy
	NewConcurrencyGate        = scheduler.NewConcurrencyGate
	DefaultPriorityForTrigger = scheduler.DefaultPriorityForTrigger
	IsBackgroundTrigger       = scheduler.IsBackgroundTrigger
	FormatQueueItemResponse   = scheduler.FormatQueueItemResponse
	DefaultRunToolsPolicy     = scheduler.DefaultRunToolsPolicy
)
