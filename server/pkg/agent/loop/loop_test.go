package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/compaction"
	"github.com/LunaY77/ello/server/pkg/agent/provider"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

type fnTool struct {
	name     string
	readOnly bool
	schema   json.RawMessage
	fn       func(context.Context, json.RawMessage) (tool.Result, error)
}

func (f *fnTool) Name() string        { return f.name }
func (f *fnTool) Description() string { return f.name }
func (f *fnTool) Schema() json.RawMessage {
	if len(f.schema) > 0 {
		return f.schema
	}
	return json.RawMessage(`{"type":"object","properties":{}}`)
}
func (f *fnTool) ReadOnly() bool         { return f.readOnly }
func (f *fnTool) ConcurrentSafe() bool   { return f.readOnly }
func (f *fnTool) Timeout() time.Duration { return 0 }
func (f *fnTool) Execute(ctx context.Context, raw json.RawMessage) (tool.Result, error) {
	return f.fn(ctx, raw)
}

func assertNoSystemReminderInHistory(t *testing.T, history []agent.Message) {
	t.Helper()
	for i, msg := range history {
		if strings.Contains(msg.Text(), "<system-reminder>") {
			t.Fatalf("unexpected <system-reminder> injected at history[%d] (role=%s): %q", i, msg.Role, msg.Text())
		}
	}
}

func TestEngineReActToolUseApprovalAndEvents(t *testing.T) {
	t.Parallel()
	sp := provider.NewScriptedProvider(
		provider.ScriptTurn{Deltas: []agent.StreamDelta{
			{ThinkingDelta: "need to inspect"},
			{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: "call_1", Name: "inspect", ArgumentsDelta: `{}`}},
			{Usage: &agent.Usage{InputTokens: 20, OutputTokens: 10}, StopReason: agent.StopReasonToolUse, Done: true},
		}},
		provider.ScriptTurn{Deltas: []agent.StreamDelta{
			{TextDelta: "All set."},
			{Usage: &agent.Usage{InputTokens: 35, OutputTokens: 8}, StopReason: agent.StopReasonEndTurn, Done: true},
		}},
	)
	reg, _ := tool.NewRegistry(&fnTool{
		name:     "inspect",
		readOnly: true,
		fn: func(_ context.Context, _ json.RawMessage) (tool.Result, error) {
			return tool.Result{Content: "status=green"}, nil
		},
	})

	approvalSeen := false
	engine, err := NewEngine(Config{
		Provider: sp,
		Model:    "scripted",
		Tools:    reg,
		Approval: agent.ApprovalHookFunc(func(_ context.Context, _ agent.ApprovalRequest) (agent.ApprovalDecision, error) {
			approvalSeen = true
			return agent.ApprovalDecision{Action: agent.ApprovalAllow}, nil
		}),
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	var events []EventKind
	state := NewRunState("run_test", []agent.Message{agent.NewSystemMessage("sys")}, nil, 10, 0, EventSinkFunc(func(ev Event) {
		events = append(events, ev.Kind)
	}))
	res, err := engine.Run(context.Background(), state, "check status")
	if err != nil {
		t.Fatalf("Engine.Run failed: %v", err)
	}
	if !approvalSeen {
		t.Fatal("expected ApprovalHook to be invoked")
	}
	if res.Text != "All set." || res.Turns != 2 || res.Usage.ToolCalls != 1 || res.Usage.Requests != 2 {
		t.Fatalf("unexpected run result: %+v", res)
	}
	if len(events) == 0 || events[len(events)-1] != EventRunCompleted {
		t.Fatalf("expected EventRunCompleted at tail, got %v", events)
	}
	assertNoSystemReminderInHistory(t, state.History)
}

func TestEngineConsecutiveDifferentFailuresNotKilledAndZeroReminders(t *testing.T) {
	t.Parallel()
	const failRounds = 10

	turns := make([]provider.ScriptTurn, 0, failRounds+1)
	for i := range failRounds {
		turns = append(turns, provider.ScriptTurn{Deltas: []agent.StreamDelta{
			{ToolCallDelta: &agent.ToolCallDelta{
				Index:          0,
				ID:             fmt.Sprintf("call_%d", i),
				Name:           "compile",
				ArgumentsDelta: fmt.Sprintf(`{"target":"./pkg/mod%d"}`, i),
			}},
			{StopReason: agent.StopReasonToolUse, Done: true},
		}})
	}
	turns = append(turns, provider.ScriptTurn{Deltas: []agent.StreamDelta{
		{TextDelta: "Fixed all compile errors."},
		{StopReason: agent.StopReasonEndTurn, Done: true},
	}})

	reg, err := tool.NewRegistry(&fnTool{
		name:   "compile",
		schema: json.RawMessage(`{"type":"object","properties":{"target":{"type":"string"}},"required":["target"]}`),
		fn: func(_ context.Context, raw json.RawMessage) (tool.Result, error) {
			return tool.Result{}, fmt.Errorf("build failed for %s", string(raw))
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	engine, err := NewEngine(Config{
		Provider: provider.NewScriptedProvider(turns...),
		Model:    "scripted",
		Tools:    reg,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	state := NewRunState("", nil, nil, 0, 0)
	res, err := engine.Run(context.Background(), state, "fix compilation errors")
	if err != nil {
		t.Fatalf("expected 10 consecutive different tool failures to complete without abort, got %v", err)
	}
	if res.Text != "Fixed all compile errors." || res.Turns != failRounds+1 {
		t.Fatalf("unexpected result: %+v", res)
	}
	assertNoSystemReminderInHistory(t, state.History)
	assertNoSystemReminderInHistory(t, res.Messages)
}

func TestEngineValidationRetriesAndPingPongNotKilled(t *testing.T) {
	t.Parallel()

	// 5 consecutive schema-validation failures with changing arguments,
	// followed by 6 alternating A<->B failing calls, then completion.
	turns := []provider.ScriptTurn{
		{Deltas: []agent.StreamDelta{
			{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: "r1", Name: "strict_edit", ArgumentsDelta: `{"bad":1}`}},
			{StopReason: agent.StopReasonToolUse, Done: true},
		}},
		{Deltas: []agent.StreamDelta{
			{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: "r2", Name: "strict_edit", ArgumentsDelta: `{"bad":2}`}},
			{StopReason: agent.StopReasonToolUse, Done: true},
		}},
		{Deltas: []agent.StreamDelta{
			{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: "r3", Name: "strict_edit", ArgumentsDelta: `{"bad":3}`}},
			{StopReason: agent.StopReasonToolUse, Done: true},
		}},
		{Deltas: []agent.StreamDelta{
			{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: "r4", Name: "strict_edit", ArgumentsDelta: `{"bad":4}`}},
			{StopReason: agent.StopReasonToolUse, Done: true},
		}},
		{Deltas: []agent.StreamDelta{
			{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: "r5", Name: "strict_edit", ArgumentsDelta: `{"bad":5}`}},
			{StopReason: agent.StopReasonToolUse, Done: true},
		}},
	}
	for i := range 8 {
		toolName := "check_a"
		if i%2 == 1 {
			toolName = "check_b"
		}
		turns = append(turns, provider.ScriptTurn{Deltas: []agent.StreamDelta{
			{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: fmt.Sprintf("p%d", i), Name: toolName, ArgumentsDelta: `{}`}},
			{StopReason: agent.StopReasonToolUse, Done: true},
		}})
	}
	turns = append(turns, provider.ScriptTurn{Deltas: []agent.StreamDelta{
		{TextDelta: "Done exploring."},
		{StopReason: agent.StopReasonEndTurn, Done: true},
	}})

	reg, err := tool.NewRegistry(
		&fnTool{
			name:   "strict_edit",
			schema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`),
			fn: func(_ context.Context, _ json.RawMessage) (tool.Result, error) {
				return tool.Result{Content: "edited"}, nil
			},
		},
		&fnTool{
			name: "check_a",
			fn: func(_ context.Context, _ json.RawMessage) (tool.Result, error) {
				return tool.Result{}, errors.New("a failed")
			},
		},
		&fnTool{
			name: "check_b",
			fn: func(_ context.Context, _ json.RawMessage) (tool.Result, error) {
				return tool.Result{}, errors.New("b failed")
			},
		},
	)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	engine, err := NewEngine(Config{
		Provider: provider.NewScriptedProvider(turns...),
		Model:    "scripted",
		Tools:    reg,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	state := NewRunState("", nil, nil, 0, 0)
	res, err := engine.Run(context.Background(), state, "debug interactively")
	if err != nil {
		t.Fatalf("expected validation retries and A<->B turns not to be killed, got %v", err)
	}
	if res.Text != "Done exploring." {
		t.Fatalf("unexpected text: %q", res.Text)
	}
	assertNoSystemReminderInHistory(t, state.History)
}

func TestEngineLoopGuardTripsOnIdenticalFailingCallsWithoutReminder(t *testing.T) {
	t.Parallel()
	const repeatStop = 6

	turns := make([]provider.ScriptTurn, repeatStop+2)
	for i := range turns {
		args := `{"a":1,"b":2}`
		if i%2 == 1 {
			args = `{"b": 2, "a": 1}`
		}
		turns[i] = provider.ScriptTurn{Deltas: []agent.StreamDelta{
			{ToolCallDelta: &agent.ToolCallDelta{
				Index:          0,
				ID:             fmt.Sprintf("c%d", i+1),
				Name:           "broken",
				ArgumentsDelta: args,
			}},
			{StopReason: agent.StopReasonToolUse, Done: true},
		}}
	}

	reg, err := tool.NewRegistry(&fnTool{
		name:   "broken",
		schema: json.RawMessage(`{"type":"object","properties":{"a":{"type":"integer"},"b":{"type":"integer"}}}`),
		fn: func(_ context.Context, _ json.RawMessage) (tool.Result, error) {
			return tool.Result{}, errors.New("permission denied")
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	engine, err := NewEngine(Config{
		Provider: provider.NewScriptedProvider(turns...),
		Model:    "scripted",
		Tools:    reg,
		Guard:    GuardConfig{MaxTurns: 20, RepeatStop: repeatStop},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	state := NewRunState("", nil, nil, 0, 0)
	_, err = engine.Run(context.Background(), state, "repeat failing call")
	if !agent.IsKind(err, agent.ErrKindLoopDetected) {
		t.Fatalf("expected ErrKindLoopDetected, got %v", err)
	}
	if state.Turns != repeatStop {
		t.Fatalf("expected abort at turn %d, got %d", repeatStop, state.Turns)
	}
	assertNoSystemReminderInHistory(t, state.History)
}

func TestEngineContextCancellationAndReactiveCompaction(t *testing.T) {
	t.Parallel()
	// 1. Immediate ctx.Done() cancellation.
	cancelProvider := provider.NewScriptedProvider(provider.ScriptTurn{WaitForCancel: true})
	engine, _ := NewEngine(Config{Provider: cancelProvider, Model: "scripted"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := engine.Run(ctx, nil, "cancel me")
	if !agent.IsKind(err, agent.ErrKindCancelled) {
		t.Fatalf("expected ErrKindCancelled, got %v", err)
	}

	// 2. Reactive compaction recovery on ContextOverflowError.
	sp := provider.NewScriptedProvider(
		provider.ScriptTurn{Err: agent.NewError(agent.ErrKindContextOverflow, "prompt is too long")},
		provider.ScriptTurn{Deltas: []agent.StreamDelta{{TextDelta: "## Goal\nCompacted summary", Done: true}}},
		provider.ScriptTurn{Deltas: []agent.StreamDelta{{TextDelta: "Recovered after compaction", Done: true}}},
	)
	policy := compaction.DefaultPolicy()
	policy.KeepRecentTokens = 5
	comp := compaction.NewCompactor(policy, 0, "", nil)
	engine2, _ := NewEngine(Config{
		Provider:  sp,
		Model:     "scripted",
		Compactor: comp,
	})
	history := []agent.Message{
		agent.NewUserMessage("earlier message 1"),
		agent.NewAssistantMessage("earlier reply 1"),
		agent.NewUserMessage("earlier message 2"),
		agent.NewAssistantMessage("earlier reply 2"),
	}
	state := NewRunState("", []agent.Message{agent.NewSystemMessage("sys")}, history, 5, 0)
	res, err := engine2.Run(context.Background(), state, "latest question")
	if err != nil {
		t.Fatalf("expected reactive compaction recovery, got %v", err)
	}
	if res.Text != "Recovered after compaction" {
		t.Fatalf("unexpected result text: %q", res.Text)
	}
}

func TestEngineCompactionStallTripsLoopDetected(t *testing.T) {
	t.Parallel()

	// Turn 1 triggers reactive compaction and invokes one tool;
	// Turn 2 triggers a second reactive compaction with only 1 tool round (< CompactionMinProgress=3).
	sp := provider.NewScriptedProvider(
		provider.ScriptTurn{Err: agent.NewError(agent.ErrKindContextOverflow, "overflow 1")},
		provider.ScriptTurn{Deltas: []agent.StreamDelta{{TextDelta: "## Summary 1", Done: true}}},
		provider.ScriptTurn{Deltas: []agent.StreamDelta{
			{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: "c1", Name: "noop", ArgumentsDelta: `{}`}},
			{StopReason: agent.StopReasonToolUse, Done: true},
		}},
		provider.ScriptTurn{Err: agent.NewError(agent.ErrKindContextOverflow, "overflow 2")},
		provider.ScriptTurn{Deltas: []agent.StreamDelta{{TextDelta: "## Summary 2", Done: true}}},
		provider.ScriptTurn{Deltas: []agent.StreamDelta{{TextDelta: "never reached", Done: true}}},
	)

	reg, err := tool.NewRegistry(&fnTool{
		name:     "noop",
		readOnly: true,
		fn: func(_ context.Context, _ json.RawMessage) (tool.Result, error) {
			return tool.Result{Content: "ok"}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	policy := compaction.DefaultPolicy()
	policy.KeepRecentTokens = 5
	comp := compaction.NewCompactor(policy, 0, "", nil)

	engine, err := NewEngine(Config{
		Provider:  sp,
		Model:     "scripted",
		Tools:     reg,
		Compactor: comp,
		Guard:     GuardConfig{MaxTurns: 10, CompactionMinProgress: 3},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	history := []agent.Message{
		agent.NewUserMessage("earlier message 1"),
		agent.NewAssistantMessage("earlier reply 1"),
		agent.NewUserMessage("earlier message 2"),
		agent.NewAssistantMessage("earlier reply 2"),
	}
	state := NewRunState("", []agent.Message{agent.NewSystemMessage("sys")}, history, 0, 0)
	_, err = engine.Run(context.Background(), state, "stall test")
	if !agent.IsKind(err, agent.ErrKindLoopDetected) {
		t.Fatalf("expected ErrKindLoopDetected on compaction stall, got %v", err)
	}
}

func TestEnginePhysicalBudgetsMaxTurnsAndMaxTokens(t *testing.T) {
	t.Parallel()

	t.Run("default MaxTurns allows long 60-turn session", func(t *testing.T) {
		t.Parallel()
		const toolTurns = 60
		turns := make([]provider.ScriptTurn, 0, toolTurns+1)
		for i := range toolTurns {
			turns = append(turns, provider.ScriptTurn{Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: fmt.Sprintf("t%d", i), Name: "ping", ArgumentsDelta: `{}`}},
				{StopReason: agent.StopReasonToolUse, Done: true},
			}})
		}
		turns = append(turns, provider.ScriptTurn{Deltas: []agent.StreamDelta{
			{TextDelta: "completed 60 turns"},
			{StopReason: agent.StopReasonEndTurn, Done: true},
		}})
		reg, _ := tool.NewRegistry(&fnTool{
			name:     "ping",
			readOnly: true,
			fn: func(_ context.Context, _ json.RawMessage) (tool.Result, error) {
				return tool.Result{Content: "pong"}, nil
			},
		})
		engine, err := NewEngine(Config{
			Provider: provider.NewScriptedProvider(turns...),
			Model:    "scripted",
			Tools:    reg,
		})
		if err != nil {
			t.Fatalf("NewEngine: %v", err)
		}
		res, err := engine.Run(context.Background(), nil, "run long task")
		if err != nil {
			t.Fatalf("expected 60-turn run to succeed under default 200-turn limit, got %v", err)
		}
		if res.Turns != toolTurns+1 || res.Text != "completed 60 turns" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("configured MaxTurns override aborts with RunLimit", func(t *testing.T) {
		t.Parallel()
		turns := make([]provider.ScriptTurn, 5)
		for i := range turns {
			turns[i] = provider.ScriptTurn{Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: fmt.Sprintf("m%d", i), Name: "ping", ArgumentsDelta: `{}`}},
				{StopReason: agent.StopReasonToolUse, Done: true},
			}}
		}
		reg, _ := tool.NewRegistry(&fnTool{
			name:     "ping",
			readOnly: true,
			fn: func(_ context.Context, _ json.RawMessage) (tool.Result, error) {
				return tool.Result{Content: "pong"}, nil
			},
		})
		engine, _ := NewEngine(Config{
			Provider: provider.NewScriptedProvider(turns...),
			Model:    "scripted",
			Tools:    reg,
			Guard:    GuardConfig{MaxTurns: 3},
		})
		_, err := engine.Run(context.Background(), nil, "exceed turns")
		if !agent.IsKind(err, agent.ErrKindRunLimit) {
			t.Fatalf("expected ErrKindRunLimit, got %v", err)
		}
	})

	t.Run("MaxTokens budget aborts with RunLimit", func(t *testing.T) {
		t.Parallel()
		sp := provider.NewScriptedProvider(
			provider.ScriptTurn{Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: "tk1", Name: "ping", ArgumentsDelta: `{}`}},
				{Usage: &agent.Usage{InputTokens: 600, OutputTokens: 500}, StopReason: agent.StopReasonToolUse, Done: true},
			}},
			provider.ScriptTurn{Deltas: []agent.StreamDelta{
				{TextDelta: "should not reach"},
				{StopReason: agent.StopReasonEndTurn, Done: true},
			}},
		)
		reg, _ := tool.NewRegistry(&fnTool{
			name:     "ping",
			readOnly: true,
			fn: func(_ context.Context, _ json.RawMessage) (tool.Result, error) {
				return tool.Result{Content: "pong"}, nil
			},
		})
		engine, _ := NewEngine(Config{
			Provider: sp,
			Model:    "scripted",
			Tools:    reg,
			Guard:    GuardConfig{MaxTokens: 1000},
		})
		_, err := engine.Run(context.Background(), nil, "exceed token budget")
		if !agent.IsKind(err, agent.ErrKindRunLimit) {
			t.Fatalf("expected ErrKindRunLimit on token budget exhaustion, got %v", err)
		}
	})
}

func TestEnginePhysicalTimeoutSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sp := provider.NewScriptedProvider(provider.ScriptTurn{WaitForCancel: true})
		engine, err := NewEngine(Config{
			Provider: sp,
			Model:    "scripted",
			Guard:    GuardConfig{Timeout: 5 * time.Second},
		})
		if err != nil {
			t.Fatalf("NewEngine: %v", err)
		}

		errCh := make(chan error, 1)
		go func() {
			_, runErr := engine.Run(context.Background(), nil, "hang")
			errCh <- runErr
		}()

		time.Sleep(5 * time.Second)
		synctest.Wait()

		runErr := <-errCh
		if !agent.IsKind(runErr, agent.ErrKindRunLimit) {
			t.Fatalf("expected ErrKindRunLimit on Guard.Timeout, got %v", runErr)
		}
		if !errors.Is(runErr, context.DeadlineExceeded) {
			t.Fatalf("expected wrapped context.DeadlineExceeded, got %v", runErr)
		}
	})
}

func TestEngineProtocolRecoveryPreserved(t *testing.T) {
	t.Parallel()

	t.Run("truncated tool call JSON is discarded and retried", func(t *testing.T) {
		t.Parallel()
		sp := provider.NewScriptedProvider(
			provider.ScriptTurn{Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: "bad_1", Name: "write", ArgumentsDelta: `{"path":"a.go","content":"unterminated`}},
				{StopReason: agent.StopReasonMaxOutputTokens, Done: true},
			}},
			provider.ScriptTurn{Deltas: []agent.StreamDelta{
				{TextDelta: "Recovered cleanly."},
				{StopReason: agent.StopReasonEndTurn, Done: true},
			}},
		)
		engine, _ := NewEngine(Config{Provider: sp, Model: "scripted"})
		state := NewRunState("", nil, nil, 5, 0)
		res, err := engine.Run(context.Background(), state, "write file")
		if err != nil {
			t.Fatalf("expected truncated tool call recovery, got %v", err)
		}
		if res.Text != "Recovered cleanly." {
			t.Fatalf("unexpected text: %q", res.Text)
		}
		for _, msg := range state.History {
			if len(msg.ToolCalls) > 0 {
				t.Fatalf("truncated tool call should have been discarded from history: %+v", msg)
			}
		}
	})

	t.Run("empty reasoning turn retries once", func(t *testing.T) {
		t.Parallel()
		sp := provider.NewScriptedProvider(
			provider.ScriptTurn{Deltas: []agent.StreamDelta{
				{ThinkingDelta: "thinking without output"},
				{StopReason: agent.StopReasonEndTurn, Done: true},
			}},
			provider.ScriptTurn{Deltas: []agent.StreamDelta{
				{TextDelta: "Final answer."},
				{StopReason: agent.StopReasonEndTurn, Done: true},
			}},
		)
		engine, _ := NewEngine(Config{Provider: sp, Model: "scripted"})
		res, err := engine.Run(context.Background(), nil, "answer me")
		if err != nil {
			t.Fatalf("expected empty reasoning recovery, got %v", err)
		}
		if res.Text != "Final answer." {
			t.Fatalf("unexpected text: %q", res.Text)
		}
	})
}

func TestRunStateEmitParallelReadOnlyToolsNoRace(t *testing.T) {
	t.Parallel()
	const parallelCount = 64

	reg, err := tool.NewRegistry(&fnTool{
		name:     "fast_read",
		readOnly: true,
		fn: func(_ context.Context, raw json.RawMessage) (tool.Result, error) {
			return tool.Result{Content: string(raw)}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	deltas := make([]agent.StreamDelta, 0, parallelCount+1)
	for i := range parallelCount {
		deltas = append(deltas, agent.StreamDelta{
			ToolCallDelta: &agent.ToolCallDelta{
				Index:          i,
				ID:             fmt.Sprintf("call_%d", i),
				Name:           "fast_read",
				ArgumentsDelta: `{}`,
			},
		})
	}
	deltas = append(deltas, agent.StreamDelta{StopReason: agent.StopReasonToolUse, Done: true})

	sp := provider.NewScriptedProvider(
		provider.ScriptTurn{Deltas: deltas},
		provider.ScriptTurn{Deltas: []agent.StreamDelta{{TextDelta: "all done", StopReason: agent.StopReasonEndTurn, Done: true}}},
	)

	// Intentionally unsynchronized slice sink to verify RunState.Emit serializes
	// sequence assignment and sink delivery without data races under -race.
	var recorded []Event
	sink := EventSinkFunc(func(ev Event) {
		recorded = append(recorded, ev)
	})

	engine, err := NewEngine(Config{
		Provider: sp,
		Model:    "scripted",
		Tools:    reg,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	state := NewRunState("", nil, nil, 5, 0, sink)

	res, err := engine.Run(context.Background(), state, "run 64 reads")
	if err != nil {
		t.Fatalf("Engine.Run failed: %v", err)
	}
	if res.Text != "all done" {
		t.Fatalf("unexpected result: %q", res.Text)
	}
	if len(recorded) < parallelCount*2 {
		t.Fatalf("expected at least %d events, got %d", parallelCount*2, len(recorded))
	}
	for i, ev := range recorded {
		wantSeq := int64(i + 1)
		if ev.Sequence != wantSeq {
			t.Fatalf("event[%d] sequence=%d, want %d (duplicate or lost increment)", i, ev.Sequence, wantSeq)
		}
	}
}
