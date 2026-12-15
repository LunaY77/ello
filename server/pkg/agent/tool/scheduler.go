package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/pkg/agent"
)

const (
	defaultMaxConcurrentReads = 8
	retrySuffix               = "Fix the errors and try again."
)

// Round tracks every ToolCall in one assistant turn and guarantees every call
// produces a paired tool Message even on failure, denial, or cancellation.
type Round struct {
	mu      sync.Mutex
	Calls   []agent.ToolCall
	results map[string]agent.Message
}

// NewRound initializes a Round for calls.
func NewRound(calls []agent.ToolCall) *Round {
	cp := make([]agent.ToolCall, len(calls))
	copy(cp, calls)
	return &Round{
		Calls:   cp,
		results: make(map[string]agent.Message, len(calls)),
	}
}

// Settle records the completed tool message for call.
func (r *Round) Settle(call agent.ToolCall, msg agent.Message) {
	r.mu.Lock()
	r.results[call.ID] = msg
	r.mu.Unlock()
}

// Results returns tool messages in original call order; any unsettled call is
// filled with a cancelled failure message so history never has dangling calls.
func (r *Round) Results() []agent.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]agent.Message, 0, len(r.Calls))
	for _, call := range r.Calls {
		if msg, ok := r.results[call.ID]; ok {
			out = append(out, msg)
			continue
		}
		out = append(out, failedToolMessage(call, agent.NewError(agent.ErrKindCancelled, "tool execution cancelled")))
	}
	return out
}

// RoundHooks carries optional callbacks fired during tool scheduling.
type RoundHooks struct {
	RunID               string
	OnCalled            func(call agent.ToolCall, display Display)
	OnFinished          func(call agent.ToolCall, msg agent.Message, summary string)
	OnApprovalRequested func(req agent.ApprovalRequest)
	OnApprovalResolved  func(req agent.ApprovalRequest, decision agent.ApprovalDecision)
}

// Scheduler executes a Round of tool calls: consecutive read-only concurrent-safe
// calls run in parallel under a bounded semaphore via gopool.CtxGo, while write
// or non-concurrent tools run serially with per-path mutual exclusion and
// optional ApprovalHook gating.
type Scheduler struct {
	registry   *Registry
	approval   agent.ApprovalHook
	readSem    chan struct{}
	pathMu     sync.Mutex
	pathLocks  map[string]*sync.Mutex
}

// NewScheduler constructs a Scheduler backed by registry.
func NewScheduler(registry *Registry, approval agent.ApprovalHook, maxConcurrentReads int) *Scheduler {
	if maxConcurrentReads < 1 {
		maxConcurrentReads = defaultMaxConcurrentReads
	}
	return &Scheduler{
		registry:  registry,
		approval:  approval,
		readSem:   make(chan struct{}, maxConcurrentReads),
		pathLocks: make(map[string]*sync.Mutex, 16),
	}
}

// Run executes all tool calls in round and populates round with paired results.
func (s *Scheduler) Run(ctx context.Context, round *Round, hooks RoundHooks) error {
	if round == nil || len(round.Calls) == 0 {
		return nil
	}
	for _, batch := range s.partitionBatches(round.Calls) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if len(batch) == 1 {
			s.settleOne(ctx, round, batch[0], hooks)
			continue
		}
		s.runParallelBatch(ctx, round, batch, hooks)
	}
	return ctx.Err()
}

func (s *Scheduler) partitionBatches(calls []agent.ToolCall) [][]agent.ToolCall {
	var batches [][]agent.ToolCall
	var parallel []agent.ToolCall
	for _, call := range calls {
		t, ok := s.registry.Get(call.Name)
		if ok && IsParallelSafe(t) {
			parallel = append(parallel, call)
			continue
		}
		if len(parallel) > 0 {
			batches = append(batches, parallel)
			parallel = nil
		}
		batches = append(batches, []agent.ToolCall{call})
	}
	if len(parallel) > 0 {
		batches = append(batches, parallel)
	}
	return batches
}

func (s *Scheduler) runParallelBatch(ctx context.Context, round *Round, batch []agent.ToolCall, hooks RoundHooks) {
	var wg sync.WaitGroup
	for _, call := range batch {
		wg.Add(1)
		c := call
		gopool.CtxGo(ctx, func() {
			defer wg.Done()
			select {
			case s.readSem <- struct{}{}:
				defer func() { <-s.readSem }()
			case <-ctx.Done():
				return
			}
			s.settleOne(ctx, round, c, hooks)
		})
	}
	wg.Wait()
}

func (s *Scheduler) settleOne(ctx context.Context, round *Round, call agent.ToolCall, hooks RoundHooks) {
	display := s.registry.DescribeCall(call)
	if hooks.OnCalled != nil {
		hooks.OnCalled(call, display)
	}
	msg, summary := s.executeOne(ctx, call, hooks)
	round.Settle(call, msg)
	if hooks.OnFinished != nil {
		hooks.OnFinished(call, msg, summary)
	}
}

func (s *Scheduler) executeOne(ctx context.Context, call agent.ToolCall, hooks RoundHooks) (agent.Message, string) {
	t, ok := s.registry.Get(call.Name)
	if !ok {
		available := strings.Join(s.registry.Names(), ", ")
		if available == "" {
			available = "none"
		}
		return retryToolMessage(call, fmt.Sprintf("Unknown tool %q. Available tools: %s", call.Name, available)), ""
	}

	rawArgs := normalizeRawArgs(call.Arguments)
	if err := ValidateArgs(t.Schema(), rawArgs); err != nil {
		return retryToolMessage(call, err.Error()), ""
	}

	rawArgs, deniedMsg, denied := s.checkApproval(ctx, t, call, rawArgs, hooks)
	if denied {
		return deniedMsg, ""
	}
	if err := ValidateArgs(t.Schema(), rawArgs); err != nil {
		return retryToolMessage(call, err.Error()), ""
	}

	if targeter, ok := t.(PathTargeter); ok {
		if target := strings.TrimSpace(targeter.TargetPath(rawArgs)); target != "" {
			mu := s.lockForPath(target)
			mu.Lock()
			defer mu.Unlock()
		}
	}

	return s.invokeWithTimeout(ctx, t, call, rawArgs)
}

func (s *Scheduler) checkApproval(
	ctx context.Context,
	t Tool,
	call agent.ToolCall,
	rawArgs json.RawMessage,
	hooks RoundHooks,
) (json.RawMessage, agent.Message, bool) {
	if s.approval == nil {
		return rawArgs, agent.Message{}, false
	}
	req := agent.ApprovalRequest{
		RunID:     hooks.RunID,
		CallID:    call.ID,
		ToolName:  call.Name,
		Arguments: rawArgs,
		ReadOnly:  t.ReadOnly(),
	}
	if hooks.OnApprovalRequested != nil {
		hooks.OnApprovalRequested(req)
	}
	decision, err := s.approval.Approve(ctx, req)
	if err != nil {
		return nil, failedToolMessage(call, agent.WrapError(agent.ErrKindTool, "approval failed", err)), true
	}
	if hooks.OnApprovalResolved != nil {
		hooks.OnApprovalResolved(req, decision)
	}
	switch decision.Action {
	case agent.ApprovalAllow, "":
		return rawArgs, agent.Message{}, false
	case agent.ApprovalModify:
		if len(decision.ModifiedArguments) > 0 {
			return decision.ModifiedArguments, agent.Message{}, false
		}
		return rawArgs, agent.Message{}, false
	case agent.ApprovalDeny:
		reason := decision.Reason
		if reason == "" {
			reason = "tool call denied by approval policy"
		}
		return nil, failedToolMessage(call, agent.NewError(agent.ErrKindTool, reason)), true
	default:
		return nil, failedToolMessage(call, agent.NewError(agent.ErrKindTool, "unknown approval decision")), true
	}
}

func (s *Scheduler) invokeWithTimeout(
	ctx context.Context,
	t Tool,
	call agent.ToolCall,
	rawArgs json.RawMessage,
) (agent.Message, string) {
	execCtx := ctx
	var cancel context.CancelFunc
	if timeout := t.Timeout(); timeout > 0 {
		execCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	res, err := t.Execute(execCtx, rawArgs)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return failedToolMessage(call, agent.NewError(agent.ErrKindToolTimeout, fmt.Sprintf("tool %s timed out", t.Name()))), ""
		}
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			return failedToolMessage(call, agent.NewError(agent.ErrKindCancelled, "tool execution cancelled")), ""
		}
		return failedToolMessage(call, err), ""
	}
	outcome := res.Outcome
	if outcome == "" {
		outcome = agent.OutcomeSuccess
	}
	msg := agent.NewToolMessage(call.ID, call.Name, res.Content, outcome, res.Metadata)
	msg.Parts = res.Parts
	return msg, res.Summary
}

func (s *Scheduler) lockForPath(p string) *sync.Mutex {
	key := normalizeStateKey(p)
	s.pathMu.Lock()
	defer s.pathMu.Unlock()
	mu, ok := s.pathLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		s.pathLocks[key] = mu
	}
	return mu
}

func normalizeRawArgs(raw string) json.RawMessage {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return json.RawMessage("{}")
	}
	return json.RawMessage(trimmed)
}

func failedToolMessage(call agent.ToolCall, err error) agent.Message {
	code := string(agent.ErrKindTool)
	message := err.Error()
	var re *agent.RuntimeError
	if errors.As(err, &re) {
		code = string(re.Kind)
		if re.Message != "" {
			message = re.Message
		}
	}
	return agent.NewToolMessage(
		call.ID,
		call.Name,
		fmt.Sprintf("Error (%s): %s", code, message),
		agent.OutcomeFailed,
		map[string]any{"code": code, "message": message},
	)
}

func retryToolMessage(call agent.ToolCall, detail string) agent.Message {
	return agent.NewToolMessage(
		call.ID,
		call.Name,
		fmt.Sprintf("%s\n\n%s", detail, retrySuffix),
		agent.OutcomeRetry,
		nil,
	)
}
