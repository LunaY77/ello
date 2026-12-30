package native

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
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	sessionprompt "github.com/LunaY77/ello/server/biz/service/session/prompt"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/provider"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

func TestNativeBuildSystemMessagesSingleSoulInjectionAndRedaction(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	pair := dal.OpenMigratedMemoryDB(t)

	memSvc, err := memory.NewService(pair, tmp, nil)
	if err != nil {
		t.Fatalf("memory.NewService: %v", err)
	}

	botID := "bot_01NATIVE"
	rawSecret := "sk-proj-native-super-secret-token-987654321"
	soulMarker := "UNIQUE_SOUL_MISSION_MARKER_285"
	soulText := "# Native Bot\n\n" + soulMarker + "\nDo not leak: " + rawSecret + "\n"

	now := pair.NowISO()
	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:        botID,
			Name:      "Native Bot",
			NameKey:   "native bot",
			CreatedAt: now,
			UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if _, err := memSvc.EnsureBotLayout(ctx, botID, soulText); err != nil {
		t.Fatalf("EnsureBotLayout: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "bots", botID, "SOUL.md"), []byte(soulText), 0o600); err != nil {
		t.Fatalf("write SOUL.md: %v", err)
	}

	reg := eventbus.NewInMemorySecretRegistry(16, 4, rawSecret)
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(reg))
	asm := sessionprompt.NewAssembler(sessionprompt.Options{
		ElloHome: tmp,
		Redactor: redactor,
	})
	assembled, err := asm.Assemble(ctx, sessionprompt.Input{
		BotID:       botID,
		BotName:     "Native Bot",
		SessionID:   "sess_01NATIVE",
		SessionKind: "home",
		HarnessID:   sse.HarnessNative,
		FirstRun:    true,
	})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}

	adapter := &Adapter{
		domain: DomainServices{Memory: memSvc},
	}

	// Case 1: Host prompt already assembled -> System message holds ONLY frozen SystemPrompt
	// (SOUL.md appears once, zero raw secret, and FirstRunPrompt/ContextDeltaMarkdown/HandoffMarkdown
	// stay strictly out of System message and ride along on the inbound user turn).
	req1 := core.RunRequest{
		BotID:                botID,
		SystemPrompt:         assembled.PersistentText,
		FirstRunPrompt:       assembled.FirstRunText,
		ContextDeltaMarkdown: "[Ello memory update]\n<<<\nAdded:\n- note\n>>>",
		HandoffMarkdown:      "## Handoff\nPrior summary",
		Inputs:               []scheduler.RunInputItem{{Text: "Hello turn 1"}},
	}
	msgs1 := adapter.buildSystemMessages(ctx, req1, redactor)
	if len(msgs1) != 1 {
		t.Fatalf("len(msgs1) = %d, want 1", len(msgs1))
	}
	sys1 := msgs1[0].Content
	if sys1 != strings.TrimSpace(assembled.PersistentText) {
		t.Fatalf("System message must equal frozen PersistentText verbatim")
	}
	if got := strings.Count(sys1, soulMarker); got != 1 {
		t.Fatalf("SOUL marker occurrences = %d, want 1", got)
	}
	if strings.Contains(sys1, rawSecret) {
		t.Fatalf("raw secret leaked into Native system message!")
	}
	for _, forbiddenInSys := range []string{"## First Run", "[Ello memory update]", "## Handoff"} {
		if strings.Contains(sys1, forbiddenInSys) {
			t.Fatalf("Native system message must NOT contain turn-scoped block %q", forbiddenInSys)
		}
	}
	_, turn1UserText := prepareNativeTurnInput(req1)
	for _, wantInUser := range []string{"<ello_first_run>", "## First Run", "[Ello memory update]", "## Handoff", "Hello turn 1"} {
		if !strings.Contains(turn1UserText, wantInUser) {
			t.Fatalf("Turn 1 inbound user text missing %q:\n%s", wantInUser, turn1UserText)
		}
	}

	// Case 2: Turn 2 -> System message stays 100% byte-for-byte identical to Turn 1.
	msgs2 := adapter.buildSystemMessages(ctx, core.RunRequest{
		BotID:                botID,
		SystemPrompt:         assembled.PersistentText,
		ContextDeltaMarkdown: "[Ello soul update]\n<<<\nUpdated soul\n>>>",
	}, redactor)
	sys2 := msgs2[0].Content
	if sys2 != sys1 {
		t.Fatalf("Turn 2 Native system message drifted from Turn 1 frozen prefix")
	}

	// Case 3: Standalone caller with empty SystemPrompt falls back to redacted SOUL.md (zero raw secret).
	msgsFallback := adapter.buildSystemMessages(ctx, core.RunRequest{
		BotID: botID,
	}, redactor)
	if len(msgsFallback) != 1 {
		t.Fatalf("len(msgsFallback) = %d, want 1", len(msgsFallback))
	}
	sysFallback := msgsFallback[0].Content
	if got := strings.Count(sysFallback, soulMarker); got != 1 {
		t.Fatalf("fallback SOUL marker occurrences = %d, want 1", got)
	}
	if strings.Contains(sysFallback, rawSecret) {
		t.Fatalf("raw secret leaked in fallback SOUL read!")
	}
}

func TestNativeRecordsToAgentMessagesInjectsBtwBranchBoundary(t *testing.T) {
	t.Parallel()
	boundaryText := sessjournal.FormatBtwBranchBoundary("sess_parent_1", 4, "Review backoff formula")
	boundaryRaw, err := json.Marshal(map[string]any{
		"code": sessjournal.BtwBranchBoundaryNoticeCode,
		"text": boundaryText,
	})
	if err != nil {
		t.Fatalf("marshal boundary notice: %v", err)
	}

	nodes := []*model.SessionNode{
		{NodeID: "nd_p1", Seq: 1, Kind: daljournal.KindItem},
		{NodeID: "nd_b1", Seq: 2, Kind: daljournal.KindSystemNotice},
		{NodeID: "nd_s1", Seq: 3, Kind: daljournal.KindItem},
	}
	records := []*daljournal.Record{
		{
			NodeID: "nd_p1",
			Seq:    1,
			Kind:   daljournal.KindItem,
			Data:   json.RawMessage(`{"item":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Parent conclusion"}]}}`),
		},
		{
			NodeID: "nd_b1",
			Seq:    2,
			Kind:   daljournal.KindSystemNotice,
			Data:   boundaryRaw,
		},
		{
			NodeID: "nd_s1",
			Seq:    3,
			Kind:   daljournal.KindItem,
			Data:   json.RawMessage(`{"item":{"type":"message","role":"user","content":[{"type":"input_text","text":"Side question"}]}}`),
		},
	}

	msgs := recordsToAgentMessages(nodes, records)
	if len(msgs) != 3 {
		t.Fatalf("len(msgs) = %d, want 3: %+v", len(msgs), msgs)
	}
	if msgs[0].Content != "Parent conclusion" {
		t.Fatalf("msgs[0] = %q, want parent message", msgs[0].Content)
	}
	if !strings.Contains(msgs[1].Content, `<system-context type="btw.branch_boundary">`) ||
		!strings.Contains(msgs[1].Content, "[Branch Boundary]") ||
		!strings.Contains(msgs[1].Content, "sess_parent_1") {
		t.Fatalf("msgs[1] missing btw.branch_boundary context wrapper: %q", msgs[1].Content)
	}
	if msgs[2].Content != "Side question" {
		t.Fatalf("msgs[2] = %q, want side question", msgs[2].Content)
	}
}

func TestNativeFormatContextNoticeDeduplicatesSideChatMergedXML(t *testing.T) {
	t.Parallel()
	conclusion := "- **Core decision**: Separate writer and reader pools."
	wrappedXML := sessjournal.FormatSideChatConclusionXML("sess_side_dedup", conclusion)
	rawNotice, err := json.Marshal(map[string]any{
		"code": "side_chat.merged",
		"text": wrappedXML,
		"metadata": map[string]any{
			"side_chat_session_id": "sess_side_dedup",
			"title":                "SQLite WAL",
			"mode":                 "summary",
			"turns_merged":         4,
			"conclusion":           conclusion,
		},
	})
	if err != nil {
		t.Fatalf("marshal merged notice: %v", err)
	}

	nodes := []*model.SessionNode{
		{NodeID: "nd_m1", Seq: 1, Kind: daljournal.KindSystemNotice},
	}
	records := []*daljournal.Record{
		{NodeID: "nd_m1", Seq: 1, Kind: daljournal.KindSystemNotice, Data: rawNotice},
	}

	msgs := recordsToAgentMessages(nodes, records)
	if len(msgs) != 1 {
		t.Fatalf("len(msgs) = %d, want 1", len(msgs))
	}
	got := msgs[0].Content
	if count := strings.Count(got, conclusion); count != 1 {
		t.Fatalf("expected merged conclusion injected exactly once, got %d occurrences in %q", count, got)
	}
	if !strings.Contains(got, `<side_chat_conclusion session_id="sess_side_dedup">`) {
		t.Fatalf("expected canonical <side_chat_conclusion> tag preserved, got %q", got)
	}
}

func TestClassifyAgentErrorAll16Kinds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		kind      agent.ErrorKind
		wantCode  string
		wantStage errno.Stage
	}{
		{agent.ErrKindAuth, errno.HarnessAuthRequired.Code, errno.StageHarnessExec},
		{agent.ErrKindConfig, errno.HarnessAuthRequired.Code, errno.StageHarnessExec},
		{agent.ErrKindRateLimited, errno.UpstreamRateLimited.Code, errno.StageHarnessExec},
		{agent.ErrKindContextOverflow, errno.HarnessContextOverflow.Code, errno.StageHarnessExec},
		{agent.ErrKindSecurity, errno.HarnessPolicyViolation.Code, errno.StagePolicyGuard},
		{agent.ErrKindCancelled, errno.SessionRunCancelled.Code, errno.StageHarnessExec},
		{agent.ErrKindTool, errno.HarnessExecutionError.Code, errno.StageToolCall},
		{agent.ErrKindToolTimeout, errno.HarnessExecutionError.Code, errno.StageToolCall},
		{agent.ErrKindToolRetryExhausted, errno.HarnessExecutionError.Code, errno.StageToolCall},
		{agent.ErrKindTimeout, errno.HarnessExecutionError.Code, errno.StageHarnessExec},
		{agent.ErrKindProvider, errno.HarnessExecutionError.Code, errno.StageHarnessExec},
		{agent.ErrKindIncompleteResponse, errno.HarnessExecutionError.Code, errno.StageHarnessExec},
		{agent.ErrKindRunLimit, errno.HarnessExecutionError.Code, errno.StageHarnessExec},
		{agent.ErrKindLoopDetected, errno.HarnessExecutionError.Code, errno.StageHarnessExec},
		{agent.ErrKindCompaction, errno.HarnessExecutionError.Code, errno.StageHarnessExec},
		{agent.ErrKindMCP, errno.HarnessExecutionError.Code, errno.StageHarnessExec},
	}

	for _, tc := range cases {
		t.Run(string(tc.kind), func(t *testing.T) {
			rtErr := &agent.RuntimeError{
				Kind:       tc.kind,
				Message:    "simulated " + string(tc.kind),
				Retryable:  tc.kind == agent.ErrKindRateLimited,
				RetryAfter: 15 * time.Second,
			}
			got := classifyAgentError(rtErr, "safe message")
			if got == nil {
				t.Fatal("classifyAgentError returned nil")
			}
			if got.Code() != tc.wantCode {
				t.Fatalf("kind %s code = %q, want %q", tc.kind, got.Code(), tc.wantCode)
			}
			diag := got.Diagnosis()
			if diag.Stage != tc.wantStage || diag.Reason != string(tc.kind) || diag.Provider != "native" {
				t.Fatalf("kind %s diagnosis = %+v", tc.kind, diag)
			}
			if hdr, ok := got.RetryAfterHeader(); !ok || hdr != "15" {
				t.Fatalf("kind %s RetryAfterHeader = (%q, %v), want (15, true)", tc.kind, hdr, ok)
			}
		})
	}
}

func TestNativeCacheControl20xDeterminismAndBuiltinMemorySearch(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	pair := dal.OpenMigratedMemoryDB(t)
	memSvc, err := memory.NewService(pair, tmp, nil)
	if err != nil {
		t.Fatalf("memory.NewService: %v", err)
	}

	botID := "bot_01NAT_DET"
	projID := "proj_01NAT_DET"
	now := pair.NowISO()
	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: botID, Name: "Det Bot", NameKey: "det bot", CreatedAt: now, UpdatedAt: now,
		}); cErr != nil {
			return nil, cErr
		}
		if cErr := tx.Project.WithContext(ctx).Create(&model.Project{
			ID: projID, Name: "ello", RootPath: tmp, DefaultBotID: &botID, CreatedAt: now, UpdatedAt: now,
		}); cErr != nil {
			return nil, cErr
		}
		if cErr := tx.Session.WithContext(ctx).Create(&model.Session{
			ID: "sess_det_1", SessionKind: "project", BotID: botID, ProjectID: &projID,
			HarnessID: string(sse.HarnessNative), CreatedAt: now, UpdatedAt: now,
		}); cErr != nil {
			return nil, cErr
		}
		return nil, tx.Run.WithContext(ctx).Create(&model.Run{
			ID: "run_det_1", SessionID: "sess_det_1", BotID: botID,
			HarnessID: string(sse.HarnessNative), Status: "running", TriggerKind: "user", CreatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed bot and project: %v", err)
	}
	if _, err := memSvc.EnsureBotLayout(ctx, botID, "# Det Bot\n"); err != nil {
		t.Fatalf("EnsureBotLayout: %v", err)
	}

	script := provider.NewScriptedProvider(
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{
					Index:          0,
					ID:             "tc_w1",
					Name:           "memory_write",
					ArgumentsDelta: `{"name":"wal-rule","description":"SQLite WAL rule","type":"project","body":"Separate WriterDB and ReaderDB pools","scope":"bot"}`,
				}},
				{ToolCallDelta: &agent.ToolCallDelta{
					Index:          1,
					ID:             "tc_w2",
					Name:           "memory_write",
					ArgumentsDelta: `{"name":"proj-arch","description":"Project transport","type":"project","body":"Always use standard.NewTransporter","scope":"project"}`,
				}},
				{StopReason: agent.StopReasonToolUse, Done: true},
			},
		},
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{
					Index:          0,
					ID:             "tc_s1",
					Name:           "memory_search",
					ArgumentsDelta: `{"query":"WriterDB","scope":"bot","limit":5}`,
				}},
				{ToolCallDelta: &agent.ToolCallDelta{
					Index:          1,
					ID:             "tc_s2",
					Name:           "memory_search",
					ArgumentsDelta: `{"query":"NewTransporter","scope":"project","limit":5}`,
				}},
				{StopReason: agent.StopReasonToolUse, Done: true},
			},
		},
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "Verified memory_search."},
				{Usage: &agent.Usage{InputTokens: 100, OutputTokens: 20}, StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
	)

	resolved := provider.ResolvedModel{
		Provider: script,
		Profile: provider.ModelProfile{
			Name:            "claude-sonnet-4-5",
			Vendor:          provider.VendorAnthropic,
			APIModel:        "claude-sonnet-4-5",
			ContextWindow:   200000,
			MaxOutputTokens: 4096,
		},
	}
	adapter := NewAdapter(Options{
		ElloHome:        tmp,
		DB:              pair,
		Domain:          DomainServices{Memory: memSvc},
		Resolver:        provider.StaticResolver{Model: resolved},
		Catalog:         &ModelCatalog{},
		DefaultWorkDir:  tmp,
		AllowFullAccess: true,
	})

	runReq := core.RunRequest{
		RunID:                "run_det_1",
		SessionID:            "sess_det_1",
		BotID:                botID,
		ProjectID:            projID,
		HarnessID:            sse.HarnessNative,
		Model:                "claude-sonnet-4-5",
		SystemPrompt:         "FROZEN_NATIVE_SYSTEM_PROMPT",
		ContextDeltaMarkdown: "[Ello memory update]\n<<<\nAdded:\n- external note\n>>>",
		Inputs:               []scheduler.RunInputItem{{InputID: "in_det_1", Text: "Run memory tools"}},
		Boundary:             core.ExecutionBoundary{CWD: tmp, Roots: []string{tmp}, AllowFullAccess: true},
	}

	// Verify 20 consecutive tool registry + system message serializations produce 100% identical bytes.
	var baselineBytes string
	for iter := range 20 {
		reg, bErr := adapter.buildToolRegistry(runReq, tmp, adapter.redactor, resolved, nil, nil)
		if bErr != nil {
			t.Fatalf("iter %d buildToolRegistry: %v", iter, bErr)
		}
		sysMsgs := adapter.buildSystemMessages(ctx, runReq, adapter.redactor)
		raw, mErr := json.Marshal(struct {
			System []agent.Message        `json:"system"`
			Tools  []agent.ToolDefinition `json:"tools"`
		}{
			System: sysMsgs,
			Tools:  reg.Definitions(),
		})
		if mErr != nil {
			t.Fatalf("iter %d marshal: %v", iter, mErr)
		}
		if iter == 0 {
			baselineBytes = string(raw)
			continue
		}
		if string(raw) != baselineBytes {
			t.Fatalf("Native tool/system serialization drifted at iter %d:\ngot:  %s\nwant: %s", iter, raw, baselineBytes)
		}
	}

	h, err := adapter.Start(ctx, runReq)
	if err != nil {
		t.Fatalf("adapter.Start: %v", err)
	}
	out, err := h.Wait(ctx)
	if err != nil || out.Status != scheduler.RunStatusCompleted {
		t.Fatalf("adapter.Wait: out=%+v err=%v", out, err)
	}

	reqs := script.Requests()
	if len(reqs) != 3 {
		t.Fatalf("expected 3 provider requests, got %d", len(reqs))
	}
	for i, pr := range reqs {
		if pr.CacheControl == nil || pr.CacheControl.Type != "ephemeral" {
			t.Fatalf("request[%d] missing ephemeral CacheControl: %+v", i, pr.CacheControl)
		}
		if len(pr.Messages) == 0 || pr.Messages[0].Role != agent.RoleSystem || pr.Messages[0].Content != "FROZEN_NATIVE_SYSTEM_PROMPT" {
			t.Fatalf("request[%d] system prefix drifted: %+v", i, pr.Messages)
		}
	}
	// ContextDeltaMarkdown rode along on the first user message, not System.
	if !strings.Contains(reqs[0].Messages[1].Content, "[Ello memory update]") ||
		!strings.Contains(reqs[0].Messages[1].Content, "Run memory tools") {
		t.Fatalf("expected ContextDeltaMarkdown prepended to user message: %q", reqs[0].Messages[1].Content)
	}
	// Verify both bot and project memory_search tool calls returned matching snippets.
	var searchOutputs strings.Builder
	for _, m := range reqs[2].Messages {
		if m.Role == agent.RoleTool && m.ToolName == "memory_search" {
			searchOutputs.WriteString(m.Text())
			searchOutputs.WriteByte('\n')
		}
	}
	for _, want := range []string{"wal-rule", "WriterDB", "proj-arch", "NewTransporter"} {
		if !strings.Contains(searchOutputs.String(), want) {
			t.Fatalf("memory_search output missing %q:\n%s", want, searchOutputs.String())
		}
	}
}
