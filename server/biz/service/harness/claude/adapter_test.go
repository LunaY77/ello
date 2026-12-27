package claude

import (
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
)

func TestClaudeFrozenSystemPromptAndRideAlongContextDelta(t *testing.T) {
	t.Parallel()

	adapter := NewAdapter(Options{Binary: "claude"})
	cwd := t.TempDir()
	frozenPrompt := "FROZEN-CLAUDE-HOST-PROMPT"

	// Turn 1 (no HarnessRef): --append-system-prompt carries ONLY frozenPrompt;
	// FirstRunPrompt and ContextDeltaMarkdown ride along in the initial user frame.
	reqTurn1 := core.RunRequest{
		SystemPrompt:         frozenPrompt,
		FirstRunPrompt:       "## First Run\nGreet concisely.",
		ContextDeltaMarkdown: "[Ello recent active chats (last 48h)]\n<<<\n- Peer (1h ago): summary\n>>>",
		HandoffMarkdown:      "## Handoff\nInitial context",
		Inputs:               []scheduler.RunInputItem{{Text: "Turn 1 user prompt"}},
		Boundary:             core.ExecutionBoundary{CWD: cwd},
	}
	argv1 := adapter.BuildArgv(reqTurn1)
	joined1 := strings.Join(argv1, "\n")
	if !strings.Contains(joined1, "--append-system-prompt="+frozenPrompt) {
		t.Fatalf("Turn 1 argv missing frozen --append-system-prompt: %v", argv1)
	}
	if strings.Contains(joined1, "First Run") || strings.Contains(joined1, "active chats") {
		t.Fatalf("Turn 1 --append-system-prompt must exclude FirstRunPrompt and ContextDeltaMarkdown: %v", argv1)
	}
	frame1 := formatClaudeInitialTurnText(reqTurn1, nil)
	for _, want := range []string{"<ello_first_run>", "## First Run", "active chats", "## Handoff", "Turn 1 user prompt"} {
		if !strings.Contains(frame1, want) {
			t.Fatalf("Turn 1 user frame missing %q:\n%s", want, frame1)
		}
	}

	// Turn 2 (--resume): --append-system-prompt stays byte-for-byte identical to Turn 1,
	// FirstRunPrompt is suppressed on resume even if passed, and ContextDeltaMarkdown rides along.
	resumeRef := "claude_sess_123"
	reqTurn2 := core.RunRequest{
		HarnessRef:           &resumeRef,
		SystemPrompt:         frozenPrompt,
		FirstRunPrompt:       "## First Run\nShould never be sent on resume.",
		ContextDeltaMarkdown: "[Ello soul update]\n<<<\nUpdated soul\n>>>\n\n[Ello memory update]\n<<<\nAdded:\n- fact\n>>>",
		HandoffMarkdown:      "[Side-chat merged] Conclusion",
		Inputs:               []scheduler.RunInputItem{{Text: "Turn 2 user prompt"}},
		Boundary:             core.ExecutionBoundary{CWD: cwd},
	}
	argv2 := adapter.BuildArgv(reqTurn2)
	var sysFlag1, sysFlag2 string
	for _, tok := range argv1 {
		if strings.HasPrefix(tok, "--append-system-prompt=") {
			sysFlag1 = tok
		}
	}
	for _, tok := range argv2 {
		if strings.HasPrefix(tok, "--append-system-prompt=") {
			sysFlag2 = tok
		}
	}
	if sysFlag1 == "" || sysFlag1 != sysFlag2 {
		t.Fatalf("--append-system-prompt drifted across resume:\nturn1=%q\nturn2=%q", sysFlag1, sysFlag2)
	}
	frame2 := formatClaudeInitialTurnText(reqTurn2, nil)
	if strings.Contains(frame2, "First Run") || strings.Contains(frame2, "<ello_first_run>") {
		t.Fatalf("resumed turn frame must omit FirstRunPrompt:\n%s", frame2)
	}
	for _, want := range []string{"[Ello soul update]", "[Ello memory update]", "[Side-chat merged] Conclusion", "Turn 2 user prompt"} {
		if !strings.Contains(frame2, want) {
			t.Fatalf("Turn 2 user frame missing %q:\n%s", want, frame2)
		}
	}
}
