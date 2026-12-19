package memory_test

import (
	"errors"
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
		ToolsConfigJSON:       "{}",
		AllowedSkillsJSON:     "[]",
		PatrolConfigJSON:      "{}",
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

func TestMemoryIndexReadWriteAndMirrorSync(t *testing.T) {
	svc, pair, homeDir := openTestMemoryService(t)
	ctx := t.Context()
	const botID = "bot_mem_index_test"
	seedBotRow(t, pair, botID)

	if _, err := svc.EnsureBotLayout(ctx, botID, "# Soul\n"); err != nil {
		t.Fatalf("EnsureBotLayout: %v", err)
	}

	// 1. Read initialized MEMORY.md.
	doc, err := svc.ReadMemoryIndex(ctx, botID)
	if err != nil {
		t.Fatalf("ReadMemoryIndex: %v", err)
	}
	if doc.BotID != botID || doc.Content != memory.DefaultMemoryIndexContent {
		t.Fatalf("unexpected initial memory index doc: %+v", doc)
	}
	wantETag := memory.ComputeETag([]byte(memory.DefaultMemoryIndexContent))
	if doc.ETag != wantETag {
		t.Fatalf("initial etag = %q, want %q", doc.ETag, wantETag)
	}

	// 2. Stale ETag returns 409 ETAG_CONFLICT.
	if _, err := svc.WriteMemoryIndex(ctx, botID, "# Updated\n", "deadbeefdeadbeef"); !errors.Is(err, errno.EtagConflict) {
		t.Fatalf("WriteMemoryIndex stale etag err = %v, want errno.EtagConflict", err)
	}

	// 3. Valid ETag updates BOTH top-level MEMORY.md and memory/MEMORY.md atomically.
	newBody := "# Memory\n\n- 2026-12-19 Keep strict Go contracts.\n"
	updated, err := svc.WriteMemoryIndex(ctx, botID, newBody, doc.ETag)
	if err != nil {
		t.Fatalf("WriteMemoryIndex: %v", err)
	}
	if updated.Content != newBody || updated.ETag != memory.ComputeETag([]byte(newBody)) || updated.UpdatedAt == "" {
		t.Fatalf("unexpected updated memory index doc: %+v", updated)
	}

	topBytes, err := os.ReadFile(filepath.Join(homeDir, "bots", botID, "MEMORY.md"))
	if err != nil {
		t.Fatalf("read top MEMORY.md: %v", err)
	}
	mirrorBytes, err := os.ReadFile(filepath.Join(homeDir, "bots", botID, "memory", "MEMORY.md"))
	if err != nil {
		t.Fatalf("read mirror memory/MEMORY.md: %v", err)
	}
	if string(topBytes) != newBody || string(mirrorBytes) != newBody {
		t.Fatalf("mirror sync mismatch: top=%q mirror=%q", string(topBytes), string(mirrorBytes))
	}

	// 4. Oversized payload (>256 KiB) rejected with 413 PAYLOAD_TOO_LARGE.
	oversized := strings.Repeat("m", memory.MaxMemoryIndexBytes+1)
	if _, err := svc.WriteMemoryIndex(ctx, botID, oversized, updated.ETag); !errors.Is(err, errno.PayloadTooLarge) {
		t.Fatalf("WriteMemoryIndex oversized err = %v, want errno.PayloadTooLarge", err)
	}

	// 5. Unknown bot returns 404 RESOURCE_NOT_FOUND.
	if _, err := svc.ReadMemoryIndex(ctx, "bot_missing"); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("ReadMemoryIndex missing bot err = %v, want errno.ResourceNotFound", err)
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

	if _, err := svc.ReadMemoryIndex(ctx, botID); !errors.Is(err, errno.SymlinkNotAllowed) {
		t.Fatalf("ReadMemoryIndex symlink err = %v, want errno.SymlinkNotAllowed", err)
	}
	if _, err := svc.WriteMemoryIndex(ctx, botID, "evil", memory.ComputeETag(nil)); !errors.Is(err, errno.SymlinkNotAllowed) {
		t.Fatalf("WriteMemoryIndex symlink err = %v, want errno.SymlinkNotAllowed", err)
	}
}
