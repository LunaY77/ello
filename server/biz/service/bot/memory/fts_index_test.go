package memory_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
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
	rawJSON, err := json.Marshal(capRes)
	if err != nil {
		t.Fatalf("marshal capRes: %v", err)
	}
	if utf8.RuneCount(rawJSON) > memory.MaxSearchTotalResponseChars {
		t.Fatalf("serialized search JSON runes = %d, exceeds cap %d", utf8.RuneCount(rawJSON), memory.MaxSearchTotalResponseChars)
	}
}

func TestSyncBotSessionChunksConcurrentCronFloodRewindAndEmptySearchNoAmplification(t *testing.T) {
	svc, pair, homeDir := openTestMemoryService(t)
	ctx := context.Background()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	seedBotRow(t, pair, botID)
	if _, err := svc.EnsureBotLayout(ctx, botID, "# B4 Bot\n"); err != nil {
		t.Fatalf("EnsureBotLayout: %v", err)
	}

	// NB5: Empty-memory Bot search must NOT rewrite MEMORY.md on disk.
	memIndexPath := filepath.Join(homeDir, "bots", botID, "MEMORY.md")
	pastTime := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(memIndexPath, pastTime, pastTime); err != nil {
		t.Fatalf("chtimes MEMORY.md: %v", err)
	}
	if _, err := svc.SearchMemory(ctx, memory.SearchMemoryInput{
		Scope: "bot", BotID: botID, Query: "anything", Limit: 5,
	}); err != nil {
		t.Fatalf("empty bot SearchMemory: %v", err)
	}
	fiAfter, err := os.Stat(memIndexPath)
	if err != nil {
		t.Fatalf("stat MEMORY.md: %v", err)
	}
	if !fiAfter.ModTime().UTC().Equal(pastTime) {
		t.Fatalf("empty bot search rewrote MEMORY.md (mtime %v != %v)", fiAfter.ModTime().UTC(), pastTime)
	}

	jStore, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(homeDir, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	now := pair.NowISO()

	appendTurn := func(sid, nodeID string, seq int64, text string) {
		payload, _ := json.Marshal(map[string]any{
			"item": map[string]any{"type": "message", "role": "user", "content": text},
		})
		loc, aErr := jStore.Append(ctx, sid, daljournal.Record{
			V: daljournal.FormatVersionV4, NodeID: nodeID, Seq: seq,
			Kind: daljournal.KindItem, CreatedAt: now, Data: payload,
		})
		if aErr != nil {
			t.Fatalf("jStore.Append: %v", aErr)
		}
		roleUser := "user"
		if err := pair.WriterQuery.SessionNode.WithContext(ctx).Create(&model.SessionNode{
			NodeID: nodeID, SessionID: sid, Seq: seq, Kind: daljournal.KindItem,
			Role: &roleUser, ByteOffset: loc.ByteOffset, ByteLength: loc.ByteLength,
			IsOnActiveBranch: 1, CreatedAt: now,
		}); err != nil {
			t.Fatalf("create session_node: %v", err)
		}
	}

	// 1. Seed 25 automation/cron turns + 1 interactive home session turn containing the same keyword.
	autoSID := constants.MustNewPrefixedID(constants.PrefixSession)
	if err := pair.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID: autoSID, SessionKind: "automation", BotID: botID, HarnessID: "native",
		Title: "Cron Patrol", LatestSeq: 25, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create auto session: %v", err)
	}
	for seq := int64(1); seq <= 25; seq++ {
		appendTurn(autoSID, fmt.Sprintf("n_auto_%02d", seq), seq,
			fmt.Sprintf("CronFloodSentinel CronFloodSentinel CronFloodSentinel patrol run #%02d", seq))
	}

	homeSID := constants.MustNewPrefixedID(constants.PrefixSession)
	if err := pair.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID: homeSID, SessionKind: "home", BotID: botID, HarnessID: "native",
		Title: "Human Chat", LatestSeq: 4, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create home session: %v", err)
	}
	appendTurn(homeSID, "n_home_1", 1, "CronFloodSentinel human decision kept before rewind.")
	appendTurn(homeSID, "n_home_2", 2, "Second kept human note.")
	appendTurn(homeSID, "n_home_3", 3, "RewindVictimSentinel turn three.")
	appendTurn(homeSID, "n_home_4", 4, "RewindVictimSentinel turn four.")

	// 2. Run 8 concurrent SyncBotSessionChunks goroutines -> zero errors & zero duplicate rows.
	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errCh <- svc.SyncBotSessionChunks(ctx, botID)
		}()
	}
	wg.Wait()
	close(errCh)
	for syncErr := range errCh {
		if syncErr != nil {
			t.Fatalf("concurrent SyncBotSessionChunks error: %v", syncErr)
		}
	}

	var totalRows int64
	if err := pair.ReaderDB.WithContext(ctx).Raw(`SELECT COUNT(*) FROM session_chunks WHERE bot_id = ?`, botID).Scan(&totalRows).Error; err != nil {
		t.Fatalf("count session_chunks: %v", err)
	}
	if totalRows != 29 {
		t.Fatalf("expected exactly 29 session_chunks (25 cron + 4 home, zero duplicates), got %d", totalRows)
	}

	// 3. Cron flood stress: with 25 cron turns matching CronFloodSentinel, Limit=5 must still rank human home session #1!
	floodRes, err := svc.SearchMemory(ctx, memory.SearchMemoryInput{
		Scope: "bot", BotID: botID, Query: "CronFloodSentinel", Limit: 5, IncludeSessions: true,
	})
	if err != nil {
		t.Fatalf("SearchMemory cron flood: %v", err)
	}
	if len(floodRes.Hits) == 0 || !strings.Contains(floodRes.Hits[0].Path, homeSID) {
		t.Fatalf("human interactive session %s was starved by 25-row cron flood; top hits = %+v", homeSID, floodRes.Hits)
	}

	// 4. Rewind homeSID from LatestSeq=4 back to LatestSeq=2 -> stale turns 3 & 4 must be purged on sync!
	if _, err := pair.WriterQuery.SessionNode.WithContext(ctx).
		Where(pair.WriterQuery.SessionNode.SessionID.Eq(homeSID), pair.WriterQuery.SessionNode.Seq.Gt(2)).
		Update(pair.WriterQuery.SessionNode.IsOnActiveBranch, 0); err != nil {
		t.Fatalf("deactivate rewound nodes: %v", err)
	}
	if _, err := pair.WriterQuery.Session.WithContext(ctx).
		Where(pair.WriterQuery.Session.ID.Eq(homeSID)).
		Update(pair.WriterQuery.Session.LatestSeq, 2); err != nil {
		t.Fatalf("rewind session latest_seq: %v", err)
	}
	if err := svc.SyncBotSessionChunks(ctx, botID); err != nil {
		t.Fatalf("SyncBotSessionChunks after partial rewind: %v", err)
	}
	rewindRes, err := svc.SearchMemory(ctx, memory.SearchMemoryInput{
		Scope: "bot", BotID: botID, Query: "RewindVictimSentinel", Limit: 5, IncludeSessions: true,
	})
	if err != nil {
		t.Fatalf("SearchMemory after partial rewind: %v", err)
	}
	if len(rewindRes.Hits) != 0 {
		t.Fatalf("expected rewound turns 3 & 4 purged from session_chunks_fts, got %+v", rewindRes.Hits)
	}
	var homeCount int64
	if err := pair.ReaderDB.WithContext(ctx).Raw(`SELECT COUNT(*) FROM session_chunks WHERE session_id = ?`, homeSID).Scan(&homeCount).Error; err != nil {
		t.Fatalf("count home session_chunks: %v", err)
	}
	if homeCount != 2 {
		t.Fatalf("expected 2 remaining chunks after partial rewind, got %d", homeCount)
	}

	// 5. Full rewind to LatestSeq=0 purges all remaining chunks for homeSID cleanly.
	if _, err := pair.WriterQuery.SessionNode.WithContext(ctx).
		Where(pair.WriterQuery.SessionNode.SessionID.Eq(homeSID)).
		Update(pair.WriterQuery.SessionNode.IsOnActiveBranch, 0); err != nil {
		t.Fatalf("deactivate all home nodes: %v", err)
	}
	if _, err := pair.WriterQuery.Session.WithContext(ctx).
		Where(pair.WriterQuery.Session.ID.Eq(homeSID)).
		Update(pair.WriterQuery.Session.LatestSeq, 0); err != nil {
		t.Fatalf("full rewind latest_seq: %v", err)
	}
	if err := svc.SyncBotSessionChunks(ctx, botID); err != nil {
		t.Fatalf("SyncBotSessionChunks after full rewind: %v", err)
	}
	if err := pair.ReaderDB.WithContext(ctx).Raw(`SELECT COUNT(*) FROM session_chunks WHERE session_id = ?`, homeSID).Scan(&homeCount).Error; err != nil {
		t.Fatalf("count home session_chunks after full rewind: %v", err)
	}
	if homeCount != 0 {
		t.Fatalf("expected 0 chunks after full rewind, got %d", homeCount)
	}
	if err := pair.WriterDB.WithContext(ctx).Exec(`INSERT INTO session_chunks_fts(session_chunks_fts) VALUES('integrity-check')`).Error; err != nil {
		t.Fatalf("session_chunks_fts integrity-check failed: %v", err)
	}
}

func TestRealRewindMonotonicSeqPurgesGhostChunksFromFTS5(t *testing.T) {
	svc, pair, homeDir := openTestMemoryService(t)
	ctx := context.Background()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	seedBotRow(t, pair, botID)
	if _, err := svc.EnsureBotLayout(ctx, botID, "# Rewind Ghost Bot\n"); err != nil {
		t.Fatalf("EnsureBotLayout: %v", err)
	}

	jStore, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(homeDir, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	now := pair.NowISO()
	sessID := constants.MustNewPrefixedID(constants.PrefixSession)
	if err := pair.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID: sessID, SessionKind: "home", BotID: botID, HarnessID: "native",
		Title: "Monotonic Rewind Session", LatestSeq: 2, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	appendNode := func(nodeID string, seq int64, role, text string) {
		payload, _ := json.Marshal(map[string]any{
			"item": map[string]any{"type": "message", "role": role, "content": text},
		})
		loc, aErr := jStore.Append(ctx, sessID, daljournal.Record{
			V: daljournal.FormatVersionV4, NodeID: nodeID, Seq: seq,
			Kind: daljournal.KindItem, CreatedAt: now, Data: payload,
		})
		if aErr != nil {
			t.Fatalf("jStore.Append %s: %v", nodeID, aErr)
		}
		r := role
		if err := pair.WriterQuery.SessionNode.WithContext(ctx).Create(&model.SessionNode{
			NodeID: nodeID, SessionID: sessID, Seq: seq, Kind: daljournal.KindItem,
			Role: &r, ByteOffset: loc.ByteOffset, ByteLength: loc.ByteLength,
			IsOnActiveBranch: 1, CreatedAt: now,
		}); err != nil {
			t.Fatalf("create session_node %s: %v", nodeID, err)
		}
	}

	// Step 1: Turn 1 (seq=1) + Turn 2 (seq=2 with ghost token) indexed into session_chunks_fts.
	appendNode("n_rw_1", 1, "user", "baseline_active_turn_1 question")
	appendNode("n_rw_2", 2, "assistant", "rewound_ghost_secret_99 answer on old branch")

	beforeRes, err := svc.SearchMemory(ctx, memory.SearchMemoryInput{
		Scope: "bot", BotID: botID, Query: "rewound_ghost_secret_99", Limit: 5, IncludeSessions: true,
	})
	if err != nil || len(beforeRes.Hits) != 1 {
		t.Fatalf("expected 1 hit for rewound_ghost_secret_99 before rewind, got %+v err=%v", beforeRes, err)
	}

	// Step 2: Real Ello Rewind semantics — deactivate seq=2 (is_on_active_branch=0),
	// append new branch nodes seq=3 & seq=4 so sessions.latest_seq increases monotonically (2 -> 4).
	if _, err := pair.WriterQuery.SessionNode.WithContext(ctx).
		Where(pair.WriterQuery.SessionNode.SessionID.Eq(sessID), pair.WriterQuery.SessionNode.Seq.Eq(2)).
		Update(pair.WriterQuery.SessionNode.IsOnActiveBranch, 0); err != nil {
		t.Fatalf("deactivate seq=2: %v", err)
	}
	appendNode("n_rw_3", 3, "user", "new_branch_user_prompt_3")
	appendNode("n_rw_4", 4, "assistant", "new_branch_active_answer_42 on replacement branch")
	if _, err := pair.WriterQuery.Session.WithContext(ctx).
		Where(pair.WriterQuery.Session.ID.Eq(sessID)).
		Update(pair.WriterQuery.Session.LatestSeq, 4); err != nil {
		t.Fatalf("advance latest_seq to 4: %v", err)
	}

	// Step 3: SearchMemory(IncludeSessions: true) MUST purge ghost seq=2 and index seq=4.
	ghostRes, err := svc.SearchMemory(ctx, memory.SearchMemoryInput{
		Scope: "bot", BotID: botID, Query: "rewound_ghost_secret_99", Limit: 5, IncludeSessions: true,
	})
	if err != nil {
		t.Fatalf("SearchMemory ghost after rewind: %v", err)
	}
	if len(ghostRes.Hits) != 0 {
		t.Fatalf("ghost chunk rewound_ghost_secret_99 leaked after monotonic rewind: %+v", ghostRes.Hits)
	}
	newBranchRes, err := svc.SearchMemory(ctx, memory.SearchMemoryInput{
		Scope: "bot", BotID: botID, Query: "new_branch_active_answer_42", Limit: 5, IncludeSessions: true,
	})
	if err != nil || len(newBranchRes.Hits) != 1 {
		t.Fatalf("expected 1 hit for new_branch_active_answer_42, got %+v err=%v", newBranchRes, err)
	}

	// Step 4: Even when sessions.latest_seq stays equal to agg.MaxSeq (pure rewind
	// without appending a new branch yet), deactivating seq=4 must bypass the
	// agg.MaxSeq == sess.LatestSeq short-circuit and purge seq=4.
	if _, err := pair.WriterQuery.SessionNode.WithContext(ctx).
		Where(pair.WriterQuery.SessionNode.SessionID.Eq(sessID), pair.WriterQuery.SessionNode.Seq.Eq(4)).
		Update(pair.WriterQuery.SessionNode.IsOnActiveBranch, 0); err != nil {
		t.Fatalf("deactivate seq=4: %v", err)
	}
	afterPureRewind, err := svc.SearchMemory(ctx, memory.SearchMemoryInput{
		Scope: "bot", BotID: botID, Query: "new_branch_active_answer_42", Limit: 5, IncludeSessions: true,
	})
	if err != nil || len(afterPureRewind.Hits) != 0 {
		t.Fatalf("expected 0 hits after pure rewind with unchanged latest_seq, got %+v err=%v", afterPureRewind, err)
	}
	if err := pair.WriterDB.WithContext(ctx).Exec(`INSERT INTO session_chunks_fts(session_chunks_fts) VALUES('integrity-check')`).Error; err != nil {
		t.Fatalf("session_chunks_fts integrity-check failed after monotonic rewind: %v", err)
	}
}

func TestCorruptTopicsBOMCRLFNestedFencesAnd28AdversarialFTS5Queries(t *testing.T) {
	svc, pair, homeDir := openTestMemoryService(t)
	ctx := context.Background()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	seedBotRow(t, pair, botID)
	if _, err := svc.EnsureBotLayout(ctx, botID, "# Resilience Bot\n"); err != nil {
		t.Fatalf("EnsureBotLayout: %v", err)
	}

	memDir := filepath.Join(homeDir, "bots", botID, "memory")

	// 1. Drop 3 genuinely corrupt files (bad YAML, missing delimiter, empty file)
	//    plus 2 valid Windows files (UTF-8 BOM + CRLF, and plain CRLF) directly on disk.
	corruptFiles := map[string][]byte{
		"bad-yaml":   []byte("---\nname: [unclosed\ntype: reference\n---\n\nbody\n"),
		"no-delim":   []byte("Plain text without YAML frontmatter.\n"),
		"empty-file": []byte(""),
	}
	for slug, raw := range corruptFiles {
		if err := os.WriteFile(filepath.Join(memDir, slug+".md"), raw, 0o600); err != nil {
			t.Fatalf("write corrupt %s: %v", slug, err)
		}
	}
	bomValid := "\xef\xbb\xbf---\r\nname: bom-file\r\ndescription: BOM header\r\ntype: reference\r\nsource: owner\r\n---\r\n\r\nBOM body SentinelValidBOM.\r\n"
	if err := os.WriteFile(filepath.Join(memDir, "bom-file.md"), []byte(bomValid), 0o600); err != nil {
		t.Fatalf("write bom-file.md: %v", err)
	}
	crlfValid := "---\r\nname: crlf-valid\r\ndescription: Windows CRLF topic\r\ntype: reference\r\nsource: owner\r\n---\r\n\r\nLine Alpha CRLF.\r\nLine Beta CRLF.\r\n"
	if err := os.WriteFile(filepath.Join(memDir, "crlf-valid.md"), []byte(crlfValid), 0o600); err != nil {
		t.Fatalf("write crlf-valid.md: %v", err)
	}

	// Corrupt writes must back up to .md.bak and return 409 errno.Conflict (never silently overwrite).
	for slug, origRaw := range corruptFiles {
		if _, err := svc.PutBotTopic(ctx, botID, slug, memory.PutTopicInput{
			Description: "Attempt overwrite", Type: memory.TypeReference, Body: "Replacement",
		}); !errors.Is(err, errno.Conflict) {
			t.Fatalf("PutBotTopic on corrupt %s = %v, want errno.Conflict", slug, err)
		}
		bakBytes, bErr := os.ReadFile(filepath.Join(memDir, slug+".md.bak"))
		if bErr != nil || string(bakBytes) != string(origRaw) {
			t.Fatalf("expected exact backup %s.md.bak, err=%v", slug, bErr)
		}
	}

	// Valid UTF-8 BOM + CRLF topic must parse cleanly via GetBotTopic, List, Rebuild, and Search.
	bomTopic, err := svc.GetBotTopic(ctx, botID, "bom-file")
	if err != nil || bomTopic.Description != "BOM header" || !strings.Contains(bomTopic.Body, "SentinelValidBOM") {
		t.Fatalf("GetBotTopic bom-file = (%+v, %v)", bomTopic, err)
	}

	// List, Rebuild, and Search must gracefully skip corrupt files and keep working!
	listed, err := svc.ListBotMemory(ctx, botID, "", 50, true)
	if err != nil {
		t.Fatalf("ListBotMemory with corrupt files failed: %v", err)
	}
	if len(listed.Items) != 2 || len(listed.Problems) != 3 {
		t.Fatalf("unexpected ListBotMemory with corrupt+BOM files: items=%d problems=%d", len(listed.Items), len(listed.Problems))
	}
	rebuilt, err := svc.RebuildBotMemoryIndex(ctx, botID)
	if err != nil || rebuilt.TopicsIndexed != 2 {
		t.Fatalf("RebuildBotMemoryIndex with corrupt+BOM files = (%+v, %v)", rebuilt, err)
	}
	found, err := svc.SearchMemory(ctx, memory.SearchMemoryInput{
		Scope: "bot", BotID: botID, Query: "Alpha CRLF", Limit: 5,
	})
	if err != nil || len(found.Items) != 1 || found.Items[0].Topic != "crlf-valid" {
		t.Fatalf("SearchMemory crlf-valid = (%+v, %v)", found, err)
	}
	foundBOM, err := svc.SearchMemory(ctx, memory.SearchMemoryInput{
		Scope: "bot", BotID: botID, Query: "SentinelValidBOM", Limit: 5,
	})
	if err != nil || len(foundBOM.Items) != 1 || foundBOM.Items[0].Topic != "bom-file" {
		t.Fatalf("SearchMemory bom-file = (%+v, %v)", foundBOM, err)
	}

	// InternalWriteWithCaller with BOM-prefixed embedded frontmatter strips frontmatter cleanly.
	bomWriteRes, err := svc.InternalWriteWithCaller(
		ctx,
		botID,
		nil,
		"bom-embedded",
		"\xef\xbb\xbf---\r\ndescription: Extracted from BOM\r\ntype: reference\r\n---\r\n\r\nClean BOM embedded body.\r\n",
		nil,
		"bot",
		memory.WriteCaller{},
	)
	if err != nil {
		t.Fatalf("InternalWriteWithCaller BOM embedded frontmatter: %v", err)
	}
	bomEmbedded, err := svc.GetBotTopic(ctx, botID, "bom-embedded")
	if err != nil || bomWriteRes == nil || bomEmbedded.Description != "Extracted from BOM" || bomEmbedded.Body != "Clean BOM embedded body." {
		t.Fatalf("GetBotTopic bom-embedded = (%+v, %v)", bomEmbedded, err)
	}

	// PatchBotTopic with Windows \r\n OldText & NewText on CRLF topic succeeds and updates FTS5.
	patched, err := svc.PatchBotTopic(ctx, botID, "crlf-valid", memory.PatchTopicInput{
		OldText: "Line Alpha CRLF.\r\nLine Beta CRLF.",
		NewText: "Line Alpha Patched.\r\nLine Beta CRLF.",
	})
	if err != nil || !strings.Contains(patched.Body, "Line Alpha Patched.") {
		t.Fatalf("PatchBotTopic with Windows CRLF failed: %+v err=%v", patched, err)
	}

	// Nested fenced code blocks (```` wrapping ``` and ~~~ wrapping ```) must never split mid-fence.
	nestedDoc := "# Nested Fences\n\nIntro.\n\n````markdown\n" +
		strings.Repeat("```go\nfmt.Println(\"nested fence line\")\n```\n", 30) +
		"````\n\n## Tilde Block\n\n~~~text\n" +
		strings.Repeat("```\ninside tilde fence\n```\n", 30) +
		"~~~\n\nTail paragraph."
	nestedChunks := memory.ChunkMarkdown(nestedDoc)
	if len(nestedChunks) < 2 {
		t.Fatalf("expected >= 2 chunks for nestedDoc, got %d", len(nestedChunks))
	}
	for i, ch := range nestedChunks {
		if strings.Count(ch.RawText, "````")%2 != 0 {
			t.Fatalf("chunk %d split inside 4-backtick nested fence:\n%s", i, ch.RawText)
		}
		if strings.Count(ch.RawText, "~~~")%2 != 0 {
			t.Fatalf("chunk %d split inside tilde fence:\n%s", i, ch.RawText)
		}
	}

	// 28 adversarial / FTS5 special-character queries against real SQLite FTS5 -> zero errors / zero 500s!
	adversarialQueries := []string{
		"", "   ", "*", "AND", "OR", "NOT", "NEAR", "NEAR/3",
		"foo:bar", "^start", "a+b", "a-b", "--flag", "___",
		"===", "###", "#440", "()", "[a-z]", "{}",
		"'quoted'", `"double"`, `a\b`, "foo/bar/baz", "C++",
		"$100 @user 100%", "foo; DROP TABLE memory_chunks;--",
		strings.Repeat("token ", 100) + "中文+English*AND(OR)NOT:^\"'",
	}
	if len(adversarialQueries) != 28 {
		t.Fatalf("expected 28 adversarial queries, got %d", len(adversarialQueries))
	}
	for idx, q := range adversarialQueries {
		if _, err := svc.SearchMemory(ctx, memory.SearchMemoryInput{
			Scope: "bot", BotID: botID, Query: q, Limit: 5, IncludeArchive: true, IncludeSessions: true,
		}); err != nil {
			t.Fatalf("adversarial FTS5 query #%d (%q) returned error: %v", idx+1, q, err)
		}
	}
}
