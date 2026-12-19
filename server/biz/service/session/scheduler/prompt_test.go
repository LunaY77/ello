package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	sessionjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	sessionprompt "github.com/LunaY77/ello/server/biz/service/session/prompt"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

type promptCaptureRunner struct {
	mu       sync.Mutex
	requests []RunExecRequest
}

func (r *promptCaptureRunner) Capabilities(_ sse.HarnessID) RunnerCapabilities {
	return RunnerCapabilities{}
}

func (r *promptCaptureRunner) StartRun(_ context.Context, req RunExecRequest) (RunHandle, error) {
	r.mu.Lock()
	r.requests = append(r.requests, req)
	r.mu.Unlock()
	return &promptCaptureHandle{runID: req.RunID}, nil
}

func (r *promptCaptureRunner) captured() []RunExecRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]RunExecRequest, len(r.requests))
	copy(out, r.requests)
	return out
}

type promptCaptureHandle struct {
	runID string
}

func (h *promptCaptureHandle) RunID() string { return h.runID }
func (h *promptCaptureHandle) PID() int      { return 0 }
func (h *promptCaptureHandle) Steer(_ context.Context, _ RunInputItem) (bool, error) {
	return false, nil
}
func (h *promptCaptureHandle) Cancel(_ context.Context) error    { return nil }
func (h *promptCaptureHandle) ForceKill(_ context.Context) error { return nil }
func (h *promptCaptureHandle) Wait(_ context.Context) (RunOutcome, error) {
	return RunOutcome{
		Status:        RunStatusCompleted,
		AssistantText: "Acknowledged.",
	}, nil
}

func TestRunSchedulerAssemblesPromptAndStopsFirstRunAfterTurnOne(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	pair, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "ello.sqlite")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()

	store, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(tmp, "sessions")})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	jCoord := sessionjournal.NewCoordinator(pair, store)

	botID := "bot_01PROMPT"
	homeSessID := "sess_01HOME"
	projSessID := "sess_01PROJ"
	botDir := filepath.Join(tmp, "bots", botID)
	if err := os.MkdirAll(filepath.Join(botDir, "workspace"), 0o700); err != nil {
		t.Fatalf("mkdir bot dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "RULES.md"), []byte("- Verify every output.\n"), 0o600); err != nil {
		t.Fatalf("write RULES.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(botDir, "SOUL.md"), []byte("# Prompt Verify Bot\n\nExpert reviewer.\n"), 0o600); err != nil {
		t.Fatalf("write SOUL.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(botDir, "MEMORY.md"), []byte("- 2026-12-19 Prefers short answers.\n"), 0o600); err != nil {
		t.Fatalf("write MEMORY.md: %v", err)
	}

	now := pair.NowISO()
	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:                    botID,
			Name:                  "Prompt Verify Bot",
			NameKey:               "prompt verify bot",
			Role:                  "Verification specialist",
			DefaultHarnessID:      string(sse.HarnessAgy),
			DefaultPermissionMode: "smart_auto",
			ToolsConfigJSON:       `{"web":true,"browser":false,"terminal":true,"computer_use":false}`,
			CreatedAt:             now,
			UpdatedAt:             now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Session.WithContext(ctx).Create(&model.Session{
			ID:          homeSessID,
			SessionKind: "home",
			BotID:       botID,
			HarnessID:   string(sse.HarnessAgy),
			Title:       "Prompt Verify Bot",
			CreatedAt:   now,
			UpdatedAt:   now,
		}); err != nil {
			return nil, err
		}
		return nil, tx.Session.WithContext(ctx).Create(&model.Session{
			ID:          projSessID,
			SessionKind: "project",
			BotID:       botID,
			HarnessID:   string(sse.HarnessClaude),
			Title:       "Project Chat",
			CreatedAt:   now,
			UpdatedAt:   now,
		})
	}); err != nil {
		t.Fatalf("seed db: %v", err)
	}

	runner := &promptCaptureRunner{}
	sched := NewRunScheduler(RunSchedulerOptions{
		DB:              pair,
		Journal:         jCoord,
		Runner:          runner,
		Bus:             sse.NewEventBus(sse.BusOptions{}),
		PromptAssembler: sessionprompt.NewAssembler(sessionprompt.Options{ElloHome: tmp}),
	})

	// Turn 1 on Home session: MUST include First Run, SOUL.md, MEMORY.md, RULES.md, and unbound workspace.
	if _, err := sched.SubmitMessage(ctx, homeSessID, RunInputItem{InputID: "in_1", Text: "Who are you?"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("SubmitMessage turn 1: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, homeSessID); err != nil {
		t.Fatalf("WaitActiveRun turn 1: %v", err)
	}

	// Turn 2 on Home session: First Run MUST automatically stop!
	if _, err := sched.SubmitMessage(ctx, homeSessID, RunInputItem{InputID: "in_2", Text: "Second turn"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("SubmitMessage turn 2: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, homeSessID); err != nil {
		t.Fatalf("WaitActiveRun turn 2: %v", err)
	}

	// Turn 1 on Project session: MUST NOT include First Run.
	if _, err := sched.SubmitMessage(ctx, projSessID, RunInputItem{InputID: "in_3", Text: "Project turn"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("SubmitMessage project turn: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, projSessID); err != nil {
		t.Fatalf("WaitActiveRun project turn: %v", err)
	}

	reqs := runner.captured()
	if len(reqs) != 3 {
		t.Fatalf("captured %d requests, want 3", len(reqs))
	}

	// Assert Turn 1 (Home): persistent 6 layers in SystemPrompt, First Run decoupled into FirstRunPrompt.
	t1 := reqs[0]
	for _, want := range []string{
		"You are Prompt Verify Bot, a persistent bot running inside Ello",
		"## Runtime Context",
		"## Tools",
		"## Global Rules",
		"- Verify every output.",
		"## SOUL.md",
		"Expert reviewer.",
		"## MEMORY.md",
		"Prefers short answers.",
		"## Rules",
		"NOT bound to any repository worktree",
	} {
		if !strings.Contains(t1.SystemPrompt, want) {
			t.Fatalf("turn 1 SystemPrompt missing %q", want)
		}
	}
	if strings.Contains(t1.SystemPrompt, "## First Run") {
		t.Fatalf("turn 1 persistent SystemPrompt must NOT contain ## First Run")
	}
	if !strings.Contains(t1.FirstRunPrompt, "## First Run") {
		t.Fatalf("turn 1 Home session FirstRunPrompt missing ## First Run")
	}
	wantBotWS := filepath.Join(tmp, "bots", botID, "workspace")
	if t1.CWD != wantBotWS {
		t.Fatalf("unbound home session CWD = %q, want %q", t1.CWD, wantBotWS)
	}

	// Assert Turn 2 (Home) stopped injecting First Run.
	t2 := reqs[1]
	if strings.Contains(t2.SystemPrompt, "## First Run") || t2.FirstRunPrompt != "" {
		t.Fatalf("turn 2 Home session must NOT include First Run, got FirstRunPrompt=%q", t2.FirstRunPrompt)
	}
	if !strings.Contains(t2.SystemPrompt, "## SOUL.md") || !strings.Contains(t2.SystemPrompt, "## MEMORY.md") {
		t.Fatalf("turn 2 Home session still needs core host prompt sections")
	}

	// Assert Project session Turn 1 never injects First Run.
	t3 := reqs[2]
	if strings.Contains(t3.SystemPrompt, "## First Run") || t3.FirstRunPrompt != "" {
		t.Fatalf("project session must never include First Run, got FirstRunPrompt=%q", t3.FirstRunPrompt)
	}
}

func TestEnsureUnboundBotWorkspaceRejectsUnsafeSegments(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	for _, bad := range []string{"", ".", "..", "../escape", "CON", "bot/sub", "bot::$DATA"} {
		if got := ensureUnboundBotWorkspace(home, bad); got != "" {
			t.Fatalf("ensureUnboundBotWorkspace(%q) = %q, want empty", bad, got)
		}
	}
	got := ensureUnboundBotWorkspace(home, "bot_01SAFE")
	want := filepath.Join(home, "bots", "bot_01SAFE", "workspace")
	if got != want {
		t.Fatalf("ensureUnboundBotWorkspace valid = %q, want %q", got, want)
	}
}
