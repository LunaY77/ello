package loop

import (
	"fmt"
	"slices"
	"sync"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/constants"
)

// MaxToolRetries caps consecutive invalid/schema-failing invocations per tool.
const MaxToolRetries = 3

// SteerQueue is a concurrency-safe FIFO queue of mid-run steering user messages.
type SteerQueue struct {
	mu    sync.Mutex
	items []string
}

// Push enqueues a mid-run steering message for delivery before the next turn.
func (q *SteerQueue) Push(text string) {
	if q == nil || text == "" {
		return
	}
	q.mu.Lock()
	q.items = append(q.items, text)
	q.mu.Unlock()
}

// HasPending reports whether at least one steering message awaits delivery.
func (q *SteerQueue) HasPending() bool {
	if q == nil {
		return false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items) > 0
}

// Drain returns and clears all queued steering messages.
func (q *SteerQueue) Drain() []string {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return nil
	}
	out := q.items
	q.items = nil
	return out
}

// RunState owns the mutable per-run state for a single ReAct execution.
type RunState struct {
	RunID       string
	MaxTurns    int
	MaxTokens   int
	Turns       int
	Usage       agent.UsageTotals
	System      []agent.Message
	History     []agent.Message
	Steer       *SteerQueue
	sinks       []EventSink
	emitMu      sync.Mutex
	seq         int64
	toolRetries map[string]int
}

// NewRunState initializes RunState with optional initial messages and sinks.
func NewRunState(runID string, system, history []agent.Message, maxTurns, maxTokens int, sinks ...EventSink) *RunState {
	if runID == "" {
		runID = constants.MustNewPrefixedID(constants.PrefixRun)
	}
	return &RunState{
		RunID:       runID,
		MaxTurns:    maxTurns,
		MaxTokens:   maxTokens,
		System:      slices.Clone(system),
		History:     slices.Clone(history),
		Steer:       &SteerQueue{},
		sinks:       sinks,
		toolRetries: make(map[string]int, 4),
	}
}

// Emit stamps ev with RunID, Sequence, and Turn, forwarding it to all sinks.
// Serialized with emitMu so parallel read-only tool batches produce strictly
// monotonic sequence numbers without racing or re-entering caller EventSinks.
func (s *RunState) Emit(ev Event) {
	s.emitMu.Lock()
	defer s.emitMu.Unlock()
	s.seq++
	ev.RunID = s.RunID
	ev.Sequence = s.seq
	ev.Turn = s.Turns
	for _, sink := range s.sinks {
		if sink != nil {
			sink.Emit(ev)
		}
	}
}

// NextTurn advances the turn counter, returning false when MaxTurns is exhausted.
func (s *RunState) NextTurn() bool {
	if s.MaxTurns > 0 && s.Turns >= s.MaxTurns {
		return false
	}
	s.Turns++
	return true
}

// CheckTokenBudget returns a RunLimit error if MaxTokens is configured and exceeded.
func (s *RunState) CheckTokenBudget() error {
	if s.MaxTokens > 0 && s.Usage.TotalTokens() >= s.MaxTokens {
		return agent.NewError(
			agent.ErrKindRunLimit,
			fmt.Sprintf("token budget exceeded (%d >= %d)", s.Usage.TotalTokens(), s.MaxTokens),
		)
	}
	return nil
}

// Append adds msg stamped with RunID into History.
func (s *RunState) Append(msg agent.Message) {
	msg.RunID = s.RunID
	s.History = append(s.History, msg)
}

// RecordModelResponse merges response usage into UsageTotals.
func (s *RunState) RecordModelResponse(msg agent.Message) {
	s.Usage = s.Usage.Add(msg.Usage, 1, 0)
}

// RecordToolRound updates retry streaks and tool-call totals, failing when any
// single tool exceeds MaxToolRetries consecutive validation retries.
func (s *RunState) RecordToolRound(round *tool.Round) error {
	results := round.Results()
	for i, call := range round.Calls {
		res := results[i]
		if res.Outcome == agent.OutcomeRetry {
			s.toolRetries[call.Name]++
		} else {
			delete(s.toolRetries, call.Name)
			s.Usage = s.Usage.Add(nil, 0, 1)
		}
	}
	for name, count := range s.toolRetries {
		if count > MaxToolRetries {
			return agent.NewError(
				agent.ErrKindToolRetryExhausted,
				fmt.Sprintf("tool %q exceeded max consecutive invalid invocations (%d)", name, MaxToolRetries),
			)
		}
	}
	return nil
}

// Result builds the final Result snapshot from the last assistant response.
func (s *RunState) Result(lastText string) *Result {
	return &Result{
		RunID:    s.RunID,
		Text:     lastText,
		Turns:    s.Turns,
		Usage:    s.Usage,
		Messages: slices.Clone(s.History),
	}
}
