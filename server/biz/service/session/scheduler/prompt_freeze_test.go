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
				sched.RecordMemoryMutation(req.RunID, "bot", req.BotID)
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

			// 6. External thread silent recreation refreshes frozen prompt snapshot in SQLite
			//    and preserves the 48h active peer chats digest for the recreated first turn.
			if reqs[3].RefreshSystemPrompt == nil {
				t.Fatal("expected RefreshSystemPrompt callback to be wired")
			}
			refreshedPrompt, refreshedDelta, err := reqs[3].RefreshSystemPrompt(ctx)
			if err != nil {
				t.Fatalf("RefreshSystemPrompt: %v", err)
			}
			for _, want := range []string{"Updated external global rule.", "Updated external persona.", "Self-written memory during turn 3."} {
				if !strings.Contains(refreshedPrompt, want) {
					t.Fatalf("refreshed SystemPrompt missing %q:\n%s", want, refreshedPrompt)
				}
			}
			if !strings.Contains(refreshedDelta, "WAL Pool Investigation") {
				t.Fatalf("expected RefreshSystemPrompt to preserve 48h active peer chat digest for rebuilt turn, got:\n%s", refreshedDelta)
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
	defer sched.Close()
	memSvc.SetOnMemoryMutation(sched.RecordMemoryMutation)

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

func TestZeroEchoDoesNotSwallowConcurrentOwnerOrPeerProjectEdits(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	fixedNow := time.Date(2026, 12, 27, 14, 0, 0, 0, time.UTC)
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

	botID := "bot_01NB1"
	projID := "proj_01NB1"
	sessID := "sess_01NB1"
	nowISO := dal.FormatISO(fixedNow)

	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: botID, Name: "ScopedEchoBot", NameKey: "scopedechobot",
			DefaultHarnessID: string(sse.HarnessNative), DefaultPermissionMode: "smart_auto",
			CreatedAt: nowISO, UpdatedAt: nowISO,
		}); err != nil {
			return nil, err
		}
		if err := tx.Project.WithContext(ctx).Create(&model.Project{
			ID: projID, Name: "ello", RootPath: tmp, DefaultBotID: &botID,
			CreatedAt: nowISO, UpdatedAt: nowISO,
		}); err != nil {
			return nil, err
		}
		return nil, tx.Session.WithContext(ctx).Create(&model.Session{
			ID: sessID, SessionKind: "project", BotID: botID, ProjectID: &projID,
			HarnessID: string(sse.HarnessNative), Title: "Scoped Zero Echo",
			CreatedAt: nowISO, UpdatedAt: nowISO,
		})
	}); err != nil {
		t.Fatalf("seed db: %v", err)
	}
	_, _ = memSvc.EnsureBotLayout(ctx, botID, "# ScopedEchoBot\n")

	runner := &freezeLifecycleRunner{}
	sched := NewRunScheduler(RunSchedulerOptions{
		DB:              pair,
		Journal:         jCoord,
		Runner:          runner,
		Bus:             sse.NewEventBus(sse.BusOptions{}),
		PromptAssembler: sessionprompt.NewAssembler(sessionprompt.Options{ElloHome: tmp}),
		Clock:           func() time.Time { return fixedNow },
	})
	defer sched.Close()
	memSvc.SetOnMemoryMutation(sched.RecordMemoryMutation)

	// Turn 1: establish initial freeze baseline.
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "nb1_1", Text: "Turn 1"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("wait turn 1: %v", err)
	}

	// Turn 2: solo Run does NOT write memory, while Owner edits Bot memory & Project memory concurrently.
	runner.setOnWait(func(_ RunExecRequest) (RunOutcome, error) {
		_, _ = memSvc.PutBotTopic(ctx, botID, "owner-mid-run", memory.PutTopicInput{
			Description: "Owner UI edit during solo run",
			Type:        memory.TypeReference,
			Body:        "Owner wrote this while run was active.",
		})
		_, _ = memSvc.PutProjectTopic(ctx, projID, "peer-mid-run", memory.PutTopicInput{
			Description: "Peer bot project edit during solo run",
			Type:        memory.TypeProject,
			Body:        "Another bot updated project rules.",
		})
		return RunOutcome{Status: RunStatusCompleted, AssistantText: "Done without writing memory."}, nil
	})
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "nb1_2", Text: "Turn 2"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("wait turn 2: %v", err)
	}

	// Turn 3: MUST deliver BOTH concurrent external memory edits (zero swallowing!).
	// During Turn 3, this Run writes ONLY Bot memory while Owner edits Project memory concurrently.
	runner.setOnWait(func(req RunExecRequest) (RunOutcome, error) {
		caller := memory.WriteCaller{IsAgentRun: true, BotID: req.BotID, SessionID: req.SessionID, RunID: req.RunID}
		_, _ = memSvc.PutBotTopic(ctx, botID, "self-only-bot", memory.PutTopicInput{
			Description: "Self bot memory",
			Type:        memory.TypeReference,
			Body:        "Self-written bot fact.",
			Caller:      caller,
		})
		_, _ = memSvc.PutProjectTopic(ctx, projID, "external-proj-concurrent", memory.PutTopicInput{
			Description: "External concurrent project edit",
			Type:        memory.TypeProject,
			Body:        "External owner project update.",
		})
		return RunOutcome{Status: RunStatusCompleted, AssistantText: "Wrote bot memory only."}, nil
	})
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "nb1_3", Text: "Turn 3"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("turn 3: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("wait turn 3: %v", err)
	}

	// Turn 4: Bot self-write has ZERO echo, while concurrent external Project edit IS delivered!
	runner.setOnWait(nil)
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "nb1_4", Text: "Turn 4"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("turn 4: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("wait turn 4: %v", err)
	}

	reqs := runner.captured()
	if len(reqs) != 4 {
		t.Fatalf("captured %d requests, want 4", len(reqs))
	}
	for _, want := range []string{"owner-mid-run", "peer-mid-run"} {
		if !strings.Contains(reqs[2].ContextDeltaMarkdown, want) {
			t.Fatalf("Turn 3 swallowed concurrent external edit %q:\n%s", want, reqs[2].ContextDeltaMarkdown)
		}
	}
	if strings.Contains(reqs[3].ContextDeltaMarkdown, "self-only-bot") {
		t.Fatalf("Turn 4 echoed self-written bot memory:\n%s", reqs[3].ContextDeltaMarkdown)
	}
	if !strings.Contains(reqs[3].ContextDeltaMarkdown, "external-proj-concurrent") {
		t.Fatalf("Turn 4 swallowed concurrent external project edit:\n%s", reqs[3].ContextDeltaMarkdown)
	}
}

func TestCompactionAndRewindPreserveMidSessionPromptDeltasAndReadonlyProjectFairness(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	fixedNow := time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)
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

	nowISO := dal.FormatISO(fixedNow)
	emptyBotID := "bot_01EMPTY"
	emptySessID := "sess_01EMPTY"
	mainBotID := "bot_01COMPREW"
	mainSessID := "sess_01COMPREW"
	memberProjID := "proj_01MEMBER"
	roProjID := "proj_01READONLY"

	botDir := filepath.Join(tmp, "bots", mainBotID)
	memberMemDir := filepath.Join(tmp, "projects", memberProjID, "memory")
	roMemDir := filepath.Join(tmp, "projects", roProjID, "memory")
	for _, dir := range []string{
		filepath.Join(botDir, "memory"),
		filepath.Join(botDir, "workspace"),
		filepath.Join(tmp, "bots", emptyBotID, "workspace"),
		memberMemDir,
		roMemDir,
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(filepath.Join(botDir, "SOUL.md"), []byte("# CompRew Bot\n\nSoul V1.\n"), 0o600); err != nil {
		t.Fatalf("write SOUL V1: %v", err)
	}
	var botLines, memberLines, roLines []string
	for i := 1; i <= 140; i++ {
		botLines = append(botLines, fmt.Sprintf("- Bot memory fact %03d", i))
	}
	for i := 1; i <= 120; i++ {
		memberLines = append(memberLines, fmt.Sprintf("- Member project fact %03d", i))
	}
	for i := 1; i <= 60; i++ {
		roLines = append(roLines, fmt.Sprintf("- Readonly project fact %03d", i))
	}
	if err := os.WriteFile(filepath.Join(botDir, "MEMORY.md"), []byte(strings.Join(botLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write bot MEMORY.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(memberMemDir, "MEMORY.md"), []byte(strings.Join(memberLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write member project MEMORY.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(roMemDir, "MEMORY.md"), []byte(strings.Join(roLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write readonly project MEMORY.md: %v", err)
	}

	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		for _, b := range []*model.Bot{
			{ID: emptyBotID, Name: "EmptyBot", NameKey: "emptybot", DefaultHarnessID: string(sse.HarnessNative), DefaultPermissionMode: "smart_auto", CreatedAt: nowISO, UpdatedAt: nowISO},
			{ID: mainBotID, Name: "CompRewBot", NameKey: "comprewbot", DefaultHarnessID: string(sse.HarnessNative), DefaultPermissionMode: "smart_auto", CreatedAt: nowISO, UpdatedAt: nowISO},
		} {
			if err := tx.Bot.WithContext(ctx).Create(b); err != nil {
				return nil, err
			}
		}
		for _, p := range []*model.Project{
			{ID: memberProjID, Name: "MemberRepo", RootPath: filepath.Join(tmp, "repo-member"), CreatedAt: nowISO, UpdatedAt: nowISO},
			{ID: roProjID, Name: "ReadonlyRepo", RootPath: filepath.Join(tmp, "repo-readonly"), CreatedAt: nowISO, UpdatedAt: nowISO},
		} {
			if err := tx.Project.WithContext(ctx).Create(p); err != nil {
				return nil, err
			}
		}
		for _, bp := range []*model.BotProject{
			{BotID: mainBotID, ProjectID: memberProjID, AccessRole: "member", CreatedAt: nowISO},
			{BotID: mainBotID, ProjectID: roProjID, AccessRole: "readonly", CreatedAt: nowISO},
		} {
			if err := tx.BotProject.WithContext(ctx).Create(bp); err != nil {
				return nil, err
			}
		}
		for _, s := range []*model.Session{
			{ID: emptySessID, SessionKind: "home", BotID: emptyBotID, HarnessID: string(sse.HarnessNative), Title: "Empty", CreatedAt: nowISO, UpdatedAt: nowISO},
			{ID: mainSessID, SessionKind: "home", BotID: mainBotID, HarnessID: string(sse.HarnessNative), Title: "CompRew", CreatedAt: nowISO, UpdatedAt: nowISO},
		} {
			if err := tx.Session.WithContext(ctx).Create(s); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed db: %v", err)
	}

	runner := &freezeLifecycleRunner{}
	sched := NewRunScheduler(RunSchedulerOptions{
		DB:              pair,
		Journal:         jCoord,
		Runner:          runner,
		Bus:             sse.NewEventBus(sse.BusOptions{}),
		PromptAssembler: sessionprompt.NewAssembler(sessionprompt.Options{ElloHome: tmp, MaxMemoryTokens: 100000}),
		Clock:           func() time.Time { return fixedNow },
	})
	defer sched.Close()

	// 1. Brand new empty Bot with zero memory and zero 48h active peer chats -> zero delta noise.
	if _, err := sched.SubmitMessage(ctx, emptySessID, RunInputItem{InputID: "emp_1", Text: "Hello"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("empty turn 1: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, emptySessID); err != nil {
		t.Fatalf("wait empty turn 1: %v", err)
	}
	if _, err := sched.SubmitMessage(ctx, emptySessID, RunInputItem{InputID: "emp_2", Text: "Follow up"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("empty turn 2: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, emptySessID); err != nil {
		t.Fatalf("wait empty turn 2: %v", err)
	}

	// 2. Multi-project (member + readonly) fair injection on Turn 1.
	if _, err := sched.SubmitMessage(ctx, mainSessID, RunInputItem{InputID: "cr_1", Text: "Turn 1"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("main turn 1: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, mainSessID); err != nil {
		t.Fatalf("wait main turn 1: %v", err)
	}

	// 3. Mid-session edit to SOUL.md and Bot MEMORY.md -> synced on Turn 2.
	if err := os.WriteFile(filepath.Join(botDir, "SOUL.md"), []byte("# CompRew Bot\n\nSoul V2 critical persona update.\n"), 0o600); err != nil {
		t.Fatalf("write SOUL V2: %v", err)
	}
	if err := os.WriteFile(filepath.Join(botDir, "MEMORY.md"), []byte(strings.Join(append(botLines[:2], "- 2026-12-27 Mid-session critical memory V2."), "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write MEMORY V2: %v", err)
	}
	if _, err := sched.SubmitMessage(ctx, mainSessID, RunInputItem{InputID: "cr_2", Text: "Turn 2"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("main turn 2: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, mainSessID); err != nil {
		t.Fatalf("wait main turn 2: %v", err)
	}

	// Capture Turn 2's synced anchor node before compaction/rewind.
	freezeAfterT2, err := sched.loadSessionPromptFreezeState(ctx, mainSessID)
	if err != nil {
		t.Fatalf("load freeze state after T2: %v", err)
	}
	snapAfterT2, ok := parseContextSnapshotJSON(freezeAfterT2.LastSyncedContextMetaJSON)
	if !ok || snapAfterT2.SyncedAnchorNodeID == "" {
		t.Fatalf("expected SyncedAnchorNodeID recorded after Turn 2 delta sync, got %+v", snapAfterT2)
	}

	// 4. Compaction happens -> Turn 3 MUST re-emit V2 diff against frozen V1 without losing SOUL/MEMORY V2!
	if _, err := jCoord.AppendCompaction(ctx, mainSessID, "Compacted turns 1-2.", snapAfterT2.SyncedAnchorNodeID, 5000); err != nil {
		t.Fatalf("AppendCompaction: %v", err)
	}
	if _, err := sched.SubmitMessage(ctx, mainSessID, RunInputItem{InputID: "cr_3", Text: "Turn 3 after compaction"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("main turn 3: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, mainSessID); err != nil {
		t.Fatalf("wait main turn 3: %v", err)
	}

	// Turn 4 (no further compaction or edits) must have ZERO redundant re-injection.
	if _, err := sched.SubmitMessage(ctx, mainSessID, RunInputItem{InputID: "cr_4", Text: "Turn 4 steady"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("main turn 4: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, mainSessID); err != nil {
		t.Fatalf("wait main turn 4: %v", err)
	}

	// 5. Rewind invalidates the synced anchor node (is_on_active_branch = 0) -> Turn 5 MUST re-emit V2 diff!
	freezeAfterT3, err := sched.loadSessionPromptFreezeState(ctx, mainSessID)
	if err != nil {
		t.Fatalf("load freeze state after T3: %v", err)
	}
	snapAfterT3, _ := parseContextSnapshotJSON(freezeAfterT3.LastSyncedContextMetaJSON)
	if _, err := pair.WriterQuery.SessionNode.WithContext(ctx).
		Where(pair.WriterQuery.SessionNode.SessionID.Eq(mainSessID), pair.WriterQuery.SessionNode.NodeID.Eq(snapAfterT3.SyncedAnchorNodeID)).
		Update(pair.WriterQuery.SessionNode.IsOnActiveBranch, 0); err != nil {
		t.Fatalf("simulate rewind on synced anchor: %v", err)
	}
	if _, err := sched.SubmitMessage(ctx, mainSessID, RunInputItem{InputID: "cr_5", Text: "Turn 5 after rewind"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("main turn 5: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, mainSessID); err != nil {
		t.Fatalf("wait main turn 5: %v", err)
	}

	reqs := runner.captured()
	if len(reqs) != 7 {
		t.Fatalf("captured %d requests, want 7 (2 empty + 5 main)", len(reqs))
	}
	// Empty bot turns 1 & 2 have zero delta noise.
	if reqs[0].ContextDeltaMarkdown != "" || reqs[1].ContextDeltaMarkdown != "" {
		t.Fatalf("expected zero delta noise on empty bot, got t1=%q t2=%q", reqs[0].ContextDeltaMarkdown, reqs[1].ContextDeltaMarkdown)
	}
	// Main Turn 1 includes Bot Memory + Member project + Readonly project fairly.
	mainFrozen := reqs[2].SystemPrompt
	for _, want := range []string{"### Bot Memory", "MemberRepo", "Member project fact 001", "ReadonlyRepo", "Readonly project fact 001"} {
		if !strings.Contains(mainFrozen, want) {
			t.Fatalf("Turn 1 SystemPrompt missing %q (readonly/multi-project fair injection):\n%s", want, mainFrozen)
		}
	}
	// All 5 main turns preserve frozen SystemPrompt byte-for-byte.
	for i := 3; i < 7; i++ {
		if reqs[i].SystemPrompt != mainFrozen {
			t.Fatalf("main turn %d SystemPrompt drifted from frozen prefix", i-1)
		}
	}
	// Turn 3 (index 4, after compaction) MUST re-emit V2 SOUL & MEMORY updates.
	for _, want := range []string{"[Ello soul update]", "Soul V2 critical persona update.", "[Ello memory update]", "Mid-session critical memory V2."} {
		if !strings.Contains(reqs[4].ContextDeltaMarkdown, want) {
			t.Fatalf("post-compaction Turn 3 missing %q:\n%s", want, reqs[4].ContextDeltaMarkdown)
		}
	}
	// Turn 4 (index 5, steady state after post-compaction re-sync) MUST be empty.
	if reqs[5].ContextDeltaMarkdown != "" {
		t.Fatalf("Turn 4 expected empty delta after post-compaction sync, got:\n%s", reqs[5].ContextDeltaMarkdown)
	}
	// Turn 5 (index 6, after rewind) MUST re-emit V2 SOUL & MEMORY updates.
	for _, want := range []string{"[Ello soul update]", "Soul V2 critical persona update.", "[Ello memory update]", "Mid-session critical memory V2."} {
		if !strings.Contains(reqs[6].ContextDeltaMarkdown, want) {
			t.Fatalf("post-rewind Turn 5 missing %q:\n%s", want, reqs[6].ContextDeltaMarkdown)
		}
	}
}

func TestNativeMidRunCompactionWithSelfMemoryWriteReemitsSoulDeltaOnNextTurn(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	fixedNow := time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)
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

	botID := "bot_01MIDCOMP"
	sessID := "sess_01MIDCOMP"
	nowISO := dal.FormatISO(fixedNow)

	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:                    botID,
			Name:                  "MidCompBot",
			NameKey:               "midcompbot",
			DefaultHarnessID:      string(sse.HarnessNative),
			DefaultPermissionMode: "smart_auto",
			CreatedAt:             nowISO,
			UpdatedAt:             nowISO,
		}); err != nil {
			return nil, err
		}
		return nil, tx.Session.WithContext(ctx).Create(&model.Session{
			ID:          sessID,
			SessionKind: "home",
			BotID:       botID,
			HarnessID:   string(sse.HarnessNative),
			Title:       "Mid-run compaction + self-write",
			CreatedAt:   nowISO,
			UpdatedAt:   nowISO,
		})
	}); err != nil {
		t.Fatalf("seed db: %v", err)
	}

	if _, err := memSvc.EnsureBotLayout(ctx, botID, "# MidCompBot\n\nSOUL_V1 baseline persona.\n"); err != nil {
		t.Fatalf("EnsureBotLayout: %v", err)
	}
	if _, err := memSvc.PutBotTopic(ctx, botID, "seed", memory.PutTopicInput{
		Description: "Initial topic",
		Type:        memory.TypeReference,
		Body:        "Initial baseline fact.",
	}); err != nil {
		t.Fatalf("seed topic: %v", err)
	}

	runner := &freezeLifecycleRunner{}
	sched := NewRunScheduler(RunSchedulerOptions{
		DB:              pair,
		Journal:         jCoord,
		Runner:          runner,
		Bus:             sse.NewEventBus(sse.BusOptions{}),
		PromptAssembler: sessionprompt.NewAssembler(sessionprompt.Options{ElloHome: tmp, MaxMemoryTokens: 100000}),
		Clock:           func() time.Time { return fixedNow },
	})
	defer sched.Close()
	memSvc.SetOnMemoryMutation(sched.RecordMemoryMutation)

	// Turn 1: freeze SOUL_V1 into SystemPrompt.
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "mc_1", Text: "Turn 1"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("SubmitMessage turn 1: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("WaitActiveRun turn 1: %v", err)
	}

	// External edit SOUL.md -> SOUL_V2 before Turn 2.
	soulPath := filepath.Join(tmp, "bots", botID, "SOUL.md")
	if err := os.WriteFile(soulPath, []byte("# MidCompBot\n\nSOUL_V2 critical mid-session directive.\n"), 0o600); err != nil {
		t.Fatalf("write SOUL_V2: %v", err)
	}

	// Turn 2: receives SOUL_V2 delta, AND during the same Native run both
	// self-writes Bot memory (triggering refreshPostRunSelfMemoryBaseline) AND
	// appends a KindCompaction checkpoint comp_1 (compacting Turn 2's wire-only
	// SOUL_V2 delta out of prompt history).
	var turn2Err error
	runner.setOnWait(func(req RunExecRequest) (RunOutcome, error) {
		caller := memory.WriteCaller{
			IsAgentRun: true,
			BotID:      req.BotID,
			SessionID:  req.SessionID,
			RunID:      req.RunID,
		}
		if _, wErr := memSvc.PutBotTopic(ctx, botID, "turn2-self-note", memory.PutTopicInput{
			Description: "Self note written during turn 2",
			Type:        memory.TypeReference,
			Body:        "Self-written topic during turn 2.",
			Caller:      caller,
		}); wErr != nil {
			turn2Err = wErr
			return RunOutcome{Status: RunStatusCompleted}, nil
		}
		if _, cErr := jCoord.AppendCompaction(ctx, sessID, "Native mid-run auto compaction", "", 4096); cErr != nil {
			turn2Err = cErr
		}
		return RunOutcome{Status: RunStatusCompleted}, nil
	})
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "mc_2", Text: "Turn 2"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("SubmitMessage turn 2: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("WaitActiveRun turn 2: %v", err)
	}
	if turn2Err != nil {
		t.Fatalf("turn 2 mid-run actions failed: %v", turn2Err)
	}
	runner.setOnWait(nil)

	// Turn 3: must detect compactionAdvanced=true (NOT swallowed by post-run
	// self-memory baseline refresh) and re-emit SOUL_V2 against frozen SOUL_V1!
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "mc_3", Text: "Turn 3"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("SubmitMessage turn 3: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("WaitActiveRun turn 3: %v", err)
	}

	// Turn 4: steady state after Turn 3 re-sync -> zero redundant delta.
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "mc_4", Text: "Turn 4"}, DeliveryAuto, "user", nil); err != nil {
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
			t.Fatalf("turn %d SystemPrompt drifted from frozen SOUL_V1 prefix", i+1)
		}
	}
	if !strings.Contains(reqs[1].ContextDeltaMarkdown, "SOUL_V2 critical mid-session directive.") {
		t.Fatalf("Turn 2 expected SOUL_V2 delta, got:\n%s", reqs[1].ContextDeltaMarkdown)
	}
	for _, want := range []string{"[Ello soul update]", "SOUL_V2 critical mid-session directive."} {
		if !strings.Contains(reqs[2].ContextDeltaMarkdown, want) {
			t.Fatalf("Turn 3 after mid-run compaction+self-write dropped %q:\n%s", want, reqs[2].ContextDeltaMarkdown)
		}
	}
	if reqs[3].ContextDeltaMarkdown != "" {
		t.Fatalf("Turn 4 expected empty delta after Turn 3 compaction re-sync, got:\n%s", reqs[3].ContextDeltaMarkdown)
	}
}
