package memory_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/pkg/constants"
)

func TestFTS5Tokenizer12QueryRecallAndMixedCJKCode(t *testing.T) {
	svc, pair, _ := openTestMemoryService(t)
	ctx := context.Background()
	const botID = "bot_fts_12queries"
	seedBotRow(t, pair, botID)
	if _, err := svc.EnsureBotLayout(ctx, botID, "# FTS Bot\n"); err != nil {
		t.Fatalf("EnsureBotLayout: %v", err)
	}

	docs := []struct {
		topic string
		desc  string
		body  string
	}{
		{
			topic: "feishu-auth",
			desc:  "飞书鉴权与连接器配置",
			body:  "飞书企业自建应用走 tenant_access_token 鉴权，并记录回放防重放窗口。",
		},
		{
			topic: "go-memory-fts",
			desc:  "纯 Go 内存与 SQLite FTS5 中文分词设计",
			body:  "后端使用Go编写，内存控制严格，采用纯 Go SQLite FTS5 中文分词与并发读写双池架构。",
		},
		{
			topic: "build-and-pr",
			desc:  "构建标志与合并记录",
			body:  "PR #440 锁定 CGO_ENABLED=0 静态构建，代码位于 server/biz/service/agent，事件等待表为 event_waits，并接入 SpanAttributeRedactor 脱敏。",
		},
	}
	for _, d := range docs {
		if _, err := svc.PutBotTopic(ctx, botID, d.topic, memory.PutTopicInput{
			Description: d.desc,
			Type:        memory.TypeReference,
			Body:        d.body,
		}); err != nil {
			t.Fatalf("PutBotTopic %s: %v", d.topic, err)
		}
	}

	// Verify CJK + ASCII mixed tokenization emits expected unigrams, bigrams, and ASCII subword.
	mixedTokens := memory.TokenizeForIndex("使用Go编写")
	for _, wantTok := range []string{"使用", "使", "用", "go", "编写", "编", "写"} {
		if !strings.Contains(" "+mixedTokens+" ", " "+wantTok+" ") {
			t.Fatalf("TokenizeForIndex(\"使用Go编写\") = %q, missing token %q", mixedTokens, wantTok)
		}
	}

	cases := []struct {
		query     string
		wantTopic string
	}{
		{query: "飞书", wantTopic: "feishu-auth"},
		{query: "鉴权", wantTopic: "feishu-auth"},
		{query: "内存", wantTopic: "go-memory-fts"},
		{query: "Go", wantTopic: "go-memory-fts"},
		{query: "飞书鉴权", wantTopic: "feishu-auth"},
		{query: "并发读写", wantTopic: "go-memory-fts"},
		{query: "PR #440", wantTopic: "build-and-pr"},
		{query: "CGO_ENABLED=0", wantTopic: "build-and-pr"},
		{query: "biz/service/agent", wantTopic: "build-and-pr"},
		{query: "event_waits", wantTopic: "build-and-pr"},
		{query: "SpanAttributeRedactor", wantTopic: "build-and-pr"},
		{query: "SQLite FTS5 中文分词", wantTopic: "go-memory-fts"},
	}

	hits := 0
	for _, tc := range cases {
		res, err := svc.SearchMemory(ctx, memory.SearchMemoryInput{
			Scope: "bot",
			BotID: botID,
			Query: tc.query,
			Limit: 5,
		})
		if err != nil {
			t.Fatalf("SearchMemory(%q) error: %v", tc.query, err)
		}
		matched := false
		for _, item := range res.Items {
			if item.Topic == tc.wantTopic {
				matched = true
				if item.L0Summary == "" || item.Kind != "memory" || item.Status != "active" {
					t.Fatalf("SearchMemory(%q) missing progressive disclosure fields: %+v", tc.query, item)
				}
				break
			}
		}
		if !matched {
			t.Errorf("query %q failed to hit expected topic %q; got items=%+v", tc.query, tc.wantTopic, res.Items)
			continue
		}
		hits++
	}
	if hits != 12 {
		t.Fatalf("expected 12/12 FTS5 query recall, got %d/12", hits)
	}
}

func TestChunkMarkdownPreservesCodeFencesAndL0L1Caps(t *testing.T) {
	codeBlock := "```go\n" + strings.Repeat("fmt.Println(\"keep fence intact\")\n", 45) + "```"
	body := "# Overview\n\nIntro paragraph explaining architecture.\n\n## Code Sample\n\n" + codeBlock + "\n\n## Tail\n\nClosing summary paragraph."

	chunks := memory.ChunkMarkdown(body)
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks for large document, got %d", len(chunks))
	}
	for i, ch := range chunks {
		fenceCount := strings.Count(ch.RawText, "```")
		if fenceCount%2 != 0 {
			t.Fatalf("chunk %d split inside fenced code block:\n%s", i, ch.RawText)
		}
	}

	longDesc := strings.Repeat("摘要", 200)
	l0, l1 := memory.BuildL0AndL1(longDesc, body)
	if utf8.RuneCountInString(l0) > 256 {
		t.Fatalf("L0 summary rune count = %d, want <= 256", utf8.RuneCountInString(l0))
	}
	if !strings.Contains(l1, "# Overview") || !strings.Contains(l1, "## Code Sample") {
		t.Fatalf("L1 outline missing headings: %q", l1)
	}
}

func TestFTS5DeterministicRebuildMatchesTopKAndRespectsArchiveFlag(t *testing.T) {
	svc, pair, _ := openTestMemoryService(t)
	ctx := context.Background()
	const botID = "bot_fts_rebuild"
	seedBotRow(t, pair, botID)
	if _, err := svc.EnsureBotLayout(ctx, botID, "# Rebuild Bot\n"); err != nil {
		t.Fatalf("EnsureBotLayout: %v", err)
	}

	topics := []struct {
		name string
		body string
	}{
		{"alpha-wal", "SQLite WAL concurrency control and checkpointing tuning notes."},
		{"beta-fts", "SQLite WAL full-text FTS5 retrieval and BM25 ranking weights."},
		{"gamma-old", "SQLite WAL retired protocol note archived from production."},
	}
	for _, tp := range topics {
		if _, err := svc.PutBotTopic(ctx, botID, tp.name, memory.PutTopicInput{
			Description: tp.name,
			Type:        memory.TypeReference,
			Body:        tp.body,
		}); err != nil {
			t.Fatalf("PutBotTopic %s: %v", tp.name, err)
		}
	}
	if _, err := svc.ArchiveBotTopic(ctx, botID, "gamma-old", memory.ArchiveTopicInput{Reason: "Obsolete"}); err != nil {
		t.Fatalf("ArchiveBotTopic gamma-old: %v", err)
	}

	beforeActive, err := svc.SearchMemory(ctx, memory.SearchMemoryInput{
		Scope: "bot", BotID: botID, Query: "SQLite WAL", Limit: 5, IncludeArchive: false,
	})
	if err != nil {
		t.Fatalf("SearchMemory before rebuild: %v", err)
	}
	for _, item := range beforeActive.Items {
		if item.Topic == "gamma-old" {
			t.Fatalf("archived topic gamma-old leaked when IncludeArchive=false")
		}
	}

	beforeWithArchive, err := svc.SearchMemory(ctx, memory.SearchMemoryInput{
		Scope: "bot", BotID: botID, Query: "SQLite WAL", Limit: 5, IncludeArchive: true,
	})
	if err != nil {
		t.Fatalf("SearchMemory with archive before rebuild: %v", err)
	}
	if len(beforeWithArchive.Items) != 3 {
		t.Fatalf("expected 3 items with IncludeArchive=true, got %d", len(beforeWithArchive.Items))
	}

	// Wipe all SQLite derived tables completely.
	for _, stmt := range []string{
		"DELETE FROM memory_chunks",
		"DELETE FROM memory_index_meta",
		"DELETE FROM session_chunks",
	} {
		if err := pair.WriterDB.WithContext(ctx).Exec(stmt).Error; err != nil {
			t.Fatalf("wipe %q: %v", stmt, err)
		}
	}

	// Rebuild deterministically from Markdown truth files.
	rebuilt, err := svc.RebuildBotMemoryIndex(ctx, botID)
	if err != nil {
		t.Fatalf("RebuildBotMemoryIndex: %v", err)
	}
	if !rebuilt.OK || rebuilt.TopicsIndexed != 3 || rebuilt.ChunksIndexed < 3 {
		t.Fatalf("unexpected rebuild result: %+v", rebuilt)
	}

	afterActive, err := svc.SearchMemory(ctx, memory.SearchMemoryInput{
		Scope: "bot", BotID: botID, Query: "SQLite WAL", Limit: 5, IncludeArchive: false,
	})
	if err != nil {
		t.Fatalf("SearchMemory after rebuild: %v", err)
	}
	if len(afterActive.Items) != len(beforeActive.Items) {
		t.Fatalf("active count changed after rebuild: before=%d after=%d", len(beforeActive.Items), len(afterActive.Items))
	}
	for i := range beforeActive.Items {
		if beforeActive.Items[i].Topic != afterActive.Items[i].Topic {
			t.Fatalf("Top-K mismatch at index %d: before=%q after=%q", i, beforeActive.Items[i].Topic, afterActive.Items[i].Topic)
		}
	}

	afterWithArchive, err := svc.SearchMemory(ctx, memory.SearchMemoryInput{
		Scope: "bot", BotID: botID, Query: "SQLite WAL", Limit: 5, IncludeArchive: true,
	})
	if err != nil || len(afterWithArchive.Items) != len(beforeWithArchive.Items) {
		t.Fatalf("with-archive count mismatch after rebuild: before=%d after=%d err=%v",
			len(beforeWithArchive.Items), len(afterWithArchive.Items), err)
	}
	for i := range beforeWithArchive.Items {
		if beforeWithArchive.Items[i].Topic != afterWithArchive.Items[i].Topic {
			t.Fatalf("Top-K (include_archive) mismatch at index %d: before=%q after=%q",
				i, beforeWithArchive.Items[i].Topic, afterWithArchive.Items[i].Topic)
		}
	}
}

func TestSessionSearchAutomationDownweightIsolationAndHardCaps(t *testing.T) {
	svc, pair, homeDir := openTestMemoryService(t)
	ctx := context.Background()
	botA := constants.MustNewPrefixedID(constants.PrefixBot)
	botB := constants.MustNewPrefixedID(constants.PrefixBot)
	seedBotRow(t, pair, botA)
	seedBotRow(t, pair, botB)
	_, _ = svc.EnsureBotLayout(ctx, botA, "# Bot A\n")
	_, _ = svc.EnsureBotLayout(ctx, botB, "# Bot B\n")

	jStore, err := daljournal.NewStore(daljournal.Options{BaseDir: homeDir + "/sessions"})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	now := pair.NowISO()

	appendSessionText := func(botID, kind, text string) string {
		sid := constants.MustNewPrefixedID(constants.PrefixSession)
		if err := pair.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
			ID:          sid,
			SessionKind: kind,
			BotID:       botID,
			HarnessID:   "native",
			Title:       kind,
			LatestSeq:   1,
			Revision:    1,
			CreatedAt:   now,
			UpdatedAt:   now,
		}); err != nil {
			t.Fatalf("create session: %v", err)
		}
		payload, _ := json.Marshal(map[string]any{
			"item": map[string]any{"type": "message", "role": "user", "content": text},
		})
		if _, err := jStore.Append(ctx, sid, daljournal.Record{
			V:         daljournal.FormatVersionV4,
			NodeID:    "n_" + sid,
			Seq:       1,
			Kind:      daljournal.KindItem,
			CreatedAt: now,
			Data:      payload,
		}); err != nil {
			t.Fatalf("append journal: %v", err)
		}
		return sid
	}

	homeSID := appendSessionText(botA, "home", "CanaryDeployRollout protocol verified on staging cluster.")
	autoSID := appendSessionText(botA, "automation", "CanaryDeployRollout protocol verified on staging cluster.")
	otherBotSID := appendSessionText(botB, "home", "CanaryDeployRollout secret isolated inside Bot B.")

	res, err := svc.SearchMemory(ctx, memory.SearchMemoryInput{
		Scope:           "bot",
		BotID:           botA,
		Query:           "CanaryDeployRollout",
		Limit:           10,
		IncludeSessions: true,
	})
	if err != nil {
		t.Fatalf("SearchMemory include_sessions: %v", err)
	}
	if len(res.Hits) != 2 {
		t.Fatalf("expected exactly 2 Bot-A session hits (Bot B isolated), got %d: %+v", len(res.Hits), res.Hits)
	}
	for _, h := range res.Hits {
		if strings.Contains(h.Path, otherBotSID) {
			t.Fatalf("cross-bot session hit leaked into Bot A search: %+v", h)
		}
	}
	// Interactive home session must outrank identical automation session due to 0.35x down-weighting.
	if !strings.Contains(res.Hits[0].Path, homeSID) || !strings.Contains(res.Hits[1].Path, autoSID) {
		t.Fatalf("expected interactive session %s to outrank automation session %s; got order %+v",
			homeSID, autoSID, res.Hits)
	}
	if res.Hits[1].Score >= res.Hits[0].Score*0.5 {
		t.Fatalf("expected automation hit score (%.4f) to be ~0.35x of home hit score (%.4f)",
			res.Hits[1].Score, res.Hits[0].Score)
	}

	// Verify 2,000-rune per-entry cap and 8,000-rune total response cap across many large hits.
	for i := 0; i < 10; i++ {
		body := fmt.Sprintf("UltraCapSentinel item %02d ", i) + strings.Repeat("详细的架构与压测记录文本内容。", 220)
		if _, err := svc.PutBotTopic(ctx, botA, fmt.Sprintf("cap-doc-%02d", i), memory.PutTopicInput{
			Description: "Cap test doc",
			Type:        memory.TypeReference,
			Body:        body,
		}); err != nil {
			t.Fatalf("PutBotTopic cap-doc-%02d: %v", i, err)
		}
	}
	capRes, err := svc.SearchMemory(ctx, memory.SearchMemoryInput{
		Scope: "bot", BotID: botA, Query: "UltraCapSentinel", Limit: 20,
	})
	if err != nil {
		t.Fatalf("SearchMemory cap test: %v", err)
	}
	totalRunes := 0
	for _, h := range capRes.Hits {
		rCount := utf8.RuneCountInString(h.Snippet)
		if rCount > memory.MaxSearchSnippetChars {
			t.Fatalf("single hit snippet runes = %d, exceeds cap %d", rCount, memory.MaxSearchSnippetChars)
		}
		totalRunes += rCount
	}
	if totalRunes > memory.MaxSearchTotalResponseChars {
		t.Fatalf("total search response snippet runes = %d, exceeds cap %d", totalRunes, memory.MaxSearchTotalResponseChars)
	}
}
