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

func TestRunSchedulerBtwBranchHandoffBoundaryAndParentSource(t *testing.T) {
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

	botID := "bot_01BTW_SCHED"
	parentSessID := "sess_01PARENT_MAIN"
	btwSessID := "sess_01BTW_CHILD"
	now := pair.NowISO()
	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:                    botID,
			Name:                  "Branch Bot",
			NameKey:               "branch bot",
			DefaultHarnessID:      string(sse.HarnessAgy),
			DefaultPermissionMode: "accept_edits",
			CreatedAt:             now,
			UpdatedAt:             now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Session.WithContext(ctx).Create(&model.Session{
			ID:          parentSessID,
			SessionKind: "project",
			BotID:       botID,
			HarnessID:   string(sse.HarnessAgy),
			Title:       "Main Thread",
			CreatedAt:   now,
			UpdatedAt:   now,
		}); err != nil {
			return nil, err
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed bot and parent session: %v", err)
	}

	if _, err := jCoord.InitSession(ctx, parentSessID, tmp, "Branch Bot", "default", nil, nil); err != nil {
		t.Fatalf("InitSession parent: %v", err)
	}

	// Seed 10 dialogue turns in parent (>6) so we verify btw preserves full recent
	// parent history rather than truncating at the 6-turn general handoff cap.
	var lastParentNode *model.SessionNode
	for i := 1; i <= 5; i++ {
		if _, err := jCoord.AppendItem(ctx, sessionjournal.AppendItemParams{
			SessionID: parentSessID,
			Role:      "user",
			Content:   "Parent question #" + string(rune('0'+i)),
		}); err != nil {
			t.Fatalf("append parent user %d: %v", i, err)
		}
		lastParentNode, err = jCoord.AppendItem(ctx, sessionjournal.AppendItemParams{
			SessionID: parentSessID,
			Role:      "assistant",
			Content:   "Parent answer #" + string(rune('0'+i)) + " detailing backoff strategy",
		})
		if err != nil {
			t.Fatalf("append parent assistant %d: %v", i, err)
		}
	}

	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Session.WithContext(ctx).Create(&model.Session{
			ID:                  btwSessID,
			SessionKind:         "btw",
			BotID:               botID,
			HarnessID:           string(sse.HarnessAgy),
			ForkedFromSessionID: &parentSessID,
			ForkedAtNodeID:      &lastParentNode.NodeID,
			Ephemeral:           1,
			Title:               "btw: backoff question",
			CreatedAt:           now,
			UpdatedAt:           now,
		})
	}); err != nil {
		t.Fatalf("seed btw session: %v", err)
	}

	if _, _, err := jCoord.ForkJournal(ctx, parentSessID, btwSessID, &lastParentNode.NodeID, tmp, "Branch Bot", "default"); err != nil {
		t.Fatalf("ForkJournal btw: %v", err)
	}
	if _, err := jCoord.AppendNotice(
		ctx,
		btwSessID,
		sessionjournal.BtwBranchBoundaryNoticeCode,
		sessionjournal.FormatBtwBranchBoundary(parentSessID, lastParentNode.Seq, "Parent answer #5 detailing backoff strategy"),
		map[string]any{"source_session_id": parentSessID},
		nil,
	); err != nil {
		t.Fatalf("append boundary notice: %v", err)
	}

	runner := &promptCaptureRunner{}
	sched := NewRunScheduler(RunSchedulerOptions{
		DB:              pair,
		Journal:         jCoord,
		Runner:          runner,
		Bus:             sse.NewEventBus(sse.BusOptions{}),
		PromptAssembler: sessionprompt.NewAssembler(sessionprompt.Options{ElloHome: tmp}),
	})

	if _, err := sched.SubmitMessage(ctx, btwSessID, RunInputItem{
		InputID: "in_btw_1",
		Text:    "Quick question: why exponential backoff?",
	}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("SubmitMessage btw: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, btwSessID); err != nil {
		t.Fatalf("WaitActiveRun btw: %v", err)
	}

	reqs := runner.captured()
	if len(reqs) != 1 {
		t.Fatalf("captured %d requests, want 1", len(reqs))
	}
	req := reqs[0]

	// SystemPrompt must enforce /btw read-only semantics and include parent origin.
	for _, want := range []string{
		"## Side Chat (/btw)",
		parentSessID,
		lastParentNode.NodeID,
		"Parent answer #5 detailing backoff strategy",
		"read-only",
	} {
		if !strings.Contains(req.SystemPrompt, want) {
			t.Fatalf("btw SystemPrompt missing %q:\n%s", want, req.SystemPrompt)
		}
	}

	// HandoffMarkdown must reference the true parent session ID (never btw's own ID),
	// keep turn #1 (proving >6 turns are retained), and end with the explicit Branch Boundary.
	if strings.Contains(req.HandoffMarkdown, "ello://sessions/"+btwSessID) {
		t.Fatalf("btw HandoffMarkdown wrongly used child session ID as source:\n%s", req.HandoffMarkdown)
	}
	for _, want := range []string{
		"ello://sessions/" + parentSessID + "#" + lastParentNode.NodeID,
		"Parent question #1",
		"Parent answer #5 detailing backoff strategy",
		"--- [Branch Boundary] Above is the read-only inherited history from parent session " + parentSessID + " up to turn 10. Everything below is a /btw side question and follow-ups. ---",
	} {
		if !strings.Contains(req.HandoffMarkdown, want) {
			t.Fatalf("btw HandoffMarkdown missing %q:\n%s", want, req.HandoffMarkdown)
		}
	}
}

func TestRunSchedulerBtwRetainsPostHandoffParentTurnsAcrossBoundary(t *testing.T) {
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

	botID := "bot_01BTW_HANDOFF"
	grandparentID := "sess_01GRANDPARENT"
	parentSessID := "sess_01PARENT_WITH_HANDOFF"
	btwCopiedID := "sess_01BTW_COPIED_BOUNDARY"
	btwCrossHarnessID := "sess_01BTW_CROSS_HARNESS"
	now := pair.NowISO()
	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:                    botID,
			Name:                  "Handoff Bot",
			NameKey:               "handoff bot",
			DefaultHarnessID:      string(sse.HarnessAgy),
			DefaultPermissionMode: "accept_edits",
			CreatedAt:             now,
			UpdatedAt:             now,
		}); err != nil {
			return nil, err
		}
		return nil, tx.Session.WithContext(ctx).Create(&model.Session{
			ID:          parentSessID,
			SessionKind: "project",
			BotID:       botID,
			HarnessID:   string(sse.HarnessAgy),
			Title:       "Parent With Prior Handoff",
			CreatedAt:   now,
			UpdatedAt:   now,
		})
	}); err != nil {
		t.Fatalf("seed bot and parent session: %v", err)
	}

	if _, err := jCoord.InitSession(ctx, parentSessID, tmp, "Handoff Bot", "default", nil, nil); err != nil {
		t.Fatalf("InitSession parent: %v", err)
	}
	// Parent carries an earlier handoff.received from a grandparent session AND an
	// earlier handoff.pack before subsequent parent dialogue turns.
	if _, err := jCoord.AppendNotice(
		ctx,
		parentSessID,
		"handoff.received",
		"## Handoff Pack (recent_turns)\nGrandparent summary from earlier handover",
		map[string]any{"source_session_id": grandparentID},
		nil,
	); err != nil {
		t.Fatalf("append grandparent handoff.received: %v", err)
	}
	if _, err := jCoord.AppendNotice(
		ctx,
		parentSessID,
		"handoff.pack",
		"## Stale Parent Pack\nShould be cleared when btw.branch_boundary is present",
		map[string]any{"source_session_id": parentSessID},
		nil,
	); err != nil {
		t.Fatalf("append earlier handoff.pack: %v", err)
	}

	var lastParentNode *model.SessionNode
	for i := 1; i <= 3; i++ {
		if _, err := jCoord.AppendItem(ctx, sessionjournal.AppendItemParams{
			SessionID: parentSessID,
			Role:      "user",
			Content:   "Post-handoff parent question #" + string(rune('0'+i)),
		}); err != nil {
			t.Fatalf("append post-handoff user %d: %v", i, err)
		}
		lastParentNode, err = jCoord.AppendItem(ctx, sessionjournal.AppendItemParams{
			SessionID: parentSessID,
			Role:      "assistant",
			Content:   "Post-handoff parent conclusion #" + string(rune('0'+i)),
		})
		if err != nil {
			t.Fatalf("append post-handoff assistant %d: %v", i, err)
		}
	}

	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Session.WithContext(ctx).Create(&model.Session{
			ID:                  btwCopiedID,
			SessionKind:         "btw",
			BotID:               botID,
			HarnessID:           string(sse.HarnessAgy),
			ForkedFromSessionID: &parentSessID,
			ForkedAtNodeID:      &lastParentNode.NodeID,
			Ephemeral:           1,
			Title:               "btw: copied history after prior handoff",
			CreatedAt:           now,
			UpdatedAt:           now,
		}); err != nil {
			return nil, err
		}
		return nil, tx.Session.WithContext(ctx).Create(&model.Session{
			ID:                  btwCrossHarnessID,
			SessionKind:         "btw",
			BotID:               botID,
			HarnessID:           string(sse.HarnessClaude),
			ForkedFromSessionID: &parentSessID,
			ForkedAtNodeID:      &lastParentNode.NodeID,
			Ephemeral:           1,
			Title:               "btw: cross harness handoff pack",
			CreatedAt:           now,
			UpdatedAt:           now,
		})
	}); err != nil {
		t.Fatalf("seed btw sessions: %v", err)
	}

	// Case 1: same-harness /btw fork copies parent history + appends btw.branch_boundary.
	if _, _, err := jCoord.ForkJournal(ctx, parentSessID, btwCopiedID, &lastParentNode.NodeID, tmp, "Handoff Bot", "default"); err != nil {
		t.Fatalf("ForkJournal btwCopiedID: %v", err)
	}
	if _, err := jCoord.AppendNotice(
		ctx,
		btwCopiedID,
		sessionjournal.BtwBranchBoundaryNoticeCode,
		sessionjournal.FormatBtwBranchBoundary(parentSessID, lastParentNode.Seq, "Post-handoff parent conclusion #3"),
		map[string]any{"source_session_id": parentSessID},
		nil,
	); err != nil {
		t.Fatalf("append boundary notice: %v", err)
	}

	// Case 2: cross-harness /btw fork persists a single handoff.pack tagged with parentSessID.
	if _, err := jCoord.InitSession(ctx, btwCrossHarnessID, tmp, "Handoff Bot", "default", &parentSessID, &lastParentNode.NodeID); err != nil {
		t.Fatalf("InitSession btwCrossHarnessID: %v", err)
	}
	crossPack := "## Inherited Parent Session Context (/btw Branch)\nCross-harness compiled parent turns\n\n" +
		sessionjournal.FormatBtwBranchBoundary(parentSessID, lastParentNode.Seq, "Post-handoff parent conclusion #3")
	if _, err := jCoord.AppendNotice(
		ctx,
		btwCrossHarnessID,
		"handoff.pack",
		crossPack,
		map[string]any{"source_session_id": parentSessID},
		nil,
	); err != nil {
		t.Fatalf("append cross-harness handoff.pack: %v", err)
	}

	runner := &promptCaptureRunner{}
	sched := NewRunScheduler(RunSchedulerOptions{
		DB:              pair,
		Journal:         jCoord,
		Runner:          runner,
		Bus:             sse.NewEventBus(sse.BusOptions{}),
		PromptAssembler: sessionprompt.NewAssembler(sessionprompt.Options{ElloHome: tmp}),
	})

	if _, err := sched.SubmitMessage(ctx, btwCopiedID, RunInputItem{
		InputID: "in_btw_copied_1",
		Text:    "Summarize post-handoff turns",
	}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("SubmitMessage btwCopiedID: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, btwCopiedID); err != nil {
		t.Fatalf("WaitActiveRun btwCopiedID: %v", err)
	}

	if _, err := sched.SubmitMessage(ctx, btwCrossHarnessID, RunInputItem{
		InputID: "in_btw_cross_1",
		Text:    "Check cross-harness pack",
	}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("SubmitMessage btwCrossHarnessID: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, btwCrossHarnessID); err != nil {
		t.Fatalf("WaitActiveRun btwCrossHarnessID: %v", err)
	}

	reqs := runner.captured()
	if len(reqs) != 2 {
		t.Fatalf("captured %d requests, want 2", len(reqs))
	}

	// Same-harness /btw must NOT collapse to either earlier handoff notice; all
	// post-handoff parent turns and the branch boundary must be preserved.
	copiedHandoff := reqs[0].HandoffMarkdown
	for _, want := range []string{
		"Post-handoff parent question #1",
		"Post-handoff parent conclusion #1",
		"Post-handoff parent question #3",
		"Post-handoff parent conclusion #3",
		"[Branch Boundary]",
	} {
		if !strings.Contains(copiedHandoff, want) {
			t.Fatalf("copied /btw HandoffMarkdown missing %q:\n%s", want, copiedHandoff)
		}
	}

	// Cross-harness /btw with source_session_id == parentSessID reuses persisted pack directly.
	if !strings.Contains(reqs[1].HandoffMarkdown, "Cross-harness compiled parent turns") ||
		!strings.Contains(reqs[1].HandoffMarkdown, "[Branch Boundary]") {
		t.Fatalf("cross-harness /btw HandoffMarkdown unexpected:\n%s", reqs[1].HandoffMarkdown)
	}
}
