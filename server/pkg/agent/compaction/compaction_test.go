package compaction

import (
	"context"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/pkg/agent"
)

func TestOfflineTiktokenEstimation(t *testing.T) {
	t.Parallel()
	n := EstimateText("Hello world, this is a deterministic offline tiktoken test.")
	if n <= 0 {
		t.Fatalf("expected positive token count, got %d", n)
	}
	imgMsg := agent.Message{
		Role: agent.RoleTool,
		Parts: []agent.ContentPart{
			{Type: agent.PartTypeImage, MediaType: "image/png", Data: []byte("fake")},
		},
	}
	if got := EstimateMessages([]agent.Message{imgMsg}, nil, 1.0); got != ImageTokens {
		t.Fatalf("expected fixed image token count %d, got %d", ImageTokens, got)
	}
	encMsg := agent.Message{Role: agent.RoleAssistant, EncryptedReason: "ciphertext"}
	if got := EstimateMessages([]agent.Message{encMsg}, nil, 1.0); got != EncryptedReasoningTokens {
		t.Fatalf("expected fixed encrypted reasoning tokens %d, got %d", EncryptedReasoningTokens, got)
	}
}

func TestDeterministicPruningPreservesHeaderHeadTail(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("A", 500) + strings.Repeat("M", 2500) + strings.Repeat("Z", 1500)
	msg := agent.NewToolMessage("call_1", "read", big, agent.OutcomeSuccess, map[string]any{"path": "foo.go"})
	if !Prunable(msg) {
		t.Fatal("expected big tool message to be prunable")
	}
	p1 := PruneMessage(msg)
	p2 := PruneMessage(msg)
	if p1.Content != p2.Content {
		t.Fatal("pruning must be byte-stable across calls")
	}
	if !strings.Contains(p1.Content, "[Pruned tool output: outcome=success") || !strings.Contains(p1.Content, "path=foo.go") {
		t.Fatalf("missing structured header: %s", p1.Content[:120])
	}
	if !strings.HasSuffix(p1.Content, strings.Repeat("Z", PruneTailChars)) {
		t.Fatal("pruned output must preserve tail chars")
	}
}

func TestCompactorMapReduceAndLedgerRendering(t *testing.T) {
	t.Parallel()
	ledger := NewWorkingLedger([]string{"a.go"}, []string{"b.go"})
	ledger.UpdatePlan([]PlanStep{{Title: "Implement pkg/agent", Status: PlanInProgress}})
	exitCode := 1
	ledger.RecordToolResults(
		[]agent.ToolCall{{ID: "c1", Name: "bash", Arguments: `{"command":"go test ./..."}`}},
		[]agent.Message{agent.NewToolMessage("c1", "bash", "FAIL pkg/agent", agent.OutcomeFailed, map[string]any{"exit_code": exitCode})},
		"",
	)

	history := []agent.Message{
		agent.NewUserMessage("Turn 1 request with lots of detail " + strings.Repeat("alpha ", 80)),
		agent.NewAssistantMessage("Turn 1 answer", agent.ToolCall{ID: "t1", Name: "read", Arguments: `{"file_path":"a.go"}`}),
		agent.NewToolMessage("t1", "read", strings.Repeat("content ", 80), agent.OutcomeSuccess, nil),
		agent.NewUserMessage("Turn 2 request " + strings.Repeat("beta ", 80)),
		agent.NewAssistantMessage("Turn 2 answer"),
		agent.NewUserMessage("Turn 3 recent question"),
		agent.NewAssistantMessage("Turn 3 recent answer"),
	}

	// Verify ChooseCut never splits between t1 call (idx 1) and t1 tool result (idx 2).
	if IsCutPoint(history, 2) {
		t.Fatal("index 2 splits pending tool call from its tool result and must not be a cut point")
	}

	policy := DefaultPolicy()
	policy.KeepRecentTokens = 20
	comp := NewCompactor(policy, 100, "", ledger)

	calls := 0
	summarize := func(_ context.Context, _ []agent.Message) (agent.Message, error) {
		calls++
		if calls == 1 {
			return agent.Message{}, agent.NewError(agent.ErrKindContextOverflow, "prompt is too long")
		}
		if calls == 2 {
			return agent.Message{Role: agent.RoleAssistant, Content: "## Intermediate\nFirst half summary", Usage: &agent.Usage{InputTokens: 30, OutputTokens: 10}}, nil
		}
		return agent.Message{Role: agent.RoleAssistant, Content: "## Goal\nFinal compacted summary", Usage: &agent.Usage{InputTokens: 40, OutputTokens: 15}}, nil
	}

	res, err := comp.Compact(context.Background(), TriggerManual, []agent.Message{agent.NewSystemMessage("sys")}, history, nil, summarize, "focus on tests")
	if err != nil {
		t.Fatalf("Compact failed: %v", err)
	}
	if calls != 3 {
		t.Fatalf("expected 3 summarize calls (initial overflow + map + reduce), got %d", calls)
	}
	if res.Checkpoint == nil || !strings.Contains(res.Checkpoint.Render(), "Final compacted summary") {
		t.Fatalf("unexpected checkpoint: %+v", res.Checkpoint)
	}
	if !strings.Contains(res.Checkpoint.Render(), "Implement pkg/agent") || !strings.Contains(res.Checkpoint.Render(), "go test ./...") {
		t.Fatalf("expected WorkingLedger plan and failure in checkpoint render:\n%s", res.Checkpoint.Render())
	}
	view := comp.BuildView([]agent.Message{agent.NewSystemMessage("sys")}, history)
	if len(view) >= len(history)+1 {
		t.Fatalf("expected compacted view to be shorter than full history: got %d", len(view))
	}
}
