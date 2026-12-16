package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/builtin"
	"github.com/LunaY77/ello/server/pkg/agent/compaction"
	"github.com/LunaY77/ello/server/pkg/agent/loop"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

type nativeRunStatePayload struct {
	State     string  `json:"state"`
	Reason    string  `json:"reason,omitempty"`
	Attempt   int     `json:"attempt,omitempty"`
	DelaySec  float64 `json:"delay,omitempty"`
	ErrorCode string  `json:"error_code,omitempty"`
	Trigger   string  `json:"trigger,omitempty"`
	Disabled  bool    `json:"disabled,omitempty"`
}

type nativeToolStartedPayload struct {
	CallID          string          `json:"call_id"`
	Name            string          `json:"name"`
	DisplayTitle    string          `json:"display_title"`
	DisplaySubtitle string          `json:"display_subtitle,omitempty"`
	Arguments       json.RawMessage `json:"arguments,omitempty"`
}

type nativeToolFinishedPayload struct {
	CallID  string          `json:"call_id"`
	Name    string          `json:"name"`
	Outcome string          `json:"outcome"`
	Summary string          `json:"summary,omitempty"`
	Output  json.RawMessage `json:"output"`
}

type subagentStartedPayload struct {
	SubagentID    string `json:"subagent_id"`
	Role          string `json:"role"`
	PromptPreview string `json:"prompt_preview"`
}

type subagentProgressPayload struct {
	SubagentID string `json:"subagent_id"`
	Role       string `json:"role"`
	Turns      int    `json:"turns"`
	ToolName   string `json:"tool_name,omitempty"`
	Message    string `json:"message"`
}

type subagentUsagePayload struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	CachedTokens     int `json:"cached_tokens,omitempty"`
	CacheWriteTokens int `json:"cache_write_tokens,omitempty"`
	ReasoningTokens  int `json:"reasoning_tokens,omitempty"`
	Requests         int `json:"requests"`
	ToolCalls        int `json:"tool_calls"`
}

type subagentCompletedPayload struct {
	SubagentID string               `json:"subagent_id"`
	Role       string               `json:"role"`
	Status     string               `json:"status"`
	Turns      int                  `json:"turns"`
	Summary    string               `json:"summary"`
	Usage      subagentUsagePayload `json:"usage"`
}

// nativeEventForwarder maps strongly-typed loop.Event notifications into
// Ello Session SSE events with SecretRedactor scrubbing and context accounting.
type nativeEventForwarder struct {
	req           RunRequest
	contextWindow int64
	state         *loop.RunState
	redactor      *eventbus.SecretRedactor

	mu             sync.Mutex
	prevTokens     int64
	latestTokens   int64
	latestBreak    *session.ContextBreakdown
	contextEmitted bool
}

func newNativeEventForwarder(req RunRequest, state *loop.RunState, contextWindow, initialPrevTokens int64) *nativeEventForwarder {
	if contextWindow <= 0 {
		contextWindow = defaultContextWindow
	}
	return &nativeEventForwarder{
		req:           req,
		contextWindow: contextWindow,
		state:         state,
		redactor:      defaultRedactor(req.Redactor),
		prevTokens:    max(int64(0), initialPrevTokens),
	}
}

// Emit satisfies loop.EventSink and translates ev into canonical Session SSE frames.
func (f *nativeEventForwarder) Emit(ev loop.Event) {
	switch ev.Kind {
	case loop.EventModelDelta:
		if ev.TextDelta != "" {
			emitEvent(f.req, session.EventTextDelta, deltaEventPayload{Delta: ev.TextDelta})
		}
		if ev.ThinkingDelta != "" {
			emitEvent(f.req, session.EventThinkingDelta, deltaEventPayload{Delta: ev.ThinkingDelta})
		}
	case loop.EventToolCalled:
		f.emitToolCalled(ev)
	case loop.EventToolFinished:
		f.emitToolFinished(ev)
	case loop.EventModelCompleted:
		f.emitContextUpdate()
	case loop.EventModelRetrying:
		emitEvent(f.req, session.EventRunState, nativeRunStatePayload{
			State:     "retrying",
			Attempt:   ev.RetryAttempt,
			DelaySec:  ev.RetryDelay.Seconds(),
			ErrorCode: classifyAgentErrorCode(ev.Err),
		})
	case loop.EventContextPruned:
		f.emitCompactionContextUpdate("context_pruned", "", ev.TokensBefore, ev.TokensAfter, ev.PrunedCount)
	case loop.EventCompactionStarted:
		emitEvent(f.req, session.EventRunState, nativeRunStatePayload{
			State:   "compacting",
			Trigger: string(ev.CompactionKind),
		})
	case loop.EventContextCompacted:
		f.emitCompactionContextUpdate("context_compacted", string(ev.CompactionKind), ev.TokensBefore, ev.TokensAfter, 0)
	case loop.EventCompactionFailed:
		emitEvent(f.req, session.EventRunState, nativeRunStatePayload{
			State:     "compaction_failed",
			Trigger:   string(ev.CompactionKind),
			ErrorCode: classifyAgentErrorCode(ev.Err),
		})
	case loop.EventApprovalRequested, loop.EventApprovalResolved, loop.EventLoopNudge, loop.EventRunCompleted, loop.EventRunFailed:
		// Approval frames are emitted directly by the permission/Inbox bridge so
		// they include the persisted request_id; terminal error frames are emitted
		// by nativeRunHandle once redacted.
	}
}

func (f *nativeEventForwarder) emitToolCalled(ev loop.Event) {
	if ev.ToolCall == nil {
		return
	}
	title := ev.ToolCall.Name
	subtitle := ""
	if ev.ToolDisplay != nil {
		if strings.TrimSpace(ev.ToolDisplay.Title) != "" {
			title = ev.ToolDisplay.Title
		}
		subtitle = f.redactor.RedactText(ev.ToolDisplay.Summary)
	}
	var rawArgs json.RawMessage
	if trimmed := strings.TrimSpace(ev.ToolCall.Arguments); trimmed != "" && json.Valid([]byte(trimmed)) {
		rawArgs = session.RedactEventPayload(f.redactor, json.RawMessage(trimmed))
	}
	emitEvent(f.req, session.EventToolStarted, nativeToolStartedPayload{
		CallID:          ev.ToolCall.ID,
		Name:            ev.ToolCall.Name,
		DisplayTitle:    title,
		DisplaySubtitle: subtitle,
		Arguments:       rawArgs,
	})
}

func (f *nativeEventForwarder) emitToolFinished(ev loop.Event) {
	callID := ""
	name := ""
	if ev.ToolCall != nil {
		callID = ev.ToolCall.ID
		name = ev.ToolCall.Name
	}
	outcome := "ok"
	outputText := ""
	if ev.ToolResult != nil {
		if callID == "" {
			callID = ev.ToolResult.ToolCallID
		}
		if name == "" {
			name = ev.ToolResult.ToolName
		}
		if ev.ToolResult.Outcome != "" {
			if ev.ToolResult.Outcome == agent.OutcomeSuccess {
				outcome = "ok"
			} else {
				outcome = string(ev.ToolResult.Outcome)
			}
		}
		outputText = redactJSONOrText(f.redactor, ev.ToolResult.Text())
	}
	encodedOutput, _ := json.Marshal(outputText)
	emitEvent(f.req, session.EventToolFinished, nativeToolFinishedPayload{
		CallID:  callID,
		Name:    name,
		Outcome: outcome,
		Summary: f.redactor.RedactText(ev.ToolSummary),
		Output:  json.RawMessage(encodedOutput),
	})
}

func (f *nativeEventForwarder) emitCompactionContextUpdate(kind, trigger string, tokensBefore, tokensAfter, pruned int) {
	after := int64(max(0, tokensAfter))
	before := int64(max(0, tokensBefore))
	buffer := int64(compaction.DefaultCompactBufferTokens)
	freeSpace := max(int64(0), f.contextWindow-after-buffer)
	breakdown := &session.ContextBreakdown{
		Precision:         "estimated",
		Messages:          after,
		AutocompactBuffer: buffer,
		FreeSpace:         freeSpace,
	}
	f.mu.Lock()
	f.prevTokens = before
	f.latestTokens = after
	f.latestBreak = breakdown
	f.contextEmitted = true
	f.mu.Unlock()

	emitEvent(f.req, session.EventContextUpdated, session.ContextUpdatedEventPayload{
		Tokens:        after,
		PrevTokens:    &before,
		Window:        f.contextWindow,
		ContextTokens: after,
		ContextWindow: f.contextWindow,
		Breakdown:     breakdown,
		Kind:          kind,
		Trigger:       trigger,
		TokensBefore:  before,
		TokensAfter:   after,
		Pruned:        pruned,
	})
}

func (f *nativeEventForwarder) emitContextUpdate() {
	if f.state == nil {
		return
	}
	sysTokens := int64(compaction.EstimateMessages(f.state.System, nil, 1.0))
	msgTokens := int64(compaction.EstimateMessages(f.state.History, nil, 1.0))
	total := sysTokens + msgTokens
	if turnTokens := latestTurnUsageTokens(f.state); turnTokens > total {
		total = turnTokens
	}
	buffer := int64(compaction.DefaultCompactBufferTokens)
	freeSpace := max(int64(0), f.contextWindow-total-buffer)
	breakdown := &session.ContextBreakdown{
		Precision:         "exact",
		SystemPrompt:      sysTokens,
		Messages:          msgTokens,
		AutocompactBuffer: buffer,
		FreeSpace:         freeSpace,
	}

	f.mu.Lock()
	prev := f.prevTokens
	f.prevTokens = total
	f.latestTokens = total
	f.latestBreak = breakdown
	f.contextEmitted = true
	f.mu.Unlock()

	var prevPtr *int64
	if prev > 0 {
		p := prev
		prevPtr = &p
	}
	emitEvent(f.req, session.EventContextUpdated, session.ContextUpdatedEventPayload{
		Tokens:        total,
		PrevTokens:    prevPtr,
		Window:        f.contextWindow,
		ContextTokens: total,
		ContextWindow: f.contextWindow,
		Breakdown:     breakdown,
	})
}

func latestTurnUsageTokens(state *loop.RunState) int64 {
	if state == nil {
		return 0
	}
	for i := len(state.History) - 1; i >= 0; i-- {
		if u := state.History[i].Usage; u != nil && u.Total() > 0 {
			return int64(u.Total())
		}
	}
	if state.Usage.InputTokens > 0 {
		return int64(state.Usage.InputTokens)
	}
	return 0
}

func (f *nativeEventForwarder) latestContextSnapshot() (tokens, window int64, breakdown *session.ContextBreakdown, emitted bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.latestBreak == nil {
		return f.latestTokens, f.contextWindow, nil, f.contextEmitted
	}
	cp := *f.latestBreak
	return f.latestTokens, f.contextWindow, &cp, f.contextEmitted
}

// nativeSubagentRunner executes depth-bounded child ReAct runs for the
// spawn_subagent builtin tool while emitting subagent.started,
// subagent.progress, and subagent.completed Session SSE frames.
type nativeSubagentRunner struct {
	req      RunRequest
	provider agent.Provider
	model    string
	workDir  string
	approval agent.ApprovalHook
	redactor *eventbus.SecretRedactor
}

// RunSubagent launches an isolated child loop.Engine with role-scoped tools.
func (r *nativeSubagentRunner) RunSubagent(ctx context.Context, subReq builtin.SubagentRequest) (builtin.SubagentResponse, error) {
	subID := "sub_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	preview := truncatePreview(r.redactor.RedactText(subReq.Prompt), 240)
	emitEvent(r.req, session.EventSubagentStarted, subagentStartedPayload{
		SubagentID:    subID,
		Role:          subReq.Role,
		PromptPreview: preview,
	})

	childReg, err := r.buildChildRegistry(subReq.AllowedTools)
	if err != nil {
		return builtin.SubagentResponse{}, err
	}
	maxTurns := subReq.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 15
	}
	sysMsg := agent.NewSystemMessage(fmt.Sprintf("You are a focused %s subagent. Complete the task concisely and return your findings.", subReq.Role))
	sink := loop.EventSinkFunc(func(ev loop.Event) {
		switch ev.Kind {
		case loop.EventToolCalled:
			if ev.ToolCall != nil {
				emitEvent(r.req, session.EventSubagentProgress, subagentProgressPayload{
					SubagentID: subID,
					Role:       subReq.Role,
					Turns:      ev.Turn,
					ToolName:   ev.ToolCall.Name,
					Message:    r.redactor.RedactText("Running tool " + ev.ToolCall.Name),
				})
			}
		case loop.EventModelCompleted:
			emitEvent(r.req, session.EventSubagentProgress, subagentProgressPayload{
				SubagentID: subID,
				Role:       subReq.Role,
				Turns:      ev.Turn,
				Message:    fmt.Sprintf("Completed turn %d", ev.Turn),
			})
		}
	})
	state := loop.NewRunState(subID, []agent.Message{sysMsg}, nil, maxTurns, 0, sink)
	eng, err := loop.NewEngine(loop.Config{
		Provider: r.provider,
		Model:    r.model,
		Tools:    childReg,
		Approval: r.approval,
		WorkDir:  r.workDir,
		Guard:    loop.GuardConfig{MaxTurns: maxTurns},
	})
	if err != nil {
		return builtin.SubagentResponse{}, err
	}

	res, runErr := eng.Run(ctx, state, subReq.Prompt)
	return r.finalizeSubagent(ctx, subID, subReq.Role, state, res, runErr)
}

func (r *nativeSubagentRunner) finalizeSubagent(
	ctx context.Context,
	subID, role string,
	state *loop.RunState,
	res *loop.Result,
	runErr error,
) (builtin.SubagentResponse, error) {
	status := "completed"
	summary := ""
	turns := state.Turns
	usage := state.Usage
	if runErr != nil {
		if ctx.Err() != nil {
			status = "cancelled"
		} else {
			status = "failed"
		}
		summary = r.redactor.RedactText(runErr.Error())
	} else if res != nil {
		summary = r.redactor.RedactText(res.Text)
		turns = res.Turns
		usage = res.Usage
	}

	emitEvent(r.req, session.EventSubagentCompleted, subagentCompletedPayload{
		SubagentID: subID,
		Role:       role,
		Status:     status,
		Turns:      turns,
		Summary:    summary,
		Usage: subagentUsagePayload{
			InputTokens:      usage.InputTokens,
			OutputTokens:     usage.OutputTokens,
			CachedTokens:     usage.CachedTokens,
			CacheWriteTokens: usage.CacheWriteTokens,
			ReasoningTokens:  usage.ReasoningTokens,
			Requests:         usage.Requests,
			ToolCalls:        usage.ToolCalls,
		},
	})
	if runErr != nil {
		return builtin.SubagentResponse{}, runErr
	}
	return builtin.SubagentResponse{
		SubagentID: subID,
		Role:       role,
		Status:     status,
		Turns:      turns,
		Summary:    summary,
		Usage:      usage,
	}, nil
}

func (r *nativeSubagentRunner) buildChildRegistry(allowed []string) (*tool.Registry, error) {
	reg, err := tool.NewRegistry()
	if err != nil {
		return nil, err
	}
	fsState := tool.NewFileState()
	candidates := []tool.Tool{
		builtin.NewReadTool(r.workDir, fsState),
		builtin.NewGlobTool(r.workDir),
		builtin.NewGrepTool(r.workDir),
	}
	if r.req.ToolsPolicy.Terminal {
		shells := builtin.NewShellManager()
		candidates = append(candidates, builtin.NewBashTool(r.workDir, shells, r.redactor))
	}
	for _, t := range candidates {
		if len(allowed) == 0 || slices.Contains(allowed, t.Name()) {
			if err := reg.Register(t); err != nil {
				return nil, err
			}
		}
	}
	return reg, nil
}

func truncatePreview(s string, maxRunes int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= maxRunes {
		return string(runes)
	}
	return string(runes[:maxRunes-3]) + "..."
}

func classifyAgentErrorCode(err error) string {
	if err == nil {
		return ""
	}
	var ae *agent.RuntimeError
	if errors.As(err, &ae) && ae != nil {
		return strings.ToUpper(string(ae.Kind))
	}
	return "HARNESS_PROCESS_ERROR"
}
