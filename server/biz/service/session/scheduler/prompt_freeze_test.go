package scheduler

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	sessionjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	sessionprompt "github.com/LunaY77/ello/server/biz/service/session/prompt"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

type freezeLifecycleRunner struct {
	mu       sync.Mutex
	requests []RunExecRequest
	onWait   func(req RunExecRequest) (RunOutcome, error)
}

func (r *freezeLifecycleRunner) Capabilities(_ sse.HarnessID) RunnerCapabilities {
	return RunnerCapabilities{}
}

func (r *freezeLifecycleRunner) StartRun(ctx context.Context, req RunExecRequest) (RunHandle, error) {
	r.mu.Lock()
	r.requests = append(r.requests, req)
	onWait := r.onWait
	r.mu.Unlock()
	return &freezeLifecycleHandle{
		ctx:    ctx,
		req:    req,
		onWait: onWait,
	}, nil
}

func (r *freezeLifecycleRunner) setOnWait(fn func(req RunExecRequest) (RunOutcome, error)) {
	r.mu.Lock()
	r.onWait = fn
	r.mu.Unlock()
}

func (r *freezeLifecycleRunner) captured() []RunExecRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]RunExecRequest, len(r.requests))
	copy(out, r.requests)
	return out
}

type freezeLifecycleHandle struct {
	ctx    context.Context
	req    RunExecRequest
	onWait func(req RunExecRequest) (RunOutcome, error)
}

func (h *freezeLifecycleHandle) RunID() string { return h.req.RunID }
func (h *freezeLifecycleHandle) PID() int      { return 0 }
func (h *freezeLifecycleHandle) Steer(_ context.Context, _ RunInputItem) (bool, error) {
	return false, nil
}
func (h *freezeLifecycleHandle) Cancel(_ context.Context) error    { return nil }
func (h *freezeLifecycleHandle) ForceKill(_ context.Context) error { return nil }
func (h *freezeLifecycleHandle) Wait(_ context.Context) (RunOutcome, error) {
	if h.onWait != nil {
		return h.onWait(h.req)
	}
	var ref *string
	if h.req.HarnessID != sse.HarnessNative {
		v := fmt.Sprintf("ref_%s_%s", h.req.HarnessID, h.req.SessionID)
		ref = &v
	}
	return RunOutcome{
		Status:        RunStatusCompleted,
		AssistantText: "OK",
		HarnessRef:    ref,
	}, nil
}

func TestFourHarnessesPrefixFreezeDeltaInjectionActiveChatsZeroEchoAndRebuild(t *testing.T) {
	harnesses := []sse.HarnessID{
		sse.HarnessNative,
		sse.HarnessClaude,
		sse.HarnessCodex,
		sse.HarnessAgy,
	}

	for _, harnessID := range harnesses {
		t.Run(string(harnessID), func(t *testing.T) {
			ctx := context.Background()
			tmp := t.TempDir()
			t.Setenv("HOME", tmp)
			t.Setenv("USERPROFILE", tmp)

			fixedNow := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
			pair, err := dal.Open(ctx, dal.Options{
				Path:  filepath.Join(tmp, "ello.sqlite"),
				Clock: func() time.Time { return fixedNow },
			})
			if err != nil {
				t.Fatalf("dal.Open: %v", err)
			}
			defer func() { _ = pair.Close() }()

			store, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(tmp, "sessions")})
			if err != nil {
				t.Fatalf("NewStore: %v", err)
			}
			jCoord := sessionjournal.NewCoordinator(pair, store)

			botID := "bot_01FREEZE"
			projID := "proj_01FREEZE"
			sessID := "sess_01MAIN_" + string(harnessID)
			botDir := filepath.Join(tmp, "bots", botID)
			if err := os.MkdirAll(filepath.Join(botDir, "memory"), 0o700); err != nil {
				t.Fatalf("mkdir bot memory: %v", err)
			}
			if err := os.MkdirAll(filepath.Join(botDir, "workspace"), 0o700); err != nil {
				t.Fatalf("mkdir bot workspace: %v", err)
			}
			projMemDir := filepath.Join(tmp, "projects", projID, "memory")
			if err := os.MkdirAll(projMemDir, 0o700); err != nil {
				t.Fatalf("mkdir proj memory: %v", err)
			}

			if err := os.WriteFile(filepath.Join(tmp, "RULES.md"), []byte("- Initial global rule.\n"), 0o600); err != nil {
				t.Fatalf("write RULES.md: %v", err)
			}
			if err := os.WriteFile(filepath.Join(botDir, "SOUL.md"), []byte("# Freeze Bot\n\nInitial persona.\n"), 0o600); err != nil {
				t.Fatalf("write SOUL.md: %v", err)
			}
			if err := os.WriteFile(filepath.Join(botDir, "MEMORY.md"), []byte("- 2026-12-20 Initial bot memory line.\n"), 0o600); err != nil {
				t.Fatalf("write bot MEMORY.md: %v", err)
			}
			if err := os.WriteFile(filepath.Join(projMemDir, "MEMORY.md"), []byte("- 2026-12-20 Shared project memory line.\n"), 0o600); err != nil {
				t.Fatalf("write project MEMORY.md: %v", err)
			}

			nowISO := dal.FormatISO(fixedNow)
			twoHoursAgoISO := dal.FormatISO(fixedNow.Add(-2 * time.Hour))
			threeDaysAgoISO := dal.FormatISO(fixedNow.Add(-72 * time.Hour))

			if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
				if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
					ID:                    botID,
					Name:                  "Freeze Bot",
					NameKey:               "freeze bot",
					DefaultHarnessID:      string(harnessID),
					DefaultPermissionMode: "smart_auto",
					CreatedAt:             nowISO,
					UpdatedAt:             nowISO,
				}); err != nil {
					return nil, err
				}
				if err := tx.Project.WithContext(ctx).Create(&model.Project{
					ID:           projID,
					Name:         "ello",
					RootPath:     tmp,
					DefaultBotID: &botID,
					CreatedAt:    nowISO,
					UpdatedAt:    nowISO,
				}); err != nil {
					return nil, err
				}
				// Active 48h peer session (should appear in Turn 1 digest).
				if err := tx.Session.WithContext(ctx).Create(&model.Session{
					ID:                 "sess_peer_recent",
					SessionKind:        "project",
					BotID:              botID,
					ProjectID:          &projID,
					HarnessID:          string(harnessID),
					Title:              "WAL Pool Investigation",
					LastMessagePreview: "Verified WriterDB=1 and ReaderDB=4 isolation.",
					CreatedAt:          twoHoursAgoISO,
					UpdatedAt:          twoHoursAgoISO,
				}); err != nil {
					return nil, err
				}
				// Ephemeral /btw session (must be excluded).
				if err := tx.Session.WithContext(ctx).Create(&model.Session{
					ID:                 "sess_peer_ephemeral",
					SessionKind:        "btw",
					BotID:              botID,
					HarnessID:          string(harnessID),
					Ephemeral:          1,
					Title:              "Ephemeral Side Chat",
					LastMessagePreview: "Should never appear in active digest.",
					CreatedAt:          twoHoursAgoISO,
					UpdatedAt:          twoHoursAgoISO,
				}); err != nil {
					return nil, err
				}
				// Stale >48h session (must be excluded).
				if err := tx.Session.WithContext(ctx).Create(&model.Session{
					ID:                 "sess_peer_stale",
					SessionKind:        "project",
					BotID:              botID,
					HarnessID:          string(harnessID),
					Title:              "Old Stale Chat",
					LastMessagePreview: "Older than 48 hours.",
					CreatedAt:          threeDaysAgoISO,
					UpdatedAt:          threeDaysAgoISO,
				}); err != nil {
					return nil, err
				}
				// Target session under test.
				return nil, tx.Session.WithContext(ctx).Create(&model.Session{
					ID:          sessID,
					SessionKind: "project",
					BotID:       botID,
					ProjectID:   &projID,
					HarnessID:   string(harnessID),
					Title:       "Target Session",
					CreatedAt:   nowISO,
					UpdatedAt:   nowISO,
				})
			}); err != nil {
				t.Fatalf("seed db: %v", err)
			}

			runner := &freezeLifecycleRunner{}
			sched := NewRunScheduler(RunSchedulerOptions{
				DB:              pair,
				Journal:         jCoord,
				Runner:          runner,
				Bus:             sse.NewEventBus(sse.BusOptions{}),
				PromptAssembler: sessionprompt.NewAssembler(sessionprompt.Options{ElloHome: tmp}),
				Clock:           func() time.Time { return fixedNow },
			})

			// --- Turn 1: Freeze SystemPrompt + deliver 48h active peer chat digest ---
			if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "in_1", Text: "Turn 1 hello"}, DeliveryAuto, "user", nil); err != nil {
				t.Fatalf("SubmitMessage turn 1: %v", err)
			}
			if err := sched.WaitActiveRun(ctx, sessID); err != nil {
				t.Fatalf("WaitActiveRun turn 1: %v", err)
			}

			freezeAfterT1, err := sched.loadSessionPromptFreezeState(ctx, sessID)
			if err != nil {
				t.Fatalf("loadSessionPromptFreezeState: %v", err)
			}
			if freezeAfterT1.FrozenPromptText == "" || freezeAfterT1.FrozenPromptMetaJSON == "{}" || freezeAfterT1.LastSyncedContextMetaJSON == "{}" {
				t.Fatalf("expected non-empty persisted freeze state after turn 1: %+v", freezeAfterT1)
			}

			// --- External edits before Turn 2: RULES.md, SOUL.md, Bot MEMORY.md, and memory/topic.md ---
			if err := os.WriteFile(filepath.Join(tmp, "RULES.md"), []byte("- Updated external global rule.\n"), 0o600); err != nil {
				t.Fatalf("update RULES.md: %v", err)
			}
			if err := os.WriteFile(filepath.Join(botDir, "SOUL.md"), []byte("# Freeze Bot\n\nUpdated external persona.\n"), 0o600); err != nil {
				t.Fatalf("update SOUL.md: %v", err)
			}
			if err := os.WriteFile(
				filepath.Join(botDir, "MEMORY.md"),
				[]byte("- 2026-12-20 Initial bot memory line.\n- 2026-12-27 External memory note with >>> delimiter.\n"),
				0o600,
			); err != nil {
				t.Fatalf("update MEMORY.md: %v", err)
			}
			if err := os.WriteFile(filepath.Join(botDir, "memory", "kv-cache.md"), []byte("Keep prefixes immutable."), 0o600); err != nil {
				t.Fatalf("create kv-cache.md: %v", err)
			}

			if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "in_2", Text: "Turn 2 clean user bubble"}, DeliveryAuto, "user", nil); err != nil {
				t.Fatalf("SubmitMessage turn 2: %v", err)
			}
			if err := sched.WaitActiveRun(ctx, sessID); err != nil {
				t.Fatalf("WaitActiveRun turn 2: %v", err)
			}

			// --- Turn 3: Solo self-write during run execution -> Turn 4 must have ZERO ECHO ---
			runner.setOnWait(func(req RunExecRequest) (RunOutcome, error) {
				// Simulate this session writing its own memory during Turn 3.
				_ = os.WriteFile(
					filepath.Join(botDir, "MEMORY.md"),
					[]byte("- 2026-12-20 Initial bot memory line.\n- 2026-12-27 External memory note with >>> delimiter.\n- 2026-12-27 Self-written memory during turn 3.\n"),
					0o600,
				)
				_ = os.WriteFile(filepath.Join(botDir, "memory", "self-note.md"), []byte("Written by self"), 0o600)
				var ref *string
				if req.HarnessID != sse.HarnessNative {
					v := fmt.Sprintf("ref_%s_%s", req.HarnessID, req.SessionID)
					ref = &v
				}
				return RunOutcome{Status: RunStatusCompleted, AssistantText: "Saved memory.", HarnessRef: ref}, nil
			})
			if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "in_3", Text: "Turn 3 save memory"}, DeliveryAuto, "user", nil); err != nil {
				t.Fatalf("SubmitMessage turn 3: %v", err)
			}
			if err := sched.WaitActiveRun(ctx, sessID); err != nil {
				t.Fatalf("WaitActiveRun turn 3: %v", err)
			}

			runner.setOnWait(nil)
			if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "in_4", Text: "Turn 4 verify zero echo"}, DeliveryAuto, "user", nil); err != nil {
				t.Fatalf("SubmitMessage turn 4: %v", err)
			}
			if err := sched.WaitActiveRun(ctx, sessID); err != nil {
				t.Fatalf("WaitActiveRun turn 4: %v", err)
			}

			reqs := runner.captured()
			if len(reqs) != 4 {
				t.Fatalf("captured %d requests, want 4", len(reqs))
			}

			// 1. SystemPrompt MUST stay 100% byte-for-byte identical across all 4 turns!
			frozenSys := reqs[0].SystemPrompt
			if !strings.Contains(frozenSys, "Initial bot memory line.") || !strings.Contains(frozenSys, "Shared project memory line.") {
				t.Fatalf("Turn 1 frozen SystemPrompt missing Bot or bound Project MEMORY.md:\n%s", frozenSys)
			}
			if strings.Contains(frozenSys, "WAL Pool Investigation") {
				t.Fatalf("Turn 1 frozen SystemPrompt must NOT contain volatile 48h active chats digest")
			}
			for idx := 1; idx < 4; idx++ {
				if reqs[idx].SystemPrompt != frozenSys {
					t.Fatalf("Turn %d SystemPrompt drifted from Turn 1 frozen prefix!", idx+1)
				}
			}

			// 2. Turn 1 ContextDeltaMarkdown contains ONLY the 48h valid peer session digest.
			if !strings.Contains(reqs[0].ContextDeltaMarkdown, "WAL Pool Investigation") ||
				strings.Contains(reqs[0].ContextDeltaMarkdown, "Ephemeral Side Chat") ||
				strings.Contains(reqs[0].ContextDeltaMarkdown, "Old Stale Chat") {
				t.Fatalf("Turn 1 48h active chats digest unexpected:\n%s", reqs[0].ContextDeltaMarkdown)
			}

			// 3. Turn 2 ContextDeltaMarkdown delivers external RULES/SOUL/MEMORY/topic updates.
			for _, want := range []string{
				"[Ello rules update]",
				"Updated external global rule.",
				"[Ello soul update]",
				"Updated external persona.",
				"[Ello memory update]",
				"Added:",
				"External memory note with >>> delimiter.",
				"<<<<\n",
				"New: kv-cache.md",
			} {
				if !strings.Contains(reqs[1].ContextDeltaMarkdown, want) {
					t.Fatalf("Turn 2 ContextDeltaMarkdown missing %q:\n%s", want, reqs[1].ContextDeltaMarkdown)
				}
			}

			// 4. Turn 3 (already synced) and Turn 4 (after solo self-write) have ZERO ContextDeltaMarkdown!
			if reqs[2].ContextDeltaMarkdown != "" {
				t.Fatalf("Turn 3 expected empty ContextDeltaMarkdown after Turn 2 sync, got:\n%s", reqs[2].ContextDeltaMarkdown)
			}
			if reqs[3].ContextDeltaMarkdown != "" {
				t.Fatalf("Turn 4 expected zero-echo empty ContextDeltaMarkdown after Turn 3 self-write, got:\n%s", reqs[3].ContextDeltaMarkdown)
			}

			// 5. Verify .v4.jsonl user bubbles were NEVER polluted by ContextDeltaMarkdown!
			_, rawRecs, err := jCoord.ReadActiveRecords(ctx, sessID)
			if err != nil {
				t.Fatalf("ReadActiveRecords: %v", err)
			}
			joinedJournal := ""
			for _, r := range rawRecs {
				if r != nil {
					joinedJournal += string(r.Data) + "\n"
				}
			}
			for _, leak := range []string{"[Ello soul update]", "[Ello memory update]", "[Ello rules update]", "WAL Pool Investigation"} {
				if strings.Contains(joinedJournal, leak) {
					t.Fatalf(".v4.jsonl user transcript was polluted with %q!", leak)
				}
			}

			// 6. External thread silent recreation refreshes frozen prompt snapshot in SQLite.
			if reqs[3].RefreshSystemPrompt == nil {
				t.Fatal("expected RefreshSystemPrompt callback to be wired")
			}
			refreshedPrompt, err := reqs[3].RefreshSystemPrompt(ctx)
			if err != nil {
				t.Fatalf("RefreshSystemPrompt: %v", err)
			}
			for _, want := range []string{"Updated external global rule.", "Updated external persona.", "Self-written memory during turn 3."} {
				if !strings.Contains(refreshedPrompt, want) {
					t.Fatalf("refreshed SystemPrompt missing %q:\n%s", want, refreshedPrompt)
				}
			}
			freezeAfterRebuild, err := sched.loadSessionPromptFreezeState(ctx, sessID)
			if err != nil || freezeAfterRebuild.FrozenPromptText != refreshedPrompt {
				t.Fatalf("expected SQLite frozen_prompt_text updated after RefreshSystemPrompt")
			}
		})
	}
}

func TestZeroEchoWithMemoryServiceWritePatchArchiveAndExternalArchiveDelta(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	fixedNow := time.Date(2026, 12, 27, 13, 0, 0, 0, time.UTC)
	pair, err := dal.Open(ctx, dal.Options{
		Path:  filepath.Join(tmp, "ello.sqlite"),
		Clock: func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()

	memSvc, err := memory.NewService(pair, tmp, nil)
	if err != nil {
		t.Fatalf("memory.NewService: %v", err)
	}
	store, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(tmp, "sessions")})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	jCoord := sessionjournal.NewCoordinator(pair, store)

	botID := "bot_01MEMECHO"
	projID := "proj_01MEMECHO"
	sessID := "sess_01MEMECHO"
	nowISO := dal.FormatISO(fixedNow)

	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:                    botID,
			Name:                  "EchoBot",
			NameKey:               "echobot",
			DefaultHarnessID:      string(sse.HarnessNative),
			DefaultPermissionMode: "smart_auto",
			CreatedAt:             nowISO,
			UpdatedAt:             nowISO,
		}); err != nil {
			return nil, err
		}
		if err := tx.Project.WithContext(ctx).Create(&model.Project{
			ID:           projID,
			Name:         "ello",
			RootPath:     tmp,
			DefaultBotID: &botID,
			CreatedAt:    nowISO,
			UpdatedAt:    nowISO,
		}); err != nil {
			return nil, err
		}
		return nil, tx.Session.WithContext(ctx).Create(&model.Session{
			ID:          sessID,
			SessionKind: "project",
			BotID:       botID,
			ProjectID:   &projID,
			HarnessID:   string(sse.HarnessNative),
			Title:       "Memory Zero Echo Integration",
			CreatedAt:   nowISO,
			UpdatedAt:   nowISO,
		})
	}); err != nil {
		t.Fatalf("seed db: %v", err)
	}
	if _, err := memSvc.EnsureBotLayout(ctx, botID, "# EchoBot\n"); err != nil {
		t.Fatalf("EnsureBotLayout: %v", err)
	}
	if _, err := memSvc.PutBotTopic(ctx, botID, "seed-topic", memory.PutTopicInput{
		Description: "Seed topic before turn 1",
		Type:        memory.TypeReference,
		Body:        "Initial content alpha.",
	}); err != nil {
		t.Fatalf("seed PutBotTopic: %v", err)
	}
	if _, err := memSvc.PutBotTopic(ctx, botID, "external-retire", memory.PutTopicInput{
		Description: "Topic to be archived externally",
		Type:        memory.TypeReference,
		Body:        "Will be archived outside the session.",
	}); err != nil {
		t.Fatalf("seed external-retire: %v", err)
	}

	runner := &freezeLifecycleRunner{}
	sched := NewRunScheduler(RunSchedulerOptions{
		DB:              pair,
		Journal:         jCoord,
		Runner:          runner,
		Bus:             sse.NewEventBus(sse.BusOptions{}),
		PromptAssembler: sessionprompt.NewAssembler(sessionprompt.Options{ElloHome: tmp}),
		Clock:           func() time.Time { return fixedNow },
	})

	// Turn 1: establish frozen prompt prefix and baseline.
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "in_me_1", Text: "Turn 1"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("SubmitMessage turn 1: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("WaitActiveRun turn 1: %v", err)
	}

	// Turn 2: solo session executes real memory.Service write + patch + archive + project write.
	var turn2Err error
	runner.setOnWait(func(req RunExecRequest) (RunOutcome, error) {
		caller := memory.WriteCaller{
			IsAgentRun: true,
			BotID:      req.BotID,
			SessionID:  req.SessionID,
			RunID:      req.RunID,
		}
		if _, err := memSvc.PutBotTopic(ctx, botID, "self-written", memory.PutTopicInput{
			Description: "Created in turn 2",
			Type:        memory.TypeReference,
			Body:        "Original value A.",
			Caller:      caller,
		}); err != nil {
			turn2Err = err
			return RunOutcome{Status: RunStatusFailed}, err
		}
		if _, err := memSvc.PatchBotTopic(ctx, botID, "self-written", memory.PatchTopicInput{
			OldText: "Original value A.",
			NewText: "Patched value B.",
			Caller:  caller,
		}); err != nil {
			turn2Err = err
			return RunOutcome{Status: RunStatusFailed}, err
		}
		if _, err := memSvc.ArchiveBotTopic(ctx, botID, "seed-topic", memory.ArchiveTopicInput{
			Reason: "archived during turn 2",
			Caller: caller,
		}); err != nil {
			turn2Err = err
			return RunOutcome{Status: RunStatusFailed}, err
		}
		if _, err := memSvc.PutProjectTopic(ctx, projID, "proj-self-written", memory.PutTopicInput{
			Description: "Shared project decision in turn 2",
			Type:        memory.TypeProject,
			Body:        "Keep WAL pools split.",
			Caller:      caller,
		}); err != nil {
			turn2Err = err
			return RunOutcome{Status: RunStatusFailed}, err
		}
		return RunOutcome{Status: RunStatusCompleted, AssistantText: "Updated bot and project memory."}, nil
	})

	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "in_me_2", Text: "Turn 2 self mutate"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("SubmitMessage turn 2: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("WaitActiveRun turn 2: %v", err)
	}
	if turn2Err != nil {
		t.Fatalf("turn 2 memory mutations failed: %v", turn2Err)
	}

	// Turn 3: zero-echo verification — no ContextDeltaMarkdown for self-written/patched/archived memory.
	runner.setOnWait(nil)
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "in_me_3", Text: "Turn 3 zero echo"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("SubmitMessage turn 3: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("WaitActiveRun turn 3: %v", err)
	}

	// External archive between Turn 3 and Turn 4: Turn 4 must report removed topic,
	// NEVER emitting reserved memory/archive.md as a new memory topic.
	if _, err := memSvc.ArchiveBotTopic(ctx, botID, "external-retire", memory.ArchiveTopicInput{
		Reason: "owner archived externally",
	}); err != nil {
		t.Fatalf("external ArchiveBotTopic: %v", err)
	}
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "in_me_4", Text: "Turn 4 external archive"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("SubmitMessage turn 4: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("WaitActiveRun turn 4: %v", err)
	}

	reqs := runner.captured()
	if len(reqs) != 4 {
		t.Fatalf("captured %d requests, want 4", len(reqs))
	}
	for i := 1; i < 4; i++ {
		if reqs[i].SystemPrompt != reqs[0].SystemPrompt {
			t.Fatalf("turn %d SystemPrompt drifted from frozen Turn 1 prefix", i+1)
		}
	}
	if reqs[2].ContextDeltaMarkdown != "" {
		t.Fatalf("Turn 3 expected zero-echo empty ContextDeltaMarkdown after Turn 2 memory.Service write/patch/archive, got:\n%s", reqs[2].ContextDeltaMarkdown)
	}
	if !strings.Contains(reqs[3].ContextDeltaMarkdown, "external-retire") {
		t.Fatalf("Turn 4 expected external-retire removal delta, got:\n%s", reqs[3].ContextDeltaMarkdown)
	}
	if strings.Contains(reqs[3].ContextDeltaMarkdown, "archive.md") {
		t.Fatalf("Turn 4 delta must not report reserved archive.md as a readable memory topic:\n%s", reqs[3].ContextDeltaMarkdown)
	}
}
