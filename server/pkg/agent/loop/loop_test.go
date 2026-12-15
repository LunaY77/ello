package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/compaction"
	"github.com/LunaY77/ello/server/pkg/agent/provider"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

type fnTool struct {
	name     string
	readOnly bool
	fn       func(context.Context, json.RawMessage) (tool.Result, error)
}

func (f *fnTool) Name() string            { return f.name }
func (f *fnTool) Description() string     { return f.name }
func (f *fnTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object","properties":{}}`) }
func (f *fnTool) ReadOnly() bool          { return f.readOnly }
func (f *fnTool) ConcurrentSafe() bool    { return f.readOnly }
func (f *fnTool) Timeout() time.Duration  { return 0 }
func (f *fnTool) Execute(ctx context.Context, raw json.RawMessage) (tool.Result, error) {
	return f.fn(ctx, raw)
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
}

func TestEngineLoopGuardTripsOnIdenticalCalls(t *testing.T) {
	t.Parallel()
	turns := make([]provider.ScriptTurn, 6)
	for i := range turns {
		turns[i] = provider.ScriptTurn{Deltas: []agent.StreamDelta{
			{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: "c" + string(rune('1'+i)), Name: "noop", ArgumentsDelta: `{"x":1}`}},
			{StopReason: agent.StopReasonToolUse, Done: true},
		}}
	}
	reg, _ := tool.NewRegistry(&fnTool{
		name:     "noop",
		readOnly: true,
		fn: func(_ context.Context, _ json.RawMessage) (tool.Result, error) {
			return tool.Result{Content: "same"}, nil
		},
	})
	engine, _ := NewEngine(Config{
		Provider: provider.NewScriptedProvider(turns...),
		Model:    "scripted",
		Tools:    reg,
		Guard:    GuardConfig{MaxTurns: 10, RepeatWarn: 2, RepeatStop: 3},
	})
	var nudged bool
	state := NewRunState("", nil, nil, 10, 0, EventSinkFunc(func(ev Event) {
		if ev.Kind == EventLoopNudge {
			nudged = true
		}
	}))
	_, err := engine.Run(context.Background(), state, "repeat")
	if !agent.IsKind(err, agent.ErrKindLoopDetected) {
		t.Fatalf("expected ErrKindLoopDetected, got %v", err)
	}
	if !nudged {
		t.Fatal("expected L1 nudge event before L2 trip")
	}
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
