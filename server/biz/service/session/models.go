// Package session implements the Ello Session DAG, Run slot queue & crash
// recovery, Session SSE streaming bus (512-frame replay + 15s heartbeat),
// os.Root-confined Session Visuals reader, and Usage FinOps aggregation.
package session

import (
	"net/http"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// ErrNoRecoverableRun is returned (HTTP 409 NO_RECOVERABLE_RUN) when
// ResumeSession is invoked on an idle session with no failed/interrupted run,
// no pending queue items, and no fallback_model.
var ErrNoRecoverableRun = errno.New(
	40926,
	"NO_RECOVERABLE_RUN",
	http.StatusConflict,
	false,
	"Session has no interrupted or failed run to resume.",
)

// HarnessID identifies one of the four canonical Ello execution harnesses.
type HarnessID string

// Canonical HarnessID values aligned across Session, Run, Usage, and SSE.
const (
	HarnessNative HarnessID = "native"
	HarnessClaude HarnessID = "claude"
	HarnessCodex  HarnessID = "codex"
	HarnessAgy    HarnessID = "agy"
)

// CanonicalHarnessOrder defines deterministic display and aggregation ordering.
var CanonicalHarnessOrder = []HarnessID{
	HarnessNative,
	HarnessClaude,
	HarnessCodex,
	HarnessAgy,
}

// NormalizeHarnessID returns a valid HarnessID, defaulting to HarnessNative.
func NormalizeHarnessID(raw string) HarnessID {
	switch HarnessID(raw) {
	case HarnessNative, HarnessClaude, HarnessCodex, HarnessAgy:
		return HarnessID(raw)
	default:
		return HarnessNative
	}
}

// IsValidHarnessID reports whether raw is one of the four canonical harnesses.
func IsValidHarnessID(raw string) bool {
	switch HarnessID(raw) {
	case HarnessNative, HarnessClaude, HarnessCodex, HarnessAgy:
		return true
	default:
		return false
	}
}

// Kind identifies the lifecycle category of a session row.
type Kind string

// Canonical Kind values enforced by ck_sessions_kind.
const (
	KindHome       Kind = "home"
	KindProject    Kind = "project"
	KindBtw        Kind = "btw"
	KindDelegation Kind = "delegation"
	KindWorkflow   Kind = "workflow"
)

// RunStatus represents the persisted lifecycle state of a run.
type RunStatus string

// Canonical RunStatus values enforced by ck_runs_status.
const (
	RunStatusQueued         RunStatus = "queued"
	RunStatusRunning        RunStatus = "running"
	RunStatusWaitingForUser RunStatus = "waiting_for_user"
	RunStatusWaitingForPeer RunStatus = "waiting_for_peer"
	RunStatusCompleted      RunStatus = "completed"
	RunStatusFailed         RunStatus = "failed"
	RunStatusCancelled      RunStatus = "cancelled"
	RunStatusInterrupted    RunStatus = "interrupted"
)

// DeliveryMode controls how mid-run messages are handled.
type DeliveryMode string

// Supported message delivery modes.
const (
	DeliveryAuto      DeliveryMode = "auto"
	DeliverySteer     DeliveryMode = "steer"
	DeliveryQueue     DeliveryMode = "queue"
	DeliveryInterrupt DeliveryMode = "interrupt"
)

// QueueItemStatus represents the lifecycle state of a run_queue_items row.
type QueueItemStatus string

// Canonical QueueItemStatus values enforced by ck_run_queue_status.
const (
	QueueStatusQueued    QueueItemStatus = "queued"
	QueueStatusSteering  QueueItemStatus = "steering"
	QueueStatusInjected  QueueItemStatus = "injected"
	QueueStatusConsumed  QueueItemStatus = "consumed"
	QueueStatusCancelled QueueItemStatus = "cancelled"
)

// SubmissionDisposition describes the outcome of submitting a message.
type SubmissionDisposition string

// Supported message submission dispositions.
const (
	DispositionStarted      SubmissionDisposition = "started"
	DispositionSteered      SubmissionDisposition = "steered"
	DispositionQueued       SubmissionDisposition = "queued"
	DispositionInterrupting SubmissionDisposition = "interrupting"
)

// ForkMode selects how a session fork is created.
type ForkMode string

// Supported session fork modes.
const (
	ForkModeBtw        ForkMode = "btw"
	ForkModeHandoff    ForkMode = "handoff"
	ForkModeBranch     ForkMode = "branch"
	ForkModeStandalone ForkMode = "standalone"
	ForkModeEditFork   ForkMode = "edit_fork"
)

// HandoffStrategy selects how dialogue history is compiled for cross-harness handoff.
type HandoffStrategy string

// Supported cross-harness handoff compilation strategies.
const (
	HandoffLatestStatus   HandoffStrategy = "latest_status"
	HandoffRecentTurns    HandoffStrategy = "recent_turns"
	HandoffFullTranscript HandoffStrategy = "full_transcript"
)

// SideChatMergeMode selects how a btw side-chat is merged back into its parent session.
type SideChatMergeMode string

// Supported side-chat merge modes.
const (
	SideChatMergeSummary      SideChatMergeMode = "summary"
	SideChatMergeVerbatimTail SideChatMergeMode = "verbatim_tail"
)

// HandoverHarnessPolicy controls how handover handles harness differences.
type HandoverHarnessPolicy string

// Supported handover harness policies.
const (
	HandoverKeepCurrent      HandoverHarnessPolicy = "keep_current"
	HandoverSwitchOnNextTurn HandoverHarnessPolicy = "switch_on_next_turn"
	HandoverForkNewSession   HandoverHarnessPolicy = "fork_new_session"
)

// RecordBranchMode selects active-branch or full-history record listing.
type RecordBranchMode string

// Supported record branch listing modes.
const (
	RecordBranchActive RecordBranchMode = "active"
	RecordBranchAll    RecordBranchMode = "all"
)

// BotOfferStatus represents the persisted resolution state of an inline bot offer.
type BotOfferStatus string

// Supported inline bot offer states.
const (
	BotOfferPending   BotOfferStatus = "pending"
	BotOfferCreated   BotOfferStatus = "created"
	BotOfferDismissed BotOfferStatus = "dismissed"
)

// UsageWindow identifies the aggregation lookback window for GET /v1/usage.
type UsageWindow string

// Supported GET /v1/usage windows.
const (
	UsageWindow24h UsageWindow = "24h"
	UsageWindow7d  UsageWindow = "7d"
	UsageWindow30d UsageWindow = "30d"
	UsageWindow90d UsageWindow = "90d"
)

// Priority tiers for run scheduling.
const (
	PriorityInteractive int64 = 100
	PriorityDelegation  int64 = 80
	PriorityConnector   int64 = 60
	PriorityBackground  int64 = 20
)

// DefaultPriorityForTrigger returns the canonical scheduling priority for triggerKind.
func DefaultPriorityForTrigger(triggerKind string) int64 {
	switch triggerKind {
	case "user", "approval_resume":
		return PriorityInteractive
	case "delegation", "mailbox_wake":
		return PriorityDelegation
	case "connector":
		return PriorityConnector
	default:
		return PriorityBackground
	}
}

// IsBackgroundTrigger reports whether triggerKind counts against background quota.
func IsBackgroundTrigger(triggerKind string) bool {
	return triggerKind == "workflow" || triggerKind == "memory_tidy"
}
