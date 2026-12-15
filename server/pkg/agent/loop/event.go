// Package loop implements the pure hand-written ReAct / Tool-Use agent state
// machine with strongly-typed streaming events, deterministic LoopGuard
// runaway protection, HITL ApprovalHook suspension/resumption, and optional
// context compaction integration.
package loop

import (
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/compaction"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

// EventKind identifies each lifecycle event emitted by a running ReAct loop.
type EventKind string

// Canonical ReAct loop event kinds.
const (
	EventModelDelta         EventKind = "model.delta"
	EventModelCompleted     EventKind = "model.completed"
	EventModelRetrying      EventKind = "model.retrying"
	EventToolCalled         EventKind = "tool.called"
	EventToolFinished       EventKind = "tool.finished"
	EventApprovalRequested  EventKind = "approval.requested"
	EventApprovalResolved   EventKind = "approval.resolved"
	EventCompactionStarted  EventKind = "compaction.started"
	EventContextPruned      EventKind = "context.pruned"
	EventContextCompacted   EventKind = "context.compacted"
	EventCompactionFailed   EventKind = "compaction.failed"
	EventLoopNudge          EventKind = "loop.nudge"
	EventRunCompleted       EventKind = "run.completed"
	EventRunFailed          EventKind = "run.failed"
)

// Event is a strongly-typed, monotonically sequenced event emitted by Engine.
type Event struct {
	RunID            string
	Sequence         int64
	Turn             int
	Kind             EventKind
	TextDelta        string
	ThinkingDelta    string
	RetryAttempt     int
	RetryDelay       time.Duration
	ToolCall         *agent.ToolCall
	ToolDisplay      *tool.Display
	ToolResult       *agent.Message
	ToolSummary      string
	ApprovalRequest  *agent.ApprovalRequest
	ApprovalDecision *agent.ApprovalDecision
	CompactionKind   compaction.Trigger
	TokensBefore     int
	TokensAfter      int
	PrunedCount      int
	Reason           string
	Result           *Result
	Err              error
}

// EventSink receives synchronous copies of every Event emitted during a run.
type EventSink interface {
	Emit(ev Event)
}

// EventSinkFunc adapts a function to EventSink.
type EventSinkFunc func(ev Event)

// Emit calls f(ev).
func (f EventSinkFunc) Emit(ev Event) {
	f(ev)
}

// Result is the terminal summary returned when a ReAct run completes normally.
type Result struct {
	RunID    string
	Text     string
	Turns    int
	Usage    agent.UsageTotals
	Messages []agent.Message
}
