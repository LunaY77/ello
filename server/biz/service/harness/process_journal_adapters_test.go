package harness_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/harness/agy"
	"github.com/LunaY77/ello/server/biz/service/harness/claude"
	"github.com/LunaY77/ello/server/biz/service/harness/codex"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/harness/native"
	"github.com/LunaY77/ello/server/biz/service/permission"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/provider"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

type adapterJournalFixture struct {
	pair  *dal.DBPair
	store *daljournal.Store
	coord *sessjournal.Coordinator
	dir   string
}

func newAdapterJournalFixture(t *testing.T) *adapterJournalFixture {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	pair, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "harness-journal.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = pair.Close() })

	store, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(tmp, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	coord := sessjournal.NewCoordinator(pair, store)

	now := pair.NowISO()
	if err := pair.WriterDB.Create(&model.Bot{
		ID:               "bot_hj_1",
		Name:             "hj-bot",
		NameKey:          "hj-bot",
		DefaultHarnessID: "claude",
		Enabled:          1,
		Revision:         1,
		CreatedAt:        now,
		UpdatedAt:        now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	return &adapterJournalFixture{pair: pair, store: store, coord: coord, dir: tmp}
}

func (fx *adapterJournalFixture) seedSession(t *testing.T, sessionID string, harnessID sse.HarnessID) {
	t.Helper()
	ctx := context.Background()
	now := fx.pair.NowISO()
	if err := fx.pair.WriterDB.Create(&model.Session{
		ID:          sessionID,
		SessionKind: "project",
		BotID:       "bot_hj_1",
		HarnessID:   string(harnessID),
		Title:       "Session " + sessionID,
		Revision:    1,
		CreatedAt:   now,
		UpdatedAt:   now,
	}).Error; err != nil {
		t.Fatalf("seed session %s: %v", sessionID, err)
	}
	if _, err := fx.coord.InitSession(ctx, sessionID, fx.dir, string(harnessID), "", nil, nil); err != nil {
		t.Fatalf("InitSession %s: %v", sessionID, err)
	}
}

func (fx *adapterJournalFixture) seedRun(t *testing.T, runID, sessionID string, harnessID sse.HarnessID) {
	t.Helper()
	now := fx.pair.NowISO()
	if err := fx.pair.WriterDB.Create(&model.Run{
		ID:          runID,
		SessionID:   sessionID,
		BotID:       "bot_hj_1",
		HarnessID:   string(harnessID),
		Status:      "running",
		TriggerKind: "user",
		CreatedAt:   now,
	}).Error; err != nil {
		t.Fatalf("seed run %s: %v", runID, err)
	}
}

type journalItemSummary struct {
	Seq      int64
	ItemType string
	Role     string
	Text     string
	CallID   string
	Name     string
	Outcome  string
	Usage    *sessjournal.ItemUsage
}

func readSessionItemSummaries(t *testing.T, coord *sessjournal.Coordinator, sessionID string) []journalItemSummary {
	t.Helper()
	nodes, recs, err := coord.ReadActiveRecords(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("ReadActiveRecords(%s): %v", sessionID, err)
	}
	var out []journalItemSummary
	for i, n := range nodes {
		if n.Kind != daljournal.KindItem {
			continue
		}
		var env struct {
			Item struct {
				Type    string `json:"type"`
				Role    string `json:"role"`
				CallID  string `json:"call_id"`
				Name    string `json:"name"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
				Summary []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"summary"`
			} `json:"item"`
			Meta struct {
				Outcome string                 `json:"outcome"`
				Usage   *sessjournal.ItemUsage `json:"usage"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(recs[i].Data, &env); err != nil {
			t.Fatalf("unmarshal record seq=%d: %v", n.Seq, err)
		}
		s := journalItemSummary{
			Seq:      n.Seq,
			ItemType: env.Item.Type,
			Role:     env.Item.Role,
			CallID:   env.Item.CallID,
			Name:     env.Item.Name,
			Outcome:  env.Meta.Outcome,
			Usage:    env.Meta.Usage,
		}
		switch env.Item.Type {
		case "reasoning":
			if len(env.Item.Summary) > 0 {
				s.Text = env.Item.Summary[0].Text
			}
		case "message":
			if len(env.Item.Content) > 0 {
				s.Text = env.Item.Content[0].Text
			}
		}
		out = append(out, s)
	}
	return out
}

func TestClaudeAdapterPersistsOrderedProcessJournalAndRedactsSecrets(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	fx := newAdapterJournalFixture(t)
	fx.seedSession(t, "sess_claude_pj", sse.HarnessClaude)
	fx.seedRun(t, "run_claude_pj_1", "sess_claude_pj", sse.HarnessClaude)

	redactor := eventbus.NewSecretRedactor()
	adapter := claude.NewAdapter(claude.Options{
		Binary:             "claude",
		CmdFactory:         helperCmdFactory("claude-ok"),
		JournalCoordinator: fx.coord,
		Redactor:           redactor,
		ConfigDir:          t.TempDir(),
		LookupEnv:          func(string) string { return "" },
	})
	bridge := &core.PermissionApprovalBridge{
		Engine: permission.NewEngine(nil, nil),
		InteractiveApprover: func(_ context.Context, _ core.ApprovalRequest) (core.ApprovalDecision, error) {
			return core.ApprovalDecision{Approved: true, Reason: "approved"}, nil
		},
	}

	h, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_claude_pj_1",
		SessionID:      "sess_claude_pj",
		BotID:          "bot_hj_1",
		Model:          "claude-sonnet-4-6",
		PermissionMode: permission.ModeAcceptEdits,
		Inputs:         []scheduler.RunInputItem{{Text: "Run echo"}},
		Boundary:       core.ExecutionBoundary{CWD: fx.dir},
		Approval:       bridge,
		Redactor:       redactor,
	})
	if err != nil {
		t.Fatalf("claude Start: %v", err)
	}
	out, err := h.Wait(ctx)
	if err != nil || out.Status != scheduler.RunStatusCompleted {
		t.Fatalf("claude Wait: out=%+v err=%v", out, err)
	}
	if !out.AssistantPersisted {
		t.Fatal("expected AssistantPersisted=true for claude run")
	}

	items := readSessionItemSummaries(t, fx.coord, "sess_claude_pj")
	wantTypes := []string{"reasoning", "function_call", "function_call_output", "message"}
	if len(items) != len(wantTypes) {
		t.Fatalf("claude journal items = %+v, want %v", items, wantTypes)
	}
	for i, wt := range wantTypes {
		if items[i].ItemType != wt {
			t.Fatalf("claude item[%d].ItemType = %q, want %q", i, items[i].ItemType, wt)
		}
	}
	if items[0].Text != "analyzing task" {
		t.Fatalf("claude reasoning = %q, want analyzing task", items[0].Text)
	}
	if items[1].CallID != "tu_1" || items[1].Name != "bash" {
		t.Fatalf("claude function_call = %+v", items[1])
	}
	if items[2].CallID != "tu_1" || items[2].Outcome != "success" {
		t.Fatalf("claude function_call_output = %+v", items[2])
	}
	if items[3].Text != "Done: " || items[3].Usage == nil || items[3].Usage.InputTokens != 120 || items[3].Usage.OutputTokens != 45 {
		t.Fatalf("claude final message = %+v", items[3])
	}

	jPath, err := fx.store.SessionPath("sess_claude_pj")
	if err != nil {
		t.Fatalf("SessionPath: %v", err)
	}
	raw, err := os.ReadFile(jPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if strings.Contains(string(raw), "sk-proj-1234567890abcdefghijklmnop") {
		t.Fatalf("raw secret leaked into claude .v4.jsonl:\n%s", string(raw))
	}
}

func TestCodexAdapterPersistsPhasedProcessJournal(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	fx := newAdapterJournalFixture(t)
	fx.seedSession(t, "sess_codex_pj", sse.HarnessCodex)
	fx.seedRun(t, "run_codex_pj_1", "sess_codex_pj", sse.HarnessCodex)

	adapter := codex.NewAdapter(codex.Options{
		Binary:             "codex",
		CmdFactory:         helperCmdFactory("codex-phased"),
		JournalCoordinator: fx.coord,
		ConfigDir:          t.TempDir(),
		LookupEnv:          func(string) string { return "" },
	})
	h, err := adapter.Start(ctx, core.RunRequest{
		RunID:     "run_codex_pj_1",
		SessionID: "sess_codex_pj",
		BotID:     "bot_hj_1",
		Model:     "gpt-5.4",
		Inputs:    []scheduler.RunInputItem{{Text: "multi-step"}},
		Boundary:  core.ExecutionBoundary{CWD: fx.dir},
	})
	if err != nil {
		t.Fatalf("codex Start: %v", err)
	}
	out, err := h.Wait(ctx)
	if err != nil || out.Status != scheduler.RunStatusCompleted {
		t.Fatalf("codex Wait: out=%+v err=%v", out, err)
	}
	if !out.AssistantPersisted {
		t.Fatal("expected AssistantPersisted=true for codex run")
	}

	items := readSessionItemSummaries(t, fx.coord, "sess_codex_pj")
	wantTypes := []string{
		"reasoning",            // plan-0
		"message",              // text-0 (commentary)
		"function_call",        // cmd_1
		"function_call_output", // cmd_1
		"reasoning",            // plan-1
		"message",              // text-1 (commentary)
		"function_call",        // cmd_2
		"function_call_output", // cmd_2
		"message",              // text-2 (final)
	}
	if len(items) != len(wantTypes) {
		t.Fatalf("codex journal items count = %d, want %d; items=%+v", len(items), len(wantTypes), items)
	}
	for i, wt := range wantTypes {
		if items[i].ItemType != wt {
			t.Fatalf("codex item[%d].ItemType = %q, want %q", i, items[i].ItemType, wt)
		}
	}
	if items[0].Text != "plan-0" || items[1].Text != "text-0" || items[4].Text != "plan-1" || items[5].Text != "text-1" || items[8].Text != "text-2" {
		t.Fatalf("unexpected codex chronological content: %+v", items)
	}
}

func TestAgyAdapterPersistsProcessJournalIsolatesLoadReplayAndHandlesCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	fx := newAdapterJournalFixture(t)

	// 1. Interleaved thinking -> commentary -> tool_call -> tool_output -> thinking -> final answer.
	fx.seedSession(t, "sess_agy_pj_1", sse.HarnessAgy)
	fx.seedRun(t, "run_agy_pj_1", "sess_agy_pj_1", sse.HarnessAgy)
	adapter := agy.NewAdapter(agy.Options{
		Binary:             "agy",
		CmdFactory:         helperCmdFactory("agy-acp-perm-options"),
		DisableLiveProbe:   true,
		JournalCoordinator: fx.coord,
	})
	defer func() { _ = adapter.Close() }()

	bridge := &core.PermissionApprovalBridge{
		Engine: permission.NewEngine(nil, nil),
		InteractiveApprover: func(_ context.Context, _ core.ApprovalRequest) (core.ApprovalDecision, error) {
			return core.ApprovalDecision{Approved: true}, nil
		},
	}
	h, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_agy_pj_1",
		SessionID:      "sess_agy_pj_1",
		BotID:          "bot_hj_1",
		PermissionMode: permission.ModeAcceptEdits,
		Inputs:         []scheduler.RunInputItem{{Text: "run echo ok"}},
		Boundary:       core.ExecutionBoundary{CWD: fx.dir},
		Approval:       bridge,
	})
	if err != nil {
		t.Fatalf("agy Start: %v", err)
	}
	out, err := h.Wait(ctx)
	if err != nil || out.Status != scheduler.RunStatusCompleted {
		t.Fatalf("agy Wait: out=%+v err=%v", out, err)
	}
	if !out.AssistantPersisted {
		t.Fatal("expected AssistantPersisted=true for agy run")
	}

	items := readSessionItemSummaries(t, fx.coord, "sess_agy_pj_1")
	wantTypes := []string{"reasoning", "message", "function_call", "function_call_output", "reasoning", "message"}
	if len(items) != len(wantTypes) {
		t.Fatalf("agy journal items = %+v, want %v", items, wantTypes)
	}
	for i, wt := range wantTypes {
		if items[i].ItemType != wt {
			t.Fatalf("agy item[%d].ItemType = %q, want %q", i, items[i].ItemType, wt)
		}
	}
	if items[0].Text != "think-0" || items[1].Text != "pre-tool|" || items[2].CallID != "tc_1" || items[3].CallID != "tc_1" || items[4].Text != "think-1" || !strings.HasPrefix(items[5].Text, "RES=") {
		t.Fatalf("unexpected agy chronological content: %+v", items)
	}

	// 2. Multi-turn LoadSession replay isolation: historical notifications during
	//    session/load must never be persisted to .v4.jsonl.
	fx.seedSession(t, "sess_agy_pj_replay", sse.HarnessAgy)
	fx.seedRun(t, "run_agy_pj_2", "sess_agy_pj_replay", sse.HarnessAgy)
	replayAdapter := agy.NewAdapter(agy.Options{
		Binary:             "agy",
		CmdFactory:         helperCmdFactory("agy-acp-load-replay"),
		DisableLiveProbe:   true,
		JournalCoordinator: fx.coord,
	})
	defer func() { _ = replayAdapter.Close() }()

	prevRef := "acp_prev_session_1"
	h2, err := replayAdapter.Start(ctx, core.RunRequest{
		RunID:      "run_agy_pj_2",
		SessionID:  "sess_agy_pj_replay",
		BotID:      "bot_hj_1",
		HarnessRef: &prevRef,
		Inputs:     []scheduler.RunInputItem{{Text: "turn 2"}},
		Boundary:   core.ExecutionBoundary{CWD: fx.dir},
	})
	if err != nil {
		t.Fatalf("agy replay Start: %v", err)
	}
	out2, err := h2.Wait(ctx)
	if err != nil || out2.Status != scheduler.RunStatusCompleted {
		t.Fatalf("agy replay Wait: out=%+v err=%v", out2, err)
	}
	if !out2.AssistantPersisted {
		t.Fatal("expected AssistantPersisted=true on resumed AGY turn")
	}
	replayItems := readSessionItemSummaries(t, fx.coord, "sess_agy_pj_replay")
	if len(replayItems) != 1 || replayItems[0].ItemType != "message" || replayItems[0].Text != "FRESH_TURN_2_REPLY" {
		t.Fatalf("expected only fresh turn 2 reply without historical replay in journal, got %+v", replayItems)
	}

	// 3. Cancelled AGY run still flushes partial streamed text to .v4.jsonl.
	fx.seedSession(t, "sess_agy_pj_cancel", sse.HarnessAgy)
	fx.seedRun(t, "run_agy_pj_cancel", "sess_agy_pj_cancel", sse.HarnessAgy)
	cancelAdapter := agy.NewAdapter(agy.Options{
		Binary:             "agy",
		CmdFactory:         helperCmdFactory("agy-acp-concurrent"),
		DisableLiveProbe:   true,
		JournalCoordinator: fx.coord,
	})
	defer func() { _ = cancelAdapter.Close() }()

	sawWaiting := make(chan struct{}, 1)
	sink := &recordingSink{
		onEvent: func(ev sse.StreamEvent) {
			if ev.Event == sse.EventTextDelta && strings.Contains(eventDelta(ev), "WAITING:") {
				select {
				case sawWaiting <- struct{}{}:
				default:
				}
			}
		},
	}
	h3, err := cancelAdapter.Start(ctx, core.RunRequest{
		RunID:     "run_agy_pj_cancel",
		SessionID: "sess_agy_pj_cancel",
		BotID:     "bot_hj_1",
		Inputs:    []scheduler.RunInputItem{{Text: "WAIT_CANCEL"}},
		Boundary:  core.ExecutionBoundary{CWD: fx.dir},
		EventSink: sink,
	})
	if err != nil {
		t.Fatalf("agy cancel Start: %v", err)
	}
	select {
	case <-sawWaiting:
	case <-ctx.Done():
		t.Fatal("timed out waiting for AGY partial text before cancel")
	}
	if err := h3.Cancel(ctx); err != nil {
		t.Fatalf("agy Cancel: %v", err)
	}
	out3, err := h3.Wait(ctx)
	if err != nil || out3.Status != scheduler.RunStatusCancelled {
		t.Fatalf("agy cancel Wait: out=%+v err=%v", out3, err)
	}
	if !out3.AssistantPersisted {
		t.Fatal("expected partial AGY text to be persisted on cancel")
	}
	cancelItems := readSessionItemSummaries(t, fx.coord, "sess_agy_pj_cancel")
	if len(cancelItems) != 1 || cancelItems[0].ItemType != "message" || !strings.HasPrefix(cancelItems[0].Text, "WAITING:") {
		t.Fatalf("expected persisted partial text on cancelled AGY run, got %+v", cancelItems)
	}
}

func TestNativeAdapterNoReplySilenceAndNormalTextPersistence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	fx := newAdapterJournalFixture(t)
	fx.seedSession(t, "sess_native_nr_silent", sse.HarnessNative)
	fx.seedRun(t, "run_native_nr_1", "sess_native_nr_silent", sse.HarnessNative)
	fx.seedSession(t, "sess_native_nr_prose", sse.HarnessNative)
	fx.seedRun(t, "run_native_nr_2", "sess_native_nr_prose", sse.HarnessNative)

	script := provider.NewScriptedProvider(
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "  NO_REPLY\n"},
				{Usage: &agent.Usage{InputTokens: 10, OutputTokens: 3}, StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "Normal answer mentioning NO_REPLY in prose."},
				{Usage: &agent.Usage{InputTokens: 10, OutputTokens: 8}, StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
	)
	adapter := native.NewAdapter(native.Options{
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Profile:  provider.ModelProfile{Name: "test-model", Vendor: provider.VendorOpenAI, APIModel: "test-model"},
				Provider: script,
			},
		},
		DB:                 fx.pair,
		JournalCoordinator: fx.coord,
		DefaultWorkDir:     fx.dir,
	})

	// 1. Exact NO_REPLY skips persisting a visible assistant message node and sets Silent=true.
	h1, err := adapter.Start(ctx, core.RunRequest{
		RunID:     "run_native_nr_1",
		SessionID: "sess_native_nr_silent",
		BotID:     "bot_hj_1",
		Inputs:    []scheduler.RunInputItem{{Text: "Stay quiet if no reply needed"}},
		Boundary:  core.ExecutionBoundary{CWD: fx.dir},
	})
	if err != nil {
		t.Fatalf("native Start(silent): %v", err)
	}
	out1, err := h1.Wait(ctx)
	if err != nil || out1.Status != scheduler.RunStatusCompleted {
		t.Fatalf("native Wait(silent): out=%+v err=%v", out1, err)
	}
	if !out1.Silent || out1.AssistantPersisted {
		t.Fatalf("expected Silent=true and AssistantPersisted=false for NO_REPLY, got %+v", out1)
	}
	if items := readSessionItemSummaries(t, fx.coord, "sess_native_nr_silent"); len(items) != 0 {
		t.Fatalf("expected 0 visible assistant items for exact NO_REPLY, got %+v", items)
	}

	// 2. Normal response mentioning NO_REPLY must still be persisted intact.
	h2, err := adapter.Start(ctx, core.RunRequest{
		RunID:     "run_native_nr_2",
		SessionID: "sess_native_nr_prose",
		BotID:     "bot_hj_1",
		Inputs:    []scheduler.RunInputItem{{Text: "Explain NO_REPLY"}},
		Boundary:  core.ExecutionBoundary{CWD: fx.dir},
	})
	if err != nil {
		t.Fatalf("native Start(prose): %v", err)
	}
	out2, err := h2.Wait(ctx)
	if err != nil || out2.Status != scheduler.RunStatusCompleted {
		t.Fatalf("native Wait(prose): out=%+v err=%v", out2, err)
	}
	if out2.Silent || !out2.AssistantPersisted {
		t.Fatalf("expected Silent=false and AssistantPersisted=true for normal prose, got %+v", out2)
	}
	items2 := readSessionItemSummaries(t, fx.coord, "sess_native_nr_prose")
	if len(items2) != 1 || !strings.Contains(items2[0].Text, "Normal answer mentioning NO_REPLY in prose.") {
		t.Fatalf("expected persisted assistant prose item, got %+v", items2)
	}
}
