package native

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	sessionprompt "github.com/LunaY77/ello/server/biz/service/session/prompt"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

func TestNativeBuildSystemMessagesSingleSoulInjectionAndRedaction(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	pair, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "ello.sqlite")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()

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

	// Case 1: Host prompt already assembled -> SOUL.md MUST appear exactly once, zero raw secret, First Run included on Turn 1.
	msgs1 := adapter.buildSystemMessages(ctx, core.RunRequest{
		BotID:          botID,
		SystemPrompt:   assembled.PersistentText,
		FirstRunPrompt: assembled.FirstRunText,
	}, redactor)
	if len(msgs1) != 1 {
		t.Fatalf("len(msgs1) = %d, want 1", len(msgs1))
	}
	sys1 := msgs1[0].Content
	if got := strings.Count(sys1, soulMarker); got != 1 {
		t.Fatalf("SOUL marker occurrences = %d, want 1", got)
	}
	if strings.Contains(sys1, rawSecret) {
		t.Fatalf("raw secret leaked into Native system message!")
	}
	if !strings.Contains(sys1, "## First Run") {
		t.Fatalf("Turn 1 Native system message missing ## First Run")
	}

	// Case 2: Turn 2 (FirstRunPrompt empty) -> no ## First Run, still exactly 1 SOUL.md.
	msgs2 := adapter.buildSystemMessages(ctx, core.RunRequest{
		BotID:        botID,
		SystemPrompt: assembled.PersistentText,
	}, redactor)
	sys2 := msgs2[0].Content
	if strings.Contains(sys2, "## First Run") {
		t.Fatalf("Turn 2 Native system message must not include ## First Run")
	}
	if got := strings.Count(sys2, soulMarker); got != 1 {
		t.Fatalf("Turn 2 SOUL marker occurrences = %d, want 1", got)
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
