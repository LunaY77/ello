package memory_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func openMemoryTestEnv(t *testing.T) (*dal.DBPair, string) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	pair, err := dal.Open(context.Background(), dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() {
		_ = pair.Close()
	})
	return pair, tmp
}

func openTestMemoryService(t *testing.T) (*memory.Service, *dal.DBPair, string) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	dbPath := filepath.Join(tmp, "ello.db")
	pair, err := dal.Open(t.Context(), dal.Options{Path: dbPath})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = pair.Close() })

	homeDir := filepath.Join(tmp, "ello-home")
	svc, err := memory.NewService(pair, homeDir, nil)
	if err != nil {
		t.Fatalf("memory.NewService: %v", err)
	}
	return svc, pair, homeDir
}

func seedBotRow(t *testing.T, pair *dal.DBPair, botID string) {
	t.Helper()
	now := pair.NowISO()
	row := &model.Bot{
		ID:                    botID,
		Name:                  "Test Bot",
		NameKey:               strings.ToLower(botID),
		DefaultHarnessID:      "native",
		DefaultEffort:         "medium",
		DefaultPermissionMode: "inherit",
		ComputerTarget:        "local",
		WhoCanAsk:             "owner_only",
		AllowedSkillsJSON:     "[]",
		MemTidyConfigJSON:     "{}",
		NotifyPrefsJSON:       "{}",
		Revision:              1,
		CreatedAt:             now,
		UpdatedAt:             now,
	}
	if err := pair.WriterQuery.Bot.WithContext(t.Context()).Create(row); err != nil {
		t.Fatalf("create bot row: %v", err)
	}
}

func TestDerivedMemoryIndexArchiveRestorePatchAndSoulLimit(t *testing.T) {
	svc, pair, homeDir := openTestMemoryService(t)
	ctx := t.Context()
	const botID = "bot_mem_index_test"
	seedBotRow(t, pair, botID)

	if _, err := svc.EnsureBotLayout(ctx, botID, "# Soul\n"); err != nil {
		t.Fatalf("EnsureBotLayout: %v", err)
	}

	// 1. Read initialized derived MEMORY.md.
	doc, err := svc.ReadMemoryIndex(ctx, botID)
	if err != nil {
		t.Fatalf("ReadMemoryIndex: %v", err)
	}
	if doc.BotID != botID || doc.Content != memory.DefaultMemoryIndexContent {
		t.Fatalf("unexpected initial memory index doc: %+v", doc)
	}
	if doc.ETag != memory.ComputeETag([]byte(memory.DefaultMemoryIndexContent)) {
		t.Fatalf("initial etag = %q, want %q", doc.ETag, memory.ComputeETag([]byte(memory.DefaultMemoryIndexContent)))
	}

	// 2. SOUL.md enforces 256 KiB pre-write ceiling.
	soulDoc, err := svc.ReadSoul(ctx, botID)
	if err != nil {
		t.Fatalf("ReadSoul: %v", err)
	}
	oversizedSoul := strings.Repeat("s", memory.MaxSoulBytes+1)
	if _, err := svc.WriteSoul(ctx, botID, oversizedSoul, soulDoc.ETag); !errors.Is(err, errno.PayloadTooLarge) {
		t.Fatalf("WriteSoul oversized err = %v, want errno.PayloadTooLarge", err)
	}

	// 3. PutBotTopic derives ONLY bots/<bot_id>/MEMORY.md and increments bots.memory_generation.
	created, err := svc.PutBotTopic(ctx, botID, "go-style", memory.PutTopicInput{
		Description: "Go engineering conventions",
		Type:        memory.TypeReference,
		Body:        "Use Go 1.25 os.OpenRoot for sandbox access.",
		CodeRefs:    []string{"server/pkg/safefs"},
	})
	if err != nil {
		t.Fatalf("PutBotTopic: %v", err)
	}
	if created.Status != memory.TopicStatusActive || created.Source != memory.SourceOwner {
		t.Fatalf("unexpected topic metadata: status=%q source=%q", created.Status, created.Source)
	}
	if len(created.CodeRefs) != 1 || created.CodeRefs[0] != "server/pkg/safefs" {
		t.Fatalf("unexpected code_refs: %+v", created.CodeRefs)
	}
	botAfterPut, err := pair.ReaderQuery.Bot.WithContext(ctx).Where(pair.ReaderQuery.Bot.ID.Eq(botID)).First()
	if err != nil || botAfterPut.MemoryGeneration != 1 {
		t.Fatalf("expected memory_generation=1 after PutBotTopic, got %+v err=%v", botAfterPut, err)
	}

	rebuiltBotIdx, err := os.ReadFile(filepath.Join(homeDir, "bots", botID, "MEMORY.md"))
	if err != nil {
		t.Fatalf("read rebuilt bots/<id>/MEMORY.md: %v", err)
	}
	if !strings.Contains(string(rebuiltBotIdx), "go-style") {
		t.Fatalf("rebuilt bots/<id>/MEMORY.md missing topic link: %q", string(rebuiltBotIdx))
	}
	if _, statErr := os.Stat(filepath.Join(homeDir, "bots", botID, "memory", "MEMORY.md")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("PutBotTopic unexpectedly created duplicate bots/<id>/memory/MEMORY.md: %v", statErr)
	}

	// 4. PatchBotTopic enforces exact single-occurrence replacement.
	if _, err := svc.PatchBotTopic(ctx, botID, "go-style", memory.PatchTopicInput{
		OldText: "missing-substring",
		NewText: "replacement",
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("PatchBotTopic missing substring = %v, want errno.Conflict", err)
	}
	patched, err := svc.PatchBotTopic(ctx, botID, "go-style", memory.PatchTopicInput{
		OldText:          "os.OpenRoot",
		NewText:          "os.OpenRoot and safefs",
		ExpectedRevision: &created.Revision,
	})
	if err != nil {
		t.Fatalf("PatchBotTopic: %v", err)
	}
	if !strings.Contains(patched.Body, "os.OpenRoot and safefs") {
		t.Fatalf("patched body mismatch: %q", patched.Body)
	}

	// Ambiguous duplicate occurrence returns errno.Conflict.
	if _, err := svc.PutBotTopic(ctx, botID, "dup-patch", memory.PutTopicInput{
		Description: "Duplicate words",
		Type:        memory.TypeReference,
		Body:        "token alpha and token beta",
	}); err != nil {
		t.Fatalf("PutBotTopic dup-patch: %v", err)
	}
	if _, err := svc.PatchBotTopic(ctx, botID, "dup-patch", memory.PatchTopicInput{
		OldText: "token",
		NewText: "secret",
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("PatchBotTopic non-unique occurrence = %v, want errno.Conflict", err)
	}

	// 5. Archive moves file into memory/archive/<topic>.md, removes it from MEMORY.md,
	// logs to memory/archive.md, and NEVER resurrects on RebuildBotMemoryIndex.
	archived, err := svc.ArchiveBotTopic(ctx, botID, "go-style", memory.ArchiveTopicInput{
		SupersededBy: "dup-patch",
		Reason:       "Superseded by consolidated guide",
	})
	if err != nil {
		t.Fatalf("ArchiveBotTopic: %v", err)
	}
	if archived.Status != memory.TopicStatusSuperseded || archived.SupersededBy != "dup-patch" {
		t.Fatalf("unexpected archived detail: %+v", archived)
	}
	if _, err := os.Stat(filepath.Join(homeDir, "bots", botID, "memory", "archive", "go-style.md")); err != nil {
		t.Fatalf("expected archived file under memory/archive/go-style.md: %v", err)
	}
	if _, err := os.Stat(filepath.Join(homeDir, "bots", botID, "memory", "go-style.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected active go-style.md removed after archive, err=%v", err)
	}
	archiveLog, err := os.ReadFile(filepath.Join(homeDir, "bots", botID, "memory", "archive.md"))
	if err != nil || !strings.Contains(string(archiveLog), "go-style") {
		t.Fatalf("expected archive.md log entry, got %q err=%v", string(archiveLog), err)
	}

	if _, err := svc.RebuildBotMemoryIndex(ctx, botID); err != nil {
		t.Fatalf("RebuildBotMemoryIndex: %v", err)
	}
	afterRebuildIdx, err := svc.ReadMemoryIndex(ctx, botID)
	if err != nil {
		t.Fatalf("ReadMemoryIndex after rebuild: %v", err)
	}
	if strings.Contains(afterRebuildIdx.Content, "go-style") {
		t.Fatalf("archived topic resurrected in MEMORY.md after rebuild:\n%s", afterRebuildIdx.Content)
	}

	// Restore brings go-style back to active status and MEMORY.md.
	restored, err := svc.RestoreArchivedTopic(ctx, botID, "go-style", nil)
	if err != nil {
		t.Fatalf("RestoreArchivedTopic: %v", err)
	}
	if restored.Status != memory.TopicStatusActive || restored.SupersededBy != "" {
		t.Fatalf("unexpected restored detail: %+v", restored)
	}
	afterRestoreIdx, err := svc.ReadMemoryIndex(ctx, botID)
	if err != nil || !strings.Contains(afterRestoreIdx.Content, "go-style") {
		t.Fatalf("restored topic missing from MEMORY.md: %v", err)
	}

	// 6. Corrupt YAML frontmatter refuses silent overwrite, preserves .bak backup, returns errno.Conflict.
	corruptPath := filepath.Join(homeDir, "bots", botID, "memory", "corrupt-topic.md")
	corruptRaw := "---\nname: [unterminated\ndescription: broken\n---\n\nbody\n"
	if err := os.WriteFile(corruptPath, []byte(corruptRaw), 0o600); err != nil {
		t.Fatalf("write corrupt-topic.md: %v", err)
	}
	if _, err := svc.PutBotTopic(ctx, botID, "corrupt-topic", memory.PutTopicInput{
		Description: "Attempt overwrite",
		Type:        memory.TypeReference,
		Body:        "Fresh text",
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("PutBotTopic on corrupt frontmatter = %v, want errno.Conflict", err)
	}
	bakBytes, err := os.ReadFile(corruptPath + ".bak")
	if err != nil || string(bakBytes) != corruptRaw {
		t.Fatalf("expected .bak backup preserving corrupt file, got %q err=%v", string(bakBytes), err)
	}

	// 7. Unknown bot returns 404.
	if _, err := svc.ReadMemoryIndex(ctx, "bot_missing"); !errors.Is(err, errno.NotFound) {
		t.Fatalf("ReadMemoryIndex missing bot err = %v, want errno.NotFound", err)
	}
}

func TestDerivedMemoryIndexHardLineAndByteCaps(t *testing.T) {
	svc, pair, _ := openTestMemoryService(t)
	ctx := t.Context()
	const botID = "bot_mem_cap_test"
	seedBotRow(t, pair, botID)
	if _, err := svc.EnsureBotLayout(ctx, botID, "# Soul\n"); err != nil {
		t.Fatalf("EnsureBotLayout: %v", err)
	}

	// Seed 220 topics with moderately long descriptions so both line (200) and byte (16 KiB) caps engage.
	descPad := strings.Repeat("architecture-guideline-", 3)
	for i := 0; i < 220; i++ {
		name := fmt.Sprintf("topic-%03d", i)
		if _, err := svc.PutBotTopic(ctx, botID, name, memory.PutTopicInput{
			Description: fmt.Sprintf("%s %03d", descPad, i),
			Type:        memory.TypeReference,
			Body:        fmt.Sprintf("Durable fact #%03d.", i),
		}); err != nil {
			t.Fatalf("PutBotTopic %s: %v", name, err)
		}
	}

	doc, err := svc.ReadMemoryIndex(ctx, botID)
	if err != nil {
		t.Fatalf("ReadMemoryIndex: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(doc.Content, "\n"), "\n")
	if len(lines) > memory.MaxMemoryIndexLines {
		t.Fatalf("MEMORY.md lines = %d, exceeds hard cap %d", len(lines), memory.MaxMemoryIndexLines)
	}
	if len(doc.Content) > memory.MaxMemoryIndexBytes {
		t.Fatalf("MEMORY.md bytes = %d, exceeds hard cap %d", len(doc.Content), memory.MaxMemoryIndexBytes)
	}
	if !strings.Contains(doc.Content, "ello memory search") {
		t.Fatalf("expected omission footer guiding to `ello memory search`, got tail:\n%s",
			doc.Content[max(0, len(doc.Content)-300):])
	}
}

func TestMemoryIndexRejectsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink test; Windows junction defense covered by bot junction tests")
	}
	svc, pair, homeDir := openTestMemoryService(t)
	ctx := t.Context()
	const botID = "bot_mem_symlink"
	seedBotRow(t, pair, botID)

	botDir := filepath.Join(homeDir, "bots", botID)
	if err := os.MkdirAll(botDir, 0o700); err != nil {
		t.Fatalf("mkdir botDir: %v", err)
	}
	outside := filepath.Join(filepath.Dir(homeDir), "outside-memory.md")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(botDir, "MEMORY.md")); err != nil {
		t.Fatalf("symlink MEMORY.md: %v", err)
	}

	if _, err := svc.ReadMemoryIndex(ctx, botID); !errors.Is(err, errno.WorkspaceInvalidPath) {
		t.Fatalf("ReadMemoryIndex symlink err = %v, want errno.WorkspaceInvalidPath", err)
	}
}
