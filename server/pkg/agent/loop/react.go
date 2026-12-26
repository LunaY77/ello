package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/compaction"
	"github.com/LunaY77/ello/server/pkg/agent/provider"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

const (
	maxIncompleteContinuations = 2
	maxEmptyReasoningRetries   = 1
	maxReactiveCompactions     = 2
)

// Config bundles all domain-agnostic dependencies for a ReAct Engine.
type Config struct {
	Provider        agent.Provider
	Model           string
	MaxOutputTokens int
	Temperature     *float64
	TopP            *float64
	ReasoningEffort string
	PromptCacheKey  string
	CacheControl    *agent.CacheControl
	Tools           *tool.Registry
	Approval        agent.ApprovalHook
	Compactor       *compaction.Compactor
	Retry           provider.RetryPolicy
	Guard           GuardConfig
	WorkDir         string
	MaxParallelRead int
}

// Engine executes a pure hand-written ReAct / Tool-Use agent loop.
type Engine struct {
	cfg       Config
	scheduler *tool.Scheduler
}

// NewEngine creates a ReAct Engine validated against cfg.
func NewEngine(cfg Config) (*Engine, error) {
	if cfg.Provider == nil {
		return nil, agent.NewError(agent.ErrKindConfig, "loop engine requires a non-nil Provider")
	}
	if cfg.Tools == nil {
		reg, err := tool.NewRegistry()
		if err != nil {
			return nil, err
		}
		cfg.Tools = reg
	}
	if cfg.Retry.MaxDelay == 0 && cfg.Retry.RequestMaxRetries == 0 && cfg.Retry.StreamMaxRetries == 0 {
		cfg.Retry = provider.DefaultRetryPolicy()
	}
	cfg.Guard = cfg.Guard.withDefaults()
	return &Engine{
		cfg:       cfg,
		scheduler: tool.NewScheduler(cfg.Tools, cfg.Approval, cfg.MaxParallelRead),
	}, nil
}

// Run executes the ReAct state machine until a final assistant answer is
// produced, ctx is cancelled, or a guard/provider/tool limit trips.
func (e *Engine) Run(ctx context.Context, state *RunState, userInput string) (*Result, error) {
	if state == nil {
		state = NewRunState("", nil, nil, e.cfg.Guard.MaxTurns, e.cfg.Guard.MaxTokens)
	} else {
		if state.MaxTurns <= 0 && e.cfg.Guard.MaxTurns > 0 {
			state.MaxTurns = e.cfg.Guard.MaxTurns
		}
		if state.MaxTokens <= 0 && e.cfg.Guard.MaxTokens > 0 {
			state.MaxTokens = e.cfg.Guard.MaxTokens
		}
	}
	runCtx := ctx
	var cancel context.CancelFunc
	if e.cfg.Guard.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, e.cfg.Guard.Timeout)
		defer cancel()
	}
	if userInput != "" {
		state.Append(agent.NewUserMessage(userInput))
	}
	res, err := e.runTurns(runCtx, state)
	if err != nil {
		if e.cfg.Guard.Timeout > 0 && ctx.Err() == nil && errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			err = agent.WrapError(
				agent.ErrKindRunLimit,
				fmt.Sprintf("run timeout exceeded (%s)", e.cfg.Guard.Timeout),
				runCtx.Err(),
			)
		}
		state.Emit(Event{Kind: EventRunFailed, Err: err})
		return nil, err
	}
	state.Emit(Event{Kind: EventRunCompleted, Result: res})
	return res, nil
}

func (e *Engine) runTurns(ctx context.Context, state *RunState) (*Result, error) {
	guard := NewGuard(e.cfg.Guard)
	incompleteContinuations := 0
	emptyReasoningRetries := 0

	for state.NextTurn() {
		res, done, err := e.runSingleTurn(ctx, state, guard, &incompleteContinuations, &emptyReasoningRetries)
		if err != nil {
			return nil, err
		}
		if done {
			return res, nil
		}
	}
	return nil, agent.NewError(agent.ErrKindRunLimit, "maximum turns reached")
}

func (e *Engine) runSingleTurn(
	ctx context.Context,
	state *RunState,
	guard *Guard,
	incompleteContinuations *int,
	emptyReasoningRetries *int,
) (*Result, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, agent.WrapError(agent.ErrKindCancelled, "run cancelled", err)
	}
	if err := state.CheckTokenBudget(); err != nil {
		return nil, false, err
	}
	e.deliverSteer(state)
	if err := e.maybeCompact(ctx, state, guard); err != nil {
		return nil, false, err
	}
	turn, err := e.requestModelWithCompaction(ctx, state, guard)
	if err != nil {
		return nil, false, err
	}
	if turn.StopReason == agent.StopReasonMaxOutputTokens && hasTruncatedToolCall(turn.Message) {
		nextCont, handleErr := e.handleTruncatedToolCall(state, *incompleteContinuations)
		if handleErr != nil {
			return nil, false, handleErr
		}
		*incompleteContinuations = nextCont
		return nil, false, nil
	}
	state.Append(turn.Message)
	state.RecordModelResponse(turn.Message)
	state.Emit(Event{Kind: EventModelCompleted})
	if len(turn.Message.ToolCalls) > 0 {
		*incompleteContinuations = 0
		*emptyReasoningRetries = 0
		return nil, false, e.executeToolsAndGuard(ctx, turn.Message.ToolCalls, state, guard)
	}
	if e.shouldContinueIncomplete(turn.StopReason, incompleteContinuations, state) ||
		e.shouldRetryEmptyReasoning(turn.Message, emptyReasoningRetries, state) ||
		state.Steer.HasPending() {
		return nil, false, nil
	}
	return state.Result(turn.Message.Text()), true, nil
}

func (e *Engine) deliverSteer(state *RunState) {
	for _, msg := range state.Steer.Drain() {
		state.Append(agent.NewUserMessage(msg))
	}
}

func (e *Engine) maybeCompact(ctx context.Context, state *RunState, guard *Guard) error {
	if e.cfg.Compactor == nil {
		return nil
	}
	res, err := e.cfg.Compactor.MaybeCompact(ctx, state.System, state.History, e.cfg.Tools.Definitions(), e.summarizer(state))
	if err != nil {
		state.Emit(Event{Kind: EventCompactionFailed, CompactionKind: compaction.TriggerAuto, Err: err})
		return nil
	}
	switch res.Action {
	case "pruned":
		state.Emit(Event{
			Kind:         EventContextPruned,
			TokensBefore: res.TokensBefore,
			TokensAfter:  res.TokensAfter,
			PrunedCount:  res.PrunedCount,
		})
	case "compacted":
		state.Emit(Event{
			Kind:           EventContextCompacted,
			CompactionKind: compaction.TriggerAuto,
			TokensBefore:   res.TokensBefore,
			TokensAfter:    res.TokensAfter,
		})
		if v := guard.RecordCompaction(); v.Action == GuardActionTrip {
			return agent.NewError(agent.ErrKindLoopDetected, v.Message)
		}
	}
	return nil
}

func (e *Engine) requestModelWithCompaction(
	ctx context.Context,
	state *RunState,
	guard *Guard,
) (provider.StreamTurn, error) {
	compactedThisReq := false
	for attempt := 0; attempt <= maxReactiveCompactions; attempt++ {
		turn, err := e.streamModel(ctx, e.buildPromptView(state), true, state)
		if err == nil {
			if compactedThisReq {
				if v := guard.RecordCompaction(); v.Action == GuardActionTrip {
					return provider.StreamTurn{}, agent.NewError(agent.ErrKindLoopDetected, v.Message)
				}
			}
			return turn, nil
		}
		if !agent.IsKind(err, agent.ErrKindContextOverflow) || e.cfg.Compactor == nil || attempt >= maxReactiveCompactions {
			return provider.StreamTurn{}, err
		}
		state.Emit(Event{Kind: EventCompactionStarted, CompactionKind: compaction.TriggerReactive})
		res, cErr := e.cfg.Compactor.Compact(ctx, compaction.TriggerReactive, state.System, state.History, e.cfg.Tools.Definitions(), e.summarizer(state), "")
		if cErr != nil {
			state.Emit(Event{Kind: EventCompactionFailed, CompactionKind: compaction.TriggerReactive, Err: cErr})
			return provider.StreamTurn{}, err
		}
		state.Emit(Event{
			Kind:           EventContextCompacted,
			CompactionKind: compaction.TriggerReactive,
			TokensBefore:   res.TokensBefore,
			TokensAfter:    res.TokensAfter,
		})
		compactedThisReq = true
	}
	return provider.StreamTurn{}, agent.NewError(agent.ErrKindContextOverflow, "context overflow persisted after reactive compaction")
}

func (e *Engine) buildPromptView(state *RunState) []agent.Message {
	if e.cfg.Compactor != nil {
		return e.cfg.Compactor.BuildView(state.System, state.History)
	}
	out := make([]agent.Message, 0, len(state.System)+len(state.History))
	out = append(out, state.System...)
	out = append(out, state.History...)
	return out
}

func (e *Engine) summarizer(state *RunState) compaction.Summarizer {
	return func(ctx context.Context, messages []agent.Message) (agent.Message, error) {
		turn, err := e.streamModel(ctx, messages, false, state)
		if err != nil {
			return agent.Message{}, err
		}
		state.RecordModelResponse(turn.Message)
		return turn.Message, nil
	}
}

func (e *Engine) streamModel(
	ctx context.Context,
	messages []agent.Message,
	visible bool,
	state *RunState,
) (provider.StreamTurn, error) {
	req := agent.StreamRequest{
		Model:           e.cfg.Model,
		Messages:        messages,
		MaxOutputTokens: e.cfg.MaxOutputTokens,
		Temperature:     e.cfg.Temperature,
		TopP:            e.cfg.TopP,
		ReasoningEffort: e.cfg.ReasoningEffort,
		PromptCacheKey:  e.cfg.PromptCacheKey,
		CacheControl:    e.cfg.CacheControl,
	}
	if visible {
		req.Tools = e.cfg.Tools.Definitions()
	} else {
		req.ToolChoice = "none"
	}
	onDelta := func(d agent.StreamDelta) {
		if !visible {
			return
		}
		if d.TextDelta != "" || d.ThinkingDelta != "" {
			state.Emit(Event{
				Kind:          EventModelDelta,
				TextDelta:     d.TextDelta,
				ThinkingDelta: d.ThinkingDelta,
			})
		}
	}
	onRetry := func(r provider.RetryEvent) {
		state.Emit(Event{
			Kind:         EventModelRetrying,
			RetryAttempt: r.Attempt,
			RetryDelay:   r.Delay,
			Err:          r.Err,
		})
	}
	return provider.CollectStreamWithRetry(ctx, e.cfg.Provider, req, e.cfg.Retry, onDelta, onRetry)
}

func (e *Engine) executeToolsAndGuard(
	ctx context.Context,
	calls []agent.ToolCall,
	state *RunState,
	guard *Guard,
) error {
	round := tool.NewRound(calls)
	hooks := tool.RoundHooks{
		RunID: state.RunID,
		OnCalled: func(call agent.ToolCall, display tool.Display) {
			c := call
			d := display
			state.Emit(Event{Kind: EventToolCalled, ToolCall: &c, ToolDisplay: &d})
		},
		OnFinished: func(call agent.ToolCall, msg agent.Message, summary string) {
			c := call
			m := msg
			state.Emit(Event{Kind: EventToolFinished, ToolCall: &c, ToolResult: &m, ToolSummary: summary})
		},
		OnApprovalRequested: func(req agent.ApprovalRequest) {
			r := req
			state.Emit(Event{Kind: EventApprovalRequested, ApprovalRequest: &r})
		},
		OnApprovalResolved: func(req agent.ApprovalRequest, dec agent.ApprovalDecision) {
			r := req
			d := dec
			state.Emit(Event{Kind: EventApprovalResolved, ApprovalRequest: &r, ApprovalDecision: &d})
		},
	}

	runErr := e.scheduler.Run(ctx, round, hooks)
	results := round.Results()
	for _, res := range results {
		state.Append(res)
	}
	if e.cfg.Compactor != nil {
		e.cfg.Compactor.Ledger().RecordToolResults(round.Calls, results, e.cfg.WorkDir)
	}
	if runErr != nil {
		return agent.WrapError(agent.ErrKindCancelled, "tool round interrupted", runErr)
	}
	state.RecordToolRound(round)
	if verdict := guard.RecordToolRound(round); verdict.Action == GuardActionTrip {
		return agent.NewError(agent.ErrKindLoopDetected, verdict.Message)
	}
	return nil
}

func (e *Engine) handleTruncatedToolCall(state *RunState, continuations int) (int, error) {
	state.Emit(Event{Kind: EventModelCompleted})
	if continuations < maxIncompleteContinuations {
		appendReminder(state, "Your previous tool call was truncated at max_output_tokens and discarded. Retry with smaller arguments or split the edit into smaller chunks.")
		return continuations + 1, nil
	}
	return continuations, agent.NewError(agent.ErrKindIncompleteResponse, "tool call arguments truncated at max_output_tokens")
}

func (e *Engine) shouldContinueIncomplete(reason agent.StopReason, continuations *int, state *RunState) bool {
	if reason != agent.StopReasonMaxOutputTokens || *continuations >= maxIncompleteContinuations {
		return false
	}
	*continuations++
	appendReminder(state, "Your previous response hit max_output_tokens. Continue directly from where you stopped.")
	return true
}

func (e *Engine) shouldRetryEmptyReasoning(msg agent.Message, retries *int, state *RunState) bool {
	if *retries >= maxEmptyReasoningRetries {
		return false
	}
	if strings.TrimSpace(msg.Text()) == "" && strings.TrimSpace(msg.Reasoning) != "" && len(msg.ToolCalls) == 0 {
		*retries++
		appendReminder(state, "Your previous turn produced only reasoning without text or tool calls. Provide your answer or next tool call now.")
		return true
	}
	return false
}

func appendReminder(state *RunState, text string) {
	state.Append(agent.NewUserMessage("<system-reminder>\n" + text + "\n</system-reminder>"))
}

func hasTruncatedToolCall(msg agent.Message) bool {
	for _, tc := range msg.ToolCalls {
		var obj map[string]any
		if err := json.Unmarshal([]byte(tc.Arguments), &obj); err != nil || obj == nil {
			return true
		}
	}
	return false
}
